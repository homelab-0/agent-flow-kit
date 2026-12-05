package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// --harness for a CLI that is installed but that AFK only discovers
// (devin, copilot) said "not installed"; it says why it can't run it.
func TestNotRoutableReason(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"devin", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, b), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Core{Home: home, Getenv: func(string) string { return "" }, Harness: harness.Env{Home: home, BinDir: bin}}
	for h, want := range map[string]string{
		"devin":   "installed, but AFK can't run it yet",
		"copilot": "not installed here, and AFK can't run it yet",
		"codex":   "codex is not installed here",
	} {
		if got := c.NotRoutableReason(h); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", h, got, want)
		}
	}
}
