package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// A mute doesn't hide that the lookup it came too late for found something else.
func TestPilotNativeSessionMuteHidesNoChange(t *testing.T) {
	for name, tc := range map[string]struct {
		found voice.Input
		err   error
		over  bool
	}{
		"same":    {headset, nil, false},
		"failed":  {voice.Input{}, errors.New("secret"), false},
		"changed": {voice.Input{ID: "webcam", Name: headset.Name}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				answer := make(chan error)
				s.parts.lookup = func(context.Context) (voice.Input, error) { err := <-answer; return s.found, err }
				s.start()
				answer <- nil
				s.did("guard, speech, browser, listen")
				for _, word := range []string{"mute", "unmute", "mute"} {
					s.press(word)
					synctest.Wait()
				}
				s.found = tc.found
				answer <- tc.err
				if v := s.now(); tc.over != (s.ctx.Err() != nil) || tc.over != strings.Contains(v.Detail, "The microphone changed.") {
					t.Fatalf("over: %v, shows %+v", s.ctx.Err(), v)
				}
			})
		})
	}
}

const (
	sessionKeyGone   = "The Stop key stopped working, so the session ended. Press Start to test it again."
	sessionNoBrowser = "The Pilot browser did not open. It needs Chromium, and Hyprland or Sway. Check them, then press Start."
	sessionBadEnd    = "The microphone stopped. Check that it is connected, then start again.\nThe Pilot browser may not have closed completely."
)

// failed expects err to be or join exactly want, of all that a session can end with, and the
// panel to offer the next Start with exactly why. Then that Start works. After a leftover the
// panel says exactly why too, but there is no next Start.
func (s *sessionRig) failed(parts nativeParts, err error, why string, want ...error) {
	s.t.Helper()
	for _, e := range append([]error{context.Canceled, context.DeadlineExceeded, errKeyLost, errGrantSlept, errOtherGrant,
		errNativeMicEnded, errNativeMicChanged, browser.ErrClosed, browser.ErrLeftover, browser.ErrNoChromium,
		errNoSpeechModel, errBadSpeechModel, errLostSpeechModel, errNoSpeechFolder, errOtherSpeech}, want...) {
		if errors.Is(err, e) != slices.Contains(want, e) {
			s.t.Errorf("returned %v, and whether that is %q is wrong", err, e)
		}
	}
	left := slices.Contains(want, browser.ErrLeftover)
	if left {
		s.retired(why + "\nMic off.")
	} else {
		s.settled(why)
	}
	for _, v := range s.seen {
		if strings.Contains(fmt.Sprint(err, v), "secret") {
			s.t.Errorf("returned %v and showed %+v", err, v)
		}
	}
	if left {
		return
	}
	s.parts, s.left = parts, nil
	s.listening()
	s.press("end")
	if err := s.returned(); err != context.Canceled {
		s.t.Error("the next one returned", err)
	}
	s.did(sessionDown)
	s.settled("Ended.")
}

