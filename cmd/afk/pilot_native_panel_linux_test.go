package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const keyPrompt = "Press the key you bound to “afk pilot stop” to test it."

// panelRig runs runNativePanel with a window, a microphone lookup and sessions that are
// only Go values.
type panelRig struct {
	t      *testing.T
	press  func(string)
	cancel context.CancelFunc // of the parent
	lose   chan error         // the window is gone
	result chan error
	clock  *sleeper
	last   *panelRun // the newest session

	input func(context.Context) (voice.Input, error)

	mu   sync.Mutex
	seen []companion.View
}

// panelRun is one session. It returns what end gets, or the end of its grant.
type panelRun struct {
	nativeControls
	ctx    context.Context
	in     voice.Input
	end    chan error
	linger atomic.Bool // it returns only when the test says so
	calls  []string
}

func panelTest(t *testing.T, f func(t *testing.T, r *panelRig)) {
	synctest.Test(t, func(t *testing.T) {
		r := &panelRig{t: t, lose: make(chan error, 1), result: make(chan error, 1), clock: new(sleeper)}
		r.find(headset, nil)
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		r.cancel = cancel
		opts := nativePanelOptions{scope: consentTerms, clock: r.clock.read, panel: r.window, run: r.session,
			input: func(ctx context.Context) (voice.Input, error) { return r.input(ctx) }}
		go func() { r.result <- runNativePanel(parent, opts) }()
		f(t, r)
	})
}

func (r *panelRig) window(ctx context.Context, views <-chan companion.View, action func(string)) error {
	r.press = action
	for {
		select {
		case v := <-views:
			r.mu.Lock()
			r.seen = append(r.seen, v)
			r.mu.Unlock()
		case err := <-r.lose:
			action("quit")
			return err
		case <-ctx.Done():
			return nil
		}
	}
}

func (r *panelRig) session(ctx context.Context, in voice.Input, c nativeControls) error {
	s := &panelRun{nativeControls: c, ctx: ctx, in: in, end: make(chan error, 1)}
	r.last = s
	select {
	case err := <-s.end:
		return err
	case <-ctx.Done():
		if s.linger.Load() {
			return <-s.end
		}
		return ctx.Err()
	}
}

func (r *panelRig) find(in voice.Input, err error) {
	r.input = func(context.Context) (voice.Input, error) { return in, err }
}

// now returns the view once nothing goes on.
func (r *panelRig) now() companion.View {
	synctest.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen[len(r.seen)-1]
}

func (r *panelRig) shows(state string, details ...string) companion.View {
	r.t.Helper()
	v := r.now()
	for _, part := range append(details, "") {
		if !strings.Contains(v.Detail, part) || v.State != state {
			r.t.Fatalf("shows %+v, not %q with %q", v, state, part)
		}
	}
	return v
}

func (r *panelRig) start() *panelRun {
	r.t.Helper()
	before := r.last
	r.press("start " + strconv.Itoa(r.shows("Ready").ConsentID))
	r.shows("Starting")
	if r.last == before || r.last.in != headset {
		r.t.Fatal("no session with that microphone")
	}
	return r.last
}

// listen brings a new session to the point where the microphone is on.
func (r *panelRig) listen() *panelRun {
	r.t.Helper()
	s := r.start()
	s.Bind(func() { s.calls = append(s.calls, "stop") }, func(m bool) { s.calls = append(s.calls, "mute "+strconv.FormatBool(m)) })
	s.Open(headset)
	s.Mic(nativeMic{State: nativeMicOn, Level: 0.5})
	r.shows("Listening")
	return s
}

// asks calls Prompt or ConfirmSearch and returns its answer, later, and the question.
func (r *panelRig) asks(ask func(context.Context, string) bool, ctx context.Context, text string) (chan bool, companion.View) {
	r.t.Helper()
	answer := make(chan bool, 1)
	go func() { answer <- ask(ctx, text) }()
	v := r.now()
	if len(answer) != 0 || v.ApprovalID == 0 || !strings.HasSuffix(v.Approval, "\n"+text) || v.ConsentID != 0 {
		r.t.Fatalf("%q is not asked: %+v", text, v)
	}
	return answer, v
}

// ended expects runNativePanel to return at once, with these errors or else nil.
func (r *panelRig) ended(want ...error) {
	r.t.Helper()
	if synctest.Wait(); len(r.result) == 0 {
		r.t.Fatal("still running")
	}
	err := <-r.result
	for _, part := range want {
		if !errors.Is(err, part) {
			r.t.Fatalf("returned %v without %v", err, part)
		}
	}
	if len(want) == 0 && err != nil {
		r.t.Fatal("returned", err)
	}
}

