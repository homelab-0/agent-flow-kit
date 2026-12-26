package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const sessionDeaf = "Pilot could not go on listening. Check your microphone, PipeWire and the speech model, then press Start."

// slowly holds back a step until the function that it returns is called.
func (s *sessionRig) slowly(step string) func() {
	wait := make(chan struct{})
	s.slow[step] = wait
	return sync.OnceFunc(func() { close(wait) })
}

// Once listening has failed, the panel offers nothing but the wait for the cleanup, however
// long that takes and whatever is pressed. Then it says what failed.
func TestPilotNativeSessionClosesAfterFailure(t *testing.T) {
	secret := errors.New("secret words")
	fails := map[string]struct {
		err, want error
		why       string
	}{
		"exits":      {nil, errNativeMicEnded, "The microphone stopped. Check that it is connected, then start again."},
		"breaks":     {secret, secret, sessionDeaf},
		"cut off":    {fmt.Errorf("secret: %w", context.Canceled), context.Canceled, sessionDeaf},
		"timed out":  {fmt.Errorf("secret: %w", context.DeadlineExceeded), context.DeadlineExceeded, sessionDeaf},
		"both ended": {errors.Join(context.Canceled, secret), secret, sessionDeaf},
	}
	for phase, does := range map[string]string{"asking": "", "reading aloud": "speak over, "} {
		for name, tc := range fails {
			t.Run(name+"/"+phase, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					clean := s.slowly("cleanup")
					defer clean()
					sessionPhases[phase].begin(s)
					asked := s.now().ApprovalID
					s.done()
					s.broken <- tc.err
					// Two things that are cut off at the same time can end in either order.
					log := s.done()
					if slices.Sort(log[:len(log)-1]); strings.Join(log, ", ") != "closed, "+does+"cleanup" {
						t.Fatalf("did %q", log)
					}
					if s.ctx.Err() == nil {
						t.Error("the grant goes on")
					}
					// The Stop key still never waits, but it isn't the reason any more.
					for _, do := range []func(){func() {}, func() { s.press("mute") }, func() { s.press("unmute") }, func() { s.press("stop") },
						func() { s.press("allow " + strconv.Itoa(asked)) }, func() { s.stopKey(nil) }, func() { s.stopKey(errKeyLost) },
						func() { s.press("unmute") }, func() { s.press("end") }, func() { time.Sleep(time.Minute) }} {
						do()
						v := s.shows("Interrupted", "\nMic off. Closing the rest.")
						if strings.Contains(v.Detail, "opening") || strings.Contains(v.Detail, "slept") || v.Working || v.Level != 0 || v.ApprovalID != 0 || v.ConsentID != 0 || len(s.errs) != 0 {
							t.Fatalf("while closing: %+v", v)
						}
					}
					s.did("")
					clean()
					err := s.returned()
					if !errors.Is(err, tc.want) || err.Error() != tc.why || errors.Is(err, errKeyLost) {
						t.Errorf("returned %v", err)
					}
					s.did("speech closed")
					if v := s.shows("Ready", "\n"+tc.why+"\nMic off."); strings.Contains(v.Detail, "secret") {
						t.Errorf("shows %q", v.Detail)
					}
					s.hold = ""
					s.listening() // a new Start works
				})
			})
		}
	}
}

// The Stop key counts beside a failure if it was pressed or lost before that was dealt with.
func TestPilotNativeSessionFailsWithStopKey(t *testing.T) {
	secret := errors.New("secret words")
	for name, tc := range map[string]struct{ key, want error }{
		"pressed": {nil, context.Canceled}, "lost": {errKeyLost, errKeyLost},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				s.parts.listen = func(voice.Input, context.Context, voice.Transcriber, func(voice.Event)) error {
					s.stopKey(tc.key)
					return secret
				}
				s.start()
				err := s.returned()
				if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "secret") {
					t.Errorf("returned %v", err)
				}
				if v := s.shows("Ready", "Mic off."); strings.Contains(v.Detail, "The Stop key stopped working") != (tc.key != nil) {
					t.Errorf("shows %q", v.Detail)
				}
			})
		})
	}
}

// A failed lookup ends the grant before the session does. Its reason stays, even if it wraps
// the end of some other context.
func TestPilotNativeSessionKeepsLookupFailure(t *testing.T) {
	const why = "Pilot can't tell which microphone is the default. Check your sound settings and that PipeWire is running, then press Start."
	for name, cause := range map[string]error{"cut off": context.Canceled, "timed out": context.DeadlineExceeded} {
		for _, when := range []string{"first", "unmuted"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					clean := s.slowly("cleanup")
					defer clean()
					unfound := fmt.Errorf("secret: %w", cause)
					if when == "first" {
						s.unfound = unfound
						s.start()
					} else {
						s.listening()
						s.press("mute")
						s.now()
						s.unfound = unfound
						s.press("unmute")
					}
					if v := s.shows("Interrupted", "Mic off. Closing the rest."); s.ctx.Err() == nil || strings.Contains(v.Detail, "opening") {
						t.Errorf("while closing: %+v", v)
					}
					clean()
					var shown nativeShown
					if err := s.returned(); !errors.As(err, &shown) || shown.text != why || !errors.Is(err, unfound) || strings.Contains(err.Error(), "secret") {
						t.Errorf("returned %v", err)
					}
					if v := s.shows("Ready", "\n"+why+"\nMic off."); strings.Contains(v.Detail, "secret") {
						t.Errorf("shows %q", v.Detail)
					}
				})
			})
		}
	}
}