// What fails is shown in safe words and stays available, also if the Stop key is pressed or
// lost at the same moment. During the setup, only that ends the grant early. The cleanup
// comes after listening has failed, which has ended the grant. So the key is too late there.
func TestPilotNativeSessionFailures(t *testing.T) {
	secret := errors.New("secret /home/me query")
	const setUp, down = "guard, speech, browser, ", ", cleanup, speech closed"
	for name, tc := range map[string]struct {
		set  func(s *sessionRig, now func()) // now is when it fails
		want []error
		did  string
		why  string
	}{
		"no model": {func(s *sessionRig, now func()) {
			s.parts.speech = func(context.Context) (nativeSpeech, error) { now(); return nativeSpeech{}, errNoSpeechModel }
		}, []error{errNoSpeechModel}, "guard", "Pilot has no speech model to use. It needs whisper-cli from whisper.cpp on your PATH, and either a ggml-tiny.en-q5_1.bin that you trust in afk/voice in your data folder, which is normally ~/.local/share, or an English model that passed afk pilot voice bench in the last 30 days. Then press Start."},
		"lost model": {func(s *sessionRig, now func()) {
			s.parts.speech = func(context.Context) (nativeSpeech, error) {
				now()
				return nativeSpeech{}, fmt.Errorf("%w: %w", secret, errLostSpeechModel)
			}
		}, []error{secret, errLostSpeechModel}, "guard", "Pilot can't use the speech model that passed your last afk pilot voice bench. That model or the whisper-cli on your PATH is missing or no longer the same. Check both and run the benchmark again, then press Start."},
		"failed benchmark": {func(s *sessionRig, now func()) {
			s.parts.speech = func(context.Context) (nativeSpeech, error) {
				now()
				return nativeSpeech{}, errors.Join(errBadSpeechModel, secret)
			}
		}, []error{secret, errBadSpeechModel}, "guard", "None of the speech models in your last afk pilot voice bench passed. Check that whisper-cli is on your PATH and run the benchmark again with another English model, then press Start."},
		"speech": {func(s *sessionRig, now func()) {
			s.parts.speech = func(context.Context) (nativeSpeech, error) { now(); return nativeSpeech{}, secret }
		}, []error{secret}, "guard", "Pilot could not open speech recognition on this computer."},
		"no Chromium": {func(s *sessionRig, now func()) {
			s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) {
				now()
				return nil, nil, fmt.Errorf("secret: %w", browser.ErrNoChromium)
			}
		}, []error{browser.ErrNoChromium}, "guard, speech, speech closed", "Install Chromium to use the Pilot browser."},
		"browser": {func(s *sessionRig, now func()) {
			s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) { now(); return nil, nil, secret }
		}, []error{secret}, "guard, speech, speech closed", sessionNoBrowser},
		"browser, leftover": {func(s *sessionRig, now func()) {
			s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) {
				now()
				return nil, nil, fmt.Errorf("%w: %w", secret, browser.ErrLeftover)
			}
		}, []error{secret, browser.ErrLeftover}, "guard, speech, speech closed", sessionNoBrowser},
		"cleanup": {func(s *sessionRig, now func()) {
			s.parts.browser = func(ctx context.Context) (nativeBrowser, func() error, error) {
				b, _, err := s.browser(ctx)
				return b, func() error { s.note("cleanup"); now(); return secret }, err
			}
			s.broken <- nil
		}, []error{errNativeMicEnded, secret}, setUp + "lookup, listen, closed" + down, sessionBadEnd},
	} {
		for ends, cause := range map[string]error{"alone": nil, "key": context.Canceled, "key lost": errKeyLost} {
			t.Run(name+"/"+ends, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					parts, late := s.parts, name == "cleanup"
					var after error
					s.parts.guard = func(ctx context.Context, prompt func(string), run func(context.Context) error) error {
						err := s.guard(ctx, prompt, run)
						after = ctx.Err()
						return err
					}
					tc.set(s, func() {
						if (s.ctx.Err() != nil) != late {
							t.Errorf("as it fails, the grant has ended with %v", s.ctx.Err())
						}
						if cause != nil {
							s.stopKey(cause)
						}
					})
					s.start()
					err := s.returned()
					if (after != nil) != (late || cause != nil) {
						t.Errorf("after it failed, the grant has ended with %v", after)
					}
					s.did(tc.did)
					want, why := tc.want, "The session ended.\n"+tc.why
					switch {
					case late || cause == nil:
					case cause == errKeyLost:
						want, why = append(want, cause), "The session ended.\n"+sessionKeyGone+"\n"+tc.why
					default:
						want, why = append(want, cause), "Stopped.\n"+tc.why
					}
					s.failed(parts, err, why, want...)
				})
			})
		}
	}
}

