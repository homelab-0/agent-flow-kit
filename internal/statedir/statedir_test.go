package statedir

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDir(t *testing.T) {
	h := "/home/u"
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{nil, "/home/u/.local/state/afk"},
		{map[string]string{"XDG_STATE_HOME": "/x"}, "/x/afk"},
		{map[string]string{"XDG_STATE_HOME": "rel"}, "/home/u/.local/state/afk"},
		{map[string]string{"AFK_STATE_DIR": "/s", "XDG_STATE_HOME": "/x"}, "/s"},
	} {
		if got := Dir(h, env(tc.env)); got != filepath.FromSlash(tc.want) {
			t.Errorf("%v: %s", tc.env, got)
		}
	}
}

// Every old folder moves into the one state folder; a file the state
// folder already has is never replaced, and the old one is kept beside
// it; folders in both are merged; the old folders go once empty.
func TestMigrateMergesTheOldFolders(t *testing.T) {
	home := t.TempDir()
	e := env(nil)
	cfgState := filepath.Join(home, ".config", "afk", "state")
	oldState := filepath.Join(home, ".local", "state", "agent-flow-kit")
	dst := filepath.Join(home, ".local", "state", "afk")
	write(t, filepath.Join(cfgState, "runs", "r-1.json"), "one")
	write(t, filepath.Join(cfgState, "signin.json"), "old signin")
	write(t, filepath.Join(oldState, "gateway-claude", "settings.json"), "gw")
	write(t, filepath.Join(dst, "runs", "r-2.json"), "two")
	write(t, filepath.Join(dst, "signin.json"), "new signin")
	write(t, filepath.Join(dst, "bg", "r-3.json"), "bg")

	moved := Migrate(home, e)
	if len(moved) != 2 {
		t.Fatalf("moved %+v", moved)
	}
	for p, want := range map[string]string{
		"runs/r-1.json": "one", "runs/r-2.json": "two", "signin.json": "new signin", "signin.json.old": "old signin",
		"gateway-claude/settings.json": "gw", "bg/r-3.json": "bg",
	} {
		if got := read(t, filepath.Join(dst, filepath.FromSlash(p))); got != want {
			t.Errorf("%s: %q", p, got)
		}
	}
	for _, o := range []string{cfgState, oldState} {
		if _, err := os.Stat(o); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", o, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, lockName)); !os.IsNotExist(err) {
		t.Errorf("the lock was left: %v", err)
	}
	// Nothing old left: nothing to do.
	if m := Migrate(home, e); m != nil {
		t.Fatalf("second run %+v", m)
	}
	// An older afk that wrote to the old folder again is merged on the
	// next start, and a second conflict gets the next free name.
	write(t, filepath.Join(cfgState, "signin.json"), "older again")
	Migrate(home, e)
	if got := read(t, filepath.Join(dst, "signin.json.old-2")); got != "older again" {
		t.Fatalf("second old copy: %q", got)
	}
}

// Another afk moving them now (a fresh lock) leaves them alone; a lock
// left by a killed afk is taken over.
func TestMigrateRespectsAFreshLock(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "afk", "state", "accounts.json")
	write(t, old, "a")
	lockPath := filepath.Join(home, ".local", "state", "afk", lockName)
	write(t, lockPath, "")
	if m := Migrate(home, nil); m != nil {
		t.Fatalf("moved under a fresh lock: %+v", m)
	}
	if read(t, old) != "a" {
		t.Fatal("old file changed")
	}
	stale := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	if m := Migrate(home, nil); len(m) != 1 || m[0].Entries != 1 {
		t.Fatalf("stale lock: %+v", m)
	}
}

// The state folder itself is never an old folder, even when
// AFK_STATE_DIR names one of the old places.
func TestOldLeavesOutTheStateFolder(t *testing.T) {
	home := "/home/u"
	e := env(map[string]string{"AFK_STATE_DIR": "/home/u/.local/state/agent-flow-kit"})
	for _, o := range Old(home, e) {
		if o == filepath.FromSlash("/home/u/.local/state/agent-flow-kit") {
			t.Fatalf("old folders %v", Old(home, e))
		}
	}
	if got := Old(home, nil); len(got) != 2 {
		t.Fatalf("default old folders %v", got)
	}
}
