package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

var nativeHeadset = voice.Input{ID: "headset", Name: "Desk headset"}

// nativeStandIn is a nativeListener without a microphone. It is also the session,
// unless a test has another one. One log has all that happens, in order.
type nativeStandIn struct {
	*nativeListener
	result chan error
	linger bool // recorders exit only when the test says so

	mu   sync.Mutex
	log  []string
	runs []*nativeRecording
}

type nativeRecording struct {
	ctx  context.Context
	emit func(voice.Event)
	end  chan error
}

func standIn(session nativeTurns) *nativeStandIn {
	f := &nativeStandIn{result: make(chan error, 1)}
	if session == nil {
		session = f
	}
	f.nativeListener = newNativeListener(nativeHeadset, nil, session, func(m nativeMic) {
		switch m.State {
		case nativeMicOn:
			f.note(fmt.Sprint("on ", m.Level))
		default:
			f.note([]string{nativeMicOff: "off", nativeMicStarting: "starting", nativeMicStopping: "stopping"}[m.State])
		}
	})
	f.lookup = func(context.Context) (voice.Input, error) { f.note("lookup"); return nativeHeadset, nil }
	f.listen = func(ctx context.Context, _ voice.Transcriber, emit func(voice.Event)) error {
		r := &nativeRecording{ctx, emit, make(chan error, 1)}
		f.mu.Lock()
		f.runs, f.log = append(f.runs, r), append(f.log, "record")
		f.mu.Unlock()
		ended := ctx.Done()
		if f.linger {
			ended = nil
		}
		select {
		case err := <-r.end:
			return err
		case <-ended:
			return ctx.Err()
		}
	}
	return f
}

func (f *nativeStandIn) note(s string) { f.mu.Lock(); defer f.mu.Unlock(); f.log = append(f.log, s) }

func (f *nativeStandIn) Onset()           { f.note("onset") }
func (f *nativeStandIn) JoinedOnset()     { f.note("joined") }
func (f *nativeStandIn) Partial(s string) { f.note("partial " + s) }
func (f *nativeStandIn) Final(s string)   { f.note("final <" + s + ">") }
func (f *nativeStandIn) Stop()            { f.note("stop") }

// start runs f and returns its first recording.
func (f *nativeStandIn) start(t *testing.T, ctx context.Context) *nativeRecording {
	t.Helper()
	go func() { f.result <- f.Run(ctx) }()
	f.expect(t, "lookup, starting, record")
	return f.newest()
}

func (f *nativeStandIn) newest() *nativeRecording {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[len(f.runs)-1]
}

// logged returns what happened since the last time.
func (f *nativeStandIn) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	log := strings.Join(f.log, ", ")
	f.log = nil
	return log
}

func (f *nativeStandIn) expect(t *testing.T, want string) {
	t.Helper()
	synctest.Wait()
	if got := f.logged(); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// ended expects Run to have returned this error.
func (f *nativeStandIn) ended(t *testing.T, want error) {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-f.result:
		if err != want {
			t.Fatalf("got %v, want %v", err, want)
		}
	default:
		t.Fatal("still running")
	}
}

var (
	soundStarts  = voice.Event{Onset: true}
	soundGoesOn  = voice.Event{Onset: true, Joined: true}
	soundIsNoise = voice.Event{Dropped: true}
	soundTooLong = voice.Event{Dropped: true, TooLong: true}
)

func TestPilotNativeListenEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := standIn(nil)
		r := f.start(t, t.Context())
		for _, step := range []struct {
			event voice.Event
			want  string
		}{
			{soundStarts, "onset"},
			{voice.Event{Partial: "open"}, "partial open"},
			{soundGoesOn, "joined"},
			{voice.Event{Partial: "Google"}, "partial Google"},
			{voice.Event{Final: "open Google"}, "final <open Google>"},
			{soundStarts, "onset"},
			{soundIsNoise, "final <>"},
			{soundStarts, "onset"},
			{soundTooLong, "stop, final <>"},
			{soundStarts, "onset"},
			{soundStarts, "onset"}, // replaces the one before
			{voice.Event{Final: "stop"}, "final <stop>"},
		} {
			// The session has it as soon as the callback returns.
			if r.emit(step.event); f.logged() != step.want {
				t.Errorf("%+v did not give %q", step.event, step.want)
			}
		}
		r.emit(voice.Event{Level: 0.5})
		f.expect(t, "on 0.5")
		r.emit(voice.Event{})
		f.expect(t, "on 0")
	})
}

// A panel that is slow to draw delays no sound and no Stop, and skips old levels.
func TestPilotNativeListenSlowPanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := standIn(nil)
		show, drawn := f.show, make(chan struct{})
		f.show = func(m nativeMic) {
			if show(m); m.State == nativeMicOn {
				<-drawn
			}
		}
		r := f.start(t, t.Context())
		r.emit(voice.Event{Level: 0.1})
		f.expect(t, "on 0.1")
		for _, level := range []float64{0.2, 0.3, 0.4} {
			r.emit(voice.Event{Level: level})
		}
		r.emit(soundStarts)
		r.emit(voice.Event{Final: "stop"})
		f.expect(t, "onset, final <stop>")
		close(drawn)
		f.expect(t, "on 0.4")
	})
}

func TestPilotNativeListenMute(t *testing.T) {
	const lost = "stop, final <>"
	for name, tc := range map[string]struct {
		heard []voice.Event
		want  string // for the session, once the recorder has exited
	}{
		"silence":        {nil, ""},
		"a level":        {[]voice.Event{{Level: 0}}, ""},
		"words":          {[]voice.Event{soundStarts, {Final: "open Google"}}, ""},
		"noise":          {[]voice.Event{soundStarts, soundIsNoise}, ""},
		"too long":       {[]voice.Event{soundStarts, soundTooLong}, ""},
		"a sound":        {[]voice.Event{soundStarts}, lost},
		"first words":    {[]voice.Event{soundStarts, {Partial: "st"}, {Level: 1}}, lost},
		"joined":         {[]voice.Event{soundStarts, soundGoesOn}, lost},
		"replaced":       {[]voice.Event{soundStarts, soundStarts}, lost},
		"after a noise":  {[]voice.Event{soundStarts, soundIsNoise, soundStarts}, lost},
		"after too long": {[]voice.Event{soundStarts, soundTooLong, soundStarts}, lost},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := standIn(nil)
				f.linger = true
				r := f.start(t, t.Context())
				for _, e := range tc.heard {
					r.emit(e)
				}
				synctest.Wait()
				f.logged()

				f.SetMuted(true)
				if r.ctx.Err() == nil {
					t.Fatal("the recorder goes on")
				}
				now := "stopping" // not off yet
				if tc.want == lost {
					now = "stop, stopping" // without waiting for the recorder
				}
				f.expect(t, now)
				late := func() {
					for _, e := range []voice.Event{soundStarts, {Partial: "stop"}, {Final: "open Google"}, soundTooLong, {Level: 1}} {
						r.emit(e)
					}
				}
				late()
				time.Sleep(time.Minute)
				f.expect(t, "")
				r.end <- r.ctx.Err()
				f.expect(t, strings.TrimSuffix("off, "+tc.want, ", "))

				f.SetMuted(true)
				time.Sleep(time.Hour)
				f.expect(t, "") // no lookup and no recorder while muted
				f.SetMuted(false)
				f.expect(t, "lookup, starting, record")
				late() // from the old recorder
				f.expect(t, "")
				f.newest().emit(soundStarts)
				f.expect(t, "onset")
				f.newest().end <- nil
			})
		})
	}
}

