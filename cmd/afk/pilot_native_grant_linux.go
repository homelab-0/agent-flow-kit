package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	grantTime  = 30 * time.Minute // awake and asleep together
	grantSleep = time.Second      // asleep in total. This much ends it at once
)

var errGrantSlept = errors.New("The computer slept, so the session ended. Mic off. Press Start for a new one.")

// grant is what one press on Start allows, and for how long. It is a context, but
// the deadline of a context stands still while the computer sleeps. Whoever starts
// one must
//
//   - run watch until it returns, or a wait can outlast a sleep,
//   - call end once the session is over, whatever ended it,
//   - derive the context of everything that the session does from it, and never detach
//     one with context.WithoutCancel, and
//   - call granted right before relying on a press or a result, and after anything
//     that can take a while.
//
// Its check can run while a pipe is locked for writing, so it only cancels. A check that
// closed the browser would wait for itself. Leave that to someone who waits for Done.
type grant struct {
	context.Context
	end    context.CancelCauseFunc // the first reason counts
	began  time.Time
	asleep suspend.Watch
}

type grantKey struct{}

// newGrant starts one now. Without a working clock there is none. A nil clock is the
// computer's own. Any other must allow concurrent calls. The hold, the check and all
// other values of parent still count.
func newGrant(parent context.Context, clock suspend.Clock) (*grant, error) {
	if clock == nil {
		clock = suspend.System
	}
	asleep, err := suspend.Start(clock)
	if err != nil {
		return nil, fmt.Errorf("Pilot can't start, because it can't tell whether the computer sleeps: %w", err)
	}
	g := &grant{began: time.Now(), asleep: asleep}
	timed, stop := context.WithTimeout(parent, grantTime)
	ctx, end := context.WithCancelCause(timed)
	// Whatever waits for speech to end asks again afterwards. That includes each
	// command to the browser.
	ctx = turn.WithCheck(ctx, func() error { return granted(g) })
	g.Context = context.WithValue(ctx, grantKey{}, g)
	g.end = func(why error) { end(why); stop() }
	return g, nil
}

// grantOf finds the grant that ctx was made from, if any.
func grantOf(ctx context.Context) *grant {
	g, _ := ctx.Value(grantKey{}).(*grant)
	return g
}

// look returns the time left, or why the grant is over. If it only finds that out now,
// it also cancels every context made from the grant before it returns. It takes no lock
// of a caller, so it can be used while holding one.
func (g *grant) look() (left time.Duration, over error) {
	if g.Err() == nil {
		slept, err := g.asleep.Asleep()
		left = grantTime - time.Since(g.began) - slept
		switch {
		case err != nil:
			g.end(fmt.Errorf("The session ended, because Pilot can't tell whether the computer slept. Mic off. %w", err))
		case slept >= grantSleep:
			g.end(errGrantSlept)
		case left <= 0:
			g.end(context.DeadlineExceeded)
		}
	}
	return left, context.Cause(g)
}

// watch ends the grant soon after it is over if nothing else asks, such as during a
// hold. It returns once the grant has ended. A timer goes on where it was when the
// computer wakes up, so this takes up to a second, and is no reason to leave out granted.
func (g *grant) watch() {
	for left, over := g.look(); over == nil; left, over = g.look() {
		select {
		case <-g.Done():
		case <-time.After(min(left, time.Second)):
		}
	}
}

// granted returns nil if ctx still counts at this very moment. Otherwise it says why its
// grant is over, and ctx has ended too. A ctx that was not made from a grant only has to
// be alive. The checks that others have added are up to turn.Check.
func granted(ctx context.Context) error {
	if g := grantOf(ctx); g != nil {
		if _, over := g.look(); over != nil {
			return over
		}
	}
	return ctx.Err()
}
