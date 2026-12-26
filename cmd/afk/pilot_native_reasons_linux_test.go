package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

const sessionShut = "The Pilot browser did not open. It needs Chromium, and Hyprland or Sway. Check them, then press Start."

// sessionReasons are the failures that the panel explains, in the packages' words and its own.
var sessionReasons = map[string]struct {
	reason, err error // err is how the package returns it
	text        string
}{
	"visibility": {browser.ErrNoVisibility, fmt.Errorf("could not open the Pilot browser: %w", browser.ErrNoVisibility),
		"This Hyprland doesn't report whether a window is visible, and Pilot needs that. Try another version of Hyprland, or Sway."},
	"focus": {browser.ErrFocus, fmt.Errorf("could not open the Pilot browser: %w", browser.ErrFocus),
		"The Pilot browser took the keyboard focus, so Pilot did not use it. Check your desktop's window rules, then press Start."},
	"focus rule": {browser.ErrFocusRule, fmt.Errorf("could not open the Pilot browser: the compositor %w", browser.ErrFocusRule),
		"The desktop did not accept the rule that keeps the Pilot browser from taking the keyboard focus, so Pilot did not open it. Try another version of Hyprland or Sway."},
	"sandbox": {browser.ErrNoSandbox, fmt.Errorf("could not open the Pilot browser: %w", fmt.Errorf("%w: %w", browser.ErrClosed, browser.ErrNoSandbox)),
		"Chromium's sandbox is unavailable on this computer, and Pilot needs it. Check your Chromium installation, then press Start."},
	"slow": {browser.ErrSlow, browser.ErrSlow,
		"The Pilot browser did not open in time. Press Start to try again."},
	"recorder": {voice.ErrNoRecorder, voice.ErrNoRecorder,
		"Pilot can't find pw-record, which it needs to hear you. Install PipeWire's tools so that pw-record is on your PATH, then press Start."},
}

// failsWith makes the step that has this reason fail. It returns what the panel says about
// other failures there, how it says that the session is over, and what the session does.
func (s *sessionRig) failsWith(name string, err func(context.Context) error) (vague, over, does string) {
	if name == "recorder" {
		s.parts.listen = func(_ voice.Input, ctx context.Context, _ voice.Transcriber, _ func(voice.Event)) error {
			s.note("listen")
			return err(ctx)
		}
		return sessionDeaf, "The session ended.\n", "guard, speech, browser, lookup, listen, cleanup, speech closed"
	}
	s.parts.browser = func(ctx context.Context) (nativeBrowser, func() error, error) {
		s.note("browser")
		return nil, nil, err(ctx)
	}
	return sessionShut, "The session ended.\n", "guard, speech, browser, speech closed"
}

// The panel explains a known failure in fixed words, whatever it is wrapped in or comes with.
// Something that only sounds like one, or belongs to another step, stays unknown.
func TestPilotNativeReasons(t *testing.T) {
	secret := errors.New("secret /home/me")
	for name, tc := range sessionReasons {
		other := voice.ErrNoRecorder
		if name == "recorder" {
			other = browser.ErrFocus
		}
		for shape, as := range map[string]struct {
			err   error
			known bool
		}{
			"as it is":     {tc.err, true},
			"wrapped":      {fmt.Errorf("secret: %w", tc.err), true},
			"joined first": {errors.Join(tc.err, secret), true},
			"joined last":  {fmt.Errorf("secret: %w", errors.Join(secret, tc.err)), true},
			"same words":   {errors.New(tc.err.Error()), false},
			"quoted":       {fmt.Errorf("secret: %v", tc.err), false},
			"quoted twice": {errors.Join(secret, errors.New(tc.reason.Error()), errors.New(tc.text)), false},
			"other step":   {other, false},
		} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					want, over, does := s.failsWith(name, func(context.Context) error { return as.err })
					if as.known {
						want = tc.text
					}
					s.start()
					err := s.returned()
					if !errors.Is(err, as.err) || errors.Is(err, tc.reason) != as.known || err.Error() != want {
						t.Errorf("returned %v", err)
					}
					s.did(does)
					if v := s.shows("Ready"); v.Detail != over+want+"\nMic off." {
						t.Errorf("shows %q", v.Detail)
					}
				})
			})
		}
	}
}

// What the cleanup leaves behind is said beside the reason.
func TestPilotNativeReasonsWithLeftover(t *testing.T) {
	for name, tc := range sessionReasons {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				failed := tc.err
				if name == "recorder" {
					s.left = browser.ErrLeftover
				} else {
					failed = fmt.Errorf("%w: %w", tc.err, browser.ErrLeftover) // as Launch does
				}
				_, over, does := s.failsWith(name, func(context.Context) error { return failed })
				s.start()
				if err := s.returned(); !errors.Is(err, tc.reason) || !errors.Is(err, browser.ErrLeftover) || !errors.Is(err, failed) {
					t.Errorf("returned %v", err)
				}
				s.did(does)
				left := "\n" + nativeSentence(browser.ErrLeftover)
				if v := s.shows("Ready"); v.Detail != over+tc.text+left+"\nMic off." {
					t.Errorf("shows %q", v.Detail)
				}
			})
		})
	}
}

// A step can fail just as the session ends. The browser's reason is then said beside the end.
// The listener puts the end first, as it does with any failure.
func TestPilotNativeReasonsAtTheEnd(t *testing.T) {
	for end, over := range map[string]struct {
		do   func(*sessionRig)
		want error
		why  string
	}{
		"ended":    {func(s *sessionRig) { s.press("end") }, context.Canceled, "Ended."},
		"key":      {func(s *sessionRig) { s.stopKey(nil) }, context.Canceled, "Stopped."},
		"key lost": {func(s *sessionRig) { s.stopKey(errKeyLost) }, errKeyLost, "The Stop key stopped working"},
		"slept":    {func(s *sessionRig) { s.clock.sleep(time.Second); time.Sleep(time.Second) }, context.Canceled, "The computer slept"},
	} {
		for name, tc := range sessionReasons {
			t.Run(end+"/"+name, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					_, _, does := s.failsWith(name, func(ctx context.Context) error { <-ctx.Done(); return tc.err })
					s.start()
					over.do(s)
					synctest.Wait()
					err, said := s.returned(), name != "recorder"
					if !errors.Is(err, over.want) || errors.Is(err, tc.reason) != said || strings.Contains(err.Error(), "secret") {
						t.Errorf("returned %v", err)
					}
					s.did(does)
					if v := s.shows("Ready", over.why, "Mic off."); strings.Contains(v.Detail, tc.text) != said {
						t.Errorf("shows %q", v.Detail)
					}
				})
			})
		}
	}
}

// The real recorder lookup, with nothing on PATH. So it starts no program.
func TestPilotNativeReasonsRealLookup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	sessionTest(t, func(t *testing.T, s *sessionRig) {
		s.parts.listen = voice.Input.Listen
		s.start()
		if err := s.returned(); !errors.Is(err, voice.ErrNoRecorder) {
			t.Errorf("returned %v", err)
		}
		s.did("guard, speech, browser, lookup, cleanup, speech closed")
		s.shows("Ready", "\n"+sessionReasons["recorder"].text+"\nMic off.")
	})
}
