package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// pilotSoundParts are the ways to the real programs. Tests replace them.
type pilotSoundParts struct {
	recorder   func() error // whether there is one
	lookup     func(context.Context) (voice.Input, error)
	recognizer func(permit func() error) (nativeRecognizer, string, error)
	reader     func() (nativeReader, error)
	output     func(context.Context) (string, error)
	listen     func(voice.Input, context.Context, voice.Transcriber, func(voice.Event)) error
	clock      suspend.Clock
}

var pilotSoundReal = pilotSoundParts{
	recorder: func() error {
		r, err := voice.FindRecorder()
		if err == nil {
			r.Close()
		}
		return err
	},
	lookup: voice.DefaultInput, recognizer: findDriveRecognizer, listen: voice.Input.ListenClean,
	reader: func() (nativeReader, error) { return voice.FindSpeaker() }, output: voice.DefaultOutput,
}

// driveModels has the better one first. A goal can be any words, and of those the base
// model got three times as many right as the tiny one, for about half a second more.
var driveModels = []string{"ggml-base.en-q5_1.bin", "ggml-tiny.en-q5_1.bin"}

func findDriveRecognizer(permit func() error) (nativeRecognizer, string, error) {
	return findModel(permit, driveModels)
}

// pilotSound is what a drive session hears and speaks with. The person agrees to
// Lines, and that counts for one Open with the microphone named there.
type pilotSound struct {
	parts   pilotSoundParts
	mic     voice.Input
	hears   nativeRecognizer // nil if it can't hear, for a reason in missing
	label   string
	reads   nativeReader // nil if it can't speak
	missing []string
	quiet   bool // it could speak, but there was no output for that

	ctx  context.Context // until Close
	end  context.CancelFunc
	free func()         // once
	work sync.WaitGroup // all that uses the programs

	mu       sync.Mutex
	closed   bool
	muted    bool
	listener *nativeListener // from Open on, also when it is over
	now      nativeMic
	until    time.Time
	over     string // why, once it is
	changed  func()
}

type pilotMicState struct {
	State string // one of these below
	Muted bool   // it is to be, but may not be yet
	Level float64
	Why   string    // it is off for good
	Until time.Time // when it goes off by itself
}

const (
	pilotMicOff       = "off"
	pilotMicMuted     = "muted"
	pilotMicOpening   = "opening"
	pilotMicListening = "listening"
	pilotMicClosing   = "closing" // it can still be open
	pilotMicUnsure    = "unsure"  // it can still be open for good, see voice.ErrStillOn
)

var (
	errPilotUnheard  = errors.New("nobody can have heard all of that")
	errPilotMicUsed  = errors.New("the microphone is only opened once for each yes")
	errPilotMicSlept = errors.New("the computer was asleep, so the microphone is off")
	errPilotMicTime  = fmt.Errorf("the microphone was on for %d minutes, and you agreed to no more", int(grantTime.Minutes()))
)

// findPilotSound looks for a microphone, a speech model and a reader. It opens and
// runs none of them. Close must follow. Without some or all of them the session
// goes on by typing and on the screen, and Lines says what is missing.
func findPilotSound(ctx context.Context) *pilotSound { return pilotSoundReal.find(ctx) }

func (p pilotSoundParts) find(ctx context.Context) *pilotSound {
	s := &pilotSound{parts: p}
	s.ctx, s.end = context.WithCancel(context.Background())
	err := p.recorder()
	if err == nil {
		s.mic, err = p.lookup(ctx)
	}
	if err != nil {
		s.missing = append(s.missing, pilotSoundWhy(err))
	}
	hears, label, failed := p.recognizer(ctx.Err)
	switch {
	case failed != nil:
		s.missing = append(s.missing, pilotSoundWhy(failed))
	case err != nil:
		hears.Close()
	default:
		s.hears, s.label = hears, label
	}
	if reads, err := p.reader(); err == nil {
		s.reads = reads
		if s.mic.ID != "" {
			_, err := p.output(ctx)
			s.quiet = err != nil
		}
	}
	s.free = sync.OnceFunc(func() {
		if s.hears != nil {
			s.hears.Close()
		}
		if s.reads != nil {
			s.reads.Close()
		}
	})
	return s
}

