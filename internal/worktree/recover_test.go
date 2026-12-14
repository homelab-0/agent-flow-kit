package worktree

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoverExactPatchInSubdirectory(t *testing.T) {
	ctx := context.Background()
	dir, root := repo(t), t.TempDir()
	src, err := Create(ctx, root, filepath.Join(dir, "sub"), "r-first", "bg")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src.Dir(), "binary"), "\x00\x01\xff")
	write(t, filepath.Join(src.Dir(), "ignored.log"), "private")
	if err = os.Remove(filepath.Join(src.Path, "a.txt")); err != nil {
		t.Fatal(err)
	}
	run(t, src.Path, "add", "-A")
	run(t, src.Path, "commit", "-m", "partial")
	write(t, filepath.Join(src.Dir(), "b.txt"), "uncommitted\n")
	if _, _, err = Settle(ctx, root, &src); err != nil {
		t.Fatal(err)
	}
	c, err := Capture(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dst, err := c.Fork(ctx, "r-next")
	if err != nil {
		t.Fatal(err)
	}
	if dst.Sub != "sub" || dst.Base != src.Base || read(t, filepath.Join(dst.Dir(), "binary")) != "\x00\x01\xff" || read(t, filepath.Join(dst.Dir(), "b.txt")) != "uncommitted\n" {
		t.Fatal(dst)
	}
	for _, p := range []string{filepath.Join(dst.Path, "a.txt"), filepath.Join(dst.Dir(), "ignored.log")} {
		if _, err = os.Stat(p); !os.IsNotExist(err) {
			t.Fatal(p, err)
		}
	}
	run(t, dst.Path, "commit", "--allow-empty", "-m", "moved")
	if CheckSeed(ctx, dst, c.Digest()) == nil {
		t.Fatal("accepted moved destination")
	}
	run(t, dir, "commit", "--allow-empty", "-m", "moved")
	if _, err = c.Fork(ctx, "r-stale"); err == nil {
		t.Fatal("accepted moved base")
	}
	if _, err = Load(root, "r-stale"); err == nil {
		t.Fatal("leaked failed fork")
	}
	if got := run(t, dir, "branch", "--list", "afk/r-stale"); got != "" {
		t.Fatal(got)
	}
	if read(t, filepath.Join(dir, "a.txt")) != "one\n" {
		t.Fatal("changed original checkout")
	}
}