// The Stop key just after a failure. Until the driver has taken the reason, the key counts
// beside a microphone that failed. While a failed setup is undone, the grant still goes on
// and the key ends it at once. A press is no reason any more then, but a lost key is told.
func TestPilotNativeSessionKeyAfterFailure(t *testing.T) {
	secret := errors.New("secret")
	for name, tc := range map[string]struct {
		listens bool // or else the browser doesn't open
		key     error
		why     string
		want    []error
	}{
		"listening, pressed": {true, nil, "Stopped.\n" + sessionBadEnd, []error{context.Canceled, errNativeMicEnded, secret}},
		"listening, lost":    {true, errKeyLost, "The session ended.\n" + sessionKeyGone + "\n" + sessionBadEnd, []error{errKeyLost, errNativeMicEnded, secret}},
		"setup, pressed":     {false, nil, "The session ended.\n" + sessionNoBrowser, []error{secret}},
		"setup, lost":        {false, errKeyLost, "The session ended.\n" + sessionKeyGone + "\n" + sessionNoBrowser, []error{errKeyLost, secret}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, failing := newSessionRig(t), false
				parts, opts := s.parts, s.options()
				key := func() {
					if s.ctx.Err() != nil {
						t.Error("the grant ended before the key", s.ctx.Err())
					}
					s.stopKey(tc.key)
				}
				run := opts.run
				opts.run = func(ctx context.Context, in voice.Input, c nativeControls) error {
					publish := c.Publish
					c.Publish = func(now live.Status) {
						if publish(now); failing { // the last thing the listener does
							failing = false
							key()
						}
					}
					return run(ctx, in, c)
				}
				go func() { s.result <- runNativePanel(t.Context(), opts) }()
				did, held, last := sessionSetup+", closed, cleanup", "cleanup", "speech closed"
				if s.left = secret; !tc.listens {
					did, held, last = "guard, speech, speech closed", last, ""
					s.parts.speech = func(ctx context.Context) (nativeSpeech, error) {
						speech, err := s.speech(ctx)
						speech.close = func() { s.step(ctx, held) }
						return speech, err
					}
					s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) { return nil, nil, secret }
				}
				free := s.slowly(held)
				defer free()
				s.start()
				if tc.listens {
					failing = true
					s.broken <- nil
				} else if v := s.shows("Starting"); v.ConsentID != 0 || v.Active {
					t.Errorf("while the setup is undone: %+v", v)
				} else {
					key()
				}
				if v := s.now(); s.ctx.Err() == nil || len(s.errs) != 0 || v != (companion.View{State: "Interrupted", Scope: consentTerms,
					Microphone: headset.Name, Active: tc.listens, Muted: tc.listens, Detail: "Closing.\nMic off. Closing the rest."}) {
					t.Errorf("while closing: %+v, and the grant has ended with %v", v, s.ctx.Err())
				}
				s.did(did)
				free()
				err := s.returned()
				s.did(last)
				s.failed(parts, err, tc.why, tc.want...)
				s.press("quit")
				s.ended()
			})
		})
	}
}

