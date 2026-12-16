package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ChatSnapshot checks working files, including edits and nonignored new
// files. Never stage files in the user's index or write uncommitted blobs
// into their object database. The identity is transient and stays local.
func ChatSnapshot(ctx context.Context, root, dir string, check func(string) error) (string, error) {
	tmp, err := os.MkdirTemp("", "afk-chat-")
	if err != nil {
		return "", err
	}
	defer RemoveAll(tmp)
	realTemp, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, realTemp); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("temporary directory is inside checkout")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	sub, err := filepath.Rel(root, dir)
	if err != nil || sub != "." && !filepath.IsLocal(sub) {
		return "", errors.New("outside checkout")
	}
	if sub == "." {
		sub = ""
	}
	paths, err := git(ctx, root, nil, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-path", "objects", "--show-toplevel", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(paths, "\n"), "\n")
	if len(lines) != 4 || lines[2] != filepath.ToSlash(root) || !validSHA.MatchString(lines[3]) || strings.ContainsRune(lines[1], os.PathListSeparator) {
		return "", errors.New("cannot identify checkout")
	}
	objects := filepath.Join(tmp, "objects")
	if err = os.Mkdir(objects, 0700); err != nil {
		return "", err
	}
	env := []string{"GIT_OBJECT_DIRECTORY=" + objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + lines[1]}
	t := Tree{Path: root, GitDir: lines[0], Sub: sub}
	// Rebuild the index from entries, dropping assume-unchanged bits.
	// Start with the real index so force-added ignored files are included.
	entries, err := inTree(ctx, t, nil, nil, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	for entry := range strings.SplitSeq(entries, "\x00") {
		meta, _, ok := strings.Cut(entry, "\t")
		if ok && (!strings.HasSuffix(meta, " 0") || strings.HasPrefix(meta, "160000 ")) {
			return "", errors.New("conflict or submodule")
		}
	}
	idx := append(env, "GIT_INDEX_FILE="+filepath.Join(tmp, "working"))
	if _, err = inTreeIn(ctx, t, idx, strings.NewReader(entries), "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	if _, err = inTree(ctx, t, idx, nil, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	tree, err := inTree(ctx, t, idx, nil, "write-tree")
	if err != nil {
		return "", err
	}
	t.Base = strings.TrimSpace(tree)
	files, err := inTree(ctx, t, idx, nil, "ls-tree", "-r", "-z", t.Base)
	if err != nil {
		return "", err
	}
	for file := range strings.SplitSeq(files, "\x00") {
		if strings.HasPrefix(file, "160000 ") {
			return "", errors.New("nested repository")
		}
	}
	key := lines[3] + ":" + t.Base
	if check != nil {
		c := Candidate{tree: t, dir: tmp}
		changed, err := c.snapshot(ctx, false, env, check)
		if err != nil {
			return "", err
		}
		if changed {
			return "", ErrChatChanged
		}
	}
	return key, nil
}

var ErrChatChanged = errors.New("check changed snapshot files")
