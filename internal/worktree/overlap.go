package worktree

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
)

// Overlap partitions the union of changed paths. Equal means the same
// final Git entry (including mode), or a deletion on both sides.
type Overlap struct {
	OnlyA     int `json:"only_a"`
	Equal     int `json:"same"`
	Different int `json:"different"`
	OnlyB     int `json:"only_b"`
}

// resultTree replays the frozen patch into a private index. As with Mark,
// the resulting Git objects are unreferenced. No checkout, commit, branch
// or live index is altered. Use Git's tree semantics for binary files,
// executable bits, deletions, and unusual path names.
func (c *Candidate) resultTree(ctx context.Context) (string, error) {
	t := c.tree
	t.Path = c.dir
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(c.dir, "comparison.index")}
	if _, err := inTree(ctx, t, env, nil, "read-tree", t.Base); err != nil {
		return "", err
	}
	if _, err := inTreeIn(ctx, t, env, bytes.NewReader(c.data), "apply", "--cached", "--binary", "--whitespace=nowarn", "-"); err != nil {
		return "", err
	}
	hash, err := inTree(ctx, t, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(hash), nil
}

// CompareCandidates compares two complete results on the same source.
// A non-nil writer also receives the direct diff from A's result to B's.
func CompareCandidates(ctx context.Context, a, b *Candidate, w io.Writer) (Overlap, error) {
	if a.tree.Repo != b.tree.Repo || a.tree.Base != b.tree.Base || a.tree.Sub != b.tree.Sub {
		return Overlap{}, errors.New("candidates have different starting points")
	}
	left, err := a.resultTree(ctx)
	if err != nil {
		return Overlap{}, err
	}
	right, err := b.resultTree(ctx)
	if err != nil {
		return Overlap{}, err
	}
	t := a.tree
	t.Path = a.dir
	diff := func(from, to string, out io.Writer, opts ...string) (string, error) {
		args := []string{"diff-tree", "-r", "--no-commit-id", "--no-renames", "--ignore-submodules=none", "--no-ext-diff", "--no-textconv", "--no-color"}
		args = append(args, opts...)
		return inTree(ctx, t, nil, out, append(args, from, to, "--")...)
	}
	// Bit 0 = changed by A, bit 1 = changed by B, bit 2 = A differs
	// from B. NUL-delimited paths need no quoting or rename heuristics.
	paths := map[string]int{}
	for i, pair := range [][2]string{{t.Base, left}, {t.Base, right}, {left, right}} {
		raw, err := diff(pair[0], pair[1], nil, "--name-only", "-z")
		if err != nil {
			return Overlap{}, err
		}
		for name := range strings.SplitSeq(raw, "\x00") {
			if name != "" {
				paths[name] |= 1 << i
			}
		}
	}
	var result Overlap
	for _, mask := range paths {
		switch mask {
		case 5:
			result.OnlyA++
		case 6:
			result.OnlyB++
		case 3:
			result.Equal++
		case 7:
			result.Different++
		default:
			return Overlap{}, errors.New("inconsistent path comparison")
		}
	}
	if err := a.Validate(ctx); err != nil {
		return Overlap{}, err
	}
	if err := b.Validate(ctx); err != nil {
		return Overlap{}, err
	}
	if w != nil {
		if _, err := diff(left, right, w, "-p", "--src-prefix=A/", "--dst-prefix=B/"); err != nil {
			return Overlap{}, err
		}
	}
	return result, nil
}
