package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// endGrant is what a session does as soon as its Stop key is pressed or lost, or its
// browser is gone. It returns only after its cleanup, and says then which of them it was.
func endGrant(s *panelRun) { grantOf(s.ctx).end(context.Canceled) }

// cleansUp makes the session return only once the test, or the end of it, says so.
func (s *panelRun) cleansUp() (free func()) {
	s.linger.Store(true)
	return func() {
		select {
		case s.end <- context.Canceled:
		default:
		}
	}
}

// settled expects the panel to offer the next Start with exactly this text, and that it
// never said that something is closing beside an offer.
func (r *panelRig) settled(want string) {
	r.t.Helper()
	if v := r.shows("Ready"); v.Detail != want+"\nMic off." || v.ConsentID == 0 {
		r.t.Fatalf("settled with %q, not %q", v.Detail, want)
	}
	for _, v := range r.seen {
		if v.ConsentID != 0 && strings.Contains(v.Detail, "Closing") {
			r.t.Errorf("offers Start, but says %q", v.Detail)
		}
	}
	r.sane()
}

// The Stop key ends the permission at once, whatever goes on. The panel says that the
// session closes, for as long as that takes, and only then that it has stopped.
func TestPilotNativePanelKeyEndsGrant(t *testing.T) {
	ask := func(r *panelRig, s *panelRun, prompt func(context.Context, string) bool) chan bool {
		answer, _ := r.asks(prompt, s.ctx, keyPrompt)
		return answer
	}
	for name, begin := range map[string]func(r *panelRig) (*panelRun, chan bool){
		"setup":    func(r *panelRig) (*panelRun, chan bool) { return r.start(), nil },
		"key test": func(r *panelRig) (*panelRun, chan bool) { s := r.start(); return s, ask(r, s, s.Prompt) },
		"after the key test": func(r *panelRig) (*panelRun, chan bool) {
			s := r.start()
			answer, v := r.asks(s.Prompt, s.ctx, keyPrompt)
			if r.press("allow " + strconv.Itoa(v.ApprovalID)); !<-answer {
				r.t.Fatal("not allowed")
			}
			s.Detail("The Stop key works.")
			return s, nil
		},
		"listening": func(r *panelRig) (*panelRun, chan bool) { return r.listen(), nil },
		"question":  func(r *panelRig) (*panelRun, chan bool) { s := r.listen(); return s, ask(r, s, s.ConfirmSearch) },
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				offered := r.shows("Ready").ConsentID
				s, answer := begin(r)
				defer s.cleansUp()()
				active, asked := r.now().Active, r.now().ApprovalID
				if endGrant(s); s.ctx.Err() == nil || s.Open(headset) {
					t.Fatal("the permission is still there")
				}
				if answer != nil && <-answer {
					t.Fatal("the key allowed something")
				}
				// closing expects the same view after each press and a long time.
				closing := func(note string, muted bool) {
					t.Helper()
					want := companion.View{State: "Interrupted", Scope: consentTerms, Microphone: headset.Name,
						Active: active, Muted: muted, Detail: "Closing.\n" + note}
					for _, word := range []string{"", "stop", "mute", "unmute", "end", "start " + strconv.Itoa(offered), "allow " + strconv.Itoa(asked)} {
						r.press(word)
						if v := r.now(); v != want {
							t.Fatalf("after %q: shows %+v, not %+v", word, v, want)
						}
					}
					time.Sleep(time.Minute)
					if v := r.now(); v != want || len(s.calls) != 0 {
						t.Fatalf("later: %+v after the calls %q", v, s.calls)
					}
				}
				if active {
					closing("The microphone is still closing.", false)
					s.Mic(micStops)
					closing("The microphone is still closing.", false)
					s.Mic(micIsOff)
				}
				closing("Mic off. Closing the rest.", active)
				s.end <- context.Canceled
				r.settled("Stopped.")
				r.start()
				r.press("end")
				r.settled("Ended.")
				r.press("quit")
				r.ended()
			})
		})
	}
}

