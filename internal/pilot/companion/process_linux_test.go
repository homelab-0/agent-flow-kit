package companion

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// owner is run's caller. Like AFK, it ends its grant when it hears "quit" and
// learns of anything else only once run has returned.
type owner struct {
	views chan View
	done  chan error
	grant context.Context
	end   context.CancelFunc

	mu     sync.Mutex
	got    []string
	busy   bool
	quitAt time.Time
}

// own runs the stand-in panel. handle, if any, is part of each action.
func own(t *testing.T, handle func(o *owner, word string)) *owner {
	t.Helper()
	dir, err := os.MkdirTemp("", "afk") // a test's own folder can be too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	o := &owner{views: make(chan View), done: make(chan error, 1)}
	o.grant, o.end = context.WithCancel(context.Background())
	t.Cleanup(o.end)
	action := func(word string) {
		o.mu.Lock()
		if o.busy {
			t.Errorf("%q came during another action", word)
		}
		o.busy = true
		o.got = append(o.got, word)
		if word == "quit" {
			o.quitAt = time.Now()
			o.end()
		}
		o.mu.Unlock()
		if handle != nil {
			handle(o, word)
		}
		o.mu.Lock()
		o.busy = false
		o.mu.Unlock()
	}
	go func() { o.done <- run(o.grant, o.views, action, standIn) }()
	return o
}

// feed sends v again and again, as levels do, until run returns.
func (o *owner) feed(t *testing.T, v View) error {
	t.Helper()
	limit := time.After(15 * time.Second)
	for {
		select {
		case o.views <- v:
		case err := <-o.done:
			return err
		case <-limit:
			t.Fatal("run did not return")
		}
	}
}

func (o *owner) words() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.got)
}

func (o *owner) wait(t *testing.T, word string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !slices.Contains(o.words(), word); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", word, o.words())
		}
	}
}

// The panel is lost while its process goes on, so the owner has to hear of it
// before run is done with that process.
func TestLostPanelEndsTheGrant(t *testing.T) {
	big := strings.Repeat("\U0001f600", maxText) // a few of these fill the socket
	for name, tc := range map[string]struct {
		script string
		next   View
		want   string
	}{
		"reading ends":     {"hang up", View{ApprovalID: 1, Approval: "send A", Transcript: "hang up"}, "disconnected"},
		"delivery fails":   {"refuse", View{ApprovalID: 2, Approval: "send B"}, "stopped responding"},
		"delivery is held": {"stick", View{ApprovalID: 2, Approval: "send B", Scope: big, Transcript: big, Detail: big}, "stopped responding"},
	} {
		t.Run(name, func(t *testing.T) {
			o := own(t, nil)
			o.views <- View{ApprovalID: 1, Approval: "send A", Transcript: tc.script}
			if tc.script != "hang up" {
				o.wait(t, "stop") // before the view that can't be delivered
			}
			err := o.feed(t, tc.next)
			returned := time.Now()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("run returned %v", err)
			}
			got := o.words()
			if n := len(got); n == 0 || slices.Index(got, "quit") != n-1 {
				t.Fatalf("the owner was not told last, and once: %q", got)
			}
			if d := returned.Sub(o.quitAt); d < exitTimeout/2 {
				t.Errorf("the owner was told only %v before run returned", d)
			}
		})
	}
}

// The owner need not wait for the reason, but still gets it.
func TestLossKeepsItsReason(t *testing.T) {
	for script, want := range map[string]string{"fail": "ERROR: lost the screen", "die": "exit status 7"} {
		o := own(t, nil)
		o.views <- View{}
		o.wait(t, "shown")
		err := o.feed(t, View{Transcript: script})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", script, err, want)
		}
		if got := o.words(); !slices.Equal(got, []string{"shown", "quit"}) {
			t.Errorf("%s: %q", script, got)
		}
	}
}

// A cut-off word is no press, but the connection is gone all the same.
func TestCutOffWordIsNoAction(t *testing.T) {
	for _, word := range []string{"allow 1", "decline 1", "stop", "start"} {
		o := own(t, nil)
		o.views <- View{}
		o.wait(t, "shown") // a failed write could overtake it
		err := o.feed(t, View{ApprovalID: 1, Approval: "send", Transcript: "cut " + word})
		if got := o.words(); err == nil || !slices.Equal(got, []string{"shown", "quit"}) {
			t.Errorf("%s: %q, %v", word, got, err)
		}
	}
}

// What the panel sent before the loss, but after the action in progress, is
// too late.
func TestNothingFollowsALoss(t *testing.T) {
	o := own(t, func(o *owner, word string) {
		if word == "start" {
			time.Sleep(200 * time.Millisecond) // the next view fails meanwhile
		}
	})
	o.views <- View{ApprovalID: 1, Approval: "send", Transcript: "start,mute,allow 1,refuse"}
	o.wait(t, "start")
	if err := o.feed(t, View{}); err == nil {
		t.Error("no error")
	}
	if got := o.words(); !slices.Equal(got, []string{"shown", "start", "quit"}) {
		t.Errorf("got %q", got)
	}
}