// pilotSoundWhy makes a sentence of an error. Some were written for the panel.
func pilotSoundWhy(err error) string {
	return nativeSentence(errors.New(strings.NewReplacer("then press Start", "then start AFK Pilot again",
		"Then press Start", "Then start AFK Pilot again", unmeasuredModels[0], driveModels[0],
		"is on your PATH", "is installed", " on your PATH", "", " and that pw-record supports --raw", "",
		"pw-record not found. Voice needs PipeWire's recorder", "the program that records sound is missing. It is a part of PipeWire",
		"pw-dump not found. Voice needs PipeWire's tools", "the program that finds the microphone is missing. It is a part of PipeWire").Replace(err.Error())))
}

// Hears reports whether there is something to agree to, and to open.
func (s *pilotSound) Hears() bool { return s.hears != nil }

// Lines are for the screen on which the person types yes.
func (s *pilotSound) Lines() string {
	var lines []string
	if s.Hears() {
		lines = append(lines,
			fmt.Sprintf("Hears: the microphone %q from your yes on, %d minutes at most. Ctrl+T in this window mutes it. It also hears other people and videos, so AFK asks before it starts a goal.", pilotPlain(s.mic.Name), int(grantTime.Minutes())),
			"This computer turns that into words and neither saves nor sends the sound. The words go to the model with the pictures. In a task, others can correct it too.",
			"You can also say stop. Use a headset, as on loudspeakers that can take seconds.")
		if strings.HasPrefix(s.label, "Unmeasured · tiny") {
			lines = append(lines, "Its speech model is small and often wrong. "+driveModels[0]+" is better.")
		}
	} else {
		why := s.missing
		if pilotVoiceRow(runtime.GOOS) { // that says the rest, and gets it
			mic := 0
			if s.mic.ID == "" {
				mic = 1
			}
			if len(why) > mic {
				why = append(why[:mic:mic], "The speech program or its model is missing or broken.")
			}
			why = append(why[:len(why):len(why)], "Set it up in AFK: Config, Pilot, Voice.")
		}
		lines = append(lines, "Hears: nothing, so type instead. "+strings.Join(why, " "))
	}
	if s.quiet {
		lines = append(lines, "Speaks: not now, as there is no sound output or it is muted. Type the answers.")
	}
	if s.reads == nil {
		get := "go to Config, Pilot, Voice"
		if runtime.GOOS == "windows" {
			get = "choose a voice in Windows' settings for text to speech"
		}
		lines = append(lines, "Speaks: only on the screen. To hear AFK, "+get+".")
	}
	return strings.Join(lines, "\n")
}

// Speak is for newDriveVoice, and nil if there is no reader. It works without a
// microphone too, and after that is off, so that AFK can say so.
func (s *pilotSound) Speak() func(context.Context, string) error {
	if s.reads == nil {
		return nil
	}
	return func(ctx context.Context, text string) error {
		if !s.begin() {
			return context.Canceled
		}
		defer s.work.Done()
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		defer context.AfterFunc(s.ctx, stop)()
		read := func() error {
			return s.reads.ReadPausable(ctx, text, func() (bool, <-chan struct{}) { return turn.State(ctx) })
		}
		if s.mic.ID == "" { // nor can outputs be listed, but then every yes is typed
			return read()
		}
		out, err := s.parts.output(ctx)
		if err != nil {
			return err
		}
		// Without an output espeak-ng is done at once and reports no error. If it
		// loses the output, it never ends.
		same := func() bool { now, err := s.parts.output(ctx); return err == nil && now == out }
		s.work.Go(func() {
			for ok := true; ok; ok = same() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(outputEvery):
				}
			}
			stop()
		})
		began := time.Now()
		if err = read(); err == nil && (time.Since(began) < 100*time.Millisecond+time.Duration(len(text))*5*time.Millisecond || !same()) {
			err = errPilotUnheard
		}
		return err
	}
}

// outputEvery is how often AFK looks for the output while it reads.
const outputEvery = time.Second

// begin adds to work, unless Close was called.
func (s *pilotSound) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.work.Add(1)
	}
	return !s.closed
}

