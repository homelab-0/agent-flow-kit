package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Fork starts an independent background worktree from the captured base.
// The original checkout and source worktree are never apply targets.
func (c *Candidate) Fork(ctx context.Context, id string) (Tree, error) {
	src := c.tree
	if src.Running {
		return Tree{}, errors.New("source run has no confirmed end")
	}
	if err := c.Validate(ctx); err != nil {
		return Tree{}, err
	}
	root := filepath.Dir(src.Path)
	dst, err := Create(ctx, root, filepath.Join(src.Repo, src.Sub), id, "bg")
	if err != nil {
		return Tree{}, err
	}
	switch {
	case dst.Repo != src.Repo || dst.Sub != src.Sub || dst.Base != src.Base:
		err = errors.New("checkout moved from the original commit or folder")
	default:
		_, err = inTreeIn(ctx, dst, nil, bytes.NewReader(c.data), "apply", "--binary", "--whitespace=nowarn", "-")
	}
	if err == nil {
		err = CheckSeed(ctx, dst, c.digest)
	}
	if err == nil {
		err = c.Validate(ctx)
	}
	if err != nil {
		cleanup(dst)
		_ = os.Remove(metaPath(root, id))
		return Tree{}, err
	}
	return dst, nil
}

// CheckSeed also checks where the CLI will actually run. A patch can
// replace the requested subfolder with a symlink or remove it entirely.
func CheckSeed(ctx context.Context, t Tree, digest string) error {
	if info, err := os.Lstat(t.Path); err != nil || !info.IsDir() {
		return errors.New("recovery worktree missing or replaced")
	}
	dir := t.Path
	for _, part := range strings.Split(t.Sub, string(filepath.Separator)) {
		if part != "" {
			dir = filepath.Join(dir, part)
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return errors.New("recovery folder missing or replaced")
		}
	}
	actual, err := git(ctx, t.Dir(), nil, "rev-parse", "--absolute-git-dir")
	if err != nil || !sameDir(strings.TrimSpace(actual), t.GitDir) {
		return errors.New("recovery folder no longer belongs to the new worktree")
	}
	head, err := inTree(ctx, t, nil, nil, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(head) != t.Base {
		return errors.New("recovery checkout moved before launch")
	}
	branch, err := inTree(ctx, t, nil, nil, "symbolic-ref", "HEAD")
	if err != nil || strings.TrimSpace(branch) != "refs/heads/"+t.Branch {
		return errors.New("recovery branch changed before launch")
	}
	h := sha256.New()
	if err := Patch(ctx, t, h); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != digest {
		return errors.New("recovery patch changed before launch")
	}
	return nil
}