// The real setup finds no model among inert files, and the panel says why and shows no
// folder. Once the person has dealt with it, the next Start listens.
func TestPilotNativeSessionFindsNoModel(t *testing.T) {
	const old = 31 * 24 * time.Hour
	for name, tc := range map[string]struct {
		set  func(t *testing.T, f speechFiles)
		want error
	}{
		"no benchmark":  {func(*testing.T, speechFiles) {}, errNoSpeechModel},
		"old benchmark": {func(t *testing.T, f speechFiles) { f.score(t, f.measured, false, old) }, errNoSpeechModel},
		"failed":        {func(t *testing.T, f speechFiles) { f.score(t, f.measured, true, 0) }, errBadSpeechModel},
		"failed, now without whisper-cli": {func(t *testing.T, f speechFiles) {
			f.score(t, f.measured, true, 0)
			f.model(t, "tiny")
			t.Setenv("PATH", f.bin) // or else one that this computer has would be next
			remove(t, f.bin+"/whisper-cli")
		}, errBadSpeechModel},
		"passed, but is gone": {func(t *testing.T, f speechFiles) {
			f.score(t, f.measured, false, 0)
			remove(t, f.measured)
		}, errLostSpeechModel},
		"passed, now without whisper-cli": {func(t *testing.T, f speechFiles) {
			f.score(t, f.measured, false, 0)
			t.Setenv("PATH", f.bin) // or else one that this computer has would be next
			remove(t, f.bin+"/whisper-cli")
		}, errLostSpeechModel},
		"passed, then whisper-cli changed": {func(t *testing.T, f speechFiles) {
			f.score(t, f.measured, false, 0)
			f.upgrade(t)
		}, errLostSpeechModel},
		"no folder": {func(t *testing.T, f speechFiles) {
			t.Setenv("XDG_DATA_HOME", "")
			t.Setenv("HOME", "secret")
		}, errNoSpeechFolder},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				f := newSpeechFiles(t) // it also checks that no file is left open and that nothing ran
				folder := os.Getenv("XDG_DATA_HOME")
				s.parts.speech = openNativeSpeech
				tc.set(t, f)
				for range 2 { // a retry says the same
					s.start()
					err := s.returned()
					if !errors.Is(err, tc.want) || errors.Is(err, context.Canceled) {
						t.Fatalf("returned %v, want %v", err, tc.want)
					}
					s.did("guard")
					text := tc.want.Error()[1:] + ".\nMic off."
					if v := s.shows("Ready", "The session ended.\n", text); strings.Contains(v.Detail, f.bin) || strings.Contains(v.Detail, folder) ||
						strings.Contains(v.Detail, "secret") || v.ApprovalID != 0 || v.Active {
						t.Fatalf("shows %+v", v)
					}
				}
				t.Setenv("XDG_DATA_HOME", folder)
				f.upgrade(t)
				f.model(t, "tiny")
				s.start()
				s.did("guard, browser, lookup, listen")
				s.hear <- voice.Event{Level: 0.5}
				if v := s.shows("Listening", "Speech: Unmeasured · tiny.en-q5_1."); strings.Contains(v.Detail, "press Start") {
					t.Fatalf("still shows %q", v.Detail)
				}
				s.press("end")
				if err := s.returned(); err != context.Canceled {
					t.Fatal("returned", err)
				}
				s.did("closed, cleanup")
				s.shows("Ready", "Ended.\nMic off.")
			})
		})
	}
}

// Failures of the microphone while the session runs.
func TestPilotNativeSessionLosesMicrophone(t *testing.T) {
	secret := errors.New("secret words")
	for name, tc := range map[string]struct {
		do   func(*sessionRig)
		want error
		why  string
	}{
		"recorder": {func(s *sessionRig) { s.broken <- secret }, secret, "Pilot could not go on listening."},
		"exits":    {func(s *sessionRig) { s.broken <- nil }, errNativeMicEnded, "The microphone stopped."},
		"unknown": {func(s *sessionRig) {
			s.press("mute")
			synctest.Wait()
			s.unfound = secret
			s.press("unmute")
		}, secret, "Pilot can't tell which microphone is the default."},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				s.listening()
				s.say("Search for lamps")
				s.done()
				tc.do(s)
				if err := s.returned(); !errors.Is(err, tc.want) || strings.Contains(err.Error(), "secret") {
					t.Fatal("returned", err)
				}
				if v := s.shows("Ready", tc.why, "Mic off."); strings.Contains(v.Detail, "secret") || v.ApprovalID != 0 {
					t.Fatalf("shows %+v", v)
				}
				if log := strings.Join(s.done(), ", "); !strings.HasSuffix(log, "cleanup, speech closed") || strings.Contains(log, "search") {
					t.Fatalf("did %q", log)
				}
			})
		})
	}
}

