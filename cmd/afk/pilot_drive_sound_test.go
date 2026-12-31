package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// soundTest is a pilotSound without sound, and a task that is under way.
type soundTest struct {
	*voiceTalk
	sound  *pilotSound
	parts  pilotSoundParts
	clock  sleeper
	found  voice.Input // the default microphone
	opened []string
	emit   func(voice.Event)
	broken chan error
	out    string // the default output
	noOut  error
	silent bool          // the reader is done at once
	stuck  bool          // or never
	slow   time.Duration // that a recorder takes to exit
	hangs  atomic.Bool   // so that nobody knows whether the microphone is off
	freed  int
	shown  []string
}

type soundProgram struct{ f *soundTest }

func (p soundProgram) Transcribe(context.Context, voice.Audio) (string, error) { return "", nil }
func (p soundProgram) Close()                                                  { p.f.freed++ }
func (p soundProgram) ReadPausable(ctx context.Context, text string, _ func() (bool, <-chan struct{})) error {
	if p.f.silent {
		return nil
	}
	if p.f.stuck {
		<-ctx.Done()
		return ctx.Err()
	}
	return p.f.aloud(ctx, text)
}

func (f *soundTest) plug(out string, err error) {
	f.mu.Lock()
	f.out, f.noOut = out, err
	f.mu.Unlock()
}

func soundRun(t *testing.T, name string, do func(f *soundTest)) {
	voiceTest(t, name, letter, func(v *voiceTalk) {
		f := &soundTest{voiceTalk: v, out: "speakers", found: nativeHeadset, broken: make(chan error, 1)}
		f.parts = pilotSoundParts{
			recorder: func() error { return nil },
			lookup:   func(context.Context) (voice.Input, error) { return f.found, nil },
			recognizer: func(func() error) (nativeRecognizer, string, error) {
				return soundProgram{f}, "Unmeasured · tiny.en", nil
			},
			reader: func() (nativeReader, error) { return soundProgram{f}, nil },
			clock:  f.clock.read,
			output: func(context.Context) (string, error) { f.mu.Lock(); defer f.mu.Unlock(); return f.out, f.noOut },
			listen: func(in voice.Input, ctx context.Context, _ voice.Transcriber, emit func(voice.Event)) error {
				f.opened, f.emit = append(f.opened, in.ID), emit
				defer func() { time.Sleep(f.slow); f.opened = append(f.opened, "closed") }()
				emit(voice.Event{Level: 0.5})
				select {
				case <-ctx.Done():
					if f.hangs.Load() {
						return voice.ErrStillOn
					}
					return ctx.Err()
				case err := <-f.broken:
					return err
				}
			},
		}
		f.sound = f.parts.find(v.t.Context())
		defer f.sound.Close()
		do(f)
	})
}

func (f *soundTest) open(ctx context.Context) {
	f.t.Helper()
	if err := f.sound.Open(ctx, f.driveVoice, func() { f.shown = append(f.shown, f.sound.State().State) }); err != nil {
		f.t.Fatal(err)
	}
	synctest.Wait()
}

// off checks that the microphone is off for good, and that the person hears it.
func (f *soundTest) off(opened, why string) {
	f.t.Helper()
	did, said := f.got()
	time.Sleep(time.Hour)
	synctest.Wait()
	if s := f.sound.State(); s.State != pilotMicOff || !strings.Contains(s.Why, why) || strings.Join(f.opened, " ") != opened {
		f.t.Error(s, f.opened)
	}
	if did != "" || !strings.HasPrefix(said, strings.TrimSpace(sayDeaf)) || f.running() == 0 {
		f.t.Errorf("did %q, said %q", did, said)
	}
	if err := f.sound.Open(f.t.Context(), f.driveVoice, func() {}); err != errPilotMicUsed {
		f.t.Error("opened again", err)
	}
}

func TestPilotDriveSoundFind(t *testing.T) {
	soundRun(t, "all", func(f *soundTest) {
		lines := f.sound.Lines()
		for _, want := range []string{`"Desk headset"`, "from your yes on", "30 minutes", "Ctrl+T", "This computer turns", "small and often", "neither saves nor sends", "others can correct it", "to the model with the pictures",
			"other people", "asks before it starts", "Use a headset"} {
			if !strings.Contains(lines, want) {
				t.Errorf("no %q in\n%s", want, lines)
			}
		}
		if f.sound.State().State != pilotMicOff || len(f.opened) > 0 || strings.Contains(lines, "espeak") {
			t.Error(f.opened, lines)
		}
	})
	soundRun(t, "missing", func(f *soundTest) {
		f.parts.reader = func() (nativeReader, error) { return nil, errors.New("none") }
		for _, err := range []error{errNoSpeechModel, errBadSpeechModel, errLostSpeechModel, errNoSpeechFolder} {
			f.parts.recognizer = func(func() error) (nativeRecognizer, string, error) { return nil, "", err }
			s := f.parts.find(f.t.Context())
			lines := s.Lines()
			if s.Hears() || s.Speak() != nil || strings.Contains(lines, "press Start") || strings.Contains(lines, "PATH") || !strings.HasPrefix(lines, "Hears: nothing, so type instead. ") || !strings.Contains(lines, "To hear AFK, ") {
				t.Error(lines)
			}
			if s.Open(f.t.Context(), f.driveVoice, func() {}) == nil {
				t.Error("opened without a model")
			}
			s.Close()
		}
	})
	soundRun(t, "no microphone", func(f *soundTest) {
		f.parts.lookup = func(context.Context) (voice.Input, error) { return voice.Input{}, errors.New("no default microphone") }
		s := f.parts.find(f.t.Context())
		if s.Hears() || f.freed != 1 || !strings.Contains(s.Lines(), "No default microphone.") || s.Speak() == nil {
			t.Error(f.freed, s.Lines())
		}
		s.Close()
		if s.Close(); f.freed != 2 {
			t.Error("freed", f.freed)
		}
	})
}

