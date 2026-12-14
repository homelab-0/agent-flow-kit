package worktree

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestVerifiedApplyHonorsIndexLock(t *testing.T) {
	ctx := t.Context()
	dir, root := repo(t), t.TempDir()
	tr, err := Create(ctx, root, dir, "r-check", "bg")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr.Path, "new-file"), "test")
	if _, _, err = Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	c, err := Capture(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	unlock, err := lockIndex(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err = c.Apply(ctx); err == nil {
		t.Fatal("applied despite another index writer")
	}
	if err = exec.Command("git", "-C", dir, "reset", "--hard", "HEAD").Run(); err == nil {
		t.Fatal("reset proceeded during verified apply")
	}
	unlock()
	if err = c.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(filepath.Join(dir, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Fatal("index lock leaked", err)
	}
	if got := run(t, dir, "diff", "--cached", "--name-only"); got != "" {
		t.Fatal("staged changes", got)
	}
}

func TestCompareStalePatch(t *testing.T) {
	ctx := context.Background()
	dir, root := repo(t), t.TempDir()
	tr, err := Create(ctx, root, dir, "r-c", "bg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Capture(ctx, tr); err == nil {
		t.Fatal("captured running task")
	}
	file := filepath.Join(tr.Path, "a.txt")
	write(t, file, "two\n")
	if _, _, err = Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	c, err := Capture(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	write(t, file, "new\n")
	if c.Validate(ctx) == nil || c.Apply(ctx) == nil {
		t.Fatal("accepted stale run")
	}
	write(t, file, "two\n")
	if err = c.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "commit", "--allow-empty", "-m", "moved")
	if c.Apply(ctx) == nil {
		t.Fatal("accepted different HEAD")
	}
	if got := read(t, filepath.Join(dir, "a.txt")); got != "one\n" {
		t.Fatal(got)
	}
	// The checked patch lives only in memory: nothing on disk that a
	// process left behind by the check could swap before the apply.
	if left, _ := filepath.Glob(filepath.Join(c.dir, "*")); len(left) != 0 {
		t.Fatalf("patch left on disk: %v", left)
	}
}

func TestCompareExports(t *testing.T) {
	ctx := context.Background()
	dir, root := repo(t), t.TempDir()
	tr, err := Create(ctx, root, filepath.Join(dir, "sub"), "r-sub", "bg")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(tr.Dir(), "b.txt"), "new\n")
	run(t, tr.Path, "commit", "-am", "edit")
	write(t, filepath.Join(tr.Dir(), "added"), "\x00\x01")
	if _, _, err = Settle(ctx, root, &tr); err != nil {
		t.Fatal(err)
	}
	c, err := Capture(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var exported string
	for _, patched := range []bool{false, true} {
		changed, err := c.Snapshot(ctx, patched, func(folder string) error {
			exported = folder
			if filepath.Base(folder) != "sub" {
				t.Fatal(folder)
			}
			b := read(t, filepath.Join(folder, "b.txt"))
			if patched {
				if b != "new\n" || read(t, filepath.Join(folder, "added")) != "\x00\x01" {
					t.Fatal("wrong snapshot")
				}
			} else if b != "two\n" {
				t.Fatal("wrong baseline")
			}
			return nil
		})
		if changed || err != nil {
			t.Fatalf("changed %v, %v", changed, err)
		}
		if _, err = os.Stat(exported); !os.IsNotExist(err) {
			t.Fatal("snapshot left on disk")
		}
	}
	if err = c.Validate(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestCapBufferHoldsTheCapThroughCopy(t *testing.T) {
	var b capBuffer
	if _, err := io.Copy(&b, io.LimitReader(zeroReader{}, MaxComparePatch+1)); err != nil {
		t.Fatal(err)
	}
	if !b.over || b.Len() > MaxComparePatch {
		t.Fatalf("over=%v len=%d", b.over, b.Len())
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