// Stop ends what is being done, by voice or in the panel, but not the session. The next
// words are ignored once, because they can be from before it.
func TestPilotNativeSessionStop(t *testing.T) {
	noise := func(s *sessionRig) { s.hear <- soundStarts; s.hear <- soundIsNoise }
	for name, stop := range map[string]func(*sessionRig){
		"panel":  func(s *sessionRig) { s.press("stop"); synctest.Wait(); noise(s) },
		"spoken": func(s *sessionRig) { s.hear <- soundStarts; s.hear <- voice.Event{Final: "Stop"}; noise(s) },
		"first words": func(s *sessionRig) {
			s.hear <- soundStarts
			s.hear <- voice.Event{Partial: "stop"}
			s.hear <- soundIsNoise
		},
		"muted sound": func(s *sessionRig) { // it could have been a Stop
			s.hear <- soundStarts
			for _, word := range []string{"mute", "unmute"} {
				synctest.Wait()
				s.press(word)
			}
			s.hear <- voice.Event{Level: 0.5}
		},
	} {
		for doing, hold := range map[string]string{"asking": "", "searching": "search lamps", "reading aloud": "speak"} {
			t.Run(name+"/"+doing, func(t *testing.T) {
				sessionTest(t, func(t *testing.T, s *sessionRig) {
					s.listening()
					s.hold = hold
					asked := s.say("Search for lamps").ApprovalID
					if hold != "" {
						s.answer("allow")
					}
					s.done()
					stop(s)
					if v := s.shows("Interrupted", "Stopped."); v.ApprovalID != 0 || !v.Active {
						t.Fatalf("shows %+v", v)
					}
					s.press("allow " + strconv.Itoa(asked)) // too late
					if log := strings.Join(s.done(), ", "); hold == "" && strings.Contains(log, "search") || hold != "" && !strings.Contains(log, hold+" over") {
						t.Fatalf("did %q", log)
					}
					s.hold = ""
					s.say("Open the second result") // which is forgotten
					s.did("speak")
					s.shows("Listening", "I need a current list first.")
					s.say("Open Google")
					s.did("home, speak")
				})
			})
		}
	}
}

// The browser can open just as permission ends, or be gone at once. Either way it is
// cleaned up, and the microphone stays closed.
func TestPilotNativeSessionLateBrowser(t *testing.T) {
	for name, tc := range map[string]struct {
		now  func(*sessionRig)
		want error
	}{
		"key":       {func(s *sessionRig) { s.stopKey(nil) }, context.Canceled},
		"end":       {func(s *sessionRig) { s.press("end") }, context.Canceled},
		"slept":     {func(s *sessionRig) { s.clock.sleep(time.Second) }, context.Canceled},
		"in speech": {nil, context.Canceled},
		"gone":      {func(s *sessionRig) { s.crash() }, browser.ErrClosed},
		"gone late": {nil, browser.ErrClosed},
	} {
		t.Run(name, func(t *testing.T) {
			sessionTest(t, func(t *testing.T, s *sessionRig) {
				s.parts.browser = func(ctx context.Context) (nativeBrowser, func() error, error) {
					d := rigTab{s, make(chan struct{})}
					s.crash = func() { close(d.done) }
					if tc.now != nil {
						tc.now(s)
					}
					return grantedBrowser{grantOf(ctx), d}, d.Cleanup, nil // without asking again
				}
				if name == "in speech" {
					s.parts.speech = func(ctx context.Context) (nativeSpeech, error) { s.stopKey(nil); return s.speech(ctx) }
					s.parts.browser = func(context.Context) (nativeBrowser, func() error, error) { panic("opened") }
				} else if tc.now == nil {
					s.parts.lookup = func(context.Context) (voice.Input, error) { s.crash(); return headset, nil }
				}
				s.start()
				if err := s.returned(); err != tc.want {
					t.Error("returned", err)
				}
				if log := strings.Join(s.done(), ", "); !strings.HasSuffix(log, "speech closed") || strings.Contains(log, "cleanup") == (name == "in speech") || strings.Contains(log, "listen") {
					t.Errorf("did %q", log)
				}
			})
		})
	}
}