// Whatever happens to the input while it is closed, only the same one opens again.
func TestPilotNativeListenInput(t *testing.T) {
	broken := errors.New("no list")
	for name, tc := range map[string]struct {
		in        voice.Input
		err, want error
	}{
		"another ID":   {voice.Input{ID: "webcam", Name: nativeHeadset.Name}, nil, errNativeMicChanged},
		"another name": {voice.Input{ID: nativeHeadset.ID, Name: "Webcam"}, nil, errNativeMicChanged},
		"none":         {voice.Input{}, nil, errNativeMicChanged},
		"no answer":    {nativeHeadset, broken, broken},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				changed := func(context.Context) (voice.Input, error) { return tc.in, tc.err }
				f := standIn(nil)
				f.lookup = changed
				go func() { f.result <- f.Run(t.Context()) }()
				f.ended(t, tc.want)
				f.expect(t, "stop, final <>")

				f = standIn(nil)
				f.start(t, t.Context())
				f.SetMuted(true)
				f.expect(t, "stopping, off")
				f.lookup = changed
				f.SetMuted(false)
				f.ended(t, tc.want)
				f.expect(t, "stop, final <>")
			})
		})
	}
	synctest.Test(t, func(t *testing.T) { // consent for nothing
		f := standIn(nil)
		f.in = voice.Input{}
		f.lookup = func(context.Context) (voice.Input, error) { return f.in, nil }
		go func() { f.result <- f.Run(t.Context()) }()
		f.ended(t, errNativeMicChanged)
	})
}

// A lookup that is slow, and ignores its context, answers for a time that is over.
func TestPilotNativeListenSlowLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var refusal error
		ctx, cancel := context.WithCancel(turn.WithCheck(t.Context(), func() error { mu.Lock(); defer mu.Unlock(); return refusal }))
		slow := func() (*nativeStandIn, chan voice.Input) {
			f, answer := standIn(nil), make(chan voice.Input)
			f.lookup = func(ctx context.Context) (voice.Input, error) {
				f.note("lookup")
				in := <-answer
				return in, nil
			}
			go func() { f.result <- f.Run(ctx) }()
			f.expect(t, "lookup")
			return f, answer
		}

		f, answer := slow()
		f.SetMuted(true)
		answer <- nativeHeadset
		f.expect(t, "") // still muted
		f.SetMuted(false)
		f.expect(t, "lookup")
		f.SetMuted(true)
		f.SetMuted(false)
		answer <- nativeHeadset // may be from before the mute
		f.expect(t, "lookup")
		answer <- nativeHeadset
		f.expect(t, "starting, record")
		f.newest().end <- nil
		f.ended(t, errNativeMicEnded)

		f, answer = slow()
		f.SetMuted(true)
		answer <- voice.Input{ID: "webcam"} // a mute doesn't hide it
		f.ended(t, errNativeMicChanged)

		f, answer = slow()
		mu.Lock()
		refusal = errors.New("permission ended")
		mu.Unlock()
		answer <- nativeHeadset
		f.ended(t, refusal)
		f.expect(t, "stop, final <>")
		mu.Lock()
		refusal = nil
		mu.Unlock()

		f, answer = slow()
		cancel()
		answer <- nativeHeadset
		f.ended(t, context.Canceled)
		f.expect(t, "stop, final <>")
	})
}

// The microphone is marked before anything can open it. A mute at that moment, or
// before Run, still counts.
func TestPilotNativeListenMutedAtStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		f := standIn(nil)
		show := f.show
		f.show = func(m nativeMic) {
			if show(m); m.State == nativeMicStarting {
				f.SetMuted(true)
			}
		}
		f.SetMuted(true)
		go func() { f.result <- f.Run(ctx) }()
		f.expect(t, "")
		f.SetMuted(false)
		synctest.Wait()
		if log := strings.Replace(f.logged(), "stopping, ", "", 1); log != "lookup, starting, off" {
			t.Fatal(log)
		}
		cancel()
		f.ended(t, context.Canceled)
		f.expect(t, "stop, final <>")
	})
}

