package worktree

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Candidate freezes one binary patch for comparison. Only the caller's
// check runs in the exported folders. No branch or Git checkout is created.
type Candidate struct {
	tree              Tree
	dir, file, digest string
}

func Capture(ctx context.Context, t Tree) (*Candidate, error) {
	if t.Running {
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
	c := &Candidate{tree: t, dir: dir, file: filepath.Join(dir, "changes.patch")}
	if err = patch(ctx, t, c.file); err == nil {
		c.digest, err = c.fileDigest()
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Candidate) Close()         { _ = os.RemoveAll(c.dir) }
func (c *Candidate) Digest() string { return c.digest }
func (c *Candidate) fileDigest() (string, error) {
	f, err := os.Open(c.file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", errors.New("no patch to compare")
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Snapshot exports the original commit or the commit plus the frozen
// patch. The scratch index is outside the export and never the run's own.
// Return true if the check changed tracked files or added nonignored files.
func (c *Candidate) Snapshot(ctx context.Context, patched bool, check func(string) error) (bool, error) {
	temp, err := os.MkdirTemp(c.dir, "sample-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(temp)
	top := filepath.Join(temp, "src")
	if err = os.Mkdir(top, 0700); err != nil {
		return false, err
	}
	t := c.tree
	t.Path = top
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(temp, "index")}
	gitCmd := func(args ...string) (string, error) { return inTree(ctx, t, env, nil, args...) }
	if _, err = gitCmd("read-tree", t.Base); err != nil {
		return false, err
	}
	if patched {
		if sum, err := c.fileDigest(); err != nil || sum != c.digest {
			return false, errors.New("comparison patch changed")
		}
		if _, err = gitCmd("apply", "--cached", "--binary", "--whitespace=nowarn", c.file); err != nil {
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
	if now != c.tree {
		return errors.New("worktree changed during comparison")
	}
	sum, err := c.fileDigest()
	if err != nil {
		return err
	}
	if sum != c.digest {
		return errors.New("comparison patch changed")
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
	head, err := git(ctx, repo, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != c.tree.Base {
		return errors.New("checkout moved from the original commit")
	}
	status, err := git(ctx, repo, nil, "status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("checkout has local changes, leaving the patch for review")
	}
	return applyPatch(ctx, repo, c.file)
}
