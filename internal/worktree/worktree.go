// Package worktree gives a run that edits files without anyone watching
// its own git worktree and branch, so its changes stay out of your working
// copy until you bring them in.
//
// A worktree keeps changes apart. It is not a sandbox: the CLI that runs
// in it can still read and write anything your user can.
//
// Each run's worktree is <root>/<run>, on the branch afk/<run>, started
// from the commit your checkout was on. Beside it, <root>/<run>.json says
// which repository it belongs to and where it started. AFK never commits
// in a worktree and never stages anything there: what a run changed is
// read through a separate index of AFK's own.
//
// Everything in the worktree, its .git file included, is the run's to
// change. So after the worktree is made, AFK never lets git find the
// repository from there: every later command names the worktree's git
// folder (recorded when it was made) and its work tree outright.
package worktree

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// processIdent is swapped in tests.
var processIdent = localengine.ProcessIdent

// selfIdent is this process's own start time, read once.
var selfIdent = sync.OnceValue(func() string { return processIdent(os.Getpid()) })

// BranchPrefix is the start of every branch AFK makes for a run.
const BranchPrefix = "afk/"

// Tree is one run's worktree.
type Tree struct {
	Run string `json:"run"`
	// Repo is the top folder of the checkout the run was started from;
	// Sub is the folder inside it the run worked in ("" for the top).
	Repo string `json:"repo"`
	Sub  string `json:"sub,omitempty"`
	// Path is the worktree's own top folder, Branch its branch and Base
	// the commit it started from.
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	// GitDir is the worktree's git folder inside the checkout's
	// repository (<common>/worktrees/<name>), read when it was made.
	GitDir  string `json:"git_dir"`
	Created string `json:"created"`
	// Where is what started the run ("serve", "race", ...).
	Where string `json:"where,omitempty"`
	// Running is set while the run is going, with the process that runs
	// it; afk runs leaves such a worktree alone.
	Running bool `json:"running,omitempty"`
	PID     int  `json:"pid,omitempty"`
	// PIDIdent is that process's start time as the OS reports it, so a
	// later process given the same PID (after a reboot, say) isn't taken
	// for the run's owner.
	PIDIdent string `json:"pid_ident,omitempty"`
}

// Dir is the folder the run works in: the worktree's copy of the folder
// it was started from.
func (t Tree) Dir() string {
	if t.Sub == "" {
		return t.Path
	}
	return filepath.Join(t.Path, t.Sub)
}

// Busy says the run is still going: it hasn't been settled, and the
// process that runs it is alive.
func (t Tree) Busy() bool {
	if !t.Running || t.PID <= 0 {
		return false
	}
	// A queued worktree can be old when its new owner adopts it.
	// Age alone never proves that a live writer has stopped. The
	// owner's start time does: a reused PID has a different one.
	if !alive(t.PID) {
		return false
	}
	if t.PIDIdent == "" {
		return true
	}
	// A start time that can't be read now proves nothing: stay busy.
	cur := processIdent(t.PID)
	return cur == "" || cur == t.PIDIdent
}

// Root is where the worktrees are kept: $XDG_STATE_HOME/afk/worktrees, or
// ~/.local/state/afk/worktrees.
func Root(home string, getenv func(string) string) string {
	state := ""
	if getenv != nil {
		state = getenv("XDG_STATE_HOME")
	}
	if state == "" || !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "afk", "worktrees")
}

// NewID is a run id for a worktree whose run has no record of its own.
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "w-" + hex.EncodeToString(b)
}