// Open lets v hear the microphone. Call it after the yes to Lines, which counts
// once. It ends with ctx, which is the session's, with Close, after grantTime, if
// the computer sleeps, once turn.Check refuses ctx, and if anything fails. Then v
// tells the person, unless the session is over too. It never starts again.
//
// changed is called after each change of State, by several goroutines, and must
// return soon.
func (s *pilotSound) Open(ctx context.Context, v *driveVoice, changed func()) error {
	if !s.Hears() {
		return errors.New(strings.Join(s.missing, " "))
	}
	if !s.begin() {
		return context.Canceled
	}
	ctx, stop := context.WithCancel(ctx)
	unhook := context.AfterFunc(s.ctx, stop)
	done := func() { unhook(); stop(); s.work.Done() }
	g, err := newGrant(ctx, s.parts.clock)
	if err != nil {
		done()
		s.mu.Lock()
		s.over = pilotSoundWhy(err)
		s.mu.Unlock()
		return err
	}
	l := newNativeListener(s.mic, s.hears, v, func(m nativeMic) { s.set(m, "") })
	l.lookup = s.parts.lookup
	l.listen = func(ctx context.Context, t voice.Transcriber, emit func(voice.Event)) error {
		levels := 0 // ten for each second of sound, so far
		return s.parts.listen(s.mic, ctx, t, func(e voice.Event) {
			if e == (voice.Event{Level: e.Level}) {
				levels++
			} else if e.Onset {
				v.mu.Lock()
				v.early = levels < voiceOpen
				v.mu.Unlock()
			}
			emit(e)
		})
	}
	s.mu.Lock()
	used := s.listener != nil
	if !used {
		s.listener, s.changed, s.until = l, changed, g.began.Add(grantTime)
		l.SetMuted(s.muted)
	}
	s.mu.Unlock()
	if used {
		done()
		return errPilotMicUsed
	}
	s.work.Go(g.watch)
	go func() {
		defer done()
		// Not with the grant's context, or its end would pass for the session's.
		v.Listen(ctx, func(context.Context) error {
			defer g.end(context.Canceled)
			err := l.Run(g)
			now, cause := nativeMic{}, context.Cause(g)
			switch {
			case errors.Is(err, voice.ErrStillOn):
				now.State = nativeMicUnsure
			case cause == errGrantSlept:
				err = errPilotMicSlept
			case cause == context.DeadlineExceeded:
				err = errPilotMicTime
			}
			why := pilotSoundWhy(err)
			if errors.Is(err, context.Canceled) {
				why = " " // the session is over, which needs no reason
			}
			s.set(now, why)
			return err
		})
	}()
	return nil
}

func (s *pilotSound) set(now nativeMic, over string) {
	s.mu.Lock()
	s.now, s.over = now, over
	s.mu.Unlock()
	s.changed()
}

func (s *pilotSound) State() pilotMicState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.Hears() {
		return pilotMicState{State: pilotMicOff, Why: strings.Join(s.missing, " ")}
	}
	if s.now.State == nativeMicUnsure {
		return pilotMicState{State: pilotMicUnsure, Muted: s.muted, Why: s.over}
	}
	if s.listener == nil || s.over != "" {
		return pilotMicState{State: pilotMicOff, Muted: s.muted, Why: s.over}
	}
	now := pilotMicState{State: pilotMicOpening, Muted: s.muted, Level: s.now.Level, Until: s.until}
	switch {
	case s.now.State == nativeMicOn:
		now.State = pilotMicListening
	case s.now.State == nativeMicStopping:
		now.State = pilotMicClosing
	case s.now.State == nativeMicOff && s.muted:
		now.State = pilotMicMuted
	}
	return now
}

// SetMuted closes the microphone or has it opened again, also before Open. It is
// closed once State says so. Words that a mute cuts off may have been a Stop, so
// that ends a task.
func (s *pilotSound) SetMuted(muted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.muted = muted; s.listener != nil {
		s.listener.SetMuted(muted)
	}
}

// Close ends listening and speaking. When it returns, the microphone is closed, unless
// State is unsure, and
// no program is left that this has started.
func (s *pilotSound) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.end()
	s.work.Wait()
	s.free()
}