func TestPilotDriveSoundOutput(t *testing.T) {
	for name, change := range map[string]func(f *soundTest){
		"none":                 func(f *soundTest) { f.noOut = errors.New("none") },
		"it goes":              func(f *soundTest) { time.AfterFunc(500*time.Millisecond, func() { f.plug("", errors.New("none")) }) },
		"the reader is silent": func(f *soundTest) { f.silent = true },
	} {
		soundRun(t, name, func(f *soundTest) {
			f.speak = f.sound.Speak()
			change(f)
			f.confirm(7)
			for range 3 { // it only counts once it was read aloud, and is not refused either
				time.Sleep(2 * time.Second)
				if f.State().Notice != sayMute+showType {
					t.Error(f.State())
				}
				f.hear("yes")
			}
			if did, _ := f.got(); did != "" {
				t.Error(did)
			}
			f.silent = false
			f.plug("speakers", nil)
			f.hear("yes")
			f.got()
			f.hear("yes")
			f.want("approve 7 true", "")
		})
	}
	soundRun(t, "it goes and the reader hangs", func(f *soundTest) {
		f.stuck = true
		time.AfterFunc(500*time.Millisecond, func() { f.plug("", errors.New("none")) })
		if began := time.Now(); f.sound.Speak()(f.t.Context(), "This is long.") == nil || time.Since(began) > 2*outputEvery {
			t.Error("it took", time.Since(began))
		}
		f.stuck = false
		f.plug("speakers", nil)
		time.AfterFunc(500*time.Millisecond, func() { f.plug("headset", nil) })
		if f.sound.Speak()(f.t.Context(), "This is long.") == nil {
			t.Error("it went on elsewhere")
		}
		f.plug("", errors.New("none"))
		if s := f.parts.find(f.t.Context()); !strings.Contains(s.Lines(), "no sound output") {
			t.Error(s.Lines())
		}
	})
}

func TestPilotDriveSoundEnds(t *testing.T) {
	soundRun(t, "another default", func(f *soundTest) {
		f.found = voice.Input{ID: "webcam", Name: "Desk headset"}
		f.open(f.t.Context())
		f.off("", "not the one you agreed to")
	})
	soundRun(t, "gone", func(f *soundTest) {
		f.open(f.t.Context())
		f.broken <- errors.New("the microphone went away")
		f.off("headset closed", "went away")
	})
	soundRun(t, "time", func(f *soundTest) {
		f.open(f.t.Context())
		if s := f.sound.State(); s.State != pilotMicListening || s.Level != 0.5 || time.Until(s.Until).Round(time.Minute) != grantTime {
			t.Error(s)
		}
		time.Sleep(grantTime - time.Minute)
		if s := f.sound.State(); s.State != pilotMicListening {
			t.Error("too early", s)
		}
		time.Sleep(time.Minute)
		f.off("headset closed", "30 minutes")
	})
	soundRun(t, "sleep", func(f *soundTest) {
		f.open(f.t.Context())
		f.clock.sleep(time.Minute)
		f.off("headset closed", "asleep")
	})
	soundRun(t, "permission", func(f *soundTest) {
		var lost error
		f.open(turn.WithCheck(f.t.Context(), func() error { return lost }))
		lost = errors.New("the screen is locked")
		f.emit(voice.Event{Level: 0.1})
		f.off("headset closed", "screen is locked")
	})
	soundRun(t, "session", func(f *soundTest) { // that is over as well, so nobody is told
		ctx, end := context.WithCancel(f.t.Context())
		f.open(ctx)
		end()
		if _, said := f.got(); said != "" || f.sound.State() != (pilotMicState{State: pilotMicOff, Why: " "}) {
			t.Error(said, f.sound.State())
		}
	})
}

