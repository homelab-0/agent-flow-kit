package main

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

type nativeMicState int

const (
	nativeMicOff      nativeMicState = iota // no recorder is running
	nativeMicStarting                       // a recorder is about to open the input
	nativeMicOn                             // the input delivers sound
	nativeMicStopping                       // it is closing, but can still be open
	nativeMicUnsure                         // nobody can tell whether it has closed, and nothing more will come
)

// nativeMic is what a panel shows about the microphone. Only nativeMicOn has a Level.
type nativeMic struct {
	State nativeMicState
	Level float64
}

// nativeTurns is the part of live.Session that a nativeListener uses.
type nativeTurns interface {
	Onset()
	JoinedOnset()
	Partial(string)
	Final(string)
	Stop()
}

var _ nativeTurns = (*live.Session)(nil)

var (
	errNativeMicChanged = errors.New("the default microphone is not the one you agreed to. Check it, then start again")
	errNativeMicEnded   = errors.New("the microphone stopped. Check that it is connected, then start again")
)

// Why there is no speech model.
var (
	errNoSpeechModel   = errors.New("Pilot has no speech model to use. It needs whisper-cli from whisper.cpp on your PATH, and either a ggml-tiny.en-q5_1.bin that you trust in afk/voice in your data folder, which is normally ~/.local/share, or an English model that passed afk pilot voice bench in the last 30 days. Then press Start")
	errBadSpeechModel  = errors.New("none of the speech models in your last afk pilot voice bench passed. Check that whisper-cli is on your PATH and run the benchmark again with another English model, then press Start")
	errLostSpeechModel = errors.New("Pilot can't use the speech model that passed your last afk pilot voice bench. That model or the whisper-cli on your PATH is missing or no longer the same. Check both and run the benchmark again, then press Start")
	errNoSpeechFolder  = errors.New("Pilot can't find your AFK data folder. Set HOME to an absolute path, then start Pilot again")
)

// unmeasuredModels are tried in this order, the fastest first.
var unmeasuredModels = []string{"ggml-tiny.en-q5_1.bin", "ggml-base.en-q5_1.bin"}

// nativeRecognizer is the part of voice.Whisper that a session uses.
type nativeRecognizer interface {
	voice.Transcriber
	Close()
}

// nativeReader is the part of voice.Speaker that a session uses.
type nativeReader interface {
	ReadPausable(context.Context, string, func() (bool, <-chan struct{})) error
	Close()
}

// nativeListener passes what one microphone hears to a session, until its context
// ends or something fails. It never moves to another microphone, and never starts
// again by itself after a failure.
//
// The caller has consent for exactly this Input, runs nothing else that feeds the
// session, and handles Quit, the Stop key and the browser. It can call the session's
// Stop at any time. As always, the next final words are no request then, even if
// they come after an unmute, unless a sound was cut off in between.
//
// The default input is checked before each recording, not during one. If it changes
// later, the recorder stays with the consented one. And voice.Input.Listen returns only
// the end of its context if it fails just after a mute. Then the failure shows up when
// the person unmutes, if it persists.
type nativeListener struct {
	in          voice.Input
	transcriber voice.Transcriber
	session     nativeTurns
	show        func(nativeMic)

	// Tests replace these before Run. They follow voice.DefaultInput and
	// voice.Input.Listen. In particular, listen returns the error of its context
	// itself, not wrapped, if and only if that is what ended it.
	lookup func(context.Context) (voice.Input, error)
	listen func(context.Context, voice.Transcriber, func(voice.Event)) error

	mu      sync.Mutex
	muted   bool
	cut     context.CancelFunc // ends the newest recording, or the lookup before it
	changed chan struct{}      // muted may have changed. It has room for one
	pending bool               // the last Onset has no Final, Dropped or next Onset. See mark
}

// newNativeListener opens nothing. Run does. show gets every change in order, from
// the goroutine of Run. It must return soon, because Run waits for it, but the
// listener's callbacks don't. No lock is held, so it can call SetMuted.
func newNativeListener(in voice.Input, t voice.Transcriber, s nativeTurns, show func(nativeMic)) *nativeListener {
	return &nativeListener{in: in, transcriber: t, session: s, show: show,
		lookup: voice.DefaultInput, listen: in.Listen, changed: make(chan struct{}, 1)}
}