func TestPilotNativePanelCycle(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		offer := r.shows("Ready")
		if first := r.seen[0]; first.State != "Starting" || !strings.Contains(first.Detail, "Checking") || first.ConsentID != 0 ||
			offer.Scope != consentTerms || offer.Microphone != headset.Name {
			t.Fatalf("began with %+v, then offered %+v", first, offer)
		}
		s := r.start()
		answer, v := r.asks(s.Prompt, s.ctx, keyPrompt)
		s.Bind(func() {}, func(bool) {})
		if v.State != "Starting" || v.Active || !strings.HasPrefix(v.Approval, "Press Allow first.") || s.Open(headset) {
			t.Fatalf("the key test is shown as %+v", v)
		}
		r.press("allow " + strconv.Itoa(v.ApprovalID))
		if v := r.shows("Starting", keyPrompt); !<-answer || v.Approval != "" || v.Active || s.ConfirmSearch(s.ctx, "early") {
			t.Fatalf("after Allow: %+v", v)
		}
		s.Open(headset)
		r.shows("Starting", "opening")
		s.Mic(nativeMic{State: nativeMicOn, Level: 0.5})
		s.Publish(live.Status{State: "Working", Transcript: "find keyboards", Detail: "Searching", Route: "local"})
		if v := r.shows("Working", "Searching"); v.Level != 0.5 || !v.Active || !v.Working || v.Muted || v.Transcript != "find keyboards" || v.Route != "local" {
			t.Fatalf("shows %+v", v)
		}
		last := v.ApprovalID
		for range 2 { // the same words need a new answer
			answer, v := r.asks(s.ConfirmSearch, s.ctx, "keyboards")
			r.press("allow " + strconv.Itoa(last))
			if synctest.Wait(); len(answer) != 0 || v.ApprovalID <= last {
				t.Fatal("an old answer counted")
			}
			last = v.ApprovalID
			r.press("allow " + strconv.Itoa(last))
			if !<-answer {
				t.Fatal("not allowed")
			}
		}
		s.linger.Store(true)
		r.press("end")
		if v := r.shows("Interrupted", "Ended.", "still closing"); strings.Contains(v.Detail, "Mic off") || v.Muted || s.ctx.Err() == nil {
			t.Fatalf("while closing: %+v", v)
		}
		s.Mic(nativeMic{})
		if v := r.shows("Interrupted", "Mic off"); !v.Muted || v.ConsentID != 0 {
			t.Fatalf("after the microphone closed: %+v", v)
		}
		s.end <- context.Canceled
		if v := r.shows("Ready", "Ended.\nMic off."); v.ConsentID <= last {
			t.Fatalf("offered %d after %d", v.ConsentID, last)
		}
		r.press("quit")
		r.ended()
	})
}

// Whatever ends a session does so at once, or within the second that the clock takes, also
// while a question is open. What the session failed with is not lost.
func TestPilotNativePanelEnds(t *testing.T) {
	lost := errors.New("window gone")
	for name, tc := range map[string]struct {
		do  func(*panelRig)
		why string // empty if the panel is over too
	}{
		"end":              {func(r *panelRig) { r.press("end") }, "Ended."},
		"slept":            {func(r *panelRig) { r.clock.sleep(time.Second); time.Sleep(time.Second) }, "The computer slept"},
		"no clock":         {func(r *panelRig) { r.clock.fail(errClock); time.Sleep(time.Second) }, "can't tell whether the computer slept"},
		"expired":          {func(*panelRig) { time.Sleep(grantTime) }, "time for this session is up"},
		"other microphone": {func(r *panelRig) { r.last.Open(voice.Input{ID: "b", Name: headset.Name}) }, "microphone changed"},
		"own Stop key":     {func(*panelRig) {}, "Stopped."},
		"quit":             {func(r *panelRig) { r.press("quit") }, ""},
		"lost":             {func(r *panelRig) { r.lose <- lost }, ""},
		"cancelled":        {func(r *panelRig) { r.cancel() }, ""},
	} {
		for _, left := range []error{nil, browser.ErrLeftover} {
			t.Run(name+"/"+strconv.FormatBool(left != nil), func(t *testing.T) {
				panelTest(t, func(t *testing.T, r *panelRig) {
					s := r.listen()
					s.linger.Store(true)
					answer, _ := r.asks(s.ConfirmSearch, s.ctx, "keyboards")
					tc.do(r)
					synctest.Wait()
					if over := s.ctx.Err() != nil; over != (len(answer) == 1) || over == (name == "own Stop key") || len(r.result) != 0 {
						t.Fatalf("session over: %v, %d answers, %d results", over, len(answer), len(r.result))
					}
					s.end <- errors.Join(context.Canceled, left)
					var want []error
					if name == "lost" {
						want = append(want, lost)
					}
					state, details := "Ready", []string{tc.why, "Mic off."}
					if left != nil {
						want, state, details = append(want, left), "Unavailable", append(details, "browsing data behind.")
					}
					if tc.why != "" {
						r.shows(state, details...)
						r.press("quit")
					}
					if r.ended(want...); <-answer {
						t.Fatal("the search was allowed")
					}
				})
			})
		}
	}
}
