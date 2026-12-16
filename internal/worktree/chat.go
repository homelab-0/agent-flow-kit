package worktree

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var ErrChatChanged = errors.New("check changed snapshot files")

// ChatSnapshot asks Git only for names. Read raw bytes so filters never
// run, CRLF changes count and no uncommitted blobs enter the Git store.
// The identity stays local. Rebuild it again before admitting a repair.
func ChatSnapshot(ctx context.Context, root, dir string, check func(dir, key string) error) (string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	sub, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(sub) {
		return "", errors.New("outside checkout")
	}
	paths, err := git(ctx, root, nil, "rev-parse", "--absolute-git-dir", "--show-toplevel", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(paths, "\n"), "\n")
	if len(lines) != 3 || lines[1] != filepath.ToSlash(root) || !validSHA.MatchString(lines[2]) {
		return "", errors.New("cannot identify checkout")
	}
	t := Tree{Path: root, GitDir: lines[0], Base: lines[2]}
	conflicts, err := inTree(ctx, t, nil, nil, "ls-files", "--unmerged", "-z")
	if err != nil || conflicts != "" {
		return "", errors.New("cannot verify an unresolved index")
	}
	if check == nil {
		return chatFiles(ctx, t, "")
	}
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
	key, err := chatFiles(ctx, t, tmp)
	if err != nil {
		return "", err
	}
	if err = check(filepath.Join(tmp, sub), key); err != nil {
		return "", err
	}
	t.Path = tmp
	after, err := chatFiles(ctx, t, "")
	if err != nil {
		return "", err
	}
	if key != after {
		return "", ErrChatChanged
	}
	return key, nil
}

// Use the original index to identify tracked files even when inspecting
// the throwaway folder. Missing tracked files represent unstaged deletions.
func chatFiles(ctx context.Context, t Tree, dest string) (string, error) {
	names, err := inTree(ctx, t, nil, nil, "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z")
	if err != nil {
		return "", err
	}
	paths := strings.Split(names, "\x00")
	slices.Sort(paths)
	src, err := os.OpenRoot(t.Path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	sum := sha256.New()
	for _, name := range slices.Compact(paths) {
		if name == "" {
			continue
		}
		if err = ctx.Err(); err != nil {
			return "", err
		}
		file, err := filepath.Localize(name)
		if err != nil {
			return "", err
		}
		info, err := src.Lstat(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "", errors.New("snapshot needs regular files")
		}
		fmt.Fprintf(sum, "%s%c%d:%d:", name, 0, info.Mode().Perm()&0111, info.Size())
		if err = chatFile(ctx, src, file, info, dest, sum); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s:%x", t.Base, sum.Sum(nil)), nil
}

func chatFile(ctx context.Context, src *os.Root, file string, info os.FileInfo, dest string, sum io.Writer) error {
	in, err := src.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	if actual, err := in.Stat(); err != nil || !os.SameFile(actual, info) {
		return errors.New("file changed during snapshot")
	}
	var out *os.File
	if dest != "" {
		p := filepath.Join(dest, file)
		if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			return err
		}
		out, err = os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		if err = out.Chmod(0600 | info.Mode().Perm()&0111); err != nil {
			return err
		}
		sum = io.MultiWriter(sum, out)
	}
	for remaining := info.Size(); remaining > 0; {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(sum, in, min(remaining, 1<<20))
		if err != nil {
			return err
		}
		remaining -= n
	}
	if actual, err := in.Stat(); err != nil || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
		return errors.New("file changed during snapshot")
	}
	return nil
}