// Only what the session returns tells the key from what else can have ended it.
func TestPilotNativePanelKeyOrFailure(t *testing.T) {
	const ended = "The session ended."
	lost := nativeShown{"The Stop key stopped working.", errors.New("secret")}
	slow := nativeShown{"The browser may still be open.", fmt.Errorf("secret: %w", context.Canceled)}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"key":                   {context.Canceled, "Stopped."},
		"key, bad cleanup":      {errors.Join(context.Canceled, browser.ErrLeftover), "Stopped."},
		"key, two bad cleanups": {errors.Join(errors.Join(context.Canceled, slow), browser.ErrLeftover), "Stopped.\n" + slow.text},
		"key lost":              {lost, ended + "\n" + lost.text},
		"key lost, bad cleanup": {errors.Join(lost, slow), ended + "\n" + lost.text + "\n" + slow.text},
		"browser closed":        {browser.ErrClosed, ended + "\nThe Pilot browser is closed."},
		"another error":         {errors.New("secret"), ended + "\nSomething failed that Pilot can't describe here."},
		"nothing":               {nil, ended},
	} {
		t.Run(name, func(t *testing.T) {
			for _, begin := range []func(*panelRig) *panelRun{(*panelRig).start, (*panelRig).listen} {
				panelTest(t, func(t *testing.T, r *panelRig) {
					s := begin(r)
					defer s.cleansUp()()
					endGrant(s)
					r.shows("Interrupted", "Closing.")
					s.end <- tc.err
					if errors.Is(tc.err, browser.ErrLeftover) {
						r.retired(tc.want + "\nMic off.")
						return
					}
					r.settled(tc.want)
				})
			}
		})
	}
}

// What ended the session first stays the reason, even if the key is pressed during the
// cleanup. A session that returns by itself has not been stopped.
func TestPilotNativePanelKeyComesSecond(t *testing.T) {
	question := func(r *panelRig) *panelRun { s := r.start(); r.asks(s.Prompt, s.ctx, keyPrompt); return s }
	for name, tc := range map[string]struct {
		begin func(*panelRig) *panelRun
		do    func(r *panelRig, s *panelRun)
		why   string
	}{
		"end":           {(*panelRig).listen, func(r *panelRig, _ *panelRun) { r.press("end") }, "Ended."},
		"stop in setup": {(*panelRig).start, func(r *panelRig, _ *panelRun) { r.press("stop") }, "Stopped."},
		"declined": {question, func(r *panelRig, _ *panelRun) { r.press("decline " + strconv.Itoa(r.now().ApprovalID)) },
			"The Stop key was not set up."},
		"blank prompt": {(*panelRig).start, func(_ *panelRig, s *panelRun) { s.Prompt(s.ctx, "") }, "The Stop key could not be set up."},
		"slept": {(*panelRig).listen, func(r *panelRig, _ *panelRun) { r.clock.sleep(time.Hour); time.Sleep(time.Second) },
			"The computer slept, so the session ended."},
		"no clock": {(*panelRig).listen, func(r *panelRig, _ *panelRun) { r.clock.fail(errClock); time.Sleep(time.Second) },
			"Pilot can't tell whether the computer slept, so there is no session."},
		"time is up": {(*panelRig).listen, func(*panelRig, *panelRun) { time.Sleep(grantTime) }, "The time for this session is up."},
		"other microphone": {(*panelRig).listen, func(_ *panelRig, s *panelRun) { s.Open(voice.Input{}) },
			"The microphone changed. Check it before you start again."},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := tc.begin(r)
				defer s.cleansUp()()
				tc.do(r, s)
				r.shows("Interrupted", tc.why)
				endGrant(s)
				r.shows("Interrupted", tc.why)
				s.end <- s.ctx.Err()
				r.settled(tc.why)
			})
		})
	}
	for name, err := range map[string]error{"completed": nil, "failed": errNativeMicEnded} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.listen()
				s.end <- err
				r.now()
				endGrant(s) // too late to matter
				if want := "The session ended."; err != nil {
					r.settled(want + "\nThe microphone stopped. Check that it is connected, then start again.")
				} else {
					r.settled(want)
				}
			})
		})
	}
	// The key and an answer to its test at the same moment.
	for i := range 60 {
		panelTest(t, func(t *testing.T, r *panelRig) {
			s := r.start()
			answer, v := r.asks(s.Prompt, s.ctx, keyPrompt)
			endGrant(s)
			if r.press([]string{"allow ", "decline "}[i%2] + strconv.Itoa(v.ApprovalID)); <-answer {
				t.Fatal("allowed after the key")
			}
			r.settled("Stopped.")
		})
	}
}

