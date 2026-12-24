package statefile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestAcquireContextStaleOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache.lock")
	first, err := Acquire(dir, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, past, past); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AcquireContext(ctx, dir, time.Second, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "owner")); err != nil {
		t.Fatal("cancelled writer reaped the lock", err)
	}
	second, err := AcquireContext(t.Context(), dir, time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	first.Release()
	if _, err := Acquire(dir, 0, time.Minute); !errors.Is(err, ErrBusy) {
		t.Fatal("old writer released the new lock", err)
	}
}

func TestNewStateIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	dest := filepath.Join(t.TempDir(), "state", "signals.json")
	if err := WriteJSON(dest, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dest); fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(dest)); fi.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v", fi.Mode().Perm())
	}
	// A file you opened up yourself keeps its mode.
	if err := os.Chmod(dest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(dest, []byte("{\"a\":1}\n")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dest); fi.Mode().Perm() != 0o644 {
		t.Errorf("kept mode %v", fi.Mode().Perm())
	}
}
