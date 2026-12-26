package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// A grant only adds a limit. Whatever already applies to its parent still does.
func TestPilotNativeGrantKeepsItsParent(t *testing.T) {
	type key struct{}
	refused := errors.New("refused")
	synctest.Test(t, func(t *testing.T) {
		var outer error
		asked := 0
		parent := context.WithValue(t.Context(), key{}, "command")
		parent = turn.WithCheck(parent, func() error { asked++; return outer })
		parent, hold := turn.New(parent)
		parent, cancel := context.WithCancelCause(parent)
		g, clock := newTestGrant(t, parent)
		if g.Value(key{}) != "command" || grantOf(g) != g || grantOf(parent) != nil {
			t.Error("lost a value")
		}
		if err := turn.Wait(g); err != nil || asked != 1 {
			t.Error(err, asked)
		}
		// Its refusal is final for a request, but not for the grant.
		outer = refused
		if turn.Submit(g) != refused || !hold.Unsent() || granted(g) != nil {
			t.Error("the outer check does not count, or ended the grant")
		}
		outer = nil
		hold.Set(true)
		ctx, stop := context.WithTimeout(g, time.Second)
		defer stop()
		if err := turn.Submit(ctx); err != context.DeadlineExceeded || !hold.Unsent() || granted(g) != nil {
			t.Error("the hold does not count, or a turn ended the grant:", err)
		}
		if granted(ctx) != context.DeadlineExceeded {
			t.Error("a turn that is over still counts")
		}
		cancel(refused)
		clock.sleep(time.Hour) // later, so not the reason
		if granted(g) != refused || turn.Check(g) != context.Canceled {
			t.Error("outlived its parent:", context.Cause(g))
		}
		// Without a grant, a context only has to be alive.
		if granted(t.Context()) != nil || granted(parent) != context.Canceled {
			t.Error("asked for a grant")
		}
	})
}

// Only sleep needs the watch. While awake, the context itself ends a wait in time.
func TestPilotNativeGrantExpiresUnwatched(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, _ := newTestGrant(t, t.Context())
		ctx, hold := turn.New(g)
		hold.Set(true)
		began := time.Now()
		if err := turn.Submit(ctx); err != ctx.Err() || context.Cause(ctx) != context.DeadlineExceeded || time.Since(began) != grantTime {
			t.Errorf("%v after %v", err, time.Since(began))
		}
	})
}

// A press asks with the panel locked, and a command with its pipe locked. What the end
// sets off can need the same lock, but nobody waits for it.
func TestPilotNativeGrantAsksUnderALock(t *testing.T) {
	g, clock := newTestGrant(t, t.Context())
	var lock sync.Mutex
	closed := make(chan struct{})
	context.AfterFunc(g, func() {
		lock.Lock()
		defer lock.Unlock()
		close(closed)
	})
	lock.Lock()
	clock.sleep(time.Second)
	asked := make(chan error, 1)
	go func() { asked <- turn.Check(g) }()
	select {
	case err := <-asked:
		if err != context.Canceled || granted(g) != errGrantSlept {
			t.Error(err, granted(g))
		}
	case <-time.After(10 * time.Second):
		t.Error("the check waits for whoever cleans up")
	}
	lock.Unlock()
	<-closed
}

// Whichever way they race, nothing that comes after the sleep counts, and everybody
// hears the same reason.
func TestPilotNativeGrantRace(t *testing.T) {
	for i := range 200 {
		g, clock := newTestGrant(t, t.Context())
		var all sync.WaitGroup
		why := make([]error, 4)
		all.Go(g.watch)
		for j := range why {
			all.Go(func() {
				clock.sleep(time.Second)
				if turn.Submit(g) == nil {
					t.Error("sent after the sleep")
				}
				why[j] = granted(g)
			})
		}
		if i%2 == 0 {
			all.Go(func() { g.end(context.Canceled) })
		}
		all.Wait()
		if why[0] == nil || len(slices.Compact(why)) != 1 || i%2 != 0 && why[0] != errGrantSlept {
			t.Fatal("different reasons:", why)
		}
	}
}

func TestPilotNativeGrantSaysWhy(t *testing.T) {
	g, clock := newTestGrant(t, t.Context())
	clock.fail(errClock)
	if err := granted(g); err == nil || !strings.Contains(err.Error(), "can't tell whether the computer slept") || !strings.Contains(err.Error(), errClock.Error()) {
		t.Error(err)
	}
}