// If the panel goes during the cleanup after the key, it still waits for that, offers
// nothing and returns what went wrong.
func TestPilotNativePanelKeyThenQuit(t *testing.T) {
	gone := errors.New("window gone")
	for name, tc := range map[string]struct {
		do   func(*panelRig)
		want []error
	}{
		"quit":      {func(r *panelRig) { r.press("quit") }, []error{browser.ErrLeftover}},
		"cancelled": {func(r *panelRig) { r.cancel() }, []error{browser.ErrLeftover}},
		"lost":      {func(r *panelRig) { r.lose <- gone }, []error{browser.ErrLeftover, gone}},
	} {
		t.Run(name, func(t *testing.T) {
			panelTest(t, func(t *testing.T, r *panelRig) {
				s := r.listen()
				defer s.cleansUp()()
				endGrant(s)
				last := r.shows("Interrupted", "Closing.", "still closing")
				tc.do(r)
				if synctest.Wait(); len(r.result) != 0 {
					t.Fatal("returned before the cleanup")
				}
				s.end <- errors.Join(context.Canceled, browser.ErrLeftover)
				r.ended(tc.want...)
				if v := r.now(); v != last {
					t.Fatalf("still shows %+v", v)
				}
			})
		})
	}
}

// lateSession runs the real listener in a new session. Each lookup waits for found, and
// late runs once the listener has looked at the mute for the last time before a recorder.
func (r *panelRig) lateSession(late func()) (s *panelRun, f *nativeStandIn, found chan struct{}) {
	s, f, found = r.start(), standIn(nil), make(chan struct{})
	s.linger.Store(true)
	f.in = s.in
	f.lookup = func(ctx context.Context) (voice.Input, error) {
		select {
		case <-found:
		case <-ctx.Done():
			return voice.Input{}, ctx.Err()
		}
		if !s.Open(headset) {
			return voice.Input{}, errNativeMicChanged
		}
		return headset, nil
	}
	f.show = func(m nativeMic) {
		if m.State == nativeMicStarting {
			late()
		}
		s.Mic(m)
	}
	s.Bind(f.Stop, f.SetMuted)
	go func() { s.end <- f.Run(s.ctx) }()
	return s, f, found
}

// With the real listener and a recorder that takes long to exit, no view after the key
// says that the microphone is off before it is, or that it listens or opens again.
func TestPilotNativePanelKeyRealListener(t *testing.T) {
	for _, again := range []bool{false, true} {
		panelTest(t, func(t *testing.T, r *panelRig) {
			s, f, found := r.lateSession(func() {})
			f.linger = true
			found <- struct{}{}
			synctest.Wait()
			recorder := f.newest()
			defer func() {
				select {
				case recorder.end <- context.Canceled:
				default:
				}
			}()
			recorder.emit(voice.Event{Level: 0.5})
			r.shown(companion.View{State: "Listening", Level: 0.5})
			if again {
				r.press("mute")
				r.press("unmute")
				r.shown(companion.View{State: "Starting", Detail: micRestarting})
			}
			seen := len(r.seen)
			endGrant(s)
			recorder.emit(voice.Event{Level: 0.75}) // late
			time.Sleep(time.Minute)
			r.shows("Interrupted")
			for _, v := range r.seen[seen:] {
				if v.State != "Interrupted" || v.Muted || v.Level != 0 || v.Detail != "Closing.\nThe microphone is still closing." {
					t.Errorf("after the key: %+v", v)
				}
			}
			recorder.end <- context.Canceled
			r.settled("Stopped.")
			if len(f.runs) != 1 {
				t.Errorf("%d recorders", len(f.runs))
			}
		})
	}
}

