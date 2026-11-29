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
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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
	// oldSource and oldIntegrity are the afk.lock line an update started
	// from; Apply refuses it if the line is no longer that.
	oldSource, oldIntegrity string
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
			return fmt.Errorf("%s://%s/…: leave the user name and token out of the url; git's own credential helper or ssh key signs in", pu.Scheme, pu.Hostname())
		case pu.RawQuery != "" || pu.Fragment != "" || strings.Contains(u, "?") || strings.Contains(u, "#"):
			return fmt.Errorf("%s://%s/…: a pack url has no ?query or #fragment (afk.lock keeps the url, and a token there would be kept too)", pu.Scheme, pu.Hostname())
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
	return runGit(ctx, dir, nil, args...)
}

// gitEnv is the environment of every git command AFK runs for a pack.
func gitEnv(ctx context.Context, dir string) []string {
	env := append(cleanEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C", "GIT_LFS_SKIP_SMUDGE=1")
	if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" {
		// ssh asks for a passphrase on the terminal unless told not to;
		// an agent or a key without one still works. GIT_SSH_COMMAND
		// wins over core.sshCommand, so the ssh your git config names
		// (a key, a wrapper, Windows' own ssh) is the one given the flag.
		ssh := "ssh"
		cmd := exec.CommandContext(ctx, "git", append(append([]string{}, gitConfig...), "config", "--get", "core.sshCommand")...)
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			ssh = strings.TrimSpace(string(out))
		}
		env = append(env, "GIT_SSH_COMMAND="+ssh+" -o BatchMode=yes")
	}
	return env
}