var (
	validRun = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	validSHA = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// ErrNotRepo is returned by Create for a folder outside any git checkout.
var ErrNotRepo = errors.New("not inside a git checkout")

// ErrNoCommit is returned by Create for a checkout with no commit yet.
var ErrNoCommit = errors.New("the checkout has no commit yet")

// ErrNotCommitted is returned by Create when the folder is in a checkout
// but not in its last commit (new, or ignored), so the worktree would
// have no copy of it.
var ErrNotCommitted = errors.New("the folder isn't in the checkout's last commit")

// mu keeps AFK's own git worktree add and remove calls from racing each
// other in one process.
var mu sync.Mutex

// gitErr is a git command that ran and failed.
type gitErr struct {
	code int
	msg  string
}

func (e *gitErr) Error() string { return e.msg }

func exitCode(err error) int {
	var ge *gitErr
	if errors.As(err, &ge) {
		return ge.code
	}
	return -1
}

// noHooks is an empty folder of AFK's own for core.hooksPath, so no hook
// of the repository's runs for AFK's own git commands. It lives with
// your other per-user files, not in a shared temp folder another user
// could fill; when it isn't there as made (a folder, yours only, empty),
// the null device stands in.
func noHooks() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return os.DevNull
	}
	d := filepath.Join(base, "afk", "no-hooks")
	_ = os.MkdirAll(d, 0o700)
	fi, err := os.Lstat(d)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return os.DevNull
	}
	if ents, err := os.ReadDir(d); err != nil || len(ents) > 0 {
		return os.DevNull
	}
	return d
}

// safety is what every AFK git command runs with: no hooks, no fsmonitor,
// and none of the diff settings that turn a patch into something git
// apply can't read back (no prefix, no context) or into something else
// than the file (textconv, external diff).
func safety() []string {
	return []string{
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + noHooks(),
		"-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false", "-c", "diff.context=3",
		"-c", "diff.external=", "-c", "core.quotepath=off",
	}
}

// git runs git in dir with the repository found the usual way: for the
// checkout you work in, which AFK only reads from and applies to.
func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	return gitRun(ctx, append([]string{"-C", dir}, args...), env, nil)
}

// inTree runs git on a run's worktree with its git folder and work tree
// named outright, never found from the worktree's own (changeable) .git
// file.
func inTree(ctx context.Context, t Tree, env []string, out io.Writer, args ...string) (string, error) {
	env = append([]string{"GIT_DIR=" + t.GitDir, "GIT_WORK_TREE=" + t.Path}, env...)
	return gitRun(ctx, append([]string{"-C", t.Path}, args...), env, out)
}

// inTreeIn is inTree with stdin.
func inTreeIn(ctx context.Context, t Tree, env []string, in io.Reader, args ...string) (string, error) {
	env = append([]string{"GIT_DIR=" + t.GitDir, "GIT_WORK_TREE=" + t.Path}, env...)
	return gitRunIn(ctx, append([]string{"-C", t.Path}, args...), env, nil, in)
}

func gitRun(ctx context.Context, args, env []string, w io.Writer) (string, error) {
	return gitRunIn(ctx, args, env, w, nil)
}

func gitRunIn(ctx context.Context, args, env []string, w io.Writer, in io.Reader) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append(safety(), args...)...)
	cmd.Stdin = in
	// Git's messages in English: "not a git repository" is read below.
	cmd.Env = append(append(cleanEnv(), "LC_ALL=C", "LANGUAGE="), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if w != nil {
		cmd.Stdout = w
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return out.String(), ctx.Err()
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return out.String(), err // git didn't run at all
		}
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), &gitErr{code: ee.ExitCode(), msg: msg}
	}
	return out.String(), nil
}

// cleanEnv is the environment without the variables that point git at a
// different repository, index or work tree than the one AFK names.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "LC_ALL", "LANGUAGE",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_PREFIX",
			"GIT_EXTERNAL_DIFF", "GIT_DIFF_OPTS", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// Create makes a worktree for run, from the commit the checkout holding
