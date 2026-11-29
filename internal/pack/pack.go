// Package pack installs, updates and removes packs (afk pack): git
// repositories that hold an afk-pack.toml and files of the kinds AFK
// already reads (package config reads them). A pack is pinned in afk.lock
// by its commit and a hash of its files, and an update shows what would
// change before it is applied.
package pack

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// Git runs git. Tests replace it; nil runs the git on PATH.
type Git func(ctx context.Context, dir string, args ...string) (string, error)

// Manager does the work of afk pack.
type Manager struct {
	Dir  string // where packs are kept (config.PacksDir)
	Lock string // afk.lock
	Git  Git
	Now  func() time.Time
}

// Plan is what an add or an update would bring, before it is applied.
type Plan struct {
	URL, Ref, Commit string
	// Old is the commit installed now; "" for an add.
	Old       string
	Integrity string
	Manifest  config.PackManifest
	Contents  config.PackContents
	// Before is what the installed pack brings now (an update).
	Before config.PackContents
	// Stat is git diff --stat from Old to Commit; "" when history doesn't
	// connect them (a force push), or for an add.
	Stat string
	// Files lists the files the pack holds, outside .git.
	Files []string
	stage string
}

// SameContent reports whether an update changes nothing.
func (p *Plan) SameContent(oldIntegrity string) bool { return p.Integrity == oldIntegrity }

// Discard removes a plan that won't be applied.
func (p *Plan) Discard() {
	if p != nil && p.stage != "" {
		os.RemoveAll(p.stage)
		p.stage = ""
	}
}