func runGit(ctx context.Context, dir string, stdin io.Reader, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	full := append(append([]string{}, gitConfig...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = gitEnv(ctx, dir)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("git isn't installed: AFK fetches packs with git")
		}
		msg := strings.TrimSpace(errb.String())
		if strings.Contains(msg, "Host key verification failed") {
			msg += " (AFK runs ssh without a prompt: connect once with ssh or git to accept the host's key)"
		}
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
			"GIT_PROXY_COMMAND", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM":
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

// fetch clones url into a new folder under m.Dir without checking any
// files out, picks the commit (ref, or the default branch when ref is ""),
// and writes that commit's files itself, from git's objects. git never
// checks a pack out, so no filter or attribute in the pack (or in your git
// config) runs on its files, and the pack's size and names are checked
// before anything is written. It returns the folder and the commit.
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
	fail := func(err error) (string, string, error) {
		os.RemoveAll(stage)
		return "", "", err
	}
	if _, err := m.git(ctx, m.Dir, "clone", "--quiet", "--no-checkout", "--no-recurse-submodules", "--", url, stage); err != nil {
		return fail(err)
	}
	commit := ""
	for _, try := range refCandidates(ref) {
		// No --end-of-options: CheckRef makes a ref start with a letter or
		// digit, and rev-parse takes the flag only from git 2.30.
		out, err := m.git(ctx, stage, "rev-parse", "--verify", "--quiet", try+"^{commit}")
		if err != nil {
			continue
		}
		if c := strings.TrimSpace(out); commit == "" {
			commit = c
		} else if c != commit && shortHexRE.MatchString(ref) {
			return fail(fmt.Errorf("%q names both a branch or tag and another commit in %s; give the whole commit id or the branch's full name", ref, url))
		}
		if !shortHexRE.MatchString(ref) {
			break
		}
	}
	if !commitRE.MatchString(commit) {
		if ref == "" {
			return fail(fmt.Errorf("%s has no default branch to install", url))
		}
		return fail(fmt.Errorf("%s has no branch, tag or commit %q", url, ref))
	}
	if err := m.materialize(ctx, stage, commit); err != nil {
		return fail(err)
	}
	return stage, commit, nil
}

// refCandidates are what ref may name, in the order git would take them:
// a branch of the remote, then a tag or a commit.
//
// A whole commit id is only ever that commit, as in git, so a branch
// someone names after it can't move a pinned pack. A shorter hex ref that
// is both a branch or tag and another commit is refused.
// shortHexRE is a ref that could be an abbreviated commit id.
var shortHexRE = regexp.MustCompile(`^[0-9a-f]{4,63}$`)

func refCandidates(ref string) []string {
	if ref == "" {
		return []string{"HEAD"}
	}
	if commitRE.MatchString(ref) {
		return []string{ref}
	}
	return []string{"refs/remotes/origin/" + ref, "refs/tags/" + ref, ref}
}

// materialize writes commit's files into dir. Only regular files: a
// symbolic link or a submodule makes the pack one AFK won't take, and so
// do too many files, too many bytes, or a path that isn't plain, local
// and outside .git.
func (m *Manager) materialize(ctx context.Context, dir, commit string) error {
	out, err := m.git(ctx, dir, "ls-tree", "-r", "-l", "-z", "--full-tree", "--end-of-options", commit)
	if err != nil {
		return err
	}
	var blobs []blob
	var total int64
	for _, rec := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if rec == "" {
			continue
		}
		meta, path, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return fmt.Errorf("git ls-tree printed %q", meta)
		}
		mode, kind, sha, size := f[0], f[1], f[2], f[3]
		if err := checkPackPath(path); err != nil {
			return err
		}
		switch {
		case kind == "commit":
			return fmt.Errorf("the pack has a submodule (%s); a pack's files are its own", path)
		case mode == "120000":
			return fmt.Errorf("the pack has a symbolic link (%s); AFK takes regular files only", path)
		case kind != "blob" || (mode != "100644" && mode != "100755"):
			return fmt.Errorf("the pack has %s, which is not a regular file", path)
		}
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil {
			return fmt.Errorf("git ls-tree printed size %q", size)
		}
		if total += n; total > config.MaxPackBytes {
			return fmt.Errorf("the pack is larger than %d MB outside .git; a pack holds data AFK reads, not assets", config.MaxPackBytes>>20)
		}
		blobs = append(blobs, blob{sha, path})
		if len(blobs) > config.MaxPackFiles {
			return fmt.Errorf("the pack has more than %d files outside .git", config.MaxPackFiles)
		}
	}
	bodies, err := m.blobs(ctx, dir, blobs)
	if err != nil {
		return err
	}
	for i, b := range blobs {
		body := bodies[i]
		to := filepath.Join(dir, filepath.FromSlash(b.path))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		// O_EXCL: AFK creates every folder and file here itself and never
		// a link, so nothing can point a write elsewhere.
		f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = f.WriteString(body)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type blob struct{ sha, path string }

// blobs reads the blobs' contents, in order, with one git cat-file.
func (m *Manager) blobs(ctx context.Context, dir string, blobs []blob) ([]string, error) {
	if len(blobs) == 0 {
		return nil, nil
	}
	if m.Git != nil {
		var out []string
		for _, b := range blobs {
			body, err := m.git(ctx, dir, "cat-file", "blob", b.sha)
			if err != nil {
				return nil, err
			}
			out = append(out, body)
		}
		return out, nil
	}
	var in strings.Builder
	for _, b := range blobs {
		in.WriteString(b.sha + "\n")
	}
	raw, err := runGit(ctx, dir, strings.NewReader(in.String()), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(blobs))
	for _, b := range blobs {
		head, rest, ok := strings.Cut(raw, "\n")
		f := strings.Fields(head)
		if !ok || len(f) != 3 || f[0] != b.sha || f[1] != "blob" {
			return nil, fmt.Errorf("git cat-file printed %q for %s", head, b.path)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || n+1 > len(rest) || rest[n] != '\n' {
			return nil, fmt.Errorf("git cat-file printed a short blob for %s", b.path)
		}
		out = append(out, rest[:n])
		raw = rest[n+1:]
	}
	return out, nil
}

// hfsIgnorable are the code points HFS+ leaves out of a name, so that
// ".g\u200cit" is ".git" there (git's is_hfs_dotgit).
var hfsIgnorable = strings.NewReplacer(
	"\u200c", "", "\u200d", "", "\u200e", "", "\u200f", "", "\u202a", "", "\u202b", "", "\u202c", "", "\u202d", "", "\u202e", "",
	"\u206a", "", "\u206b", "", "\u206c", "", "\u206d", "", "\u206e", "", "\u206f", "", "\ufeff", "")

// checkPackPath refuses a path in a pack's tree that could write outside
// the pack or into its .git: git doesn't check a fetched tree's names
// unless fsck is on.
func checkPackPath(p string) error {
	bad := p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") || !filepath.IsLocal(filepath.FromSlash(p))
	for _, seg := range strings.Split(p, "/") {
		// A name that ends in a dot or a space is another name on
		// Windows, which drops them; one of only dots and spaces is
		// refused with it.
		low := strings.ToLower(hfsIgnorable.Replace(seg))
		bad = bad || seg == "" || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") || low == ".git" || strings.HasPrefix(low, "git~")
	}
	if bad || len(p) > 4096 {
		return fmt.Errorf("the pack has a file AFK won't write: %q", p)
	}
	return nil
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
	p := &Plan{URL: in.URL, Ref: ref, Commit: commit, Old: in.Commit, stage: stage, oldSource: in.Source, oldIntegrity: in.Integrity}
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
		case p.Old != "" && (cur.Source != p.oldSource || cur.Integrity != p.oldIntegrity || cur.Version != p.Ref):
			return fmt.Errorf("the pack %s changed meanwhile; nothing was changed. Check for an update again", name)
		}
		dest := filepath.Join(m.Dir, name)
		// restore puts the replaced folder back after a failed install. If
		// even that fails, the folder is kept where it is, under a name
		// the sweep leaves alone, and the error says where.
		restore := func(cause error) error {
			if old == "" {
				return cause
			}
			if rerr := os.Rename(old, dest); rerr != nil {
				keep := filepath.Join(m.Dir, ".keep-"+name+"-"+randHex())
				if os.Rename(old, keep) != nil {
					// Still a .old- folder: the sweep removes it after an hour.
					err := fmt.Errorf("%v; and the pack's earlier folder couldn't be put back (%v): it is at %s, which AFK removes after an hour; move it to keep it", cause, rerr, old)
					old = ""
					return err
				}
				old = ""
				return fmt.Errorf("%v; and the pack's earlier folder couldn't be put back (%v): it is kept at %s", cause, rerr, keep)
			}
			old = ""
			return cause
		}
		if _, err := os.Lstat(dest); err == nil {
			old = filepath.Join(m.Dir, ".old-"+name+"-"+randHex())
			if err := os.Rename(dest, old); err != nil {
				return err
			}
		}
		if err := os.Rename(p.stage, dest); err != nil {
			return restore(err)
		}
		p.stage = ""
		l.Put(config.Install{Name: name, Kind: "pack", Version: p.Ref, Source: "git:" + p.URL + "@" + p.Commit,
			Integrity: p.Integrity, InstalledAt: now().UTC().Truncate(time.Second)})
		if err := config.WriteLockHeld(m.Lock, l); err != nil {
			// Put the folder back as it was, so afk.lock and it agree.
			// The lock is still held: dest is this install's.
			os.RemoveAll(dest)
			return restore(err)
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
//
// A line of afk.lock whose name isn't a pack's (afk pack list shows it
// quoted) is removed by that quoted name; no folder is touched for it.
func (m *Manager) Remove(name string) error {
	if !config.PackNameRE.MatchString(name) {
		raw, err := strconv.Unquote(name)
		if err != nil {
			return fmt.Errorf("%q is not a pack name", name)
		}
		if config.PackNameRE.MatchString(raw) {
			return fmt.Errorf("remove the pack %s by its name, without quotes", raw)
		}
		return config.EditLock(m.Lock, func(l *config.Lock) error {
			if !l.Remove("pack", raw) {
				return fmt.Errorf("afk.lock has no pack line called %s", name)
			}
			return nil
		})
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