// An action may send views, also when the panel is lost under it.
func TestLossDuringAnAction(t *testing.T) {
	o := own(t, func(o *owner, word string) {
		if word == "start" {
			for range 200 {
				o.views <- View{Transcript: "die"}
				time.Sleep(time.Millisecond)
			}
		}
	})
	o.views <- View{Transcript: "start"}
	select {
	case err := <-o.done:
		if err == nil || !strings.Contains(err.Error(), "exit status 7") {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock")
	}
	if got := o.words(); !slices.Equal(got, []string{"shown", "start", "quit"}) {
		t.Errorf("got %q", got)
	}
}

// readActions still passes on "shown" once the grant has ended, but run does not.
func TestActionCanEndTheGrant(t *testing.T) {
	o := own(t, func(o *owner, word string) {
		if word == "start" {
			o.end()
		}
	})
	if err := o.feed(t, View{Transcript: "early"}); err != nil {
		t.Error(err)
	}
	if got := o.words(); !slices.Equal(got, []string{"start"}) {
		t.Errorf("got %q", got)
	}
}

// An owner that ends the grant itself hears nothing more, whatever that breaks.
func TestEndedGrantIsNoLoss(t *testing.T) {
	big := strings.Repeat("\U0001f600", maxText)
	for _, script := range []string{"deaf", "stick"} {
		o := own(t, nil)
		o.views <- View{Transcript: script}
		o.wait(t, "shown")
		for range 20 { // the last ones wait behind a write that is held
			o.views <- View{Scope: big, Transcript: big, Detail: big}
			time.Sleep(10 * time.Millisecond)
		}
		began := time.Now()
		o.end()
		if err := o.feed(t, View{}); err != nil {
			t.Errorf("%s: %v", script, err)
		}
		if d := time.Since(began); d >= writeTimeout {
			t.Errorf("%s: took %v", script, d)
		}
		if got := o.words(); slices.Contains(got, "quit") {
			t.Errorf("%s: %q", script, got)
		}
	}
}

// A panel that never started is an error without a "quit", unless the grant
// has ended by then.
func TestPanelThatNeverStarts(t *testing.T) {
	for want, tc := range map[string]struct {
		views, tries int
		failure      error
	}{
		"no session state": {0, 20, nil}, // select picks at random
		"no display":       {1, 1, errors.New("no display")},
		"could not open":   {1, 1, nil},
	} {
		for try := range 2 * tc.tries {
			ended := try%2 == 1
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			ctx, cancel := context.WithCancel(context.Background())
			views := make(chan View, 1)
			if tc.views > 0 {
				views <- View{}
			} else if ended {
				cancel()
			}
			close(views)
			err := run(ctx, views, func(a string) { t.Errorf("%s: action %q", want, a) }, func(dir, _ string) (*exec.Cmd, error) {
				if ended {
					cancel()
				}
				return exec.Command(filepath.Join(dir, "missing")), tc.failure
			})
			cancel()
			if ended && err != nil || !ended && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s: ended %v, returned %v", want, ended, err)
			}
			if left, _ := os.ReadDir(os.Getenv("XDG_RUNTIME_DIR")); len(left) != 0 {
				t.Errorf("%s: left behind %v", want, left)
			}
		}
	}
}

// Only the process that run started can be the panel.
func TestStrangerIsRefused(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	views, words, done := make(chan View, 1), make(chan string, 10), make(chan error, 1)
	stranger := make(chan net.Conn, 1)
	var panel *exec.Cmd
	go func() {
		done <- run(ctx, views, func(a string) { words <- a }, func(dir, socket string) (*exec.Cmd, error) {
			c, err := net.Dial("unix", socket) // first in line
			if err != nil {
				return nil, err
			}
			_, _ = io.WriteString(c, "quit\n")
			stranger <- c
			panel, err = standIn(dir, socket)
			return panel, err
		})
	}()
	views <- View{Transcript: "stop"}
	for _, want := range []string{"shown", "stop"} {
		select {
		case got := <-words:
			if got != want {
				t.Fatalf("%q, want %q", got, want)
			}
		case err := <-done:
			t.Fatal("run returned early:", err)
		case <-time.After(5 * time.Second):
			t.Fatal("no", want)
		}
	}
	c := <-stranger
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("the stranger got %d bytes, %v", n, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if !panel.ProcessState.Success() { // it leaves when its connection closes
		t.Errorf("the panel had to be stopped: %v", panel.ProcessState)
	}
}

// The panel can connect just as the grant ends. It leaves only if it hears so.
func TestUnclaimedConnectionIsClosed(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	accepted := make(chan *net.UnixConn) // that nobody takes from
	go acceptFrom(ctx, l, os.Getpid(), accepted)
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("still open: %v", err)
	}
}
