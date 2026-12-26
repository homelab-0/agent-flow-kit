package browser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Launch closes its files itself. Without garbage collection nothing else does.
func TestLaunchClosesFiles(t *testing.T) {
	gc := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(gc) }) // after the checks of standIn
	for _, tc := range []struct {
		name, act string
		pipes     int // that stay open
		want      error
		sent      []string // nil if nothing started
	}{
		{"opened", "", 2, nil, launchCommands},
		{"refused", "refuse Page.enable", 0, errProtocol, launchCommands[:3]},
		{"no start", "", 0, syscall.ENOEXEC, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, tc.act)
			if tc.name == "no start" {
				unrunnable(t)
			}
			stop := hyprlandPeer(t, deskShows(unfocused))
			before := pipeCount(t)
			b, err := Launch(t.Context(), Config{})
			if got := commands(); !errors.Is(err, tc.want) || (got == nil) != (tc.sent == nil) || !slices.Equal(got, tc.sent) {
				t.Errorf("%v, sent %q", err, got)
			}
			for _, link := range openFiles(t, os.Getpid()) {
				if strings.Contains(link, "afk-pilot-browser-") {
					t.Errorf("still open: %s", link)
				}
			}
			// A failed Launch has closed the connection, which waits until the reader lets go.
			if n := pipeCount(t) - before; n != tc.pipes {
				t.Errorf("%d pipe ends are open, not %d", n, tc.pipes)
			}
			if b != nil {
				if err := b.Cleanup(); err != nil {
					t.Error(err)
				}
			}
			undone(t, stop())
		})
	}
}

// Launch has a limit of its own, which passes here on a fake clock during speech. The
// caller's later one only ends the test if there is none.
func TestLaunchTimeLimit(t *testing.T) {
	commands := standIn(t, "")
	stop := hyprlandPeer(t, deskShows(unfocused))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*launchTime)
		defer cancel()
		ctx, hold := turn.New(ctx)
		hold.Set(true)
		began := time.Now()
		b, err := Launch(ctx, Config{})
		if refusedLaunch(t, b, err); err == nil || !strings.Contains(err.Error(), "did not open in time") {
			t.Error(err)
		}
		if took := time.Since(began); took != launchTime {
			t.Errorf("gave up after %v", took)
		}
	})
	undone(t, stop())
	if commands() != nil {
		t.Errorf("sent %q", commands())
	}
}

// A log without a line is not a command, but an empty line is a malformed one.
func TestStandInLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "commands")
	if got, err := received(log); got != nil || err != nil {
		t.Errorf("no log: %q %v", got, err)
	}
	for data, want := range map[string][]string{"": {}, "\n": {""}, "- A {}\n": {"- A {}"}, "- A {}\n\n": {"- A {}", ""}} {
		if err := os.WriteFile(log, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := received(log); got == nil || !slices.Equal(got, want) || err != nil {
			t.Errorf("%q: %q, nil %v, %v", data, got, got == nil, err)
		}
	}
	if got, err := received(filepath.Dir(log)); got != nil || err == nil {
		t.Errorf("unreadable: %q %v", got, err)
	}
}

// Permission can end when the browser runs but has not been told anything.
func TestRefusalDuringStartup(t *testing.T) {
	over := errors.New("no longer allowed")
	commands := standIn(t, "")
	stop := hyprlandPeer(t, deskShows(unfocused))
	checks := 0
	b, err := Launch(turn.WithCheck(t.Context(), func() error {
		if checks++; checks < 3 { // the rule and the start
			if commands() != nil {
				t.Error("started too early")
			}
			return nil
		}
		eventually(t, func() bool { return commands() != nil })
		return over
	}), Config{})
	if refusedLaunch(t, b, err); !errors.Is(err, over) || checks != 3 {
		t.Errorf("after %d checks: %v", checks, err)
	}
	if got := commands(); got == nil || len(got) != 0 {
		t.Errorf("sent %q, nil %v", got, got == nil)
	}
	undone(t, stop())
}