// A Mute and an Unmute can cut a recorder off just before it reports that it starts. The
// next one is on its way then, so nothing says that the microphone is closed.
func TestPilotNativePanelLateStart(t *testing.T) {
	reopening := companion.View{State: "Starting", Detail: micOpening, Muted: true}
	panelTest(t, func(t *testing.T, r *panelRig) {
		words := []string{"mute", "unmute"}
		_, f, found := r.lateSession(func() {
			for _, word := range words {
				r.press(word)
				time.Sleep(ms) // relay passes it on
			}
		})
		for range 3 { // as often as it happens
			found <- struct{}{}
			time.Sleep(time.Second)
			r.shown(reopening)
		}
		words = []string{"mute", "unmute", "mute"}
		found <- struct{}{}
		time.Sleep(time.Second)
		r.shown(companion.View{State: "Listening", Muted: true})
		if len(f.runs) != 0 {
			t.Fatal("a recorder runs that was cut off")
		}
		r.press("unmute")
		r.shown(reopening)
		words = nil
		found <- struct{}{}
		r.shown(companion.View{State: "Starting", Detail: micOpening})
		f.newest().emit(voice.Event{Level: 0.5})
		r.shown(companion.View{State: "Listening", Level: 0.5})
		// The usual restart, which the listener reports in full.
		r.press("mute")
		r.press("unmute")
		r.shown(reopening)
		found <- struct{}{}
		synctest.Wait()
		f.newest().emit(voice.Event{Level: 0.25})
		r.shown(companion.View{State: "Listening", Level: 0.25})
		if r.press("end"); len(f.runs) != 2 {
			t.Fatalf("%d recorders", len(f.runs))
		}
		r.settled("Ended.")
		for _, v := range r.seen {
			if strings.Contains(v.Detail, micClosed) {
				t.Errorf("closed, although it opens again: %+v", v)
			}
		}
	})
}

// The same step by step. It takes a new look after the Unmute, or the end of the recorder
// that was cut off, before a start is the one that Unmute was pressed for.
func TestPilotNativePanelStartAfterUnmute(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		s, hang := r.start(), make(chan struct{})
		s.Bind(func() {
			select {
			case <-hang:
			case <-s.ctx.Done():
			}
		}, func(m bool) { s.calls = append(s.calls, strconv.FormatBool(m)) })
		do := func(want companion.View, steps ...any) {
			t.Helper()
			for _, step := range steps {
				switch step := step.(type) {
				case nativeMic:
					s.Mic(step)
				case string:
					switch step {
					case "open":
						s.Open(headset)
					case "free":
						hang <- struct{}{}
					default:
						r.press(step)
					}
				}
				synctest.Wait()
			}
			r.shown(want)
		}
		opening := companion.View{State: "Starting", Detail: micOpening}
		reopening := companion.View{State: "Starting", Detail: micOpening, Muted: true}
		restarting := companion.View{State: "Starting", Detail: micRestarting}
		listening := companion.View{State: "Listening", Level: 0.5}
		do(opening, "open", "mute", "unmute", micStarts)
		do(restarting, micStops)
		do(reopening, micIsOff)
		do(listening, "open", micStarts, micIsOn)
		do(companion.View{State: "Listening", Detail: micClosed, Muted: true}, micIsOff) // of its own accord
		do(listening, "open", micStarts, micIsOn, micStops, micIsOff, "mute", "open", "unmute", "open", micStarts, micIsOn)

		// Behind a slow Stop the Mute and the Unmute come after the look and the start.
		do(opening, micStops, micIsOff, "stop", "mute", "unmute", "open", micStarts)
		do(companion.View{State: "Starting", Detail: micRestarting, Level: 0.5}, micIsOn)
		do(restarting, "free", micStops)
		do(reopening, micIsOff)
		do(listening, "open", micStarts, micIsOn)
		for _, look := range [][]any{{"mute", "unmute", "open", "free"}, {"mute", "open", "unmute", "free"}, {"mute", "open", "free", "unmute"}} {
			do(listening, micStops, micIsOff, "open", micStarts, micIsOn)
			do(reopening, micStops, micIsOff, "mute", "unmute", "stop")
			do(opening, append(look, micStarts)...) // it had looked before the Mute was passed on
			do(reopening, micIsOff)
			do(listening, "open", micStarts, micIsOn)
		}
		do(companion.View{State: "Starting", Detail: micRestarting, Level: 0.5}, micStops, micIsOff, "stop", "mute", "unmute", micIsOn)
		if do(restarting, "free", micStops); strings.Join(s.calls, " ") != strings.TrimSpace(strings.Repeat("true false ", 10)) {
			t.Fatalf("called %q", s.calls)
		}
		r.sane()
	})
}
