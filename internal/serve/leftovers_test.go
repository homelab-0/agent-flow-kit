package serve

import (
	"os"
	"path/filepath"
	"testing"
)

// A served Claude call in a throwaway folder left
// ~/.claude/projects/-tmp-afk-serve-N/memory behind, one per call.
func TestDropClaudeLeftovers(t *testing.T) {
	home := t.TempDir()
	run := "/tmp/afk-serve-123"
	empty := filepath.Join(home, ".claude", "projects", "-tmp-afk-serve-123")
	if err := os.MkdirAll(filepath.Join(empty, "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(home, ".claude", "projects", "-tmp-afk-serve-456")
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "s.jsonl"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropClaudeLeftovers(home, nil, run, "/tmp/afk-serve-456")
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Error("the empty project folder is still there")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("a project folder with a file in it was removed")
	}
}