// lateClock changes right before one of its readings, so that a grant can end between two
// questions. Only one goroutine may ask it.
type lateClock struct {
	sleeper
	asked, at int // the reading that starts the grant is the first
	change    func(*sleeper)
}

func (c *lateClock) read() (time.Duration, error) {
	if c.asked++; c.asked == c.at {
		c.change(&c.sleeper)
	}
	return c.sleeper.read()
}

func newLateGrant(t *testing.T, at int, change func(*sleeper)) (*grant, *lateClock) {
	t.Helper()
	clock := &lateClock{at: at, change: change}
	g, err := newGrant(t.Context(), clock.read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.end(context.Canceled) })
	return g, clock
}

// lateEnds are what a reading can find out half a second before the time is up.
var lateEnds = []struct {
	name string
	do   func(*sleeper)
	want error
}{
	{"slept", func(c *sleeper) { c.sleep(time.Second) }, errGrantSlept},
	{"no clock", func(c *sleeper) { c.fail(errClock) }, errClock},
	{"expired", func(c *sleeper) { c.sleep(999 * ms) }, context.DeadlineExceeded},
}

// A grant that was made from another one ends with it, and for the same reason, although
// its own clock knows nothing of that.
func TestPilotNativeGrantOuterReason(t *testing.T) {
	for _, end := range lateEnds {
		for _, a := range nativeActions {
			t.Run(end.name+"/"+a.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					outer, clock := newTestGrant(t, t.Context())
					g, _ := newTestGrant(t, outer)
					d := new(inertDriver)
					b := openInert(t, g, d)
					time.Sleep(grantTime - 500*ms)
					end.do(clock)
					ctx, hold := heldTurn(g)
					err := a.run(b, ctx)
					if !errors.Is(err, end.want) || err != granted(outer) || err != granted(g) {
						t.Errorf("%v, but the outer one ended with %v", err, granted(outer))
					}
					if len(d.calls) != 0 || !hold.Unsent() {
						t.Errorf("called %q, unsent %v", d.calls, hold.Unsent())
					}
				})
			})
		}
	}
}

// What refused first is what the caller hears, even if the grant ends right after it. A
// refusal also stays one if the same question would be answered with yes by now.
func TestPilotNativeGrantKeepsAnEarlierReason(t *testing.T) {
	for _, tc := range []struct {
		name string
		// refuse is asked after the grant has allowed the request. end is that of the turn.
		refuse func(g *grant, clock *sleeper, end context.CancelCauseFunc) error
		want   error
	}{
		{"another check, then slept", func(_ *grant, c *sleeper, _ context.CancelCauseFunc) error {
			c.sleep(time.Second)
			return browser.ErrBlocked
		}, browser.ErrBlocked},
		{"end of the turn, then slept", func(_ *grant, c *sleeper, end context.CancelCauseFunc) error {
			end(nil)
			c.sleep(time.Second)
			return nil
		}, context.Canceled},
		{"end of the turn, then of the grant", func(g *grant, _ *sleeper, end context.CancelCauseFunc) error {
			end(nil)
			g.end(errGrantSlept)
			return nil
		}, context.Canceled},
		{"end of the turn with a cause", func(_ *grant, _ *sleeper, end context.CancelCauseFunc) error {
			end(errClock)
			return nil
		}, context.Canceled},
		{"time of the turn, then slept", func(_ *grant, c *sleeper, _ context.CancelCauseFunc) error {
			time.Sleep(2 * time.Minute)
			c.sleep(time.Second)
			return nil
		}, context.DeadlineExceeded},
	} {
		for _, a := range nativeActions {
			t.Run(tc.name+"/"+a.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g, clock := newTestGrant(t, t.Context())
					d := new(inertDriver)
					b := openInert(t, g, d)
					timed, stop := context.WithTimeout(g, time.Minute)
					defer stop()
					ctx, end := context.WithCancelCause(timed)
					asked := 0
					ctx, hold := heldTurn(turn.WithCheck(ctx, func() error {
						if asked++; asked > 1 {
							return nil
						}
						return tc.refuse(g, clock, end)
					}))
					if err := a.run(b, ctx); err != tc.want || asked != 1 {
						t.Errorf("%v, want %v, asked %d times", err, tc.want, asked)
					}
					if len(d.calls) != 0 || !hold.Unsent() {
						t.Errorf("called %q, unsent %v", d.calls, hold.Unsent())
					}
				})
			})
		}
	}
}
