package statedir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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

// later is a clock past the busy window, so files the test just wrote
// count as settled.
func later() time.Time { return time.Now().Add(time.Hour) }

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

	moved := migrate(home, e, later())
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
	if m := migrate(home, e, later()); m != nil {
		t.Fatalf("second run %+v", m)
	}
	// An older afk that wrote to the old folder again is merged on the
	// next start, and a second conflict gets the next free name.
	write(t, filepath.Join(cfgState, "signin.json"), "older again")
	migrate(home, e, later())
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
	settled := time.Now().Add(-time.Hour)
	for _, p := range []string{old, filepath.Dir(old)} {
		if err := os.Chtimes(p, settled, settled); err != nil {
			t.Fatal(err)
		}
	}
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

// A folder written in the last two minutes may belong to an older afk
// that is running now, so it waits for the next start.
func TestMigratePostponesABusyFolder(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "afk", "state", "runs", "r.json")
	write(t, old, "a")
	m := Migrate(home, nil)
	if len(m) != 1 || !m[0].Postponed {
		t.Fatalf("busy folder: %+v", m)
	}
	if read(t, old) != "a" {
		t.Fatal("busy folder was moved")
	}
}

// Identical files are not kept twice, and the old install scripts
// folder goes to install-scripts, not over the install receipt.
func TestMigrateDropsCopiesAndKeepsTheReceipt(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".local", "state", "agent-flow-kit")
	dst := filepath.Join(home, ".local", "state", "afk")
	write(t, filepath.Join(old, "accounts.json"), "same")
	write(t, filepath.Join(dst, "accounts.json"), "same")
	write(t, filepath.Join(old, "install", "codex", "run.sh"), "script")
	write(t, filepath.Join(dst, "install"), "receipt")
	if m := migrate(home, nil, later()); len(m) != 1 || m[0].Err != nil {
		t.Fatalf("moved %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dst, "accounts.json.old")); !os.IsNotExist(err) {
		t.Errorf("an identical copy was kept: %v", err)
	}
	if read(t, filepath.Join(dst, "install")) != "receipt" {
		t.Error("the receipt changed")
	}
	if read(t, filepath.Join(dst, "install-scripts", "codex", "run.sh")) != "script" {
		t.Error("the scripts did not move")
	}
}

// An old folder that is the state folder under another name (a
// symlink) is left alone, so nothing is moved onto itself.
func TestMigrateSkipsTheStateFolderUnderAnotherName(t *testing.T) {
	home := t.TempDir()
	dst := filepath.Join(home, ".local", "state", "afk")
	write(t, filepath.Join(dst, "runs", "r.json"), "keep")
	cfg := filepath.Join(home, ".config", "afk")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dst, filepath.Join(cfg, "state")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	migrate(home, nil, later())
	if read(t, filepath.Join(dst, "runs", "r.json")) != "keep" {
		t.Fatal("run history changed")
	}
}

