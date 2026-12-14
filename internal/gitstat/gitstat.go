// Package gitstat measures what a session changed in the git repository it
// ran in: files changed and commits made. It only reads; it never writes to
// the repository.
package gitstat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// maxHashed caps how many already-dirty files are fingerprinted up front.
const maxHashed = 500

// Snapshot is the repository state before a session.
type Snapshot struct {
	Dir   string            // top of the work tree once the snapshot is OK
	Head  string            // HEAD commit, "" on an unborn branch
	Dirty map[string]string // path -> content hash of files dirty before
	ok    bool
}

// Change is what the session changed. Nil fields are unknown.
type Change struct {
	Files   *int
	Commits *int
}

// quiet turns off the setting in a repository's own .git/config that makes
// a read-only git command run a program: afk looks at a directory before
// anyone has said they trust it.
var quiet = []string{"-c", "core.fsmonitor=false"}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", dir, "--no-optional-locks"}, quiet...), args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// gitUpTo is git with its output kept to at most max bytes: over reports
// that there was more, and git is stopped then, so a huge diff is never
// held in memory.
func gitUpTo(ctx context.Context, dir string, max int, args ...string) (string, bool, error) {
	if max < 0 {
		max = 0
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", dir, "--no-optional-locks"}, quiet...), args...)...)
	w := &capped{max: max, stop: cancel}
	cmd.Stdout = w
	err := cmd.Run()
	return w.buf.String(), w.over, err
}

// capped keeps the first max bytes written to it, and calls stop once
// more come.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
	stop func()
}

func (w *capped) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room < len(p) {
		w.buf.Write(p[:max(room, 0)])
		if !w.over {
			w.over = true
			w.stop()
		}
		return len(p), nil
	}
	return w.buf.Write(p)
}

func ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// Take records the state of the repository at dir. Outside a repository
// (or without git) the snapshot reports nothing.
func Take(dir string) Snapshot {
	c, cancel := ctx()
	defer cancel()
	s := Snapshot{Dir: dir, Dirty: map[string]string{}}
	if out, err := git(c, dir, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return s
	}
	// git status lists paths from the top of the work tree, so everything
	// below works from there, whichever subdirectory afk started in.
	if out, err := git(c, dir, "rev-parse", "--show-toplevel"); err == nil && strings.TrimSpace(out) != "" {
		dir = strings.TrimSuffix(out, "\n")
		s.Dir = dir
	}
	if out, err := git(c, dir, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		s.Head = strings.TrimSpace(out)
	}
	paths, err := dirty(c, dir)
	if err != nil {
		return s
	}
	if len(paths) > maxHashed {
		return s
	}
	hashes, err := fingerprints(c, dir, paths, false)
	if err != nil {
		return s
	}
	s.Dirty = hashes
	s.ok = true
	return s
}

// OK reports whether the snapshot is from a repository.
func (s Snapshot) OK() bool { return s.ok }

// Since is what changed after the snapshot.
func (s Snapshot) Since() Change {
	ch, _ := s.since()
	return ch
}

// ChangedFiles lists the files changed after the snapshot, sorted, from
// the top of the work tree. ok is false when that isn't known.
func (s Snapshot) ChangedFiles() (files []string, ok bool) {
	ch, set := s.since()
	if ch.Files == nil {
		return nil, false
	}
	for p := range set {
		files = append(files, p)
	}
	sort.Strings(files)
	return files, true
}