// The label of the speech is there before the microphone opens and until there is a reply.
// It never takes the place of one, whatever is muted or heard after that.
func TestPilotNativeSessionLabel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, mute := newSessionRig(t), func(bool) {}
		g, _ := newTestGrant(t, t.Context())
		c := nativeControls{Prompt: func(context.Context, string) bool { return true }, Mic: func(nativeMic) {},
			Detail:  func(text string) { s.note("detail " + text) },
			Bind:    func(_ func(), m func(bool)) { mute = m },
			Open:    func(in voice.Input) bool { s.note("open"); return in == headset },
			Publish: func(v live.Status) { s.note(v.State + ": " + v.Detail) }}
		s.tested <- struct{}{}
		go func() { s.errs <- s.parts.run(g, headset, c) }()
		const label, key = "Speech: Measured · tiny.en-q5_1.", "The Stop key works. Press it again at any time to end the session.\n"
		s.did("guard, detail " + key + "Opening speech recognition., speech, detail " + key + label +
			"\nOpening the Pilot browser., browser, Listening: " + label + ", lookup, open, listen")
		s.hear <- soundStarts
		s.hear <- soundIsNoise
		s.did("Hearing: " + label + ", Listening: " + label)
		const reply = "Google is open. What should I search for?"
		s.hear <- soundStarts
		s.hear <- voice.Event{Final: "Open Google"}
		s.did("Hearing: " + label + ", Thinking: " + label + ", Working: Opening Google, home, Speaking: " + reply + ", speak, Listening: " + reply)
		mute(true)
		synctest.Wait()
		mute(false)
		s.did("closed, lookup, open, listen")
		time.Sleep(3 * time.Second)
		s.hear <- soundStarts
		s.hear <- soundIsNoise
		s.did("Hearing: " + label + ", Listening: " + reply)
		s.stopKey(nil)
		if err := s.returned(); err != context.Canceled {
			t.Fatal("returned", err)
		}
	})
}

// The session waits for a question that outlasts its context, and speaks nothing without a
// reader. A source that Open refuses is never opened.
func TestPilotNativeSessionWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, asked := newSessionRig(t), make(chan struct{})
		g, _ := newTestGrant(t, t.Context())
		open, reply := true, ""
		c := nativeControls{Prompt: func(context.Context, string) bool { return true }, Detail: func(string) {},
			Bind: func(func(), func(bool)) {}, Mic: func(nativeMic) {}, Publish: func(v live.Status) { reply = v.State + ": " + v.Detail },
			Open:          func(in voice.Input) bool { return open && in == headset },
			ConfirmSearch: func(context.Context, string) bool { <-asked; return true }}
		speech := s.parts.speech
		s.parts.speech = func(ctx context.Context) (nativeSpeech, error) {
			mute, err := speech(ctx)
			mute.speak = nil
			return mute, err
		}
		s.tested <- struct{}{}
		go func() { s.errs <- s.parts.run(g, headset, c) }()
		s.did(sessionSetup)
		say := func(text string) { s.hear <- soundStarts; s.hear <- voice.Event{Final: text}; synctest.Wait() }
		say("Open Google")
		s.did("home")
		if reply != "Listening: Google is open. What should I search for?" {
			t.Fatalf("replied %q", reply)
		}
		say("Search for lamps")
		s.stopKey(nil)
		if s.did("closed"); len(s.errs) != 0 || g.Err() == nil {
			t.Fatal("returned during a question, or let the grant go on")
		}
		close(asked)
		if err := s.returned(); err != context.Canceled {
			t.Fatal("returned", err)
		}
		s.did("cleanup, speech closed")

		open = false
		g, _ = newTestGrant(t, t.Context())
		s.tested <- struct{}{}
		if err := s.parts.run(g, headset, c); !errors.Is(err, errNativeMicChanged) {
			t.Fatal("returned", err)
		}
		s.did("guard, speech, browser, lookup, cleanup, speech closed")

		g, _ = newTestGrant(t, t.Context())
		c.Prompt = func(context.Context, string) bool { return false }
		s.tested <- struct{}{}
		if err := s.parts.run(g, headset, c); err != context.Canceled {
			t.Fatal("returned", err)
		}
		s.did("guard")
	})
}

// The guard can end by itself once the work is over. Its reason is joined to what failed.
func TestPilotNativeSessionGuardAfterWork(t *testing.T) {
	for late, both := range map[error]bool{errKeyLost: true, context.Canceled: false, nil: false} {
		sessionTest(t, func(t *testing.T, s *sessionRig) {
			s.parts.guard = func(ctx context.Context, _ func(string), run func(context.Context) error) error {
				return cmp.Or(run(ctx), late)
			}
			s.broken <- nil
			s.press("start " + strconv.Itoa(s.shows("Ready").ConsentID))
			if err := s.returned(); !errors.Is(err, errNativeMicEnded) || errors.Is(err, errKeyLost) != both || strings.Contains(err.Error(), "secret") {
				t.Errorf("with %v: returned %v", late, err)
			}
		})
	}
}

