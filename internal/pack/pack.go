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
	"encoding/hex"
	"errors"
	"fmt"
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

// scpLike is [user@]host:path, the host perhaps an alias from
// ~/.ssh/config (work-gh:org/repo).
var scpLike = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9._-]*:[A-Za-z0-9._~/][A-Za-z0-9._~/-]*$`)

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
		case err != nil || pu.Host == "" || strings.HasPrefix(pu.Host, "-") || strings.ContainsAny(u, " \t"):
			return fmt.Errorf("%q is not a pack url", u)
		case pu.Scheme == "https" && pu.User != nil, pu.Scheme == "ssh" && func() bool { _, has := pu.User.Password(); return has }():
			// afk.lock keeps the url; a token in it would be kept too.
			return fmt.Errorf("%s: leave the user name and token out of the url; git's own credential helper or ssh key signs in", pu.Redacted())
		case pu.RawQuery != "" || pu.Fragment != "" || strings.Contains(u, "?") || strings.Contains(u, "#"):
			return fmt.Errorf("%s: a pack url has no ?query or #fragment (afk.lock keeps the url, and a token there would be kept too)", pu.Redacted())
		}
		return nil
	case strings.Contains(u, "::"):
		return fmt.Errorf("%s: AFK fetches packs over https, ssh or from a folder, not through a git transport helper", u)
	case scpLike.MatchString(u) && !strings.Contains(u, "://"):
		return nil
	case strings.HasPrefix(u, `\\`) || strings.HasPrefix(u, "//"):
		// A network share would send your sign-in to that host.
		return fmt.Errorf("%s: a pack folder is on this machine, not a network share", u)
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

// gitConfig is what every git command AFK runs for a pack is given: only
// the https, ssh and file transports (a redirect to anything else is
// refused too), no hooks, submodules or Git LFS filters from the pack, and
// line endings as committed, so a pack hashes the same on every machine.
var gitConfig = []string{
	"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always", "-c", "protocol.file.allow=always",
	"-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false", "-c", "core.autocrlf=false", "-c", "core.eol=lf",
	"-c", "filter.lfs.smudge=", "-c", "filter.lfs.process=", "-c", "filter.lfs.required=false", "-c", "core.fsmonitor=false",
}

// RunGit runs git in dir, without a terminal prompt, without git's ext and
// fd transports, and with none of the variables that point git elsewhere.
func RunGit(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	full := append(append([]string{}, gitConfig...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C", "GIT_LFS_SKIP_SMUDGE=1")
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
		switch k {
		case "GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "GIT_SSL_CERT", "GIT_SSL_KEY",
			"GIT_PROXY_COMMAND", "GIT_CONFIG_GLOBAL":
			// How you reach a host: your ssh key or wrapper, your CA.
		default:
			if strings.HasPrefix(k, "GIT_") || k == "LC_ALL" || k == "LANGUAGE" {
				continue
			}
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
	// Under afk.lock's lock, so it never takes a fetch an Apply is
	// installing.
	// The folders are renamed out of the way under the lock and removed
	// after it is let go.
	var doomed []string
	config.HoldLock(m.Lock, func() error { doomed = m.sweepHeld(); return nil })
	for _, d := range doomed {
		os.RemoveAll(d)
	}
}

func (m *Manager) sweepHeld() []string {
	var doomed []string
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || !(strings.HasPrefix(n, ".stage-") || strings.HasPrefix(n, ".old-") || strings.HasPrefix(n, ".gone-")) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
			to := filepath.Join(m.Dir, ".gone-"+randHex())
			if os.Rename(filepath.Join(m.Dir, n), to) == nil {
				doomed = append(doomed, to)
			}
		}
	}
	return doomed
}

func randHex() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Hash is the content hash of a pack (config.PackHash).
func Hash(dir string) (string, []string, error) { return config.PackHash(dir) }

// Installed is a pack's line in afk.lock.
type Installed struct {
	config.Install
	URL, Commit string
	// Problem says why AFK won't use this line of afk.lock: a name that
	// isn't a pack's, or a source that isn't git:<url>@<commit>.
	Problem string
}

var commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ParseSource splits a pack's lock source, git:<url>@<commit>.
func ParseSource(s string) (url, commit string, ok bool) {
	rest, ok := strings.CutPrefix(s, "git:")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(rest, "@")
	if i < 0 || !commitRE.MatchString(rest[i+1:]) {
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
		u, c, ok := ParseSource(in.Source)
		x := Installed{Install: in, URL: u, Commit: c}
		switch {
		case !config.PackNameRE.MatchString(in.Name):
			x.Name = strings.ToValidUTF8(fmt.Sprintf("%q", in.Name), "?")
			x.Problem = "afk.lock gives it a name that isn't a pack's"
		case !ok:
			x.Problem = "afk.lock's source for it isn't git:<url>@<commit>"
		}
		out = append(out, x)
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
	if in.Problem != "" {
		return nil, in, fmt.Errorf("%s: %s; afk pack remove %s, then add it again", name, in.Problem, name)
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
		if stat, err := m.git(ctx, stage, "diff", "--stat", "--no-color", "--no-ext-diff", "--no-textconv", "--end-of-options", in.Commit, commit, "--"); err == nil {
			p.Stat = strings.TrimRight(stat, "\n")
		}
	}
	return p, in, nil
}

// Apply installs the plan: the pack's folder is replaced and afk.lock
// records its commit and hash. It all happens under afk.lock's lock, so
// two afk commands can't leave one's folder with the other's line. The
// fetched files are hashed again first: what is installed is what the
// plan showed. An add is refused when the pack was installed meanwhile,
// and an update when the pack moved on from the commit it started from.
func (m *Manager) Apply(p *Plan) error {
	if p == nil || p.stage == "" {
		return errors.New("nothing to apply")
	}
	name := p.Manifest.Name
	if !config.PackNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a pack name", name)
	}
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	old := ""
	err := config.HoldLock(m.Lock, func() error {
		if _, err := os.Stat(p.stage); err != nil {
			return errors.New("the fetched pack is gone (a fetch is kept for an hour); fetch it again")
		}
		if got, _, err := Hash(p.stage); err != nil || got != p.Integrity {
			return errors.New("the fetched files changed since they were shown; nothing was installed. Fetch the pack again")
		}
		l, err := config.ReadLock(m.Lock)
		if err != nil {
			return err
		}
		var cur *config.Install
		for i := range l.Installs {
			if l.Installs[i].Kind == "pack" && l.Installs[i].Name == name {
				cur = &l.Installs[i]
			}
		}
		switch {
		case p.Old == "" && cur != nil:
			return fmt.Errorf("a pack called %s was installed meanwhile; nothing was changed", name)
		case p.Old != "" && cur == nil:
			return fmt.Errorf("the pack %s was removed meanwhile; nothing was changed", name)
		case p.Old != "":
			if _, c, _ := ParseSource(cur.Source); c != p.Old {
				return fmt.Errorf("the pack %s changed meanwhile; nothing was changed. Check for an update again", name)
			}
		}
		dest := filepath.Join(m.Dir, name)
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
		l.Put(config.Install{Name: name, Kind: "pack", Version: p.Ref, Source: "git:" + p.URL + "@" + p.Commit,
			Integrity: p.Integrity, InstalledAt: now().UTC().Truncate(time.Second)})
		if err := config.WriteLockHeld(m.Lock, l); err != nil {
			// Put the folder back as it was, so afk.lock and it agree.
			// The lock is still held: dest is this install's.
			os.RemoveAll(dest)
			if old != "" {
				os.Rename(old, dest)
				old = ""
			}
			return err
		}
		return nil
	})
	// The replaced folder goes after the lock is let go: removing it can
	// take a while, and the lock is for quick changes. A .old- folder
	// left behind is swept later.
	if old != "" {
		os.RemoveAll(old)
	}
	return err
}

// Remove takes a pack out: its line in afk.lock and its folder.
func (m *Manager) Remove(name string) error {
	if !config.PackNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a pack name", name)
	}
	return config.HoldLock(m.Lock, func() error {
		l, err := config.ReadLock(m.Lock)
		if err != nil {
			return err
		}
		found := l.Remove("pack", name)
		dir := filepath.Join(m.Dir, name)
		if _, err := os.Lstat(dir); !found && err != nil {
			return fmt.Errorf("no pack called %s is installed", name)
		}
		if found {
			if err := config.WriteLockHeld(m.Lock, l); err != nil {
				return err
			}
		}
		return os.RemoveAll(dir)
	})
}

// Verify reports whether an installed pack's files still hash to what
// afk.lock recorded.
func (m *Manager) Verify(in Installed) (bool, error) {
	if in.Problem != "" {
		return false, errors.New(in.Problem)
	}
	got, _, err := Hash(filepath.Join(m.Dir, in.Name))
	if err != nil {
		return false, err
	}
	return got == in.Integrity, nil
}