// With AFK_STATE_DIR set, nothing moves on its own: the folder may be a
// scratch one. Asked to (afk state move), the default ~/.local/state/afk
// moves in too.
func TestAFKStateDirMovesOnlyWhenAsked(t *testing.T) {
	home := t.TempDir()
	dst := filepath.Join(t.TempDir(), "state")
	e := env(map[string]string{"AFK_STATE_DIR": dst})
	old := filepath.Join(home, ".local", "state", "afk", "runs", "r.json")
	legacy := filepath.Join(home, ".config", "afk", "state", "runs", "l.json")
	write(t, old, "run")
	write(t, legacy, "legacy")
	if m := migrate(home, e, later()); m != nil {
		t.Fatalf("moved on its own: %+v", m)
	}
	if read(t, old) != "run" || read(t, legacy) != "legacy" {
		t.Fatal("the state moved")
	}
	if w := Waiting(home, e); len(w) != 2 {
		t.Fatalf("waiting %v", w)
	}
	moveFrom(home, e, later(), Old(home, e))
	if read(t, filepath.Join(dst, "runs", "r.json")) != "run" || read(t, filepath.Join(dst, "runs", "l.json")) != "legacy" {
		t.Fatal("the state did not follow when asked")
	}
	if w := Waiting(home, e); len(w) != 0 {
		t.Fatalf("still waiting %v", w)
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

// Worktrees are found by git at their full path, so they never move,
// and a busy worktree doesn't hold the rest back.
func TestMigrateLeavesWorktreesWhereTheyAre(t *testing.T) {
	home := t.TempDir()
	dst := filepath.Join(t.TempDir(), "state")
	old := filepath.Join(home, ".local", "state", "afk")
	write(t, filepath.Join(old, "runs", "r.json"), "run")
	settled := time.Now().Add(-time.Hour)
	for _, p := range []string{filepath.Join(old, "runs", "r.json"), filepath.Join(old, "runs"), old} {
		if err := os.Chtimes(p, settled, settled); err != nil {
			t.Fatal(err)
		}
	}
	wt := filepath.Join(old, "worktrees", "r-1", "file")
	write(t, wt, "busy")
	m := MoveHere(home, env(map[string]string{"AFK_STATE_DIR": dst}))
	if len(m) != 1 || m[0].Postponed || m[0].Err != nil {
		t.Fatalf("moved %+v", m)
	}
	if read(t, wt) != "busy" {
		t.Fatal("the worktree moved")
	}
	if read(t, filepath.Join(dst, "runs", "r.json")) != "run" {
		t.Fatal("the run did not move")
	}
}

// The install receipt stays where afk update reads it, even when
// AFK_STATE_DIR moves the state folder.
func TestMigrateLeavesTheInstallReceipt(t *testing.T) {
	home := t.TempDir()
	dst := filepath.Join(t.TempDir(), "state")
	receipt := filepath.Join(home, ".local", "state", "afk", "install")
	write(t, receipt, "receipt")
	e := env(map[string]string{"AFK_STATE_DIR": dst})
	moveFrom(home, e, later(), Old(home, e))
	if read(t, receipt) != "receipt" {
		t.Fatal("the receipt moved")
	}
	if _, err := os.Stat(filepath.Join(dst, "install")); !os.IsNotExist(err) {
		t.Fatalf("a receipt in the state folder: %v", err)
	}
}

// Only what was written moments ago waits: the rest of the folder,
// such as AFK's record of the MCP servers it manages, moves now.
func TestMigrateMovesWhatIsSettled(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "afk", "state")
	dst := filepath.Join(home, ".local", "state", "afk")
	settledFile := filepath.Join(old, "mcp.json")
	write(t, settledFile, "mcp")
	settled := time.Now().Add(-time.Hour)
	if err := os.Chtimes(settledFile, settled, settled); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(old, "runs", "r-new.json")
	write(t, fresh, "run")
	m := Migrate(home, nil)
	if len(m) != 1 || !m[0].Postponed || m[0].Entries != 1 {
		t.Fatalf("moved %+v", m)
	}
	if read(t, filepath.Join(dst, "mcp.json")) != "mcp" {
		t.Fatal("the settled file did not move")
	}
	if read(t, fresh) != "run" {
		t.Fatal("the fresh file moved")
	}
	// Later, the rest follows and the old folder goes.
	migrate(home, nil, later())
	if read(t, filepath.Join(dst, "runs", "r-new.json")) != "run" {
		t.Fatal("the run did not follow")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old folder still there: %v", err)
	}
}

// Records of your decisions move at once, even when just written: AFK
// reads them only from the state folder.
func TestMigrateMovesRecordsAtOnce(t *testing.T) {
	home := t.TempDir()
	old := filepath.Join(home, ".config", "afk", "state")
	dst := filepath.Join(home, ".local", "state", "afk")
	write(t, filepath.Join(old, "mcp.json"), "mcp")
	write(t, filepath.Join(old, "mcp-projects", "abc.json"), "scopes")
	write(t, filepath.Join(old, "runs", "r.json"), "run")
	m := Migrate(home, nil)
	if len(m) != 1 || !m[0].Postponed {
		t.Fatalf("moved %+v", m)
	}
	if read(t, filepath.Join(dst, "mcp.json")) != "mcp" || read(t, filepath.Join(dst, "mcp-projects", "abc.json")) != "scopes" {
		t.Fatal("a record waited")
	}
	if read(t, filepath.Join(old, "runs", "r.json")) != "run" {
		t.Fatal("the fresh run moved")
	}
}

// With AFK_STATE_DIR and XDG_STATE_HOME both set, both default places
// are old folders.
func TestOldWithAFKStateDirAndXDG(t *testing.T) {
	e := env(map[string]string{"AFK_STATE_DIR": "/s", "XDG_STATE_HOME": "/x"})
	got := strings.Join(Old("/home/u", e), " ")
	for _, want := range []string{filepath.FromSlash("/x/afk"), filepath.FromSlash("/home/u/.local/state/afk")} {
		if !strings.Contains(got, want) {
			t.Errorf("old folders %s: no %s", got, want)
		}
	}
}

// The no-replace rename never replaces a file that is there.
func TestRenameNoReplace(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a"), filepath.Join(d, "b")
	write(t, a, "new")
	write(t, b, "kept")
	err := renameNoReplace(a, b)
	if errors.Is(err, errNoNoReplace) {
		t.Skip("no no-replace rename here")
	}
	if !errors.Is(err, fs.ErrExist) || read(t, b) != "kept" || read(t, a) != "new" {
		t.Fatalf("over a file: %v", err)
	}
	c := filepath.Join(d, "c")
	if err := renameNoReplace(a, c); err != nil || read(t, c) != "new" {
		t.Fatalf("to a free name: %v", err)
	}
}

// AFK_STATE_DIR naming the default folder is no custom folder: older
// folders still move on their own. What never moves (the receipt,
// worktrees) and the state folder itself never count as waiting.
func TestDefaultAFKStateDirAndWhatWaits(t *testing.T) {
	home := t.TempDir()
	def := filepath.Join(home, ".local", "state", "afk")
	e := env(map[string]string{"AFK_STATE_DIR": def})
	if Custom(home, e) {
		t.Fatal("the default folder counts as custom")
	}
	legacy := filepath.Join(home, ".config", "afk", "state", "runs", "l.json")
	write(t, legacy, "legacy")
	migrate(home, e, later())
	if read(t, filepath.Join(def, "runs", "l.json")) != "legacy" {
		t.Fatal("the legacy folder didn't move")
	}
	dst := filepath.Join(t.TempDir(), "scratch")
	c := env(map[string]string{"AFK_STATE_DIR": dst})
	write(t, filepath.Join(def, "install"), "receipt")
	if err := os.RemoveAll(filepath.Join(def, "runs")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(def, "worktrees", "r-1", "f"), "wt")
	if w := Waiting(home, c); len(w) != 0 {
		t.Fatalf("waiting %v", w)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(def, link); err == nil {
		write(t, filepath.Join(def, "runs", "r.json"), "run")
		l := env(map[string]string{"AFK_STATE_DIR": link})
		if Custom(home, l) || len(Waiting(home, l)) != 0 {
			t.Fatalf("a link to the default: custom %v waiting %v", Custom(home, l), Waiting(home, l))
		}
	}
}
