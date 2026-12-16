package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// MaxComparePatch is the largest patch afk runs prove holds for a check.
const MaxComparePatch = 64 << 20

// Candidate freezes one binary patch for comparison. Only the caller's
// check runs in the exported folders. No branch or Git checkout is created.
//
// The patch is held in memory and handed to git on stdin, never read back
// from a file: the check runs as the same user, and a process it leaves
// behind could otherwise swap a file between the digest check and git apply.
type Candidate struct {
	tree        Tree
	dir, digest string
	data        []byte
}

func Capture(ctx context.Context, t Tree) (*Candidate, error) {
	if t.Busy() {
		return nil, errors.New("run has no confirmed end, cannot compare")
	}
	nested, err := Nested(ctx, t)
	if err != nil {
		return nil, err
	}
	if len(nested) > 0 {
		return nil, errors.New("cannot compare changes inside nested repositories")
	}
	dir, err := os.MkdirTemp("", "afk-compare-")
	if err != nil {
		return nil, err
	}
	c := &Candidate{tree: t, dir: dir}
	var buf capBuffer
	if err = Patch(ctx, t, &buf); err == nil && buf.over {
		err = fmt.Errorf("the patch is over %d MiB, too large to compare", MaxComparePatch>>20)
	} else if err == nil && buf.Len() == 0 {
		err = errors.New("no patch to compare")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	c.data = buf.Bytes()
	c.digest = fmt.Sprintf("%x", sha256.Sum256(c.data))
	return c, nil
}

// capBuffer keeps at most MaxComparePatch bytes and notes when more came.
// The buffer is a named field, not embedded: an embedded bytes.Buffer
// would promote ReadFrom, which io.Copy prefers and which skips the cap.
type capBuffer struct {
	buf  bytes.Buffer
	over bool
}

func (b *capBuffer) Write(p []byte) (int, error) {
	if b.over || b.buf.Len()+len(p) > MaxComparePatch {
		b.over = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *capBuffer) Len() int      { return b.buf.Len() }
func (b *capBuffer) Bytes() []byte { return b.buf.Bytes() }

func (c *Candidate) Close()         { _ = RemoveAll(c.dir) }
func (c *Candidate) Digest() string { return c.digest }

// Show writes the frozen diff, so review never displays a later patch.
func (c *Candidate) Show(w io.Writer) error {
	_, err := io.Copy(w, bytes.NewReader(c.data))
	return err
}

// RemoveAll is os.RemoveAll that also clears folders a check made
// read-only (Go's module cache is), so a scratch copy never stays behind.
func RemoveAll(dir string) error {
	if err := os.RemoveAll(dir); err == nil {
		return nil
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// Baseline exports just the starting commit for a preflight check. The
// command never runs in the new agent worktree or the original checkout.
func Baseline(ctx context.Context, t Tree, check func(string) error) (bool, error) {
	dir, err := os.MkdirTemp("", "afk-baseline-")
	if err != nil {
		return false, err
	}
	c := &Candidate{tree: t, dir: dir}
	defer c.Close()
	return c.Snapshot(ctx, false, check)
}

// CheckStart requires the original commit and an untouched new worktree.
func CheckStart(ctx context.Context, t Tree) error {
	current, err := Load(filepath.Dir(t.Path), t.Run)
	if err != nil || current != t {
		return errors.New("worktree metadata changed before launch")
	}
	head, err := git(ctx, t.Repo, nil, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(head) != t.Base {
		return errors.New("source checkout moved before launch")
	}
	return CheckSeed(ctx, t, fmt.Sprintf("%x", sha256.Sum256(nil)))
}

// Snapshot exports the original commit or the commit plus the frozen
// patch. The scratch index is outside the export and never the run's own.
// Return true if the check changed tracked files or added nonignored files.
func (c *Candidate) Snapshot(ctx context.Context, patched bool, check func(string) error) (bool, error) {
	return c.snapshot(ctx, patched, nil, check)
}

func (c *Candidate) snapshot(ctx context.Context, patched bool, objects []string, check func(string) error) (bool, error) {
	temp, err := os.MkdirTemp(c.dir, "sample-")
	if err != nil {
		return false, err
	}
	defer RemoveAll(temp)
	top := filepath.Join(temp, "src")
	if err = os.Mkdir(top, 0700); err != nil {
		return false, err
	}
	t := c.tree
	t.Path = top
	env := append(objects, "GIT_INDEX_FILE="+filepath.Join(temp, "index"))
	// core.ignoreStat lets checkout-index -u mark tracked files as
	// assume-unchanged. A check that rewrites them must never look clean.
	snapshotGit := func(input io.Reader, args ...string) (string, error) {
		return inTreeIn(ctx, t, env, input, append([]string{"-c", "core.ignoreStat=false"}, args...)...)
	}
	gitCmd := func(args ...string) (string, error) { return snapshotGit(nil, args...) }
	if _, err = gitCmd("read-tree", t.Base); err != nil {
		return false, err
	}
	if patched {
		if _, err = snapshotGit(bytes.NewReader(c.data), "apply", "--cached", "--binary", "--whitespace=nowarn", "-"); err != nil {
			return false, err
		}
	}
	if _, err = gitCmd("checkout-index", "--all", "--ignore-skip-worktree-bits", "-u"); err != nil {
		return false, err
	}
	// Never start the command through a symlink replacing the original subdirectory.
	dir := top
	if t.Sub != "" {
		for _, part := range strings.Split(t.Sub, string(filepath.Separator)) {
			dir = filepath.Join(dir, part)
			fi, e := os.Lstat(dir)
			if e != nil || !fi.IsDir() {
				return false, errors.New("run subdirectory missing or replaced in snapshot")
			}
		}
	}
	if err = check(dir); err != nil {
		return false, err
	}
	diff, err := gitCmd("diff-files", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "--")
	if err != nil {
		return false, err
	}
	extra, err := gitCmd("ls-files", "--others", "--exclude-standard", "-z")
	return diff != "" || extra != "", err
}

// Validate checks the retained patch and its source again after every
// comparison. The command can access other files as the current user.
func (c *Candidate) Validate(ctx context.Context) error {
	now, err := Load(filepath.Dir(c.tree.Path), c.tree.Run)
	if err != nil {
		return err
	}
	if now.Busy() || now != c.tree {
		return errors.New("worktree changed during comparison")
	}
	h := sha256.New()
	if err = Patch(ctx, c.tree, h); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != c.digest {
		return errors.New("run changed during comparison, check it again")
	}
	return nil
}

// Apply only uses the exact patch checked above, never a regenerated one.
// The worktree is retained, even after a successful apply.
func (c *Candidate) Apply(ctx context.Context) error {
	if err := c.Validate(ctx); err != nil {
		return err
	}
	repo := c.tree.Repo
	// Serialize with Git operations such as reset --hard and checkout.
	// Use this checkout's own index (a linked worktree has a separate one).
	unlock, err := lockIndex(ctx, repo)
	if err != nil {
		return err
	}
	defer unlock()
	head, err := git(ctx, repo, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != c.tree.Base {
		return errors.New("checkout moved from the original commit")
	}
	status, err := git(ctx, repo, nil, "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("checkout has local changes, leaving the patch for review")
	}
	return applyPatchData(ctx, repo, c.tree.Base, c.data)
}

func lockIndex(ctx context.Context, repo string) (func(), error) {
	index, err := git(ctx, repo, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return nil, err
	}
	path := strings.TrimSpace(index) + ".lock"
	if !filepath.IsAbs(path) {
		return nil, errors.New("could not locate checkout index")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("cannot lock checkout index: %w", err)
	}
	return func() {
		owned, e := f.Stat()
		_ = f.Close()
		if now, err := os.Lstat(path); e == nil && err == nil && os.SameFile(now, owned) {
			_ = os.Remove(path)
		}
	}, nil
}
