package assist

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// MaxShorten is the largest file AFK sends to be shortened.
const MaxShorten = 256 << 10

// shortenSystem is what the model is told. It is asked for the file
// alone, so AFK can show the change as a diff.
const shortenSystem = `You shorten instruction files that coding agents (Claude Code, Codex and others) read at the start of every session.
Rewrite the file the user gives you so it is shorter and keeps every rule, command, path, name and constraint it states. Merge repeats, cut filler and explanations an agent doesn't need, and keep its headings and the order of its sections where you can. Don't add anything new.
Answer with the new file only: no preamble, no notes, no code fence around it.`

// Proposal is a shorter version of a file, as the model proposed it.
// Nothing is written until Apply.
type Proposal struct {
	Path   string `json:"path"`
	By     string `json:"by"`
	Before Size   `json:"before"`
	After  Size   `json:"after"`
	Diff   string `json:"diff"`
	Run    string `json:"run,omitempty"`
	// Tokens are what the model's engine reported for the answer.
	Tokens *Tokens `json:"tokens"`

	old, new string
	hash     string
}

// Size is a file's size, counted by AFK.
type Size struct {
	Bytes int `json:"bytes"`
	Lines int `json:"lines"`
}

func sizeOf(s string) Size {
	n := strings.Count(s, "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		n++
	}
	return Size{Bytes: len(s), Lines: n}
}

// Text is the proposed file.
func (p Proposal) Text() string { return p.new }

// Shorten asks the reasoning slot for a shorter version of the file at
// path. AFK checks what comes back: it must be shorter, keep at least a
// fifth of the file, and not be empty.
func Shorten(ctx context.Context, d Deps, path string) (Proposal, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Proposal{}, err
	}
	if len(b) > MaxShorten {
		return Proposal{}, fmt.Errorf("%s is %d KB; AFK sends at most %d KB to be shortened", path, len(b)>>10, MaxShorten>>10)
	}
	old := string(b)
	if strings.TrimSpace(old) == "" {
		return Proposal{}, fmt.Errorf("%s is empty", path)
	}
	a, err := Ask(ctx, d, Request{Slot: Reasoning, Job: "shorten " + filepath.Base(path), System: shortenSystem, Prompt: "The file " + filepath.Base(path) + ":\n\n" + old})
	if err != nil {
		return Proposal{}, err
	}
	nw := unfence(a.Text)
	if strings.HasSuffix(old, "\n") && !strings.HasSuffix(nw, "\n") {
		nw += "\n"
	}
	// A file with Windows line ends keeps them.
	if strings.Contains(old, "\r\n") {
		nw = strings.ReplaceAll(strings.ReplaceAll(nw, "\r\n", "\n"), "\n", "\r\n")
	}
	p := Proposal{Path: path, By: a.By, Run: a.Run, Tokens: a.Tokens, Before: sizeOf(old), After: sizeOf(nw), old: old, new: nw, hash: hashOf(b)}
	switch {
	case strings.TrimSpace(nw) == "":
		return p, errors.New(a.By + " answered with nothing, so there is nothing to offer")
	case len(nw) >= len(old):
		return p, fmt.Errorf("%s proposed %d bytes for a %d-byte file, which is no shorter, so AFK doesn't offer it", a.By, len(nw), len(old))
	case len(nw)*5 < len(old):
		return p, fmt.Errorf("%s proposed %d bytes for a %d-byte file, less than a fifth of it; that is more likely lost rules than a shorter file, so AFK doesn't offer it", a.By, len(nw), len(old))
	}
	p.Diff = Diff(old, nw)
	return p, nil
}

// unfence takes off a code fence around the whole answer, which models
// add though asked not to.
func unfence(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") || !strings.HasSuffix(t, "```") || len(t) < 6 {
		return s
	}
	first, rest, ok := strings.Cut(t, "\n")
	if !ok || strings.Contains(first[3:], "`") {
		return s
	}
	body := strings.TrimSuffix(rest, "```")
	if strings.Contains(body, "\n```") {
		// More than one fence: the file has its own code blocks.
		return s
	}
	return strings.TrimRight(body, "\n") + "\n"
}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Apply writes the proposal, after a backup of the file in backups, if
// the file is still what was proposed against. It returns the backup's
// path.
func Apply(p Proposal, state string, now time.Time) (string, error) {
	if p.hash == "" {
		return "", errors.New("nothing was proposed")
	}
	l, err := statefile.FileLock(state, p.Path)
	if err != nil {
		return "", err
	}
	defer l.Release()
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return "", err
	}
	if hashOf(b) != p.hash {
		return "", fmt.Errorf("%s changed since the proposal; nothing was written (run it again)", p.Path)
	}
	dir := filepath.Join(state, "backups", "assist")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	backup := filepath.Join(dir, now.UTC().Format("20060102T150405.000000000Z")+"-"+filepath.Base(p.Path))
	if err := os.WriteFile(backup, b, 0o600); err != nil {
		return "", err
	}
	if err := statefile.WriteFile(statefile.RealPath(p.Path), []byte(p.new)); err != nil {
		return backup, err
	}
	// The write is atomic, so other contents now are another program's
	// save: AFK leaves them, and the file as it was is in the backup.
	if got, err := os.ReadFile(p.Path); err != nil {
		return backup, fmt.Errorf("%s was written but AFK couldn't read it back (%v); the file as it was is in %s", p.Path, err, backup)
	} else if string(got) != p.new {
		return backup, fmt.Errorf("%s changed again right after AFK wrote it (another program saved it?); AFK left it as it is, and the file as it was is in %s", p.Path, backup)
	}
	return backup, nil
}