// Diff is git's diff of files against the snapshot's commit, as text, cut
// at max bytes (cut reports that). A new file is shown whole, as added.
// With no commit to compare to, only new files are shown. File names are
// taken literally, never as patterns.
func (s Snapshot) Diff(files []string, max int) (diff string, cut bool) {
	if !s.ok || len(files) == 0 {
		return "", false
	}
	c, cancel := ctx()
	defer cancel()
	untracked := map[string]bool{}
	for _, part := range chunks(files, 200) {
		out, err := git(c, s.Dir, append([]string{"--literal-pathspecs", "ls-files", "-z", "--others", "--exclude-standard", "--"}, part...)...)
		if err != nil {
			return "", false
		}
		for _, p := range splitZ(out) {
			untracked[p] = true
		}
	}
	var b strings.Builder
	add := func(text string) bool {
		if b.Len()+len(text) > max {
			b.WriteString(cutAt(text, max-b.Len()))
			return false
		}
		b.WriteString(text)
		return true
	}
	// Files in the commit the snapshot was taken on; any other tracked
	// file is new since, staged or committed.
	old := map[string]bool{}
	if s.Head != "" {
		for _, part := range chunks(files, 200) {
			out, err := git(c, s.Dir, append([]string{"--literal-pathspecs", "ls-tree", "-r", "-z", "--name-only", s.Head, "--"}, part...)...)
			if err != nil {
				return "", false
			}
			for _, p := range splitZ(out) {
				old[p] = true
			}
		}
	}
	var tracked []string
	for _, f := range files {
		switch {
		case untracked[f]:
		case !old[f] && MaySecret(f):
			// New since the snapshot, and its name says it may hold a
			// secret: named, its content left out.
			if !add("new file " + f + ": not shown, its name says it may hold secrets\n") {
				return b.String(), true
			}
		default:
			tracked = append(tracked, f)
		}
	}
	if s.Head != "" {
		for _, part := range chunks(tracked, 200) {
			out, over, err := gitUpTo(c, s.Dir, max-b.Len(), append([]string{"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", s.Head, "--"}, part...)...)
			if err != nil && !over {
				return "", false
			}
			if over {
				out = cutAt(out, len(out)-1)
			}
			if !add(out) || over {
				return b.String(), true
			}
		}
	}
	for _, f := range files {
		if !untracked[f] {
			continue
		}
		if MaySecret(f) {
			// Its name says it may hold a key or password: it is named,
			// and its content stays here.
			if !add("new file " + f + ": not shown, its name says it may hold secrets\n") {
				return b.String(), true
			}
			continue
		}
		// git diff --no-index exits 1 when the files differ.
		out, over, _ := gitUpTo(c, s.Dir, max-b.Len(), "diff", "--no-color", "--no-ext-diff", "--no-index", "--", os.DevNull, f)
		if c.Err() != nil {
			return b.String(), true // git ran out of time: what is here is not all of it
		}
		if over {
			out = cutAt(out, len(out)-1)
		}
		if !add(out) || over {
			return b.String(), true
		}
	}
	return b.String(), false
}

// MaySecret reports a file whose name says it may hold a key, a token or
// a password: a dotfile (.env, .npmrc), a key or certificate, or a name
// with credential, secret, token or password in it.
func MaySecret(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if strings.HasPrefix(base, ".") {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	for _, w := range []string{"credential", "secret", "token", "password", "passwd", "id_rsa", "id_ed25519"} {
		if strings.Contains(base, w) {
			return true
		}
	}
	return false
}

// cutAt is s cut to at most n bytes, at the end of a line when there is
// one, and never inside a UTF-8 character.
func cutAt(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	s = s[:n]
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[:i+1]
	}
	return TrimPartialRune(s)
}

// TrimPartialRune drops a UTF-8 character cut short at the end of s.
func TrimPartialRune(s string) string {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}

func chunks(xs []string, n int) [][]string {
	var out [][]string
	for len(xs) > n {
		out = append(out, xs[:n])
		xs = xs[n:]
	}
	if len(xs) > 0 {
		out = append(out, xs)
	}
	return out
}