// dir is on, and marks it running. Changes you haven't committed are not
// in it: the run starts from your last commit. Settle ends the run.
func Create(ctx context.Context, root, dir, run, where string) (Tree, error) {
	if !validRun.MatchString(run) {
		return Tree{}, fmt.Errorf("%q is not a run id", run)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Tree{}, err
	}
	top, err := git(ctx, abs, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		// Only git saying so means "not a checkout"; git missing, a
		// timeout or anything else is an error, not a reason to run in
		// your folder.
		if exitCode(err) == 128 && strings.Contains(err.Error(), "not a git repository") {
			return Tree{}, ErrNotRepo
		}
		return Tree{}, fmt.Errorf("git rev-parse: %v", err)
	}
	// git prints C:/like/this on Windows; Load only trusts a clean,
	// native path, so store it the way filepath would write it.
	top = strings.TrimSpace(top)
	if top == "" {
		return Tree{}, ErrNotRepo
	}
	top = filepath.Clean(top)
	base, err := git(ctx, top, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return Tree{}, ErrNoCommit
		}
		return Tree{}, fmt.Errorf("git rev-parse HEAD: %v", err)
	}
	base = strings.TrimSpace(base)
	if !validSHA.MatchString(base) {
		return Tree{}, fmt.Errorf("git rev-parse HEAD gave %q", base)
	}
	sub := ""
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	realTop := top
	if r, err := filepath.EvalSymlinks(top); err == nil {
		realTop = r
	}
	if rel, err := filepath.Rel(realTop, abs); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		sub = rel
	}
	if sub != "" {
		// The worktree only has what is committed: a new or ignored
		// folder wouldn't be there to run in.
		if out, err := git(ctx, top, nil, "ls-tree", "-d", "--name-only", base, "--", filepath.ToSlash(sub)); err != nil || strings.TrimSpace(out) == "" {
			return Tree{}, ErrNotCommitted
		}
	}
	if _, err := git(ctx, top, nil, "rev-parse", "--verify", "--quiet", "refs/heads/afk"); err == nil {
		return Tree{}, errors.New("this repository has a branch named afk, so git can't make afk/<run> branches beside it; rename it (for afk serve, turning serve.worktrees off also works)")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Tree{}, err
	}
	t := Tree{
		Run: run, Repo: top, Sub: sub, Path: filepath.Join(root, run), Branch: BranchPrefix + run,
		Base: base, Created: time.Now().UTC().Format(time.RFC3339), Where: where,
		Running: true, PID: os.Getpid(), PIDIdent: selfIdent(),
	}
	for _, path := range []string{t.Path, metaPath(root, run)} {
		if _, err := os.Lstat(path); err == nil {
			return Tree{}, fmt.Errorf("a worktree for %s is already there", run)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return Tree{}, err
		}
	}
	mu.Lock()
	_, err = git(ctx, top, nil, "worktree", "add", "--quiet", "-b", t.Branch, t.Path, base)
	mu.Unlock()
	if err != nil {
		// A collision can mean the branch or path belongs to another
		// run. Only a successful add gives us ownership for cleanup.
		return Tree{}, fmt.Errorf("git worktree add: %v", err)
	}
	// Read the git folder now, before anything has run in the worktree.
	gd, err := git(ctx, t.Path, nil, "rev-parse", "--absolute-git-dir")
	if err == nil {
		t.GitDir = filepath.Clean(strings.TrimSpace(gd))
		err = checkGitDir(ctx, t)
	}
	if err == nil {
		err = writeMeta(root, t)
	}
	if err != nil {
		cleanup(t)
		return Tree{}, err
	}
	return t, nil
}

// checkGitDir makes sure GitDir is the checkout's own record of this
// worktree: <common>/worktrees/<name>, with a gitdir file naming Path.
func checkGitDir(ctx context.Context, t Tree) error {
	if t.GitDir == "" || !filepath.IsAbs(t.GitDir) {
		return fmt.Errorf("no git folder recorded for %s", t.Run)
	}
	common, err := git(ctx, t.Repo, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("git rev-parse --git-common-dir: %v", err)
	}
	want := filepath.Join(filepath.Clean(strings.TrimSpace(common)), "worktrees")
	if filepath.Dir(t.GitDir) != want && !sameDir(filepath.Dir(t.GitDir), want) {
		return fmt.Errorf("%s is not one of %s's worktrees", t.GitDir, t.Repo)
	}
	b, err := os.ReadFile(filepath.Join(t.GitDir, "gitdir"))
	if err != nil {
		return err
	}
	if p := filepath.Dir(strings.TrimSpace(string(b))); p != t.Path && !sameDir(p, t.Path) {
		return fmt.Errorf("%s belongs to %s, not %s", t.GitDir, p, t.Path)
	}
	return nil
}

func sameDir(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// cleanup undoes a Create that went wrong, on its own clock: the
// caller's may be the one that ran out.
func cleanup(t Tree) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	mu.Lock()
	defer mu.Unlock()
	_, _ = git(ctx, t.Repo, nil, "worktree", "unlock", t.Path)
	_, _ = git(ctx, t.Repo, nil, "worktree", "remove", "--force", "--force", t.Path)
	_ = os.RemoveAll(t.Path)
	_, _ = git(ctx, t.Repo, nil, "worktree", "prune")
	if _, err := git(ctx, t.Repo, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch); err == nil {
		_, _ = git(ctx, t.Repo, nil, "branch", "-D", t.Branch)
	}
}

