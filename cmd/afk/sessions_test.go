package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// The sessions of turns run here are listed, by the CLI's id, with their
// folder and context, and afk attach finds them, or says why it can't
// open one.
func TestSessionsAndAttach(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 45000, false), 0 }
	conv := h.began(t, "claude")
	h.send(t, "go on", engine.RouteFlags{}, conv)
	dir, err := runrec.Dir()
	if err != nil {
		t.Fatal(err)
	}
	// A gateway session: listed, not opened.
	gw := runrec.Record{ID: "r-9a9a", Where: "here", Session: "0199a213-81c0-7800-8aa1-bbab2a0aaaaa", StartedAt: "2026-01-01T00:00:00Z", EndedAt: "2026-01-01T00:01:00Z",
		Route: engine.Route{Harness: "claude", Model: "q", LaunchClass: "claude-gateway"}}
	if _, err := runrec.Write(dir, gw); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := sessionsCmd(nil, &out, &errb); code != 0 {
		t.Fatalf("afk sessions: %d %s", code, errb.String())
	}
	wd, _ := os.Getwd()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 3 || !strings.Contains(lines[1], conv.first) || !strings.Contains(lines[1], "claude / sonnet") || !strings.Contains(lines[1], "5% of 1M") || !strings.Contains(lines[1], " 2 ") || !strings.Contains(lines[1], filepath.Base(wd)) {
		t.Errorf("afk sessions:\n%s", out.String())
	}
	out.Reset()
	if code := sessionsCmd([]string{"--json"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	var doc struct {
		Schema   string
		Sessions []struct {
			ID, CLI, Session, Dir, Via string
			Turns                      int
		}
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Schema != "afk-sessions/1" || len(doc.Sessions) != 2 {
		t.Fatalf("--json: %v %s", err, out.String())
	}
	if s := doc.Sessions[0]; s.ID != conv.first || s.Session != stubClaudeSession || s.Dir != wd || s.Turns != 2 || s.Via != "sign-in" {
		t.Errorf("--json session %+v", s)
	}
	if doc.Sessions[1].Via != "gateway" || strings.Contains(out.String(), "gateway_url") {
		t.Errorf("--json gateway row: %s", out.String())
	}

	for args, want := range map[string]string{
		"":       "which session?",
		"r-zzzz": "no session AFK started matches that",
		"2":      "a gateway or local session can't be reopened",
		"1":      "needs a terminal",
		"r-9a9a": "a gateway or local session can't be reopened",
	} {
		errb.Reset()
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		if code := attachCmd(argv, &out, &errb); code == 0 || !strings.Contains(errb.String(), want) {
			t.Errorf("afk attach %s: %d %q, want %q", args, code, errb.String(), want)
		}
	}

	// In AFK: /open <#> goes by the list /sessions printed, even when
	// another session has run since; a gateway one says why.
	var shown []sessionRow
	_, printedOut := printed(t, func() {
		var n string
		if n, shown = printSessions(); !strings.Contains(n, "/open <#>") {
			t.Errorf("notice %q", n)
		}
	})
	if _, why := sessionToOpen("1", nil); !strings.Contains(why, "type /sessions") {
		t.Errorf("/open 1 before /sessions: %q", why)
	}
	h.began(t, "codex") // a newer session moves the rows
	if s, why := sessionToOpen("1", shown); why != "" || s.Session != stubClaudeSession {
		t.Errorf("/open 1: %+v %q", s, why)
	}
	if _, why := sessionToOpen("2", shown); !strings.Contains(why, "gateway") {
		t.Errorf("/open 2: %q", why)
	}
	if !strings.Contains(printedOut, conv.first) {
		t.Errorf("/sessions printed:\n%s", printedOut)
	}
}

// A background run left running by a supervisor that is gone is shown as
// failed, as afk bg list shows it, and isn't waited for.
func TestALostBackgroundRunIsNotRunning(t *testing.T) {
	hereWith(t, "")
	dir := bgDir()
	if err := bg.Save(dir, bg.Job{ID: "r-7777", Status: bg.Running, Supervisor: "gone", Harness: "claude", Created: "2026-12-02T10:00:00Z", Started: "2026-12-02T10:00:01Z"}); err != nil {
		t.Fatal(err)
	}
	list, err := loadSessions()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.ID == "r-7777" {
			t.Errorf("a lost run is listed as %s", s.State)
		}
	}
	var out, errb bytes.Buffer
	if code := waitForRun("r-7777", &out, &errb); code != 0 || !strings.Contains(out.String(), "failed") {
		t.Errorf("wait: %d %q %q", code, out.String(), errb.String())
	}
}
