// Package suspend tells how long the computer has been asleep. On Linux,
// Go's timers, context deadlines and time.Since all stand still meanwhile, so
// to them a night asleep looks like no time at all.
package suspend

import (
	"errors"
	"time"
)

// A Clock returns how long the computer has been asleep in total. Only the
// difference between two readings means anything. A reading can be up to 10
// milliseconds too high, but not too low. After an error nobody knows whether it
// slept, so assume that it did.
//
// Goroutines that share a Watch also share its Clock, which then must allow
// concurrent calls. System does.
type Clock func() (time.Duration, error)

// A Watch measures sleep from a moment on. It never changes, so any number of
// goroutines can use one if its Clock allows concurrent calls. It has no timer
// and wakes nobody: ask it right before relying on anything from before.
//
// For a limit in real time, add Asleep to the time.Since of the same moment.
type Watch struct {
	clock Clock
	start time.Duration
}

var errBackwards = errors.New("the clock for time asleep went backwards")

// Start begins to measure now.
func Start(c Clock) (Watch, error) {
	start, err := c()
	return Watch{c, start}, err
}

// Asleep returns how long the computer has slept since Start. Reading it
// takes a moment, so it can be off by up to 10 milliseconds either way. If the
// clock went back by more than that, it returns an error.
func (w Watch) Asleep() (time.Duration, error) {
	now, err := w.clock()
	if err != nil {
		return 0, err
	}
	if now < w.start-maxRead {
		return 0, errBackwards
	}
	return max(0, now-w.start), nil
}

// maxRead is how long one reading of a Clock may take, and so how far off it can
// be. The comments above give it as a number.
const maxRead = 10 * time.Millisecond