func metaPath(root, run string) string { return filepath.Join(root, run+".json") }

func writeMeta(root string, t Tree) error {
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteFile(metaPath(root, t.Run), append(b, '\n'))
}

// ErrNoWorktree is what Load's error is (errors.Is) when the run has no
// worktree: it changed nothing, or its changes were applied or discarded.
var ErrNoWorktree = errors.New("no worktree")

type noTree string

func (n noTree) Error() string        { return "no worktree for " + string(n) }
func (n noTree) Is(target error) bool { return target == ErrNoWorktree }

// Load reads one run's worktree.
func Load(root, run string) (Tree, error) {
	if !validRun.MatchString(run) {
		return Tree{}, fmt.Errorf("%q is not a run id", run)
	}
	b, err := os.ReadFile(metaPath(root, run))
	if errors.Is(err, fs.ErrNotExist) {
		return Tree{}, noTree(run)
	}
	if err != nil {
		return Tree{}, err
	}
	var t Tree
	if err := json.Unmarshal(b, &t); err != nil {
		return Tree{}, fmt.Errorf("%s: %v", metaPath(root, run), err)
	}
	// The note says where the worktree is, but only one place is AFK's:
	// never act on a note that points anywhere else.
	switch {
	case t.Run != run || t.Path != filepath.Join(root, run) || t.Branch != BranchPrefix+run:
	case !validSHA.MatchString(t.Base):
	case !filepath.IsAbs(t.Repo) || filepath.Clean(t.Repo) != t.Repo:
	case t.Sub != "" && (filepath.IsAbs(t.Sub) || t.Sub == ".." || strings.HasPrefix(t.Sub, ".."+string(filepath.Separator)) || filepath.Clean(t.Sub) != t.Sub):
	case !filepath.IsAbs(t.GitDir):
	default:
		return t, nil
	}
	return Tree{}, fmt.Errorf("%s doesn't match its run; leaving it alone", metaPath(root, run))
}

// List is every worktree AFK has kept, oldest first.
func List(root string) ([]Tree, error) {
	ents, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Tree
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		t, err := Load(root, strings.TrimSuffix(name, ".json"))
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].Run < out[j].Run
	})
	return out, nil
}

// Changes are the files a run changed, against the commit it started
// from: what it committed, what it left uncommitted and the new files it
// made (ignored files left out, as git leaves them out). The worktree's
// own index is not touched.
func Changes(ctx context.Context, t Tree) ([]string, error) {
	return ChangesSince(ctx, t, t.Base)
}

// Mark records the Git tree of the visible files, without a commit or a
// change to either live index. The object is unreferenced and short-lived.
func Mark(ctx context.Context, t Tree) (string, error) {
	out, err := withIndex(ctx, t, func(env []string) (string, error) {
		return inTree(ctx, t, env, nil, "write-tree")
	})
	return strings.TrimSpace(out), err
}

// ChangesSince compares the current files with a commit or earlier Mark.
// A path edited twice or restored by a check is still a change from Mark.
func ChangesSince(ctx context.Context, t Tree, base string) ([]string, error) {
	if !validSHA.MatchString(base) {
		return nil, errors.New("invalid worktree comparison base")
	}
	out, err := withIndex(ctx, t, func(env []string) (string, error) {
		return inTree(ctx, t, env, nil, "diff-index", "--cached", "--no-renames", "--name-only", "-z", base, "--")
	})
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, nil
}

