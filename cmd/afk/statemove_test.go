package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrateStateSaysWhatItMoved(t *testing.T) {
	home := t.TempDir()
	env := func(string) string { return "" }
	old := filepath.Join(home, ".config", "afk", "state", "runs", "r-1.json")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Written an hour ago: a folder written in the last two minutes waits.
	settled := time.Now().Add(-time.Hour)
	for _, p := range []string{old, filepath.Dir(old)} {
		if err := os.Chtimes(p, settled, settled); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	migrateState(home, env, &b)
	if !strings.Contains(b.String(), "moved AFK's state from "+filepath.Join(home, ".config", "afk", "state")) {
		t.Fatalf("said %q", b.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "state", "afk", "runs", "r-1.json")); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	migrateState(home, env, &b)
	if b.Len() != 0 {
		t.Fatalf("second start said %q", b.String())
	}
}