func TestPilotNativeListenFailure(t *testing.T) {
	broken := errors.New("unplugged")
	hidden := errors.Join(context.Canceled, broken)
	for name, tc := range map[string]struct{ err, want error }{
		"an error":         {broken, broken},
		"no error":         {nil, errNativeMicEnded},
		"a hidden error":   {hidden, hidden},
		"an early timeout": {context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		for _, mute := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", muted ", mute), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := standIn(nil)
					f.linger = true
					r := f.start(t, t.Context())
					if mute {
						f.SetMuted(true)
						f.expect(t, "stopping")
					}
					r.end <- tc.err
					f.SetMuted(false) // is no reason to try again
					f.ended(t, tc.want)
					if log := strings.TrimPrefix(f.logged(), "stopping, "); log != "off, stop, final <>" {
						t.Fatal(log)
					}
					r.emit(soundStarts)
					r.emit(voice.Event{Final: "open Google"})
					f.SetMuted(true)
					f.SetMuted(false)
					f.expect(t, "")
				})
			})
		}
	}
	// It ended by itself, whatever it says, so it doesn't start again.
	synctest.Test(t, func(t *testing.T) {
		f := standIn(nil)
		f.start(t, t.Context()).end <- context.Canceled
		f.ended(t, context.Canceled)
	})
}

// Work ends at once, not when the recorder has exited. Run waits for that.
func TestPilotNativeListenEnd(t *testing.T) {
	refusal := errors.New("permission ended")
	for name, tc := range map[string]struct {
		end  func(cancel func(), refuse func(), r *nativeRecording)
		want error
	}{
		"cancelled": {func(cancel, _ func(), _ *nativeRecording) { cancel() }, context.Canceled},
		"deadline":  {func(_, _ func(), _ *nativeRecording) { time.Sleep(time.Hour) }, context.DeadlineExceeded},
		"refused": {func(_, refuse func(), r *nativeRecording) {
			refuse()
			r.emit(voice.Event{Final: "open Google"})
		}, refusal},
	} {
		for _, muted := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", muted ", muted), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
					defer cancel()
					var refused error // only the test and the callbacks that it calls use it
					var mu sync.Mutex
					ctx = turn.WithCheck(ctx, func() error { mu.Lock(); defer mu.Unlock(); return refused })
					refuse := func() { mu.Lock(); defer mu.Unlock(); refused = refusal }
					f := standIn(nil)
					f.linger = true
					r := f.start(t, ctx)
					r.emit(soundStarts)
					f.expect(t, "onset")
					if muted { // but the recorder has not exited
						f.SetMuted(true)
						f.expect(t, "stop, stopping")
					}
					tc.end(cancel, refuse, r)
					synctest.Wait()
					log := f.logged()
					if stops := strings.Count(log, "stop") - strings.Count(log, "stopping"); stops != 1 && !(muted && tc.want == refusal) {
						t.Fatalf("no prompt stop: %q", log)
					}
					if strings.Contains(log, "final") || strings.Contains(log, "off") || r.ctx.Err() == nil {
						t.Fatal(log)
					}
					r.emit(voice.Event{Final: "open Google"})
					f.expect(t, "")
					r.end <- r.ctx.Err()
					f.ended(t, tc.want)
					f.expect(t, "off, stop, final <>")
				})
			})
		}
	}
	synctest.Test(t, func(t *testing.T) { // while muted, or before anything starts
		ctx, cancel := context.WithCancel(t.Context())
		f := standIn(nil)
		f.start(t, ctx)
		f.SetMuted(true)
		f.expect(t, "stopping, off")
		cancel()
		f.ended(t, context.Canceled)
		f.expect(t, "stop, final <>")
		f = standIn(nil)
		go func() { f.result <- f.Run(ctx) }()
		f.ended(t, context.Canceled)
		f.expect(t, "stop, final <>")
	})
}