// Nested are the changes git can't carry in a patch: submodules (or
// repositories the run cloned inside the worktree) whose content changed.
// A patch holds only their commit, so Apply refuses them and Settle keeps
// the worktree.
func Nested(ctx context.Context, t Tree) ([]string, error) {
	var nested []string
	seen := map[string]bool{}
	// Gitlinks the run added or moved.
	raw, err := withIndex(ctx, t, func(env []string) (string, error) {
		return inTree(ctx, t, env, nil, "diff-index", "--cached", "--no-renames", "--raw", "-z", t.Base, "--")
	})
	if err != nil {
		return nil, err
	}
	parts := strings.Split(raw, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		meta, path := parts[i], parts[i+1]
		f := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(f) >= 2 && (f[0] == "160000" || f[1] == "160000") && !seen[path] {
			seen[path] = true
			nested = append(nested, path)
		}
	}
	// Submodules the run filled in. A worktree starts with every
	// submodule folder empty, so one with anything in it now holds work
	// a patch can't carry. This never runs git inside the submodule,
	// whose .git the run could have pointed anywhere.
	lt, err := inTree(ctx, t, nil, nil, "ls-tree", "-r", "-z", "--full-tree", t.Base)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %v", err)
	}
	for _, e := range strings.Split(lt, "\x00") {
		meta, path, ok := strings.Cut(e, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") || seen[path] {
			continue
		}
		if ents, err := os.ReadDir(filepath.Join(t.Path, filepath.FromSlash(path))); err == nil && len(ents) > 0 {
			seen[path] = true
			nested = append(nested, path)
		}
	}
	sort.Strings(nested)
	return nested, nil
}

// Patch writes the run's changes as a binary-safe patch against the
// commit it started from, made with git's plumbing so no diff setting of
// yours changes what it holds.
func Patch(ctx context.Context, t Tree, w io.Writer) error {
	_, err := withIndex(ctx, t, func(env []string) (string, error) {
		_, err := inTree(ctx, t, env, w, "diff-index", "--cached", "-p", "--binary", "--full-index",
			"--no-renames", "--no-textconv", "--no-ext-diff", "--no-color", t.Base, "--")
		if err != nil {
			return "", fmt.Errorf("git diff-index: %v", err)
		}
		return "", nil
	})
	return err
}

// patch writes the patch to a file, so a large one is never held whole
// in memory.
func patch(ctx context.Context, t Tree, to string) error {
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return Patch(ctx, t, f)
}

// withIndex runs fn with a throwaway index holding everything in the
// worktree, so a diff against Base sees new files without AFK staging
// anything in the worktree's own index.
func withIndex(ctx context.Context, t Tree, fn func(env []string) (string, error)) (string, error) {
	if fi, err := os.Stat(t.Path); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("the worktree for %s is gone (%s)", t.Run, t.Path)
	}
	if err := checkGitDir(ctx, t); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "afk-index-")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	tmp.Close()
	os.Remove(name) // git wants to create the index itself
	defer os.Remove(name)
	defer os.Remove(name + ".lock")
	// The index is built from HEAD, never copied from the worktree's own:
	// that one can carry assume-unchanged or skip-worktree marks (from
	// core.ignoreStat, or set by the run) that would hide its edits.
	env := []string{"GIT_INDEX_FILE=" + name}
	if _, err := inTree(ctx, t, env, nil, "read-tree", "HEAD"); err != nil {
		return "", fmt.Errorf("git read-tree: %v", err)
	}
	if _, err := inTree(ctx, t, env, nil, "add", "-A", "--", "."); err != nil {
		return "", fmt.Errorf("git add: %v", err)
	}
	return fn(env)
}

// Settle is called when a run has ended. It marks the worktree as no
// longer running, and removes it with its branch when the run changed
// nothing; kept says it is still there.
func Settle(ctx context.Context, root string, t *Tree) (kept bool, files []string, err error) {
	t.Running, t.PID, t.PIDIdent = false, 0, ""
	files, err = Changes(ctx, *t)
	if err != nil {
		_ = writeMeta(root, *t)
		return true, nil, err
	}
	nested, err := Nested(ctx, *t)
	if err != nil || len(files) > 0 || len(nested) > 0 {
		_ = writeMeta(root, *t)
		return true, append(files, nested...), err
	}
	// The run may have committed and then undone its change, leaving the
	// branch moved but the files as they were; nothing to keep either way.
	// The note says the run ended first, so a removal that fails leaves a
	// worktree afk runs can still remove.
	_ = writeMeta(root, *t)
	return false, nil, Discard(ctx, root, *t)
}

// ErrBusy is returned for a run that is still going.
var ErrBusy = errors.New("the run is still going; wait for it to end")

