package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// No test that uses NewSite may be parallel. The cleanup of driver waits until the whole
// process has no reader left, so it would wait for the browsers of the others too.

// tally counts how often the page got a command.
func tally(r Record, name string) (n int) {
	for _, c := range r.Commands {
		if c == name {
			n++
		}
	}
	return n
}

// settled is what the page got once a search is over and nothing is on its way any more.
// The refusal of a document can come later than the end of the search. Each document that
// the page asked for gets exactly one decision.
func settled(t *testing.T, b *Browser, site *Site) Record {
	t.Helper()
	const marker = "Test.marker"
	asked := 0
	site.change(func() { asked = site.loads })
	decisions := func(r Record) int { return tally(r, "Fetch.continueRequest") + tally(r, "Fetch.failRequest") }
	eventually(t, func() bool { return decisions(site.Seen()) >= asked })
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	if err := b.conn.call(ctx, "", marker, nil, nil); err != nil {
		t.Fatal("the browser is gone: ", err)
	}
	got := site.Seen()
	if n := decisions(got); n != asked {
		t.Errorf("%d decisions about %d documents: %q", n, asked, got.Commands)
	}
	got.Commands = slices.DeleteFunc(got.Commands, func(c string) bool { return c == marker })
	return got
}

// heldSearch is a search for the secret in the background, with a hold on it.
type heldSearch struct {
	b      *Browser
	site   *Site
	hold   *turn.Hold
	hidden atomic.Bool // the window
	done   chan struct{}
	err    error // once done is closed
}

// searchHeld returns once the nth of these commands has arrived. The hold starts then.
func searchHeld(ctx context.Context, t *testing.T, command string, nth int) *heldSearch {
	t.Helper()
	s := &heldSearch{done: make(chan struct{})}
	ctx, s.hold = turn.New(ctx)
	held := make(chan struct{})
	s.b, s.site = NewSite(t, on(command, nth, func() { s.hold.Set(true); close(held) }))
	s.b.desk = looking{s.b.desk.(fakeDesk), func() bool { return !s.hidden.Load() }}
	go func() {
		defer close(s.done)
		_, s.err = attempt(ctx, t, s.b, s.site)
	}()
	t.Cleanup(func() { receive(t, s.done) }) // it uses t
	receive(t, held)
	return s
}

// waits returns once a goroutine in this method of Browser waits for the hold to end.
func waits(t *testing.T, method string) {
	t.Helper()
	eventually(t, func() bool { return running("browser.(*Browser)."+method+"(", "turn.askOnce(", "[select") })
}

// Speech starts between the look at the page and the text, or after the text and before
// Enter. Until it ends no document is permitted, not even the results that Enter would ask
// for. Then the window counts again, and after Stop nothing more is entered.
func TestHoldBeforeAnInput(t *testing.T) {
	for _, c := range []struct {
		input, on string
		nth       int
		typed     []string // before the hold
	}{
		{"text", "clear", 1, nil},
		{"Enter", "field", 2, []string{secret}},
	} {
		for _, want := range []error{nil, ErrHidden, context.Canceled} {
			t.Run(fmt.Sprint(c.input, ", ", want), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s := searchHeld(ctx, t, c.on, c.nth)
				waits(t, "steady")
				s.b.mu.Lock()
				permitted := s.b.permit != nil
				s.b.mu.Unlock()
				if permitted {
					t.Error("a document is permitted during the hold")
				}
				// The page submits by itself.
				s.site.change(func() { s.site.request("http://127.0.0.1:1/search?q=" + url.QueryEscape(secret)) })
				eventually(t, func() bool { return tally(s.site.Seen(), "Fetch.failRequest") == 1 })
				before := s.site.Seen()
				if !slices.Equal(before.Typed, c.typed) || tally(before, "keyDown") != 0 || len(before.Submitted) != 0 || s.hold.Unsent() != (c.typed == nil) {
					t.Errorf("during the hold: %+v, unsent %v", before, s.hold.Unsent())
				}
				switch want {
				case ErrHidden:
					s.hidden.Store(true)
				case context.Canceled:
					cancel()
				}
				s.hold.Set(false)
				receive(t, s.done)
				if !errors.Is(s.err, want) {
					t.Errorf("%v, want %v", s.err, want)
				}
				if got := settled(t, s.b, s.site); want != nil {
					same(t, got.Commands[len(before.Commands):], stop)
				}
			})
		}
	}
}

// Enter was pressed, and speech keeps the results waiting. Stop refuses them for good,
// even if the hold ends right after it. The refusal may come after the page was stopped.
func TestStopRefusesTheWaitingResults(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := searchHeld(ctx, t, "keyDown", 1)
	waits(t, "release")
	waits(t, "arrive")
	before := len(s.site.Seen().Commands)
	cancel()
	s.hold.Set(false)
	receive(t, s.done)
	if s.err != context.Canceled {
		t.Error(s.err)
	}
	got := settled(t, s.b, s.site)
	refusal := func(c string) bool { return c == "Fetch.failRequest" }
	same(t, slices.DeleteFunc(slices.Clone(got.Commands[before:]), refusal), stop)
	if tally(got, "Fetch.failRequest") != 1 || len(got.Submitted) != 0 {
		t.Errorf("%+v", got)
	}
}