// privateStop gives desktop.KeyGuard a runtime folder that this test has just made in the
// temporary folder, so no real session or shortcut can meet it.
func privateStop(t *testing.T) (socket string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "key-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	real, err := filepath.EvalSymlinks(dir)
	base, wrong := filepath.EvalSymlinks(os.TempDir())
	above, lost := os.Stat(base)
	// Only the setgid bit can come from the folder above, and changes nothing about who may enter.
	if info, gone := os.Lstat(dir); errors.Join(err, wrong, lost, gone) != nil || filepath.Dir(real) != base ||
		info.Mode()&^(above.Mode()&os.ModeSetgid) != os.ModeDir|0o700 {
		t.Fatal("no private folder", real, base, err, wrong, lost, gone)
	}
	if socket = filepath.Join(real, "afk-pilot-stop.sock"); len(socket) > 107 {
		t.Skip("TMPDIR is too long for a socket")
	}
	t.Setenv("XDG_RUNTIME_DIR", real)
	t.Log("the only socket is", socket)
	return socket
}

// With the real guard and its socket, in real time: the panel says at once that the session
// is closing, and doesn't call the microphone off before it is.
func TestPilotNativeSessionKeyGuard(t *testing.T) {
	for name, ends := range map[string]func(socket string) error{
		"pressed": func(string) error { return desktop.PressStop() }, "lost": os.Remove, "declined": nil,
	} {
		t.Run(name, func(t *testing.T) {
			socket, s := privateStop(t), newSessionRig(t)
			s.parts.guard = desktop.KeyGuard
			s.slow["listen"], s.slow["cleanup"] = make(chan struct{}), make(chan struct{})
			sent, press, opts := make(chan (<-chan companion.View), 1), make(chan func(string), 1), s.options()
			opts.panel = func(ctx context.Context, views <-chan companion.View, action func(string)) error {
				sent <- views
				press <- action
				<-ctx.Done()
				return nil
			}
			closeMic := sync.OnceFunc(func() { close(s.slow["listen"]) })
			closeBrowser := sync.OnceFunc(func() { close(s.slow["cleanup"]) })
			over := make(chan struct{})
			go func() { defer close(over); s.result <- runNativePanel(t.Context(), opts) }()
			// A guard that a failure leaves behind would pass for that of the next run below.
			t.Cleanup(func() {
				closeMic()
				closeBrowser()
				select {
				case <-over:
				case <-time.After(10 * time.Second):
					t.Error("still running")
				}
			})
			views, do := <-sent, <-press
			limit := time.After(30 * time.Second)
			until := func(what string, ok func(companion.View) bool) companion.View {
				t.Helper()
				for {
					select {
					case v := <-views:
						if ok(v) {
							return v
						}
					case <-limit:
						t.Fatal("never", what)
					}
				}
			}
			offered := func(v companion.View) bool { return v.ConsentID != 0 }
			do("start " + strconv.Itoa(until("offered", offered).ConsentID))
			id := strconv.Itoa(until("asked", func(v companion.View) bool { return v.ApprovalID != 0 }).ApprovalID)
			if ends == nil {
				do("decline " + id)
				until("offered again", offered)
				if err := <-s.errs; err != context.Canceled || len(s.log) != 0 || desktop.PressStop() == nil {
					t.Fatalf("returned %v after %q", err, s.log)
				}
				do("quit")
				if err := <-s.result; err != nil {
					t.Fatal(err)
				}
				return
			}
			do("allow " + id)
			// A press before the guard accepts any is refused.
			for stacks := make([]byte, 1<<20); !bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("AcceptUnix")); {
				select {
				case <-limit:
					t.Fatal("never accepting the key")
				default:
					runtime.Gosched()
				}
			}
			if err := desktop.PressStop(); err != nil {
				t.Fatal(err)
			}
			until("active", func(v companion.View) bool { return v.Active })
			s.hear <- voice.Event{Level: 0.5}
			until("on", func(v companion.View) bool { return v.Level == 0.5 })

			if err := ends(socket); err != nil {
				t.Fatal(err)
			}
			// The key ends the recording, the work and the grant separately. So the panel can first
			// say, just as truly, that the work has stopped, that the microphone is closing, or one
			// and then both. That is not yet the end of the session, which must be shown too while
			// the recorder is still open.
			const closing = "Closing.\nThe microphone is still closing."
			const stopped, note = "Stopped. A submitted search can't be recalled.", "\nThe microphone is closing."
			shows := func(detail string, level float64) companion.View {
				return companion.View{State: "Interrupted", Microphone: headset.Name, Scope: consentTerms, Detail: detail, Level: level, Active: true}
			}
			early := []companion.View{shows(stopped, 0.5), shows("Speech: Measured · tiny.en-q5_1."+note, 0), shows(stopped+note, 0)}
			did := func() string {
				s.logMu.Lock()
				defer s.logMu.Unlock()
				return strings.Join(s.log, ", ")
			}
			opened := strings.TrimPrefix(sessionSetup, "guard, ") // the real one is not in the log
			until("closing", func(v companion.View) bool {
				ended, i := v == shows(closing, 0), slices.Index(early, v)
				if !ended && i < 0 || did() != opened || len(s.errs) != 0 {
					t.Fatalf("while the microphone closes: %+v after %q", v, did())
				}
				early = early[max(i+1, len(early)-1):] // only both can follow one, and nothing both
				return ended
			})
			closeMic()
			until("off", func(v companion.View) bool {
				off := strings.Contains(v.Detail, "Mic off. Closing the rest.")
				if v.State != "Interrupted" || !off && v.Detail != closing || off != v.Muted ||
					off && !strings.HasPrefix(did(), opened+", closed") || len(s.errs) != 0 {
					t.Fatalf("while the browser closes: %+v after %q", v, did())
				}
				return v.Muted
			})
			closeBrowser()
			v := until("offered again", offered)
			err := <-s.errs
			do("quit")
			left := <-s.result
			if all := did(); all != opened+", "+sessionDown {
				t.Fatalf("did %q", all)
			}
			if name == "pressed" && err == context.Canceled && left == nil && v.Detail == "Stopped.\nMic off." {
				return
			}
			shown := nativeShown{}
			if name != "lost" || left == nil || !errors.As(err, &shown) || !strings.Contains(shown.err.Error(), "shortcut") ||
				v.Detail != "The session ended.\n"+sessionKeyGone+"\nMic off." {
				t.Fatalf("returned %v and %v, and shows %+v", err, left, v)
			}
		})
	}
}

