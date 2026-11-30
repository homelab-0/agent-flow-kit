package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/progstat"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

var statusRe = regexp.MustCompile("\x1b\\]7501;state=([a-z]+):app=afk(?::msg=([A-Za-z0-9+/=]*))?\x1b\\\\")

// reports are the status reports in out, as "state" or "state: msg".
func reports(t *testing.T, out string) []string {
	t.Helper()
	var got []string
	for _, m := range statusRe.FindAllStringSubmatch(out, -1) {
		r := m[1]
		if m[2] != "" {
			b, err := base64.StdEncoding.DecodeString(m[2])
			if err != nil {
				t.Fatalf("msg %q: %v", m[2], err)
			}
			r += ": " + string(b)
		}
		got = append(got, r)
	}
	return got
}

// lockedBuf is a buffer a program and a test may both write.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// withStatus has h report to a buffer, and its turns' programs draw into
// another, so both can be read.
func withStatus(h *here, stubs *stubCLIs) (status, screen *lockedBuf) {
	status, screen = &lockedBuf{}, &lockedBuf{}
	h.status = progstat.New(true, status)
	h.play = func(rm *tui.RunModel) error {
		stubs.prog = tea.NewProgram(rm, tea.WithInput(nil), tea.WithOutput(screen))
		_, err := stubs.prog.Run()
		return err
	}
	return status, screen
}

func TestATurnTellsTheTerminalWhatAFKIsDoing(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	status, screen := withStatus(h, stubs)
	ran, _, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	if ran == nil {
		t.Fatalf("no answer:\n%s", out)
	}
	if got := reports(t, status.String()); len(got) != 2 || got[0] != "working: routing" || !strings.HasPrefix(got[1], "done: claude / ") {
		t.Errorf("reports written between frames = %q", got)
	}
	// The route goes out through the turn's program, which owns the
	// screen while the turn runs.
	if got := reports(t, screen.String()); len(got) != 1 || !strings.HasPrefix(got[0], "working: claude") {
		t.Errorf("reports from the turn's program = %q", got)
	}
}

func TestATurnWithNoAnswerReportsAnError(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	status, _ := withStatus(h, stubs)
	stubs.answer = func(string, []string) (string, int) { return "", 1 }
	if ran, _, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil); ran != nil {
		t.Fatalf("a failed turn left a record:\n%s", out)
	}
	got := reports(t, status.String())
	if len(got) == 0 || got[len(got)-1] != "error: no answer" {
		t.Errorf("reports = %q", got)
	}
}

func TestAStoppedTurnGoesBackToIdle(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	status, _ := withStatus(h, stubs)
	stubs.stop = func(string, []string) bool { return true }
	h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil)
	got := reports(t, status.String())
	if len(got) == 0 || got[len(got)-1] != "idle" {
		t.Errorf("reports = %q", got)
	}
}

func TestAnOffReporterWritesNothing(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	_, screen := withStatus(h, stubs)
	h.status = nil
	_, raw := printed(t, func() {
		h.run(tui.Decision{RunHere: true, Prompt: "add a flag", Flags: engine.RouteFlags{Harness: "claude"}}, nil)
	})
	if strings.Contains(raw, "\x1b]7501") || strings.Contains(screen.String(), "\x1b]7501") {
		t.Error("a status report went out with no reporter")
	}
}

// A CLI run headless never gets the terminal's pane identity: its hooks
// would report into AFK's tab as if the tab were that CLI's.
func TestAHeadlessCLIDoesNotGetThePaneIdentity(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	h.c.Environ = func() []string {
		return []string{"PATH=/usr/bin", "ORCA_PANE_KEY=tab-1", "ORCA_AGENT_PANE=tab-1", "ORCA_AGENT_HOOK_PORT=4444", "ORCA_TERMINAL_ID=term-9"}
	}
	var env []string
	inner := h.c.Headless
	h.c.Headless = func(ctx context.Context, argv, e []string, dir string) ([]byte, []byte, int) {
		env = e
		return inner(ctx, argv, e, dir)
	}
	if ran, _, _, out := h.send(t, "add a flag", engine.RouteFlags{Harness: "claude"}, nil); ran == nil {
		t.Fatalf("no answer:\n%s", out)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "ORCA_PANE_KEY=") || strings.HasPrefix(kv, "ORCA_AGENT_") {
			t.Errorf("the CLI was run with %s", kv)
		}
	}
	if !slices.Contains(env, "ORCA_TERMINAL_ID=term-9") || !slices.Contains(env, "PATH=/usr/bin") {
		t.Errorf("other variables were dropped: %q", env)
	}
	_ = stubs
}

func TestTerminalStatusSetting(t *testing.T) {
	h, _, home := hereWith(t, "")
	if got := terminalStatus(h.c, true, ""); got != "auto" {
		t.Errorf("default = %q", got)
	}
	setConfig(t, home, "[terminal]\nstatus = \"off\"\n")
	if got := terminalStatus(h.c, true, ""); got != "off" {
		t.Errorf("set off = %q", got)
	}
	if got := terminalStatus(nil, false, ""); got != "auto" {
		t.Errorf("no core = %q", got)
	}
}