// Whatever ends the listening, a microphone that hangs is never called off.
func TestPilotDriveSoundHangs(t *testing.T) {
	var refused error
	for name, end := range map[string]func(f *soundTest, end func()){
		"time":    func(*soundTest, func()) { time.Sleep(grantTime) },
		"sleep":   func(f *soundTest, _ func()) { f.clock.sleep(time.Minute) },
		"mute":    func(f *soundTest, _ func()) { f.sound.SetMuted(true) },
		"unmute":  func(f *soundTest, _ func()) { f.sound.SetMuted(true); f.sound.SetMuted(false) },
		"error":   func(f *soundTest, _ func()) { f.broken <- voice.ErrStillOn },
		"session": func(_ *soundTest, end func()) { end() },
		"close":   func(f *soundTest, _ func()) { f.sound.Close() },
		"refusal": func(f *soundTest, _ func()) { refused = errors.New("no"); f.emit(voice.Event{Level: 0.1}) },
	} {
		soundRun(t, name, func(f *soundTest) {
			f.hangs.Store(true)
			f.slow, refused = time.Second, nil
			ctx, cancel := context.WithCancel(turn.WithCheck(f.t.Context(), func() error { return refused }))
			defer cancel()
			f.open(ctx)
			end(f, cancel)
			time.Sleep(time.Hour)
			synctest.Wait()
			if s := f.sound.State(); s.State != pilotMicUnsure || !strings.Contains(s.Why, "may still be on") || slices.Contains(f.shown, pilotMicOff) || slices.Contains(f.shown, pilotMicMuted) || len(f.opened) != 2 {
				t.Error(s, f.shown, f.opened)
			}
			if _, said := f.got(); name != "session" && name != "close" && !strings.Contains(said, "may still be on") {
				t.Errorf("said %q", said)
			}
		})
	}
}

func TestPilotDriveSoundMute(t *testing.T) {
	soundRun(t, "", func(f *soundTest) {
		f.sound.SetMuted(true) // before the yes
		f.open(f.t.Context())
		if s := f.sound.State(); s.State != pilotMicMuted || len(f.opened) > 0 {
			t.Error(s, f.opened)
		}
		f.sound.SetMuted(false)
		synctest.Wait()
		f.slow = time.Second
		f.emit(voice.Event{Onset: true})
		f.sound.SetMuted(true) // in the middle of a word, which may have been "stop"
		synctest.Wait()
		if s := f.sound.State(); s.State != pilotMicClosing {
			t.Error("still open, but shown as", s)
		}
		f.want("stop", sayMissed)
		if s := f.sound.State(); s.State != pilotMicMuted {
			t.Error(s)
		}
		f.sound.SetMuted(false)
		synctest.Wait()
		if got := fmt.Sprint(f.shown); got != "[opening listening closing muted opening listening]" {
			t.Error(got)
		}
	})
}

// Whatever is heard right after the microphone was opened can be the end of a sentence.
func TestPilotDriveSoundOpened(t *testing.T) {
	hear := func(f *soundTest, levels int, text string) {
		f.sound.SetMuted(true)
		synctest.Wait()
		f.sound.SetMuted(false)
		synctest.Wait() // with the first level
		for range levels - 1 {
			f.emit(voice.Event{Level: 0.1})
		}
		f.emit(voice.Event{Onset: true})
		f.emit(voice.Event{Final: text, Dropped: text == ""})
	}
	soundRun(t, "yes", func(f *soundTest) {
		f.open(f.t.Context())
		f.confirm(7)
		f.got()
		hear(f, 5, "Yes.")
		f.want("", sayOnceMore)
		hear(f, 6, "Yes.")
		f.want("approve 7 true", "")
	})
	for text, did := range map[string]string{"stop": "stop", "please stop": "stop", "top": "", "up": "", "": "", "top doing that": "", "use the blue one": "say use the blue one"} {
		soundRun(t, "stop as "+text, func(f *soundTest) {
			f.open(f.t.Context())
			hear(f, 1, text)
			synctest.Wait()
			f.driveVoice.mu.Lock()
			if f.unsure != (did == "") {
				t.Error("it asks", f.unsure)
			}
			f.driveVoice.mu.Unlock()
			time.Sleep(voiceWait) // until the hands go on
			f.want(did, map[string]string{"stop": sayStopped, "": sayUnsure}[did])
		})
	}
}

func TestPilotDriveSoundClose(t *testing.T) {
	soundRun(t, "", func(f *soundTest) {
		f.slow = 3 * time.Second
		f.open(f.t.Context())
		read := make(chan error, 1)
		speak := f.sound.Speak()
		go func() { read <- speak(f.t.Context(), "a text") }()
		synctest.Wait()
		began := time.Now()
		f.sound.Close()
		if len(read) != 1 || <-read == nil || strings.Join(f.opened, " ") != "headset closed" || time.Since(began) != f.slow || f.freed != 2 {
			t.Error(f.opened, time.Since(began), f.freed)
		}
		if speak(f.t.Context(), "later") == nil || f.sound.Open(f.t.Context(), f.driveVoice, func() {}) == nil {
			t.Error("works after Close")
		}
	})
}
