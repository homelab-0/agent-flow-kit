package router

import (
	"path/filepath"
	"testing"
)

// A config named by AFK_CONFIG keeps its own failure signals beside it,
// so a test host doesn't share them with the person's own AFK.
func TestSignalsFollowAFKConfig(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	env := map[string]string{"AFK_CONFIG": filepath.Join(dir, "config.toml")}
	e := ProbeEnv{Home: home, Getenv: func(k string) string { return env[k] }}
	if got, want := e.SignalsPath(), filepath.Join(dir, "pool-signals.json"); got != want {
		t.Errorf("with AFK_CONFIG: %s, want %s", got, want)
	}
	e.Getenv = func(string) string { return "" }
	if got, want := e.SignalsPath(), filepath.Join(home, ".config", "afk", "pool-signals.json"); got != want {
		t.Errorf("default: %s, want %s", got, want)
	}
}
