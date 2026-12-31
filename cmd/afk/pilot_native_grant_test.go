package main

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// sleeper is the clock of a computer that sleeps when told to. Virtual time stands
// still meanwhile, as Go's timers do. It has slept before.
type sleeper struct {
	mu    sync.Mutex
	slept time.Duration
	err   error
}

func (s *sleeper) read() (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return 8*time.Hour + s.slept, s.err
}

func (s *sleeper) sleep(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slept += d
}

func (s *sleeper) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

var errClock = errors.New("no clock")

const ms = time.Millisecond

// newTestGrant returns a grant that nothing watches, so only a question can notice sleep.
func newTestGrant(t *testing.T, parent context.Context) (*grant, *sleeper) {
	t.Helper()
	clock := new(sleeper)
	g, err := newGrant(parent, clock.read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.end(context.Canceled) })
	return g, clock
}

func TestPilotNativeGrantLimits(t *testing.T) {
	type nap struct{ awake, asleep time.Duration }
	for _, tc := range []struct {
		name string
		naps []nap // with a question after each
		fail error
		why  error // nil while it counts
	}{
		{"awake", []nap{{30*time.Minute - 1, 0}}, nil, nil},
		{"awake too long", []nap{{30 * time.Minute, 0}}, nil, context.DeadlineExceeded},
		{"slept just under a second", []nap{{time.Minute, 999 * ms}}, nil, nil},
		{"slept a second", []nap{{time.Minute, time.Second}}, nil, errGrantSlept},
		{"slept a night", []nap{{0, 8 * time.Hour}}, nil, errGrantSlept},
		{"slept twice, a second in total", []nap{{time.Minute, 500 * ms}, {time.Minute, 500 * ms}}, nil, errGrantSlept},
		{"a short sleep before the end", []nap{{29*time.Minute + 59*time.Second, 999 * ms}}, nil, nil},
		{"a short sleep up to the end", []nap{{29*time.Minute + 59*time.Second + ms, 999 * ms}}, nil, context.DeadlineExceeded},
		{"clock went backwards", []nap{{time.Minute, -time.Second}}, nil, errors.ErrUnsupported}, // any reason
		{"no clock", []nap{{time.Minute, 0}}, errClock, errClock},
	} {
		// Each way to ask must notice by itself.
		for name, ask := range map[string]func(context.Context) error{
			"granted": granted, "check": turn.Check, "wait": turn.Wait, "submit": turn.Submit,
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g, clock := newTestGrant(t, t.Context())
					ctx, stop := context.WithTimeout(g, time.Hour) // as for a turn
					defer stop()
					var err error
					for i, n := range tc.naps {
						if err != nil {
							t.Fatal("over before nap", i, err)
						}
						time.Sleep(n.awake)
						clock.sleep(n.asleep)
						clock.fail(tc.fail)
						err = ask(ctx)
					}
					if (err == nil) != (tc.why == nil) || (ctx.Err() == nil) != (tc.why == nil) {
						t.Fatalf("answered %v, and the context %v", err, ctx.Err())
					}
					why := context.Cause(ctx)
					if tc.why != errors.ErrUnsupported && !errors.Is(why, tc.why) || name == "granted" && err != why {
						t.Errorf("ended with %v, because %v", err, why)
					}
					if tc.why == nil {
						return
					}
					clock.fail(nil) // too late, and so is any other reason
					clock.sleep(-tc.naps[0].asleep)
					g.end(errors.New("another reason"))
					if granted(ctx) != why || ask(ctx) == nil {
						t.Error("it came back as", granted(ctx))
					}
				})
			})
		}
	}
}

func TestPilotNativeGrantNeedsAClock(t *testing.T) {
	clock := &sleeper{err: errClock}
	if g, err := newGrant(t.Context(), clock.read); g != nil || !errors.Is(err, errClock) {
		t.Error(g, err)
	}
	// Without one, it uses the computer's own. Nothing here sleeps.
	g, err := newGrant(t.Context(), nil)
	if runtime.GOOS != "linux" && errors.Is(err, errors.ErrUnsupported) {
		return // this system has none yet
	}
	if err != nil {
		t.Fatal(err)
	}
	defer g.end(context.Canceled)
	if left, over := g.look(); over != nil || left <= grantTime-time.Minute || left > grantTime {
		t.Error(left, over)
	}
}

// A request waits for speech to end, which may never happen. With a watch, every end of
// the permission also ends that wait within a second, and nothing was sent.
func TestPilotNativeGrantEndsAWait(t *testing.T) {
	for _, tc := range []struct {
		name   string
		do     func(g *grant, clock *sleeper, cancel func())
		within time.Duration
		why    error
	}{
		{"slept", func(_ *grant, c *sleeper, _ func()) { c.sleep(time.Second) }, time.Second, errGrantSlept},
		{"slept bit by bit", func(_ *grant, c *sleeper, _ func()) {
			for range 3 {
				c.sleep(300 * ms)
				time.Sleep(time.Minute)
			}
			c.sleep(100 * ms)
		}, 3*time.Minute + time.Second, errGrantSlept},
		{"slept shortly", func(_ *grant, c *sleeper, _ func()) { c.sleep(700 * ms) }, 25*time.Minute - 700*ms, context.DeadlineExceeded},
		{"awake", func(*grant, *sleeper, func()) {}, 25 * time.Minute, context.DeadlineExceeded},
		{"no clock", func(_ *grant, c *sleeper, _ func()) { c.fail(errClock) }, time.Second, errClock},
		{"end", func(g *grant, _ *sleeper, _ func()) { g.end(context.Canceled) }, 0, context.Canceled},
		{"parent", func(_ *grant, _ *sleeper, cancel func()) { cancel() }, 0, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parent, cancel := context.WithCancel(t.Context())
				defer cancel()
				g, clock := newTestGrant(t, parent)
				watched, done := make(chan struct{}), make(chan error, 1)
				go func() { defer close(watched); g.watch() }()
				ctx, hold := turn.New(g)
				hold.Set(true)
				go func() { done <- turn.Submit(ctx) }()
				time.Sleep(5*time.Minute - 300*ms) // off the beat of the watch
				time.Sleep(300 * ms)
				synctest.Wait()
				if len(done) != 0 {
					t.Fatal("did not wait:", <-done)
				}
				began := time.Now()
				tc.do(g, clock, cancel)
				err := <-done
				<-watched
				if took := time.Since(began); took > tc.within || tc.why == context.DeadlineExceeded && took < tc.within {
					t.Errorf("took %v, not %v", took, tc.within)
				}
				if err != ctx.Err() || !errors.Is(granted(ctx), tc.why) || !hold.Unsent() {
					t.Errorf("%v, because %v, unsent %v", err, granted(ctx), hold.Unsent())
				}
			})
		})
	}
}

// The watch may not have come round yet when speech ends. The request asks by itself.
func TestPilotNativeGrantAfterAWait(t *testing.T) {
	for name, wait := range map[string]func(context.Context) error{"wait": turn.Wait, "submit": turn.Submit} {
		for _, slept := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				ctx, hold := turn.New(g)
				hold.Set(true)
				done := make(chan error, 1)
				go func() { done <- wait(ctx) }()
				synctest.Wait()
				if slept {
					clock.sleep(time.Second)
				}
				hold.Set(false)
				if err := <-done; (err != nil) != slept || hold.Unsent() != (slept || name == "wait") {
					t.Errorf("%s, slept %v: %v, unsent %v", name, slept, err, hold.Unsent())
				}
			})
		}
	}
}
