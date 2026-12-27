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

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const cleanupWarning = "The microphone is closed, but this Pilot browser may have left a process or browsing data behind. " +
	"Start and Retry are off in this panel. Quit Pilot and check that its browser is gone. Then open Pilot again and press Start there."

// retired expects the panel to show the warning before exactly this text, and to stay like
// that without an offer, whatever is pressed and however long it takes.
func (r *panelRig) retired(want string) {
	r.t.Helper()
	v := r.now()
	if v != (companion.View{State: "Unavailable", Microphone: headset.Name, Detail: cleanupWarning + "\n" + want}) {
		r.t.Fatalf("shows %+v, not the warning with %q", v, want)
	}
	last := 0
	for _, old := range r.seen {
		last = max(last, old.ConsentID, old.ApprovalID)
	}
	words := []string{"stop", "end", "mute", "unmute", "shown", "start", "start 0"}
	for id := range last + 3 { // also those that would come next
		words = append(words, "start "+strconv.Itoa(id), "allow "+strconv.Itoa(id), "decline "+strconv.Itoa(id))
	}
	session := r.last
	for _, word := range words {
		if r.press(word); r.now() != v || r.last != session {
			r.t.Fatalf("after %q: shows %+v", word, r.now())
		}
	}
	if time.Sleep(2 * grantTime); r.now() != v || r.last != session {
		r.t.Fatalf("later: shows %+v", r.now())
	}
	r.sane()
}

// noLook fails the test if the panel looks for a microphone from now on.
func (r *panelRig) noLook() {
	r.now()
	r.input = func(context.Context) (voice.Input, error) {
		r.t.Error("looked for a microphone")
		return headset, nil
	}
}

// After a cleanup that may have left something, this panel starts nothing any more, in
// whatever the error is wrapped. It still closes, however it does, and returns the error.
func TestPilotNativePanelCleanup(t *testing.T) {
	secret, gone := errors.New("secret /home/me"), errors.New("window gone")
	const vague = "\nSomething failed that Pilot can't describe here."
	shapes := map[string]struct {
		err  error
		says string
	}{
		"alone":        {browser.ErrLeftover, ""},
		"joined":       {errors.Join(context.Canceled, browser.ErrLeftover), ""},
		"wrapped":      {fmt.Errorf("secret: %w", browser.ErrLeftover), ""},
		"with another": {fmt.Errorf("%w: %w", secret, browser.ErrLeftover), vague},
		"shown":        {nativeShown{"The browser did not open.", errors.Join(secret, browser.ErrLeftover)}, "\nThe browser did not open."},
		"deep":         {errors.Join(errNativeMicEnded, fmt.Errorf("secret: %w", errors.Join(context.Canceled, fmt.Errorf("secret: %w", browser.ErrLeftover)))), "\n" + nativeSentence(errNativeMicEnded)},
	}
	for name, leave := range map[string]struct {
		do   func(*panelRig)
		want error
	}{
		"quit":      {func(r *panelRig) { r.press("quit") }, nil},
		"cancelled": {func(r *panelRig) { r.cancel() }, nil},
		"lost":      {func(r *panelRig) { r.lose <- gone }, gone},
	} {
		for shape, as := range shapes {
			for phase, begin := range map[string]func(*panelRig) *panelRun{"setup": (*panelRig).start, "active": (*panelRig).listen} {
				t.Run(name+"/"+shape+"/"+phase, func(t *testing.T) {
					panelTest(t, func(t *testing.T, r *panelRig) {
						s := begin(r)
						r.noLook()
						s.linger.Store(true)
						r.press("end")
						if v := r.shows("Interrupted", "Ended."); strings.Contains(v.Detail, "left") {
							t.Fatalf("warns before the cleanup is over: %+v", v)
						}
						s.end <- as.err
						r.retired("Ended." + as.says + "\nMic off.")
						leave.do(r)
						synctest.Wait()
						err := <-r.result
						r.result <- err
						want := []error{browser.ErrLeftover, as.err}
						if leave.want != nil {
							want = append(want, leave.want)
						}
						if r.ended(want...); strings.Contains(err.Error(), "secret") {
							t.Errorf("returned %v", err)
						}
					})
				})
			}
		}
	}
}

// Other failures don't stop the next Start, and only a real leftover does, not its words.
func TestPilotNativePanelCleanupOnlyLeftover(t *testing.T) {
	panelTest(t, func(t *testing.T, r *panelRig) {
		for _, err := range []error{nil, context.Canceled, browser.ErrClosed, errors.New(browser.ErrLeftover.Error()),
			nativeShown{nativeSentence(browser.ErrLeftover), errors.New("secret")}} {
			r.listen().end <- err
			if v := r.shows("Ready", "Mic off."); v.ConsentID == 0 || v.Scope != consentTerms || strings.Contains(v.Detail, cleanupWarning) {
				t.Fatalf("after %v: shows %+v", err, v)
			}
		}
		s := r.listen()
		r.noLook()
		s.end <- browser.ErrLeftover
		r.retired("The session ended.\nMic off.")
		r.press("quit")
		r.ended(browser.ErrLeftover)
	})
}