func (s Snapshot) since() (Change, map[string]bool) {
	if !s.ok {
		return Change{}, nil
	}
	c, cancel := ctx()
	defer cancel()
	var ch Change
	head := ""
	if out, err := git(c, s.Dir, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		head = strings.TrimSpace(out)
	}
	switch {
	case head == "" || head == s.Head:
		n := 0
		ch.Commits = &n
	case s.Head == "":
		if out, err := git(c, s.Dir, "rev-list", "--count", head); err == nil {
			ch.Commits = atoi(out)
		}
	default:
		if out, err := git(c, s.Dir, "rev-list", "--count", s.Head+".."+head); err == nil {
			ch.Commits = atoi(out)
		}
	}
	files := map[string]bool{}
	// Committed during the session.
	if s.Head != "" && head != "" && head != s.Head {
		out, err := git(c, s.Dir, "diff", "--name-only", "-z", s.Head, head)
		if err != nil {
			return ch, nil
		}
		for _, p := range splitZ(out) {
			files[p] = true
		}
	}
	// Dirty now: new, or changed since the snapshot.
	now, err := dirty(c, s.Dir)
	if err != nil {
		return ch, nil
	}
	var recheck []string
	for _, p := range now {
		if _, was := s.Dirty[p]; was {
			recheck = append(recheck, p)
		} else {
			files[p] = true
		}
	}
	if len(recheck) > 0 {
		hs, err := fingerprints(c, s.Dir, recheck, false)
		if err != nil {
			return ch, nil
		}
		for _, p := range recheck {
			if hs[p] != s.Dirty[p] {
				files[p] = true
			}
		}
	}
	// Dirty before and clean now: committed or reverted, either way changed.
	nowSet := map[string]bool{}
	for _, p := range now {
		nowSet[p] = true
	}
	for p := range s.Dirty {
		if !nowSet[p] {
			files[p] = true
		}
	}
	n := len(files)
	ch.Files = &n
	return ch, files
}

// dirty lists tracked files that differ from HEAD and untracked files that
// are not ignored.
func dirty(c context.Context, dir string) ([]string, error) {
	out, err := git(c, dir, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	parts := splitZ(out)
	for i := 0; i < len(parts); i++ {
		e := parts[i]
		if len(e) < 4 {
			continue
		}
		x := e[0]
		paths = append(paths, e[3:])
		if x == 'R' || x == 'C' {
			i++ // the rename source follows
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// fingerprints reads status paths literally (including embedded newlines).
// A tracked directory replaced with a symlink can leave deleted child
// paths in Git status. Confine those reads to the original checkout.
func fingerprints(c context.Context, dir string, paths []string, strict bool) (map[string]string, error) {
	var remaining int64 = 256 << 20
	out := make(map[string]string, len(paths))
	if len(paths) == 0 {
		return out, nil
	}
	tree, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	for _, file := range paths {
		if err := c.Err(); err != nil {
			return nil, err
		}
		st, err := tree.Lstat(file)
		if os.IsNotExist(err) {
			out[file] = ""
			continue
		}
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		fmt.Fprintf(h, "%o:", st.Mode())
		switch {
		case st.Mode()&os.ModeSymlink != 0:
			target, err := tree.Readlink(file)
			if err != nil {
				return nil, err
			}
			io.WriteString(h, target)
		case st.Mode().IsRegular():
			if strict && st.Size() > remaining {
				return nil, errors.New("changed files exceed 256 MiB")
			}
			f, err := statefile.OpenRegular(tree, file, st)
			if err != nil {
				return nil, err
			}
			stop := context.AfterFunc(c, func() { _ = f.Close() })
			n, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
			stop()
			f.Close()
			if err != nil || n != st.Size() {
				return nil, errors.New("files changed while fingerprinting")
			}
			remaining -= n
		case st.IsDir() && !strict:
			// Ordinary receipts historically count the rest of the checkout
			// even with a dirty submodule or an untracked nested repository.
			out[file] = ""
			continue
		default:
			return nil, errors.New("cannot fingerprint a dirty submodule or special file")
		}
		out[file] = fmt.Sprintf("%x", h.Sum(nil))
	}
	return out, c.Err()
}

func splitZ(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "\x00") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func atoi(s string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &n
}