// SetMuted closes the microphone, or lets Run open it again. It returns at once and
// can be called from anywhere, also before Run. The microphone is closed once show
// gets nativeMicOff, not when this returns. Every mute counts, even if it is taken
// back at once: it cuts off the sound being heard, and the input is checked again.
// Words that are lost like that may have been a Stop. So Run ends all work then,
// without waiting for the recorder. A mute at a quiet moment ends none.
func (l *nativeListener) SetMuted(muted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.muted = muted
	if muted && l.cut != nil {
		l.cut()
	}
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// Run listens until ctx ends, permission does, or something fails, and says which.
// It never returns nil. No recorder is running by then, unless it is voice.ErrStillOn, and the session has stopped
// all work but can go on. Call it once. To start again, ask the person first and
// then make a new listener.
//
// ctx has the deadline and the permission check of the session. A check that refuses
// without ending ctx is only noticed at the next event, of which there are about ten
// a second, or when the person unmutes. The end of ctx is noticed at once. It and a
// refusal come before any other error but voice.ErrStillOn.
func (l *nativeListener) Run(ctx context.Context) error {
	defer l.abandon()
	for {
		rec, stop, err := l.arm(ctx)
		if err != nil {
			return err
		}
		err = l.record(ctx, rec, stop)
		stop()
		if err != nil {
			return err
		}
	}
}

// arm waits until the microphone is not muted, and returns a context that the next
// mute ends. It covers the lookup too, so an answer from before a mute is not used.
func (l *nativeListener) arm(ctx context.Context) (context.Context, context.CancelFunc, error) {
	for {
		if err := turn.Check(ctx); err != nil {
			return nil, nil, err
		}
		l.mu.Lock()
		if !l.muted {
			rec, stop := context.WithCancel(ctx)
			l.cut, l.pending = stop, false
			l.mu.Unlock()
			return rec, stop, nil
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-l.changed:
		}
	}
}

// mark notes that a sound starts or that its words are known, and reports whether
// rec goes on. Once rec has ended, it changes nothing. So whether a mute has cut off
// a sound is certain from then on, even if a callback is still running.
func (l *nativeListener) mark(rec context.Context, starts, resolved bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rec.Err() != nil {
		return false
	}
	l.pending = (l.pending || starts) && !resolved
	return true
}

func (l *nativeListener) unresolved() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pending
}

// record listens until rec ends. It returns nil if that was because of a mute.
func (l *nativeListener) record(ctx, rec context.Context, stop context.CancelFunc) error {
	in, err := l.lookup(rec)
	// That can take seconds. Permission can have ended, or the person muted.
	if over := turn.Check(ctx); over != nil {
		return over
	}
	switch {
	case err != nil && err == rec.Err():
		return nil
	case err != nil:
		return err
	case in != l.in || in.ID == "":
		return errNativeMicChanged
	case rec.Err() != nil:
		return nil
	}

	l.show(nativeMic{State: nativeMicStarting})
	levels := make(chan float64, 1) // the newest that was not shown yet
	done := make(chan struct{})
	// These belong to the listener until done is closed.
	var refused, failed error
	go func() {
		defer close(done)
		defer stop() // whatever comes after this is late
		if rec.Err() != nil {
			return // muted by show
		}
		err := l.listen(rec, l.transcriber, func(e voice.Event) {
			if !l.mark(rec, e.Onset, false) {
				return
			}
			if refused = turn.Check(ctx); refused != nil {
				l.session.Stop() // the recorder can take a while to exit
				l.mark(rec, false, true)
				stop()
				return
			}
			// A mute can have come during the check. Then these words are lost too.
			if !l.mark(rec, false, e.Final != "" || e.Dropped) {
				return
			}
			switch {
			case e.Onset:
				if e.Joined {
					l.session.JoinedOnset()
				} else {
					l.session.Onset()
				}
			case e.Partial != "":
				l.session.Partial(e.Partial)
			case e.Final != "":
				l.session.Final(e.Final)
			case e.Dropped:
				if e.TooLong {
					l.abandon()
				} else {
					l.session.Final("")
				}
			default:
				select {
				case <-levels:
				default:
				}
				levels <- e.Level // never waits, since nothing else sends
			}
		})
		if err == nil {
			failed = errNativeMicEnded
		} else if err != rec.Err() {
			failed = err // even if the person muted at the same moment
		}
	}()

	over, closing, heard := ctx.Done(), rec.Done(), (<-chan float64)(levels)
	for ended := false; !ended; {
		select {
		case <-over:
			l.session.Stop() // without waiting for the recorder
			over = nil
		case <-closing:
			if ctx.Err() == nil && l.unresolved() { // or else over sees to it
				l.session.Stop()
			}
			l.show(nativeMic{State: nativeMicStopping})
			closing, heard = nil, nil
		case level := <-heard:
			if rec.Err() == nil {
				l.show(nativeMic{State: nativeMicOn, Level: level})
			}
		case <-done:
			ended = true
		}
	}
	if errors.Is(failed, voice.ErrStillOn) { // more important than why it was to close
		l.show(nativeMic{State: nativeMicUnsure})
		return failed
	}
	l.show(nativeMic{})
	if refused != nil {
		return refused
	}
	if err := turn.Check(ctx); err != nil {
		return err
	}
	if failed != nil {
		return failed
	}
	if l.unresolved() {
		l.abandon() // again, because the next words count only from here on
	}
	return nil
}

// abandon is for a sound whose words will never come. They may have been a Stop, so
// all work ends, and the last search is forgotten. The session's Stop also ignores the
// next final words, because they can be from before it. Here nothing from before
// can follow, so empty ones take their place. Otherwise the person's next request
// would be lost as well.
func (l *nativeListener) abandon() {
	l.session.Stop()
	l.session.Final("")
}

func nativeSentence(err error) string {
	text := err.Error()
	return strings.ToUpper(text[:1]) + strings.TrimSuffix(text[1:], ".") + "."
}
