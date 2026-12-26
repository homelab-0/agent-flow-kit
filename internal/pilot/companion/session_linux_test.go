package companion

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// session is a caller of run that writes down each action and does nothing
// else about it, not even about "quit".
type session struct {
	views   chan View
	actions chan string
	cancel  context.CancelFunc
	done    chan struct{} // closed when run has returned, which sets the rest
	err     error
	panel   *exec.Cmd
}

func start(t *testing.T, mode string) *session {
	t.Helper()
	runtimeDir(t)
	return open(t, mode)
}

// open is start for a test that has its runtime folder already.
func open(t *testing.T, mode string) *session {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{views: make(chan View), actions: make(chan string, 1000), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		s.err = run(ctx, s.views, func(a string) {
			select {
			case s.actions <- a:
			default:
				t.Errorf("no room for %q", a)
			}
		}, func(dir, socket string) (*exec.Cmd, error) {
			cmd, err := standIn(dir, socket)
			if err == nil {
				cmd.Env = append(cmd.Env, "AFK_TEST_PANEL_MODE="+mode)
			}
			s.panel = cmd
			return cmd, err
		})
	}()
	t.Cleanup(func() { // no panel outlives its test
		cancel()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("run did not return after the test")
		}
	})
	return s
}

func (s *session) send(t *testing.T, v View) {
	t.Helper()
	select {
	case s.views <- v:
	case <-s.done:
		t.Fatalf("run returned early: %v", s.err)
	case <-time.After(5 * time.Second):
		t.Fatal("views are not drained")
	}
}

func (s *session) next(t *testing.T) string {
	t.Helper()
	select {
	case got := <-s.actions:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no action")
		return ""
	}
}

func (s *session) want(t *testing.T, words ...string) {
	t.Helper()
	for _, w := range words {
		if got := s.next(t); got != w {
			t.Fatalf("action %q, want %q", got, w)
		}
	}
}

// result is what run returned, and the actions that nobody asked for yet.
func (s *session) result(t *testing.T) (rest []string, err error) {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(openTimeout + 10*time.Second):
		t.Fatal("run did not return")
	}
	for len(s.actions) > 0 {
		rest = append(rest, <-s.actions)
	}
	return rest, s.err
}

// state is how the panel's process ended, once run has returned.
func (s *session) state(t *testing.T) *os.ProcessState {
	t.Helper()
	if s.panel == nil || s.panel.ProcessState == nil {
		t.Fatal("run returned without waiting for the panel's process")
	}
	return s.panel.ProcessState
}

func TestOnlyKnownActionsPass(t *testing.T) {
	s := start(t, "")
	s.send(t, View{Transcript: "start,rm -rf,START,mute,quit now,unmute,shown,stop,allow,decline,end,quit"})
	s.want(t, "shown", "mute", "unmute", "stop", "end", "quit") // there is no question to answer, and no Start offered
	// The panel only asks to quit. It is up to the caller to end this.
	s.send(t, View{Transcript: "mute"})
	s.want(t, "mute")
	s.cancel()
	if rest, err := s.result(t); err != nil || len(rest) != 0 {
		t.Errorf("%v, then %q", err, rest)
	}
	if state := s.state(t); !state.Success() {
		t.Errorf("the panel had to be stopped: %v", state)
	}
}

// It never connects, so only its exit and its log can tell.
func TestPanelThatFailsAtOnce(t *testing.T) {
	s := start(t, "broken")
	s.send(t, View{})
	rest, err := s.result(t)
	if err == nil || !strings.HasSuffix(err.Error(), "ERROR: no layer-shell[31m here") { // without the escape
		t.Errorf("run returned %q", err)
	}
	if !slices.Equal(rest, []string{"quit"}) {
		t.Errorf("got %q", rest)
	}
}

func TestCancelNeverWaitsForThePanel(t *testing.T) {
	for _, mode := range []string{"silent", ""} {
		s := start(t, mode)
		s.send(t, View{Transcript: "stop,deaf"})
		if mode == "silent" {
			s.send(t, View{}) // taken only once the process runs
		} else {
			s.want(t, "shown", "stop")
		}
		began := time.Now()
		s.cancel()
		if rest, err := s.result(t); err != nil || len(rest) != 0 {
			t.Errorf("%q: %v, then %q", mode, err, rest)
		}
		if d := time.Since(began); d >= writeTimeout {
			t.Errorf("%q: took %v", mode, d)
		}
		if state := s.state(t); state.Exited() {
			t.Errorf("%q: the panel left by itself: %v", mode, state)
		}
	}
}

// run waits for the action, so it has to go on taking views meanwhile.
func TestActionMaySendViewsAndCancel(t *testing.T) {
	o := own(t, func(o *owner, word string) {
		if word == "mute" {
			for range 100 {
				o.views <- View{}
			}
			o.end()
			for range 100 {
				o.views <- View{}
			}
		}
	})
	o.views <- View{Transcript: "mute,unmute,deaf"}
	select {
	case err := <-o.done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock")
	}
	if got := o.words(); !slices.Equal(got, []string{"shown", "mute"}) {
		t.Errorf("got %q", got)
	}
}
