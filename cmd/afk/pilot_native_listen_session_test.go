package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// inertBrowser only notes what it is told. Each action waits for the test.
type inertBrowser struct {
	mu   sync.Mutex
	log  []string
	load chan struct{}
}

func (b *inertBrowser) note(s string) { b.mu.Lock(); defer b.mu.Unlock(); b.log = append(b.log, s) }

func (b *inertBrowser) do(ctx context.Context, action string) error {
	b.note(action)
	select {
	case <-ctx.Done():
		b.note("cancelled")
		return ctx.Err()
	case <-b.load:
	}
	if err := turn.Submit(ctx); err != nil {
		b.note("cancelled")
		return err
	}
	b.note("done")
	return nil
}

func (b *inertBrowser) Home(ctx context.Context) error { return b.do(ctx, "home") }
func (b *inertBrowser) Search(ctx context.Context, q string) ([]string, error) {
	return []string{"Cable", "Radio"}, b.do(ctx, "search "+q)
}
func (b *inertBrowser) Open(ctx context.Context, _ int) error { return b.do(ctx, "open") }

func (b *inertBrowser) expect(t *testing.T, want string) {
	t.Helper()
	synctest.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	if got := strings.Join(b.log, ", "); got != want {
		t.Fatalf("the browser did %q, want %q", got, want)
	}
	b.log = nil
}

// The public session keeps, drops and accepts exactly the right work.
func TestPilotNativeListenSession(t *testing.T) {
	type conversation struct {
		*nativeStandIn
		*inertBrowser
		session *live.Session
		cancel  context.CancelFunc
	}
	say := func(c conversation, events ...voice.Event) {
		for _, e := range events {
			c.newest().emit(e)
		}
		synctest.Wait()
	}
	request := voice.Event{Final: "Open Google."}
	mute := func(c conversation) { c.SetMuted(true); synctest.Wait(); c.SetMuted(false); synctest.Wait() }
	for name, tc := range map[string]struct {
		during func(conversation) // while the browser opens Google
		want   string             // from the browser, before the page has loaded
		over   bool               // the microphone is gone, so no next request
	}{
		"noise":               {func(c conversation) { say(c, soundStarts, soundIsNoise) }, "", false},
		"mute in silence":     {mute, "", false},
		"mute after noise":    {func(c conversation) { say(c, soundStarts, soundIsNoise); mute(c) }, "", false},
		"too long":            {func(c conversation) { say(c, soundStarts, soundTooLong) }, "cancelled", false},
		"too long, joined":    {func(c conversation) { say(c, soundStarts, soundGoesOn, soundTooLong) }, "cancelled", false},
		"mute during a sound": {func(c conversation) { say(c, soundStarts); mute(c) }, "cancelled", false},
		"replaced sound":      {func(c conversation) { say(c, soundStarts, soundStarts, soundIsNoise) }, "cancelled", false},
		"joined noise":        {func(c conversation) { say(c, soundStarts, soundGoesOn, soundIsNoise) }, "", false},
		"spoken stop":         {func(c conversation) { say(c, soundStarts, voice.Event{Partial: "Stop."}, voice.Event{Final: "Stop."}) }, "cancelled", false},
		// Those words can be from before the Stop.
		"stop key during words": {func(c conversation) { say(c, soundStarts); c.session.Stop(); say(c, request) }, "cancelled", false},
		// They will never come, so the next ones count.
		"stop key, then mute":     {func(c conversation) { say(c, soundStarts); c.session.Stop(); mute(c) }, "cancelled", false},
		"stop key, then too long": {func(c conversation) { say(c, soundStarts); c.session.Stop(); say(c, soundTooLong) }, "cancelled", false},
		"unplugged": {func(c conversation) {
			c.newest().end <- errors.New("unplugged")
			synctest.Wait()
			say(c, soundStarts, request) // late
		}, "cancelled", true},
		"quit": {func(c conversation) { c.cancel(); synctest.Wait(); say(c, soundStarts, request) }, "cancelled", true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &inertBrowser{load: make(chan struct{})}
				// It outlives the listener here, so only the listener can end its work.
				s := live.New(t.Context(), live.Options{Browser: b})
				defer s.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c := conversation{standIn(s), b, s, cancel}
				c.start(t, ctx)
				say(c, soundStarts, voice.Event{Partial: "Open"}, request)
				b.expect(t, "home")
				tc.during(c)
				b.expect(t, tc.want)
				if tc.want == "" {
					b.load <- struct{}{}
					b.expect(t, "done")
				}
				if tc.over {
					return
				}
				say(c, soundStarts, request)
				b.expect(t, "home")
				b.load <- struct{}{}
				b.expect(t, "done")
			})
		})
	}
}

// Mutes, sounds and the end come at any time, from several goroutines. Run this with
// the race detector.
func TestPilotNativeListenRaces(t *testing.T) {
	broken := errors.New("unplugged")
	for round := range 40 {
		b := &inertBrowser{load: make(chan struct{})}
		s := live.New(t.Context(), live.Options{Browser: b})
		var open, last atomic.Int32
		started := make(chan struct{})
		start := sync.OnceFunc(func() { close(started) })
		l := newNativeListener(nativeHeadset, nil, s, func(m nativeMic) {
			if m.State == nativeMicOff && open.Load() != 0 {
				t.Error("off with a recorder open")
			}
			last.Store(int32(m.State))
		})
		l.lookup = func(context.Context) (voice.Input, error) { return nativeHeadset, nil }
		l.listen = func(ctx context.Context, _ voice.Transcriber, emit func(voice.Event)) error {
			if open.Add(1) != 1 {
				t.Error("two recorders")
			}
			defer open.Add(-1)
			start()
			if s := nativeMicState(last.Load()); s != nativeMicStarting && s != nativeMicStopping {
				t.Error("opened without a mark", s)
			}
			for i := 0; ctx.Err() == nil; i++ {
				emit([]voice.Event{{Level: 0.5}, soundStarts, {Partial: "Open"}, soundGoesOn, raceEnd(i)}[i%5])
			}
			if round%4 == 0 {
				return broken // at the same moment as the mute
			}
			return ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- l.Run(ctx) }()
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				for i := range 50 {
					l.SetMuted(i%2 == 0)
				}
			})
		}
		wg.Go(func() {
			for range 10 {
				s.Stop()
			}
		})
		wg.Wait()
		l.SetMuted(false)
		<-started // if it wasn't already
		l.SetMuted(true)
		want := broken
		if round%4 != 0 {
			cancel()
			want = context.Canceled
		}
		if err := <-result; err != want {
			t.Errorf("round %d: %v", round, err)
		}
		if open.Load() != 0 || nativeMicState(last.Load()) != nativeMicOff {
			t.Error("not closed")
		}
		cancel()
		s.Close()
	}
}

func raceEnd(i int) voice.Event {
	if i%2 == 0 {
		return voice.Event{Final: "Open Google."}
	}
	return soundTooLong
}
