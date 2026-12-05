package bench

import (
	"path/filepath"
	"testing"
)

// A second AFK run with its own config (AFK_CONFIG) synced its catalog
// into the first one's ~/.config/afk, changing how that one routes.
func TestCatalogPathFollowsAFKConfig(t *testing.T) {
	home := t.TempDir()
	if got, want := CatalogPath(home, nil), filepath.Join(home, ".config", "afk", "benchmarks.json"); got != want {
		t.Errorf("default: %s, want %s", got, want)
	}
	other := filepath.Join(t.TempDir(), "afk.toml")
	env := func(k string) string {
		if k == "AFK_CONFIG" {
			return other
		}
		return ""
	}
	if got, want := CatalogPath(home, env), filepath.Join(filepath.Dir(other), "benchmarks.json"); got != want {
		t.Errorf("with AFK_CONFIG: %s, want %s", got, want)
	}
}

// A relative AFK_CONFIG is read from the current folder, so its catalog
// goes beside it there; a folder AFK can't write to keeps the usual one.
func TestCatalogPathRelativeAndReadOnly(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	t.Chdir(dir)
	rel := func(k string) string {
		if k == "AFK_CONFIG" {
			return "afk.toml"
		}
		return ""
	}
	real, _ := filepath.EvalSymlinks(dir)
	if got := CatalogPath(home, rel); got != filepath.Join(dir, "benchmarks.json") && got != filepath.Join(real, "benchmarks.json") {
		t.Errorf("relative AFK_CONFIG: %s", got)
	}
	gone := func(k string) string {
		if k == "AFK_CONFIG" {
			return filepath.Join(home, "no", "such", "afk.toml")
		}
		return ""
	}
	if got, want := CatalogPath(home, gone), filepath.Join(home, ".config", "afk", "benchmarks.json"); got != want {
		t.Errorf("unwritable folder: %s, want %s", got, want)
	}
}