// Apply brings a run's changes into the checkout it was started from, as
// uncommitted changes. It applies all of them or none: when one doesn't
// apply, the error says which and why, and your working copy is as it was.
func Apply(ctx context.Context, t Tree) ([]string, error) {
	if t.Busy() {
		return nil, ErrBusy
	}
	files, err := Changes(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s changed nothing", t.Run)
	}
	nested, err := Nested(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(nested) > 0 {
		return nil, fmt.Errorf("%s changed what is inside %s, which a patch can't carry; look in %s and bring those changes over yourself", t.Run, strings.Join(nested, ", "), t.Path)
	}
	if fi, err := os.Stat(t.Repo); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("the checkout %s is not there any more", t.Repo)
	}
	dir, err := os.MkdirTemp("", "afk-apply-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "run.patch")
	if err := patch(ctx, t, p); err != nil {
		return nil, err
	}
	if err := applyPatch(ctx, t.Repo, p); err != nil {
		return nil, err
	}
	return files, nil
}

func applyPatch(ctx context.Context, repo, p string) error {
	// --check first: git apply without --index stops at the first file
	// that fails, but may already have written others. Checking first keeps
	// it all or nothing.
	if _, err := git(ctx, repo, nil, "apply", "--check", "--binary", "--whitespace=nowarn", p); err != nil {
		return fmt.Errorf("the changes don't apply to %s as it is now:\n%v", repo, err)
	}
	if _, err := git(ctx, repo, nil, "apply", "--binary", "--whitespace=nowarn", p); err != nil {
		return fmt.Errorf("git apply: %v", err)
	}
	return nil
}

// applyPatchData is applyPatch for a patch held in memory, given to git
// on stdin so no file can change between the check and the apply.
func applyPatchData(ctx context.Context, repo, base string, data []byte) error {
	gitIn := func(args ...string) (string, error) {
		return gitRunIn(ctx, append([]string{"-C", repo}, args...), nil, nil, bytes.NewReader(data))
	}
	if _, err := gitIn("apply", "--check", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return fmt.Errorf("the changes don't apply to %s as it is now:\n%v", repo, err)
	}
	if head, err := git(ctx, repo, nil, "rev-parse", "--verify", "HEAD"); err != nil || strings.TrimSpace(head) != base {
		return errors.New("checkout moved from the original commit")
	}
	if _, err := gitIn("apply", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return fmt.Errorf("git apply: %v", err)
	}
	return nil
}

// Discard removes a run's worktree, its branch and AFK's note of it.
func Discard(ctx context.Context, root string, t Tree) error {
	if t.Path != filepath.Join(root, t.Run) || t.Branch != BranchPrefix+t.Run {
		return fmt.Errorf("%s is not AFK's worktree for %s", t.Path, t.Run)
	}
	if t.Busy() {
		return ErrBusy
	}
	if err := remove(ctx, t); err != nil {
		return err
	}
	if err := os.Remove(metaPath(root, t.Run)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func remove(ctx context.Context, t Tree) error {
	mu.Lock()
	defer mu.Unlock()
	repoThere := false
	if fi, err := os.Stat(t.Repo); err == nil && fi.IsDir() {
		repoThere = true
	}
	if !repoThere {
		// The checkout is gone, so git can't be asked; the folder is AFK's.
		return os.RemoveAll(t.Path)
	}
	if _, err := os.Stat(t.Path); err == nil {
		if _, err := git(ctx, t.Repo, nil, "worktree", "remove", "--force", t.Path); err != nil {
			// The run may have changed the worktree's .git file, so git
			// no longer knows it as its own; the folder is AFK's, so it
			// goes, and prune drops git's record of it.
			if rerr := os.RemoveAll(t.Path); rerr != nil {
				return fmt.Errorf("git worktree remove: %v", err)
			}
		}
	}
	_, _ = git(ctx, t.Repo, nil, "worktree", "prune")
	if _, err := git(ctx, t.Repo, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch); err == nil {
		if _, err := git(ctx, t.Repo, nil, "branch", "-D", t.Branch); err != nil {
			return fmt.Errorf("git branch -D %s: %v", t.Branch, err)
		}
	}
	return nil
}

// Adopt marks the worktree as run by this process, for a run made in one
// process and run in another (afk bg makes it, its supervisor runs it).
func Adopt(root string, t *Tree) error {
	t.Running, t.PID, t.PIDIdent = true, os.Getpid(), selfIdent()
	return writeMeta(root, *t)
}
