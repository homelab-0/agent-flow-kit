package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With AFK_STATE_DIR set, starting afk moves nothing and says where the
// state is; afk state move moves it in when asked.
func TestAFKStateDirMovesOnlyOnAfkStateMove(t *testing.T) {
	home := t.TempDir()
	dst := filepath.Join(t.TempDir(), "scratch")
	run := filepath.Join(home, ".local", "state", "afk", "runs", "r.json")
	if err := os.MkdirAll(filepath.Dir(run), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(run, []byte("run"), 0o600); err != nil {
		t.Fatal(err)
	}
	settled := time.Now().Add(-time.Hour)
	for p := run; strings.HasPrefix(p, home+string(filepath.Separator)); p = filepath.Dir(p) {
		_ = os.Chtimes(p, settled, settled)
	}
	getenv := func(k string) string {
		if k == "AFK_STATE_DIR" {
			return dst
		}
		return ""
	}
	var errb bytes.Buffer
	migrateState(home, getenv, &errb)
	if _, err := os.Stat(run); err != nil {
		t.Fatalf("the run moved: %v", err)
	}
	if !strings.Contains(errb.String(), "afk state move") {
		t.Errorf("no hint: %q", errb.String())
	}
	// Said once.
	errb.Reset()
	migrateState(home, getenv, &errb)
	if errb.Len() != 0 {
		t.Errorf("the hint again: %q", errb.String())
	}
	var out bytes.Buffer
	if rc := stateCmd(home, getenv, nil, &out, &errb); rc != 0 || !strings.Contains(out.String(), "still holding state") {
		t.Errorf("afk state: %d %q", rc, out.String())
	}
	out.Reset()
	if rc := stateCmd(home, getenv, []string{"move"}, &out, &errb); rc != 0 || !strings.Contains(out.String(), "moved AFK's state") {
		t.Fatalf("afk state move: %d %q", rc, out.String())
	}
	if b, err := os.ReadFile(filepath.Join(dst, "runs", "r.json")); err != nil || string(b) != "run" {
		t.Fatalf("not moved in: %v %q", err, b)
	}
	out.Reset()
	if rc := stateCmd(home, getenv, []string{"move"}, &out, &errb); rc != 0 || !strings.Contains(out.String(), "Nothing to move") {
		t.Errorf("second move: %d %q", rc, out.String())
	}
	if !isStateCommand([]string{"state"}) || !isStateCommand([]string{"state", "move"}) || isStateCommand([]string{"state", "of", "the", "union"}) || isStateCommand([]string{"state", "move", "the", "button"}) || isStateCommand([]string{"state", "where"}) {
		t.Error("isStateCommand")
	}
}
