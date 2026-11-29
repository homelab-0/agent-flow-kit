//go:build linux

package mcp

import (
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