// If the computer slept just as listening failed, the grant says so, and the failure stays.
func TestPilotNativeSessionFailsAsleep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newSessionRig(t)
		g, clock := newTestGrant(t, t.Context())
		broken := false
		c := nativeControls{Prompt: func(context.Context, string) bool { return true }, Detail: func(string) {},
			Bind: func(func(), func(bool)) {}, Mic: func(nativeMic) {}, Open: func(in voice.Input) bool { return in == headset },
			Publish: func(live.Status) {
				if broken { // the last thing the listener does
					clock.sleep(time.Second)
				}
			}}
		s.tested <- struct{}{}
		go func() { s.errs <- s.parts.run(g, headset, c) }()
		s.did(sessionSetup)
		broken = true
		s.broken <- nil
		if err := s.returned(); !errors.Is(err, errNativeMicEnded) || context.Cause(g) != errGrantSlept {
			t.Errorf("returned %v, and the grant ended with %v", err, context.Cause(g))
		}
		s.did(sessionDown)
	})
}

// desktop.KeyGuard looks for a press that came too early before it looks at its parent. That
// is no failure if the person has just ended or refused the test, but it is after Allow.
func TestPilotNativeSessionEarlyKey(t *testing.T) {
	early := errors.New("Stop was pressed before its test was ready. Retry and wait for the prompt.")
	for name, tc := range map[string]struct {
		do  func(*sessionRig)
		why string
	}{
		"end":     {func(s *sessionRig) { s.press("end") }, "Ended."},
		"stop":    {func(s *sessionRig) { s.press("stop") }, "Stopped."},
		"decline": {func(s *sessionRig) { s.answer("decline") }, "The Stop key was not set up."},
		"quit":    {func(s *sessionRig) { s.press("quit") }, ""},
		"slept":   {func(s *sessionRig) { s.clock.sleep(time.Second); s.answer("allow") }, "The computer slept, so the session ended."},
		"expired": {func(*sessionRig) { time.Sleep(grantTime) }, "The time for this session is up."},
		"allow":   {func(s *sessionRig) { s.answer("allow") }, "The session ended.\n" + early.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				s.parts.guard = func(_ context.Context, prompt func(string), _ func(context.Context) error) error {
					s.note("guard")
					prompt(keyPrompt)
					return early
				}
				s.press("start " + strconv.Itoa(s.shows("Ready").ConsentID))
				s.now()
				tc.do(s)
				err := s.returned()
				if name == "allow" {
					if !errors.Is(err, early) || errors.Is(err, context.Canceled) {
						t.Errorf("returned %v", err)
					}
				} else if err != s.ctx.Err() {
					t.Errorf("returned %v, not %v", err, s.ctx.Err())
				}
				s.did("guard")
				if name == "quit" {
					s.ended()       // without an error
					s.result <- nil // for sessionTest
				} else if v := s.shows("Ready"); v.Detail != tc.why+"\nMic off." {
					t.Errorf("shows %q", v.Detail)
				}
			})
		})
	}
}

// Once the person has allowed the key test, that stays allowed, even if they end the session
// before run has the answer. So what the guard says about an early press still counts.
func TestPilotNativeSessionEndsOnceAllowed(t *testing.T) {
	early := errors.New("Stop was pressed before its test was ready. Retry and wait for the prompt.")
	for _, word := range []string{"end", "quit"} {
		for name, want := range map[string][]error{"early key": {early}, "no early key": nil} {
			t.Run(word+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := newSessionRig(t)
					s.tested <- struct{}{} // the key works, but by then the session is over
					if want != nil {
						s.parts.guard = func(_ context.Context, prompt func(string), _ func(context.Context) error) error {
							s.note("guard")
							prompt(keyPrompt)
							return early
						}
					}
					opts, allowed := s.options(), false
					run := opts.run
					opts.run = func(ctx context.Context, in voice.Input, c nativeControls) error {
						ask := c.Prompt
						c.Prompt = func(ctx context.Context, text string) bool {
							allowed = ask(ctx, text)
							<-ctx.Done() // the answer is on its way back when word is pressed
							return allowed
						}
						return run(ctx, in, c)
					}
					go func() { s.result <- runNativePanel(t.Context(), opts) }()
					s.press("start " + strconv.Itoa(s.shows("Ready").ConsentID))
					s.answer("allow")
					if s.now(); !allowed || s.ctx.Err() != nil || len(s.errs) != 0 {
						t.Fatalf("allowed %v, and the grant ended with %v", allowed, s.ctx.Err())
					}
					s.press(word)
					err := s.returned()
					if want == nil && err != context.Canceled || want != nil && (!errors.Is(err, early) || !errors.Is(err, context.Canceled)) {
						t.Errorf("returned %v", err)
					}
					s.did("guard") // and nothing else has started
					s.press("quit")
					s.ended(want...)
					s.sane()
				})
			})
		}
	}
}

// A guard that fails for another reason is heard, even if the person ends the session before
// it has returned.
func TestPilotNativeSessionGuardFailsLate(t *testing.T) {
	busy := errors.New("Pilot Stop is busy. Close the other session first.")
	for _, asks := range []bool{false, true} {
		t.Run(fmt.Sprint("asked ", asks), func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				failed := make(chan struct{})
				s.parts.guard = func(_ context.Context, prompt func(string), _ func(context.Context) error) error {
					if asks {
						prompt(keyPrompt)
					}
					<-failed
					return busy
				}
				s.press("start " + strconv.Itoa(s.shows("Ready").ConsentID))
				if s.now(); asks {
					s.answer("allow")
					s.now()
				}
				s.press("end")
				synctest.Wait()
				close(failed)
				if err := s.returned(); !errors.Is(err, busy) || !errors.Is(err, context.Canceled) {
					t.Errorf("returned %v", err)
				}
				s.shows("Ready", "Ended.\n"+busy.Error()+"\nMic off.")
			})
		})
	}
}
