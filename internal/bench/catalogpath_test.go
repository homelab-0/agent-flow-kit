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