var scpLike = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/-]+$`)

// CheckURL says whether AFK will fetch a pack from u: an https:// or
// ssh:// url, user@host:path, or an absolute path on this machine.
// Nothing that starts with "-" and none of git's other transports (ext::,
// fd::, http:// and the rest).
func CheckURL(u string) error {
	switch {
	case u == "", strings.HasPrefix(u, "-"), strings.ContainsAny(u, "\n\r\x00"):
		return fmt.Errorf("%q is not a pack url", u)
	case strings.HasPrefix(u, "https://"), strings.HasPrefix(u, "ssh://"):
		pu, err := url.Parse(u)
		switch {
		case err != nil || pu.Host == "" || strings.HasPrefix(pu.Host, "-"):
			return fmt.Errorf("%q is not a pack url", u)
		case pu.Scheme == "https" && pu.User != nil:
			// afk.lock keeps the url; a token in it would be kept too.
			return fmt.Errorf("%s: leave the user name and token out of the url; git's own credential helper signs in", pu.Redacted())
		}
		return nil
	case strings.Contains(u, "::"):
		return fmt.Errorf("%s: AFK fetches packs over https, ssh or from a folder, not through a git transport helper", u)
	case scpLike.MatchString(u) && !strings.Contains(u, "://"):
		return nil
	case filepath.IsAbs(u):
		return nil
	}
	return fmt.Errorf("%s: a pack url is https://…, ssh://…, user@host:path, or an absolute path", u)
}

var refRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

// CheckRef says whether r can be a pack's --ref: a branch, a tag or a
// commit.
func CheckRef(r string) error {
	if r == "" || (refRE.MatchString(r) && !strings.Contains(r, "..") && !strings.HasSuffix(r, ".lock")) {
		return nil
	}
	return fmt.Errorf("%q is not a branch, tag or commit", r)
}

func (m *Manager) git(ctx context.Context, dir string, args ...string) (string, error) {
	if m.Git != nil {
		return m.Git(ctx, dir, args...)
	}
	return RunGit(ctx, dir, args...)
}

// RunGit runs git in dir, without a terminal prompt, without git's ext and
// fd transports, and with none of the variables that point git elsewhere.
func RunGit(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	full := append([]string{"-c", "protocol.ext.allow=never", "-c", "protocol.fd.allow=never", "-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C")
	cmd.Stdin = nil
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("git isn't installed: AFK fetches packs with git")
		}
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 600 {
			msg = msg[:600]
		}
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return out.String(), nil
}

func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "LC_ALL" || k == "LANGUAGE" {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// fetch clones url into a new folder under m.Dir and checks out ref (the
// default branch when ref is ""). It returns the folder and the commit.
func (m *Manager) fetch(ctx context.Context, url, ref string) (string, string, error) {
	if err := CheckURL(url); err != nil {
		return "", "", err
	}
	if err := CheckRef(ref); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(m.Dir, 0o755); err != nil {
		return "", "", err
	}
	m.sweep()
	stage := filepath.Join(m.Dir, ".stage-"+randHex())
	if _, err := m.git(ctx, m.Dir, "clone", "--quiet", "--no-recurse-submodules", "--", url, stage); err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	if ref != "" {
		target := ref
		if _, err := m.git(ctx, stage, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+ref+"^{commit}"); err == nil {
			target = "refs/remotes/origin/" + ref
		}
		if _, err := m.git(ctx, stage, "-c", "advice.detachedHead=false", "checkout", "--quiet", "--detach", target+"^{commit}", "--"); err != nil {
			os.RemoveAll(stage)
			return "", "", fmt.Errorf("%s has no branch, tag or commit %q", url, ref)
		}
	}
	commit, err := m.git(ctx, stage, "rev-parse", "HEAD")
	if err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	return stage, strings.TrimSpace(commit), nil
}

// sweep removes what an add or update that never finished left in the
// packs folder: a fetch nobody installed, or a replaced folder an update
// didn't get to remove, once it is an hour old.
func (m *Manager) sweep() {
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || !(strings.HasPrefix(n, ".stage-") || strings.HasPrefix(n, ".old-")) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
			os.RemoveAll(filepath.Join(m.Dir, n))
		}
	}
}

func randHex() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Hash is the content hash of a pack: every file outside .git, by path,
// mode and content, and every symbolic link by where it points (AFK never
// follows one in a pack). It returns the files too.
func Hash(dir string) (string, []string, error) {
	h := sha256.New()
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if rel == ".git" {
			return filepath.SkipDir
		}
		switch t := d.Type(); {
		case t.IsDir():
			return nil
		case t&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "L %q %q\n", rel, to)
		case t.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			fh := sha256.New()
			_, err = io.Copy(fh, f)
			f.Close()
			if err != nil {
				return err
			}
			exe := info.Mode()&0o111 != 0
			fmt.Fprintf(h, "F %q %t %x\n", rel, exe, fh.Sum(nil))
		default:
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	sort.Strings(files)
	return "sha256-" + base64.StdEncoding.EncodeToString(h.Sum(nil)), files, nil
}

// Installed is a pack's line in afk.lock.
type Installed struct {
	config.Install
	URL, Commit string
}

// ParseSource splits a pack's lock source, git:<url>@<commit>.
func ParseSource(s string) (url, commit string, ok bool) {
	rest, ok := strings.CutPrefix(s, "git:")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(rest, "@")
	if i < 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// List is the packs afk.lock lists, by name.
func (m *Manager) List() ([]Installed, error) {
	l, err := config.ReadLock(m.Lock)
	if err != nil {
		return nil, err
	}
	var out []Installed
	for _, in := range l.Installs {
		if in.Kind != "pack" {
			continue
		}
		u, c, _ := ParseSource(in.Source)
		out = append(out, Installed{Install: in, URL: u, Commit: c})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Find is the installed pack called name.
func (m *Manager) Find(name string) (Installed, bool, error) {
	list, err := m.List()
	if err != nil {
		return Installed{}, false, err
	}
	for _, p := range list {
		if p.Name == name {
			return p, true, nil
		}
	}
	return Installed{}, false, nil
}

// PlanAdd fetches a pack and reads it, without installing it. Apply
// installs it; Discard drops it.
func (m *Manager) PlanAdd(ctx context.Context, url, ref string) (*Plan, error) {
	stage, commit, err := m.fetch(ctx, url, ref)
	if err != nil {
		return nil, err
	}
	p := &Plan{URL: url, Ref: ref, Commit: commit, stage: stage}
	if err := p.read(); err != nil {
		p.Discard()
		return nil, err
	}
	if _, ok, err := m.Find(p.Manifest.Name); err != nil {
		p.Discard()
		return nil, err
	} else if ok {
		p.Discard()
		return nil, fmt.Errorf("a pack called %s is installed already: afk pack update %s brings it up to date, afk pack remove %s takes it out", p.Manifest.Name, p.Manifest.Name, p.Manifest.Name)
	}
	return p, nil
}

func (p *Plan) read() error {
	m, c, err := config.ReadPack(p.stage)
	if err != nil {
		return err
	}
	p.Manifest, p.Contents = m, c
	p.Integrity, p.Files, err = Hash(p.stage)
	return err
}

// PlanUpdate fetches the newest commit of an installed pack's ref and
// reads it, with what changed since the installed one.
func (m *Manager) PlanUpdate(ctx context.Context, name string) (*Plan, Installed, error) {
	in, ok, err := m.Find(name)
	if err != nil {
		return nil, in, err
	}
	if !ok {
		return nil, in, fmt.Errorf("no pack called %s is installed", name)
	}
	if in.URL == "" {
		return nil, in, fmt.Errorf("afk.lock doesn't say where the pack %s came from", name)
	}
	// Version is the --ref the pack was added with; "" is the default
	// branch.
	ref := in.Version
	stage, commit, err := m.fetch(ctx, in.URL, ref)
	if err != nil {
		return nil, in, err
	}
	p := &Plan{URL: in.URL, Ref: ref, Commit: commit, Old: in.Commit, stage: stage}
	if err := p.read(); err != nil {
		p.Discard()
		return nil, in, err
	}
	if p.Manifest.Name != name {
		p.Discard()
		return nil, in, fmt.Errorf("the pack now calls itself %s, not %s: afk pack remove %s, then afk pack add it again", p.Manifest.Name, name, name)
	}
	if _, c, err := config.ReadPack(filepath.Join(m.Dir, name)); err == nil {
		p.Before = c
	}
	if in.Commit != "" && in.Commit != commit {
		if stat, err := m.git(ctx, stage, "diff", "--stat", "--no-color", "--no-ext-diff", in.Commit, commit, "--"); err == nil {
			p.Stat = strings.TrimRight(stat, "\n")
		}
	}
	return p, in, nil
}

// Apply installs the plan: the pack's folder is replaced and afk.lock
// records its commit and hash.
func (m *Manager) Apply(p *Plan) error {
	if p == nil || p.stage == "" {
		return errors.New("nothing to apply")
	}
	name := p.Manifest.Name
	if !config.PackNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a pack name", name)
	}
	if _, err := os.Stat(p.stage); err != nil {
		return errors.New("the fetched pack is gone (a fetch is kept for an hour); fetch it again")
	}
	dest := filepath.Join(m.Dir, name)
	old := ""
	if _, err := os.Lstat(dest); err == nil {
		old = filepath.Join(m.Dir, ".old-"+name+"-"+randHex())
		if err := os.Rename(dest, old); err != nil {
			return err
		}
	}
	if err := os.Rename(p.stage, dest); err != nil {
		if old != "" {
			os.Rename(old, dest)
		}
		return err
	}
	p.stage = ""
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	err := config.EditLock(m.Lock, func(l *config.Lock) error {
		l.Put(config.Install{Name: name, Kind: "pack", Version: p.Ref, Source: "git:" + p.URL + "@" + p.Commit,
			Integrity: p.Integrity, InstalledAt: now().UTC().Truncate(time.Second)})
		return nil
	})
	if err != nil {
		// Put the folder back as it was, so afk.lock and it agree.
		os.RemoveAll(dest)
		if old != "" {
			os.Rename(old, dest)
		}
		return err
	}
	if old != "" {
		os.RemoveAll(old)
	}
	return nil
}

// Remove takes a pack out: its line in afk.lock and its folder.
func (m *Manager) Remove(name string) error {
	if !config.PackNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a pack name", name)
	}
	found := false
	err := config.EditLock(m.Lock, func(l *config.Lock) error {
		found = l.Remove("pack", name)
		return nil
	})
	if err != nil {
		return err
	}
	dir := filepath.Join(m.Dir, name)
	_, statErr := os.Lstat(dir)
	if !found && statErr != nil {
		return fmt.Errorf("no pack called %s is installed", name)
	}
	return os.RemoveAll(dir)
}

// Verify reports whether an installed pack's files still hash to what
// afk.lock recorded.
func (m *Manager) Verify(in Installed) (bool, error) {
	got, _, err := Hash(filepath.Join(m.Dir, in.Name))
	if err != nil {
		return false, err
	}
	return got == in.Integrity, nil
}
