package browser

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Speech starts while the button goes down on the search field. The click is
// finished at once, not held, repeated or dropped. The text waits for the words.
func TestHoldDuringTheFieldClick(t *testing.T) {
	for _, tc := range []struct {
		name   string
		during string
		long   time.Duration
		resume bool
	}{
		{"press", "mousePressed", 300 * time.Millisecond, true},
		{"press, long speech", "mousePressed", 2300 * time.Millisecond, true}, // longer than a release may take
		{"press, revoked", "mousePressed", 300 * time.Millisecond, false},
		{"release, long speech", "mouseReleased", 2300 * time.Millisecond, true},
		{"release, revoked", "mouseReleased", 300 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			held := make(chan struct{})
			b, site := NewSite(t, func(command string) {
				if command == tc.during {
					hold.Set(true)
					close(held) // a second one would panic
				}
			})
			done := make(chan error, 1)
			go func() { _, err := b.Search(ctx, "mice"); done <- err }()
			<-held
			time.Sleep(tc.long)
			select {
			case err := <-done:
				t.Fatal("did not wait: ", err)
			default:
			}
			got := site.Seen()
			if got.Down || got.Presses != 1 || got.Clicks != 1 || got.Away != 0 || len(got.Typed) != 0 || !hold.Unsent() {
				t.Fatalf("while held: %+v, unsent %v", got, hold.Unsent())
			}
			// Only the end of this click, and nothing that waits for the words.
			i := slices.Index(got.Commands, "mousePressed")
			if rest := got.Commands[i+1:]; !slices.Equal(rest, []string{"mouseReleased", "disarm"}) {
				t.Fatalf("while held: %q", rest)
			}
			var want []string
			if tc.resume {
				want = []string{"mice"}
				hold.Set(false)
			} else {
				cancel()
			}
			err := <-done
			if tc.resume && err != nil || !tc.resume && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			got = site.Seen()
			if got.Presses != 1 || got.Clicks != 1 || !slices.Equal(got.Typed, want) || !slices.Equal(got.Submitted, want) || hold.Unsent() == tc.resume {
				t.Fatalf("in the end: %+v, unsent %v", got, hold.Unsent())
			}
		})
	}
}

// Finishing the click is no reason to believe it. Whatever cannot be proved
// ends the search with the button up, nothing typed and no second press.
func TestHeldFieldClickNeedsProof(t *testing.T) {
	const short, long = 200 * time.Millisecond, 2300 * time.Millisecond
	for _, tc := range []struct {
		name  string
		free  bool // nobody speaks
		long  time.Duration
		setup func(*Site)
		after func(*Site) // while held, once the click is over
		want  error
		away  int
	}{
		{"target moved", false, short, func(s *Site) { s.moved = true }, nil, ErrStale, 0},
		{"target moved, long speech", false, long, func(s *Site) { s.moved = true; s.focused = true }, nil, ErrStale, 0},
		{"release refused", false, short, func(s *Site) { s.release = "refused" }, nil, ErrStale, 1},
		{"release refused, nobody speaks", true, 0, func(s *Site) { s.release = "refused" }, nil, ErrStale, 1},
		{"release not answered", false, long, func(s *Site) { s.release = "silent" }, nil, ErrUnverified, 1},
		{"page replaced", false, short, nil, func(s *Site) { s.loader, s.token = "other", "other" }, ErrStale, 0},
		{"focus lost", false, short, nil, func(s *Site) { s.focused = false }, ErrUnverified, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, hold := turn.New(t.Context())
			held := make(chan struct{})
			var once sync.Once
			b, site := NewSite(t, func(command string) {
				if command == "mousePressed" {
					once.Do(func() { hold.Set(!tc.free); close(held) })
				}
			})
			if tc.setup != nil {
				site.change(func() { tc.setup(site) })
			}
			done := make(chan error, 1)
			go func() { _, err := b.Search(ctx, "mice"); done <- err }()
			<-held
			time.Sleep(tc.long)
			if tc.after != nil {
				site.change(func() { tc.after(site) })
			}
			hold.Set(false)
			if err := <-done; !errors.Is(err, tc.want) {
				t.Errorf("%v, want %v", err, tc.want)
			}
			if got := site.Seen(); got.Down || got.Presses != 1 || got.Away != tc.away || len(got.Typed) != 0 || len(got.Submitted) != 0 || !hold.Unsent() {
				t.Errorf("%+v, unsent %v", got, hold.Unsent())
			}
		})
	}
}

// Stop is not a hold. A press that it interrupts still never becomes a click.
func TestStopDuringTheHeldFieldClick(t *testing.T) {
	for _, during := range []string{"mousePressed", "mouseReleased", "disarm"} {
		t.Run(during, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			b, site := NewSite(t, func(command string) {
				if command == during {
					hold.Set(true)
					cancel()
				}
			})
			if _, err := b.Search(ctx, "mice"); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			hold.Set(false)
			got := site.Seen()
			if got.Down || got.Presses != 1 || len(got.Typed) != 0 || !hold.Unsent() || during == "mousePressed" && (got.Clicks != 0 || got.Away != 1) {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// The same without an exact moment, for the race detector: speech starts
// somewhere between the press and the text.
func TestHoldRacesTheFieldClick(t *testing.T) {
	for n := range 12 {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			ctx, hold := turn.New(t.Context())
			b, site := NewSite(t, func(command string) {
				if command == "mousePressed" {
					time.AfterFunc(time.Duration(n)*50*time.Microsecond, func() {
						hold.Set(true)
						time.AfterFunc(50*time.Millisecond, func() { hold.Set(false) })
					})
				}
			})
			if _, err := b.Search(ctx, "mice"); err != nil {
				t.Fatal(err)
			}
			if got := site.Seen(); got.Down || got.Presses != 1 || got.Clicks != 1 || got.Away != 0 || len(got.Typed) != 1 || len(got.Submitted) != 1 {
				t.Fatalf("%+v", got)
			}
		})
	}
}
