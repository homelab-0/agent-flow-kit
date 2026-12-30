package drive

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// linked behaves as real hands do: Release cancels whatever call is running,
// and takes a moment to get there.
type linked struct {
	*rig
	lock    sync.Mutex
	running []context.CancelFunc
	hang    chan struct{} // when set, Release blocks until it is closed
}

func (l *linked) Look(ctx context.Context) (Frame, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l.lock.Lock()
	l.running = append(l.running, cancel)
	l.lock.Unlock()
	f, err := l.rig.Look(ctx)
	select {
	case <-time.After(20 * time.Millisecond):
		return f, err
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	}
}

func (l *linked) Release() error {
	if l.hang != nil {
		<-l.hang
	}
	time.Sleep(5 * time.Millisecond)
	l.lock.Lock()
	defer l.lock.Unlock()
	for _, cancel := range l.running {
		cancel()
	}
	l.running = nil
	return nil
}

func (l *linked) run(on func(Event)) error {
	l.s = New(l, l, l, Options{}, on)
	return l.s.Run(context.Background(), "goal")
}

func TestReleaseDoesNotEndACorrectedTask(t *testing.T) {
	for _, point := range []string{"thinking", "answering", "looking"} {
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				defer time.Sleep(time.Second) // let a late Release finish, pass or fail
				l := &linked{rig: &rig{}}
				var once sync.Once
				correct := func() { once.Do(func() { go l.s.Say("instead") }) }
				l.next = func(ctx context.Context, turn Turn, emit func(string)) error {
					switch {
					case turn.Goal != "goal":
						emit(`done "new"`)
						return nil
					case point == "thinking":
						correct()
						<-ctx.Done()
					default:
						emit(`ask "which?"`)
					}
					return nil
				}
				l.onLook = func(context.Context) {
					if point == "looking" {
						correct()
					}
				}
				want(t, l.run(func(e Event) {
					if e.Kind == Ask {
						correct()
					}
				}), nil)
			})
		})
	}
}

func TestReleaseDoesNotEndTheNextTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		defer time.Sleep(time.Second) // let a late Release finish, pass or fail
		l := &linked{rig: script(`done "ok"`)}
		next := make(chan error)
		var once sync.Once
		want(t, l.run(func(e Event) {
			if e.Kind == Done {
				once.Do(func() {
					go func() { next <- New(l, l, l, Options{}, nil).Run(context.Background(), "next") }()
				})
			}
		}), nil)
		want(t, <-next, nil)
		want(t, l.run(nil), nil)
		want(t, l.run(nil), nil)
	})
}

// A Release that never returns holds up nothing for long, and no look starts
// while it can still arrive.
func TestHungRelease(t *testing.T) {
	for _, point := range []string{"say", "stop", "end"} {
		t.Run(point, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				defer time.Sleep(time.Second) // let a late Release finish, pass or fail
				l := &linked{rig: script(`done "ok"`), hang: make(chan struct{})}
				defer close(l.hang)
				looks, start := 0, time.Now()
				l.onLook = func(context.Context) { looks++ }
				done := false
				err := l.run(func(e Event) {
					done = done || e.Kind == Done
					switch {
					case e.Kind == Thinking && point == "say":
						l.s.Say("instead")
					case e.Kind == Thinking && point == "stop":
						l.s.Stop()
					}
				})
				switch point {
				case "stop":
					want(t, err, ErrStopped)
				default:
					want(t, err, ErrStuck)
				}
				if most := map[string]int{"say": 1, "stop": 1, "end": 2}[point]; looks > most || time.Since(start) > 10*time.Second || done {
					t.Fatal(looks, time.Since(start))
				}
			})
		})
	}
}
