package main

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
)

// Start leads to the test of the Stop key and to nothing else. This is the real driver
// with stand-ins for its parts.
func TestPilotNativeLaunchStart(t *testing.T) {
	s := newSessionRig(t)
	r := launchRigged(t, findsHeadset, s.parts.run)
	log := func() string {
		s.logMu.Lock()
		defer s.logMu.Unlock()
		return strings.Join(s.log, ", ")
	}
	if log() != "" {
		t.Fatalf("did %q before Start", log())
	}
	r.start()
	v := r.until("asked", func(v companion.View) bool { return v.ApprovalID != 0 })
	if !strings.Contains(v.Approval, keyPrompt) || v.Active || log() != "guard" {
		t.Fatalf("asks %q after %q", v.Approval, log())
	}
	r.press("allow " + strconv.Itoa(v.ApprovalID))
	r.until("allowed", func(v companion.View) bool { return v.ApprovalID == 0 })
	if log() != "guard" {
		t.Fatalf("did %q before the key was pressed", log())
	}
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	r.ends(0, "")
	if log() != "guard" {
		t.Fatalf("did %q", log())
	}
}

// afk pilot stop reaches a session without looking for anything else that Pilot needs. The
// socket is in a private folder of this test.
func TestPilotNativeLaunchStop(t *testing.T) {
	socket := privateStop(t)
	t.Setenv("PATH", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	stop := func() (int, string) {
		var out, errs strings.Builder
		never := func(io.Writer, io.Writer) int { t.Error("opened something"); return 0 }
		code := pilotWays{stop: stopNativePilot, native: never, check: func() error { t.Error("checked something"); return nil },
			text: func(_ bool, out, errs io.Writer) int { return never(out, errs) }}.open([]string{"stop"}, &out, &errs)
		return code, out.String() + errs.String()
	}
	if code, said := stop(); code != 1 || said != "afk pilot stop: no native Pilot session waiting for Stop\n" || strings.Contains(said, socket) {
		t.Fatalf("without a session it returned %d and %q", code, said)
	}
	asked, tested, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		result <- desktop.KeyGuard(t.Context(), func(string) {
			// KeyGuard refuses a press from before the end of this function.
			time.AfterFunc(50*time.Millisecond, func() { close(asked) })
		}, func(ctx context.Context) error {
			close(tested)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	for _, step := range []chan struct{}{asked, tested} {
		select {
		case <-step:
		case err := <-result:
			t.Fatal(err)
		case <-time.After(20 * time.Second):
			t.Fatal("the key does nothing")
		}
		if code, said := stop(); code != 0 || said != "" {
			t.Fatalf("returned %d and %q", code, said)
		}
	}
	if err := soon(t, "ended the session", result); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
