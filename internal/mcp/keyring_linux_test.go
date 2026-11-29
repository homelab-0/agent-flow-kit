//go:build linux

package mcp

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The kernel keyring keeps an entry, gives it back, and drops it on Forget.
func TestKeyring(t *testing.T) {
	c := systemCache()
	if c == nil {
		t.Skip("no kernel keyring here")
	}
	k := "afk-mcp:test:" + time.Now().Format("150405.000000")
	if err := c.Put(k, "v1", time.Minute); err != nil {
		t.Skip("keyring refused a key:", err)
	}
	defer c.Forget(k)
	if v, ok := c.Get(k, time.Minute); !ok || v != "v1" {
		t.Fatalf("%q %v", v, ok)
	}
	if err := c.Put(k, "v2", time.Minute); err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Get(k, time.Minute); v != "v2" {
		t.Fatalf("update: %q", v)
	}
	c.Forget(k)
	if _, ok := c.Get(k, time.Minute); ok {
		t.Fatal("still there after Forget")
	}
}

// The read lock is an flock: a second taker waits, and closing the file
// (as the kernel does when a process dies) lets it in.
func TestReadLockIsLetGoOnClose(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k.lock")
	release, err := readLock(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := readLock(ctx, p); err == nil {
		t.Fatal("a second taker got the lock while it was held")
	}
	release()
	r2, err := readLock(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	r2()
}