// Presses and callbacks that arrive while the session returns, or after it, change nothing.
func TestPilotNativePanelCleanupRace(t *testing.T) {
	for i := range 60 {
		panelTest(t, func(t *testing.T, r *panelRig) {
			offered := r.shows("Ready").ConsentID
			s := r.listen()
			r.noLook()
			s.linger.Store(true)
			late := []func(){
				func() { s.end <- errors.Join(context.Canceled, browser.ErrLeftover) },
				func() { endGrant(s) },
				func() {
					for id := range offered + 4 {
						r.press("start " + strconv.Itoa(id))
					}
				},
				func() { s.Open(headset); s.Mic(nativeMic{State: nativeMicOn, Level: 1}) },
				func() { s.Publish(live.Status{State: "Listening", Detail: "late"}); s.Detail("late") },
				func() {
					if s.ConfirmSearch(s.ctx, "late") || s.Prompt(s.ctx, "late") {
						t.Error("a late question was allowed")
					}
				},
			}
			late = append(late[i%len(late):], late[:i%len(late)]...)
			var calls sync.WaitGroup
			for _, call := range late {
				calls.Go(call)
			}
			calls.Wait()
			r.retired("Stopped.\nMic off.")
			before := r.now()
			for _, call := range slices.Concat(late, late) {
				select {
				case <-s.end:
				default:
				}
				if call(); r.now() != before {
					t.Fatalf("a late call shows %+v", r.now())
				}
			}
			r.press("quit")
			r.ended(browser.ErrLeftover)
		})
	}
}

// Nor does a look that is still on its way bring the offer back.
func TestPilotNativeConsentRetired(t *testing.T) {
	c := newNativeConsent(t.Context(), 0)
	c.offer(consentTerms, headset, "")
	grants := 0
	grant := func() (context.Context, context.CancelFunc, error) {
		grants++
		ctx, end := context.WithCancel(t.Context())
		return ctx, end, nil
	}
	_, s := c.press("start 1", grant)
	if c.retire(nil, "") || c.retire(&nativeSession{}, "") || c.view().State != "Starting" {
		t.Fatal("retired by another session")
	}
	if !c.retire(s, "left") || s.ctx.Err() == nil {
		t.Fatal("not retired")
	}
	want := companion.View{State: "Unavailable", Microphone: headset.Name, Detail: "left"}
	for _, in := range []voice.Input{headset, {}, {ID: "twin", Name: "Twin"}} {
		if c.offer(consentTerms, in, "found") || c.view() != want {
			t.Fatalf("offers %+v", c.view())
		}
		for id := range 5 {
			if do, _ := c.press("start "+strconv.Itoa(id), grant); do != nativeNothing || grants != 1 {
				t.Fatalf("start %d did %v", id, do)
			}
		}
	}
	if do, _ := c.press("quit", grant); do != nativeQuit {
		t.Fatal("can't quit")
	}
}

// The same with the real session driver: the browser that failed to open, or could not be
// cleaned up after it was used, whatever ended that.
func TestPilotNativeSessionCleanup(t *testing.T) {
	launch := func(s *sessionRig) {
		s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) {
			s.note("browser")
			return nil, nil, fmt.Errorf("secret /home/me: %w: %w", browser.ErrSlow, browser.ErrLeftover)
		}
		s.start()
	}
	browse := func(end func(*sessionRig)) func(*sessionRig) {
		return func(s *sessionRig) {
			s.left = browser.ErrLeftover
			s.listening()
			s.say("Open Google")
			s.did("home, speak")
			end(s)
		}
	}
	for name, tc := range map[string]struct {
		do   func(*sessionRig)
		did  string
		want string // empty if the panel is over too
	}{
		"failed launch":   {launch, "guard, speech, browser, speech closed", "The session ended.\n" + nativeWords[browser.ErrSlow]},
		"browser closed":  {browse(func(s *sessionRig) { s.crash() }), sessionDown, "The session ended.\nThe Pilot browser is closed."},
		"key":             {browse(func(s *sessionRig) { s.stopKey(nil) }), sessionDown, "Stopped."},
		"end":             {browse(func(s *sessionRig) { s.press("end") }), sessionDown, "Ended."},
		"quit":            {browse(func(s *sessionRig) { s.press("quit") }), sessionDown, ""},
		"panel lost":      {browse(func(s *sessionRig) { s.lose <- errors.New("no window") }), sessionDown, ""},
		"key, then quit":  {browse(func(s *sessionRig) { s.stopKey(nil); s.press("quit") }), sessionDown, ""},
		"quit, then lost": {browse(func(s *sessionRig) { s.press("quit"); s.lose <- errors.New("no window") }), sessionDown, ""},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				tc.do(s)
				if err := s.returned(); !errors.Is(err, browser.ErrLeftover) {
					t.Fatalf("the session returned %v", err)
				}
				s.did(tc.did)
				if tc.want != "" {
					s.retired(tc.want + "\nMic off.")
					s.did("") // no session came of all that
				}
				s.press("quit")
				synctest.Wait()
				err := <-s.result
				if s.result <- err; !errors.Is(err, browser.ErrLeftover) || strings.Contains(err.Error(), "secret") {
					t.Errorf("the panel returned %v", err)
				}
			})
		})
	}
}
