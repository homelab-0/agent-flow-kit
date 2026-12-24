package statefile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

func TestPartialStaleRemoval(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "cache.lock")
	lock, err := Acquire(dir, 0, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	blocked := filepath.Join(dir, "blocked")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blocked, 0700)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, past, past); err != nil {
		t.Fatal(err)
	}
	// Removing the old owner before the blocked file freshens the lock.
	restore := make(chan error, 1)
	time.AfterFunc(150*time.Millisecond, func() { restore <- os.Chmod(blocked, 0700) })
	next, err := AcquireContext(t.Context(), dir, 2*time.Second, time.Minute)
	if e := <-restore; e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
}

func TestStaleLockRemovalRetry(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions")
	}
	for _, recoverable := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "cache.lock")
		child := filepath.Join(dir, "blocked")
		if err := os.MkdirAll(child, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(child, "file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(child, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(child, 0o700)
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			past := start.Add(-time.Hour)
			if err := os.Chtimes(dir, past, past); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if recoverable {
				time.AfterFunc(150*time.Millisecond, func() {
					if err := os.Chmod(child, 0o700); err != nil {
						t.Error(err)
					}
				})
			}
			lock, err := AcquireContext(ctx, dir, time.Second, time.Minute)
			if recoverable {
				if err != nil || time.Since(start) >= time.Second {
					t.Fatalf("temporary obstruction: %v after %v", err, time.Since(start))
				}
				lock.Release()
			} else if !errors.Is(err, os.ErrPermission) || time.Since(start) != time.Second {
				t.Fatalf("permanent obstruction: %v after %v", err, time.Since(start))
			}
		})
	}
}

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
