package host

import (
	"context"
	"time"
)

// Watcher reads the plans' usage on a schedule, and again shortly before
// and after each reset a CLI reported, so the usage history has a
// reading near the end of every window. It reads only what AFK reads
// anyway (each CLI's status command, the vendor lookups that are on),
// never by sending a prompt.
type Watcher struct {
	// Every is the time between readings; 0 turns the watcher off.
	Every time.Duration
	// Read reads the plans once, keeps what it read, and returns the
	// resets the CLIs reported.
	Read func(ctx context.Context) ([]time.Time, error)
	Bus  *Bus
	Log  func(format string, a ...any)
	Now  func() time.Time
}

// Before and After are how long before and after a reset the watcher
// reads again.
const (
	Before = 2 * time.Minute
	After  = time.Minute
)

// Run reads until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	if w.Every <= 0 || w.Read == nil {
		return
	}
	now := w.Now
	if now == nil {
		now = time.Now
	}
	for {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		resets, err := w.Read(rctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil && w.Log != nil {
			w.Log("usage: %v", err)
		}
		if err == nil && w.Bus != nil {
			w.Bus.Publish(PlansChanged, "", nil)
		}
		wait := NextRead(now(), w.Every, resets)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// NextRead is how long to wait before the next reading: every, or less
// when a reset falls before that, so there is a reading Before it and
// one After it. It is never under 30 seconds.
func NextRead(now time.Time, every time.Duration, resets []time.Time) time.Duration {
	wait := every
	for _, r := range resets {
		for _, at := range []time.Time{r.Add(-Before), r.Add(After)} {
			d := at.Sub(now)
			if d > 0 && d < 30*time.Second && at.Before(r) && r.Sub(now) > 30*time.Second {
				// Too close to read before the reset at Before: read as
				// soon as the minimum allows, while it's still before.
				d = 30 * time.Second
			}
			if d >= 30*time.Second && d < wait {
				wait = d
			}
		}
	}
	return max(wait, 30*time.Second)
}
