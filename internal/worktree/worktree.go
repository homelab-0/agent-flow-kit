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

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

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
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Created string `json:"created"`
	// Where is what started the run ("serve", "race", ...).
	Where string `json:"where,omitempty"`
}

// Dir is the folder the run works in: the worktree's copy of the folder
// it was started from.
func (t Tree) Dir() string {
	if t.Sub == "" {
		return t.Path
	}
	return filepath.Join(t.Path, t.Sub)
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

var validRun = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ErrNotRepo is returned by Create for a folder outside any git checkout.
var ErrNotRepo = errors.New("not inside a git checkout")

// ErrNoCommit is returned by Create for a checkout with no commit yet.
var ErrNoCommit = errors.New("the checkout has no commit yet")

// mu keeps AFK's own git worktree add and remove calls from racing each
// other in one process.
var mu sync.Mutex

// git runs git in dir with hooks and the fsmonitor switched off: AFK runs
// these without anyone watching, and a repository's own settings must not
// start a program then.
func git(ctx context.Context, dir string, env []string, stdin []byte, args ...string) (string, error) {
	full := append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(cleanEnv(), env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

// cleanEnv is the environment without the variables that point git at a
// different repository, index or work tree than the one named with -C.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_PREFIX":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// Create makes a worktree for run, from the commit the checkout holding
// dir is on. Changes you haven't committed are not in it: the run starts
// from your last commit.
func Create(ctx context.Context, root, dir, run, where string) (Tree, error) {
	if !validRun.MatchString(run) {
		return Tree{}, fmt.Errorf("%q is not a run id", run)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Tree{}, err
	}
	top, err := git(ctx, abs, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return Tree{}, ErrNotRepo
	}
	top = strings.TrimSpace(top)
	if bare, _ := git(ctx, abs, nil, nil, "rev-parse", "--is-bare-repository"); strings.TrimSpace(bare) == "true" || top == "" {
		return Tree{}, ErrNotRepo
	}
	base, err := git(ctx, top, nil, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil || strings.TrimSpace(base) == "" {
		return Tree{}, ErrNoCommit
	}
	base = strings.TrimSpace(base)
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
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Tree{}, err
	}
	t := Tree{
		Run: run, Repo: top, Sub: sub, Path: filepath.Join(root, run), Branch: BranchPrefix + run,
		Base: base, Created: time.Now().UTC().Format(time.RFC3339), Where: where,
	}
	if _, err := os.Lstat(t.Path); err == nil {
		return Tree{}, fmt.Errorf("a worktree for %s is already there", run)
	}
	mu.Lock()
	_, err = git(ctx, top, nil, nil, "worktree", "add", "--quiet", "-b", t.Branch, t.Path, base)
	mu.Unlock()
	if err != nil {
		return Tree{}, fmt.Errorf("git worktree add: %v", err)
	}
	if err := writeMeta(root, t); err != nil {
		_ = remove(ctx, t)
		return Tree{}, err
	}
	return t, nil
}

func metaPath(root, run string) string { return filepath.Join(root, run+".json") }

func writeMeta(root string, t Tree) error {
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteFile(metaPath(root, t.Run), append(b, '\n'))
}

// Load reads one run's worktree.
func Load(root, run string) (Tree, error) {
	if !validRun.MatchString(run) {
		return Tree{}, fmt.Errorf("%q is not a run id", run)
	}
	b, err := os.ReadFile(metaPath(root, run))
	if errors.Is(err, fs.ErrNotExist) {
		return Tree{}, fmt.Errorf("no worktree for %s", run)
	}
	if err != nil {
		return Tree{}, err
	}
	var t Tree
	if err := json.Unmarshal(b, &t); err != nil {
		return Tree{}, fmt.Errorf("%s: %v", metaPath(root, run), err)
	}
	// The record says where the worktree is, but only one place is
	// AFK's: never act on a path the file points elsewhere.
	if t.Run != run || t.Path != filepath.Join(root, run) || t.Branch != BranchPrefix+run {
		return Tree{}, fmt.Errorf("%s doesn't match its run; leaving it alone", metaPath(root, run))
	}
	return t, nil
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
	out, err := withIndex(ctx, t, func(env []string) (string, error) {
		return git(ctx, t.Path, env, nil, "-c", "core.quotepath=off", "diff", "--cached", "--no-renames", "--name-only", "-z", t.Base)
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

// Patch writes the run's changes as a binary-safe patch against the
// commit it started from.
func Patch(ctx context.Context, t Tree, w io.Writer) error {
	_, err := withIndex(ctx, t, func(env []string) (string, error) {
		full := []string{"-C", t.Path, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull,
			"diff", "--cached", "--binary", "--full-index", "--no-renames", "--no-color", "--no-ext-diff", t.Base}
		cmd := exec.CommandContext(ctx, "git", full...)
		cmd.Env = append(cleanEnv(), env...)
		var errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = w, &errb
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("git diff: %s", strings.TrimSpace(errb.String()))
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
	tmp, err := os.CreateTemp("", "afk-index-")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	tmp.Close()
	os.Remove(name) // git wants to create the index itself
	defer os.Remove(name)
	defer os.Remove(name + ".lock")
	env := []string{"GIT_INDEX_FILE=" + name}
	if _, err := git(ctx, t.Path, env, nil, "read-tree", "HEAD"); err != nil {
		return "", fmt.Errorf("git read-tree: %v", err)
	}
	if _, err := git(ctx, t.Path, env, nil, "add", "-A", "--", "."); err != nil {
		return "", fmt.Errorf("git add: %v", err)
	}
	return fn(env)
}

// Settle is called when a run has ended: a worktree the run changed
// nothing in is removed, with its branch, and kept reports false.
func Settle(ctx context.Context, root string, t Tree) (kept bool, files []string, err error) {
	files, err = Changes(ctx, t)
	if err != nil {
		return true, nil, err
	}
	if len(files) > 0 {
		return true, files, nil
	}
	// The run may have committed and then undone its change, leaving the
	// branch moved but the files as they were; nothing to keep either way.
	return false, nil, Discard(ctx, root, t)
}

// Apply brings a run's changes into the checkout it was started from, as
// uncommitted changes. It applies all of them or none: when one doesn't
// apply, the error says which and why, and your working copy is as it was.
func Apply(ctx context.Context, t Tree) ([]string, error) {
	files, err := Changes(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s changed nothing", t.Run)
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
	// --check first: git apply without --index stops at the first file
	// that fails, but may already have written others. Checking first keeps
	// it all or nothing.
	if _, err := git(ctx, t.Repo, nil, nil, "apply", "--check", "--binary", "--whitespace=nowarn", p); err != nil {
		return nil, fmt.Errorf("the changes don't apply to %s as it is now:\n%v", t.Repo, err)
	}
	if _, err := git(ctx, t.Repo, nil, nil, "apply", "--binary", "--whitespace=nowarn", p); err != nil {
		return nil, fmt.Errorf("git apply: %v", err)
	}
	return files, nil
}

// Discard removes a run's worktree, its branch and AFK's note of it.
func Discard(ctx context.Context, root string, t Tree) error {
	if t.Path != filepath.Join(root, t.Run) || t.Branch != BranchPrefix+t.Run {
		return fmt.Errorf("%s is not AFK's worktree for %s", t.Path, t.Run)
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
	if repoThere {
		if _, err := os.Stat(t.Path); err == nil {
			if _, err := git(ctx, t.Repo, nil, nil, "worktree", "remove", "--force", "--force", t.Path); err != nil {
				return fmt.Errorf("git worktree remove: %v", err)
			}
		} else {
			_, _ = git(ctx, t.Repo, nil, nil, "worktree", "prune")
		}
		if _, err := git(ctx, t.Repo, nil, nil, "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch); err == nil {
			if _, err := git(ctx, t.Repo, nil, nil, "branch", "-D", t.Branch); err != nil {
				return fmt.Errorf("git branch -D %s: %v", t.Branch, err)
			}
		}
		return nil
	}
	// The checkout is gone, so git can't be asked; the folder is AFK's.
	return os.RemoveAll(t.Path)
}
