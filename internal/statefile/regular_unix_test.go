//go:build unix

package statefile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOpenRegularRejectsSwap(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "data")
	if err := os.WriteFile(path, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(d)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	st, err := root.Lstat("data")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Rename("data", "other"); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("other", "data"); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenRegular(root, "data", st); err == nil {
		f.Close()
		t.Fatal("followed link to original file")
	}
	if err := root.Remove("data"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := OpenRegular(root, "data", st)
		if f != nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("accepted FIFO")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked on FIFO")
	}
}