func TestPilotNativeSessionMute(t *testing.T) {
	sessionTest(t, func(t *testing.T, s *sessionRig) {
		s.listening()
		for range 3 {
			s.slow["listen"] = make(chan struct{})
			s.press("mute")
			if v := s.shows("Listening", "still closing"); v.Muted {
				t.Fatalf("muted too early: %+v", v)
			}
			close(s.slow["listen"])
			s.did("closed")
			if v := s.now(); !v.Muted || !v.Active {
				t.Fatalf("not muted: %+v", v)
			}
			// This lookup is cut off, and what it returns must end nothing.
			s.hold = "lookup"
			s.press("unmute")
			s.did("lookup")
			s.press("mute")
			s.did("lookup over")
			s.hold = ""
			s.press("unmute")
			s.did("lookup, listen")
			s.hear <- voice.Event{Level: 0.5}
			if v := s.shows("Listening"); v.Muted || s.ctx.Err() != nil {
				t.Fatalf("still muted: %+v", v)
			}
		}
		s.press("mute")
		s.did("closed")
		s.found = voice.Input{ID: "webcam", Name: headset.Name} // looks the same
		s.press("unmute")
		if err := s.returned(); err != context.Canceled {
			t.Fatal("returned", err)
		}
		s.did("lookup, cleanup, speech closed")
		s.shows("Ready", "The microphone changed.", "Mic off.")
	})
}
