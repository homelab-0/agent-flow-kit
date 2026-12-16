package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatSnapshot(t *testing.T) {
	root, err := filepath.EvalSymlinks(repo(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "sub")
	write(t, filepath.Join(dir, "force.log"), "forced")
	run(t, root, "add", "-f", "sub/force.log")
	run(t, root, "update-index", "--assume-unchanged", "a.txt")
	write(t, filepath.Join(root, "a.txt"), "working bytes")
	write(t, filepath.Join(dir, "private"), "secret untracked bytes")
	write(t, filepath.Join(dir, "other.log"), "ignored")
	before := read(t, filepath.Join(root, ".git", "index"))
	key, err := ChatSnapshot(t.Context(), root, dir, func(d, _ string) error {
		if d == dir || read(t, filepath.Join(d, "..", "a.txt")) != "working bytes" || read(t, filepath.Join(d, "force.log")) != "forced" || read(t, filepath.Join(d, "private")) != "secret untracked bytes" {
			t.Error("wrong export")
		}
		if _, err := os.Stat(filepath.Join(d, "other.log")); !os.IsNotExist(err) {
			t.Error("exported ignored file")
		}
		return nil
	})
	if err != nil || key == "" {
		t.Fatal(key, err)
	}
	if before != read(t, filepath.Join(root, ".git", "index")) {
		t.Error("touched live index")
	}
	blob := strings.TrimSpace(run(t, dir, "hash-object", "private"))
	if exec.Command("git", "-C", root, "cat-file", "-e", blob).Run() == nil {
		t.Error("untracked bytes in Git database")
	}
	_, err = ChatSnapshot(t.Context(), root, dir, func(d, _ string) error { write(t, filepath.Join(d, "b.txt"), "modified"); return nil })
	if !errors.Is(err, ErrChatChanged) {
		t.Fatal("missed changes", err)
	}
	write(t, filepath.Join(dir, "private"), "changed")
	if now, err := ChatSnapshot(t.Context(), root, dir, nil); err != nil || now == key {
		t.Fatal("missed drift", err)
	}
}

func TestChatUsesRawBytesWithoutFilters(t *testing.T) {
	root, err := filepath.EvalSymlinks(repo(t))
	if err != nil {
		t.Fatal(err)
	}
	run(t, root, "config", "filter.example.clean", "exit 1")
	run(t, root, "config", "filter.example.required", "true")
	write(t, filepath.Join(root, ".gitattributes"), "a.txt text eol=lf filter=example\n")
	file := filepath.Join(root, "a.txt")
	write(t, file, "a\r\n")
	key, err := ChatSnapshot(t.Context(), root, root, func(d, _ string) error {
		if read(t, filepath.Join(d, "a.txt")) != "a\r\n" {
			t.Error("CRLF was normalized")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, "a\n")
	if now, err := ChatSnapshot(t.Context(), root, root, nil); err != nil || now == key {
		t.Fatal("missed line ending change", err)
	}
	if err = os.Symlink(file, filepath.Join(root, "link")); err == nil {
		if _, err = ChatSnapshot(t.Context(), root, root, nil); err == nil {
			t.Fatal("accepted symlink")
		}
	}
}
