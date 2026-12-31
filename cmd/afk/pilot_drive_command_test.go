//go:build linux || windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// What a killed session left is gone, and nothing that it only points to.
func TestPilotOwnFolder(t *testing.T) {
	path, other := filepath.Join(t.TempDir(), "own"), t.TempDir()
	keep := filepath.Join(other, "keep")
	left := errors.Join(os.WriteFile(keep, nil, 0o600), os.MkdirAll(filepath.Join(path, "afk-pictures-1"), 0o700), os.WriteFile(filepath.Join(path, "afk-pictures-1", "1.png"), nil, 0o400))
	_ = os.Symlink(other, filepath.Join(path, "link")) // Windows may not allow it
	got := pilotOwnFolder(path)
	in, err := os.ReadDir(path)
	if _, kept := os.Stat(keep); left != nil || got != path || err != nil || len(in) != 0 || kept != nil {
		t.Error(left, got, in, err, kept)
	}
	if got := pilotOwnFolder(filepath.Join(keep, "x")); got != "" {
		t.Error("has a folder that can't be", got)
	}
}
