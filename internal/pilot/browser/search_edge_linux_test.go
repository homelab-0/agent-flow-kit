package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const secret = "quiet keyboards"

// attempt is one Search for the secret, and what every one must keep to. Whatever comes
// of it, each input leaves at most once, no permit is left, and nothing private is in the
// error. A failure leaves no list.
func attempt(ctx context.Context, t *testing.T, b *Browser, site *Site) (Record, error) {
	t.Helper()
	found, err := b.Search(ctx, secret)
	got := site.Seen()
	count := func(name string) (n int) {
		for _, c := range got.Commands {
			if c == name {
				n++
			}
		}
		return n
	}
	for _, name := range []string{"mousePressed", "Input.insertText", "keyDown", "keyUp", "Page.navigate"} {
		if count(name) > 1 {
			t.Errorf("%d times %s", count(name), name)
		}
	}
	if count("keyUp") != count("keyDown") || got.Down {
		t.Errorf("something stays pressed: %+v", got)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.permit != nil {
		t.Error("a permit is left")
	}
	if err == nil {
		if len(found) != 2 || !slices.Equal(got.Submitted, []string{secret}) || b.list.loader == "" {
			t.Errorf("found %v, list %+v after %+v", found, b.list, got)
		}
		return got, nil
	}
	for _, private := range []string{"quiet", "keyboards", "private", "127.0.0.1", "One"} {
		if strings.Contains(err.Error(), private) {
			t.Errorf("the error shows %q: %v", private, err)
		}
	}
	if found != nil || b.list != nil && (b.list.loader != "" || b.list.results != nil) {
		t.Errorf("found %v, list %+v after a failure", found, b.list)
	}
	return got, err
}

// on runs f as the nth of these commands arrives, before the page reacts to it.
func on(name string, nth int, f func()) func(string) {
	var seen atomic.Int32
	return func(command string) {
		if command == name && int(seen.Add(1)) == nth {
			f()
		}
	}
}

// Queries that are not one plain line never get as far as the browser.
func TestInvalidQuerySendsNothing(t *testing.T) {
	b, site := NewSite(t, nil)
	ctx, hold := turn.New(t.Context())
	turn.HandOver(ctx)
	for _, query := range []string{"", " ", " secret", "secret ", "sec\nret", "sec\x00ret", "sec\u2028ret", "secret\xff", strings.Repeat("secret ", 80) + "x"} {
		if found, err := b.Search(ctx, query); err == nil || found != nil || strings.Contains(err.Error(), "sec") {
			t.Errorf("%q: %v, %v", query, found, err)
		}
	}
	if got := site.Seen(); len(got.Commands) != 0 || hold.Unsent() || b.list != nil {
		t.Errorf("sent %q, list %v", got.Commands, b.list)
	}
}

// Neither an action that is over before it starts nor one without a visible window
// touches the page or the list.
func TestSearchThatNeverBegins(t *testing.T) {
	b, site := NewSite(t, nil)
	if _, err := b.Search(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	list, before := *b.list, len(site.Seen().Commands)
	over, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Search(over, "mice"); err != context.Canceled {
		t.Error(err)
	}
	if err := b.Home(over); err != context.Canceled {
		t.Error(err)
	}
	b.desk = looking{b.desk.(fakeDesk), func() bool { return false }}
	if _, err := b.Search(t.Context(), "mice"); err != ErrHidden {
		t.Error(err)
	}
	if got := site.Seen().Commands[before:]; len(got) != 0 || b.list.loader != list.loader || !slices.Equal(b.list.results, list.results) {
		t.Errorf("sent %q, list %+v", got, b.list)
	}
}

// Speech can start as any command arrives, and end as noise. The search waits and goes
// on. If the page or the permission has changed during it, nothing more is entered.
func TestHoldAtEachStep(t *testing.T) {
	for _, c := range []struct {
		on     string
		nth    int
		typed  int // text insertions before the hold is over
		change func(*Site)
		want   error
	}{
		{"clear", 1, 0, nil, nil},
		{"Input.insertText", 1, 1, nil, nil},
		{"field", 2, 1, nil, nil},
		{"keyDown", 1, 1, nil, nil},
		{"results", 1, 1, nil, nil},
		{"clear", 1, 0, func(s *Site) { s.focused = false }, ErrUnverified},
		{"clear", 1, 0, func(s *Site) { s.token = "other" }, ErrStale},
		{"field", 2, 1, func(s *Site) { s.focused = false }, ErrUnverified},
		{"field", 2, 1, func(s *Site) { s.value += " and more" }, ErrUnverified},
		{"field", 2, 1, func(s *Site) { s.token = "other" }, ErrStale},
	} {
		for _, revoked := range []bool{false, true} {
			if revoked && c.change != nil {
				continue
			}
			t.Run(fmt.Sprint(c.on, ", changed ", c.change != nil, ", ", c.want, ", revoked ", revoked), func(t *testing.T) {
				ctx, over := expiring(t, false, errOver)
				ctx, hold := turn.New(ctx)
				held := make(chan struct{})
				b, site := NewSite(t, on(c.on, c.nth, func() { hold.Set(true); close(held) }))
				done := make(chan struct{})
				go func() {
					defer close(done)
					<-held
					time.Sleep(100 * time.Millisecond)
					before := site.Seen()
					time.Sleep(50 * time.Millisecond)
					got := site.Seen()
					if !slices.Equal(got.Commands, before.Commands) || len(got.Typed) != c.typed || hold.Unsent() != (c.typed == 0) {
						t.Errorf("during the hold: %+v, before %q", got, before.Commands)
					}
					if slices.Contains(got.Commands, "Fetch.continueRequest") != (c.on == "results") {
						t.Errorf("a document during the hold: %q", got.Commands)
					}
					if c.change != nil {
						site.change(func() { c.change(site) })
					}
					over.Store(revoked)
					hold.Set(false)
				}()
				want := c.want
				if revoked {
					want = errOver
				}
				got, err := attempt(ctx, t, b, site)
				receive(t, done)
				if !errors.Is(err, want) {
					t.Errorf("%v, want %v", err, want)
				}
				if err != nil && len(got.Typed) != c.typed {
					t.Errorf("typed %q", got.Typed)
				}
				if err != nil && c.on == "field" && slices.Contains(got.Commands, "keyDown") {
					t.Errorf("sent %q", got.Commands)
				}
			})
		}
	}
}

// Even the shortest hold between a look at the page and the input means another look.
// The input does not use the focus from before it.
func TestShortHoldMeansAnotherLook(t *testing.T) {
	for _, c := range []struct {
		look, input string
		checks      int // from the look until the first byte of the input
	}{{"clear", "Input.insertText", 3}, {"field", "keyDown", 2}} {
		for at := range c.checks {
			t.Run(fmt.Sprint(c.look, " ", at), func(t *testing.T) {
				var site *Site
				var hold *turn.Hold
				var mu sync.Mutex
				checks, blinked := 0, false
				ctx := turn.WithCheck(t.Context(), func() error {
					mu.Lock()
					defer mu.Unlock()
					did := site.Seen().Commands
					if n := len(did); blinked || n == 0 || did[n-1] != c.look || c.look == "field" && !slices.Contains(did, "Input.insertText") {
						return nil
					}
					if checks++; checks <= at {
						return nil
					}
					blinked = true
					site.change(func() { site.focused = false })
					hold.Set(true)
					hold.Set(false)
					return nil
				})
				ctx, hold = turn.New(ctx)
				b, s := NewSite(t, nil)
				site = s
				got, err := attempt(ctx, t, b, site)
				if !blinked || !errors.Is(err, ErrUnverified) || slices.Contains(got.Commands, c.input) || len(got.Submitted) != 0 {
					t.Errorf("%v after %q", err, got.Commands)
				}
			})
		}
	}
}

// Stop at any command ends the search there. No input follows, and no document. The second
// field is the look between the text and Enter.
func TestCancelAtEachCommand(t *testing.T) {
	inputs := []string{"mouseMoved", "mousePressed", "mouseReleased", "Input.insertText", "keyDown", "Page.navigate", "Fetch.continueRequest"}
	for _, at := range []string{"Page.getFrameTree", "script", "state", "field", "aim", "clear", "Input.insertText", "second field", "keyDown", "keyUp", "results"} {
		t.Run(at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			name, second := strings.CutPrefix(at, "second ")
			nth, stopped := 1, 0
			if second {
				nth = 2
			}
			var site *Site
			b, s := NewSite(t, on(name, nth, func() { stopped = len(site.Seen().Commands); cancel() }))
			site = s
			if _, err := attempt(ctx, t, b, site); err != context.Canceled {
				t.Error(err)
			}
			got := settled(t, b, site)
			after := got.Commands[stopped:]
			for _, c := range after {
				if slices.Contains(inputs, c) && !(name == "keyUp" && c == "Fetch.continueRequest") {
					t.Errorf("%s after %s", c, at)
				}
			}
			// Enter asks for a document. Its refusal can come after the page was stopped.
			after = slices.DeleteFunc(slices.Clone(after), func(c string) bool { return c == "Fetch.failRequest" })
			if len(after) == 0 || after[len(after)-1] != stop {
				t.Errorf("sent %q", got.Commands)
			}
		})
	}
}

// The window can go out of view, and permission can end, before each input.
func TestEachInputNeedsTheWindowAndPermission(t *testing.T) {
	for _, c := range []struct{ after, input string }{{"disarm", "Input.insertText"}, {"Input.insertText", "keyDown"}} {
		for _, want := range []error{ErrHidden, errOver} {
			t.Run(fmt.Sprint(c.input, ", ", want), func(t *testing.T) {
				ctx, over := expiring(t, false, errOver)
				var hidden atomic.Bool
				b, site := NewSite(t, on(c.after, 1, func() {
					if want == ErrHidden {
						hidden.Store(true)
					} else {
						over.Store(true)
					}
				}))
				b.desk = looking{b.desk.(fakeDesk), func() bool { return !hidden.Load() }}
				if got, err := attempt(ctx, t, b, site); !errors.Is(err, want) || slices.Contains(got.Commands, c.input) {
					t.Errorf("%v after %q", err, got.Commands)
				}
			})
		}
	}
}
