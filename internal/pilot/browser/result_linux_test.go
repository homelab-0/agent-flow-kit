package browser

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const (
	resultsPage = "http://127.0.0.1:1/search?q=mice"
	second      = "http://127.0.0.1:1/two"
)

// showing returns a browser on the results of a Search for mice. With opened, the page is
// the second of them, as after an Open.
func showing(t *testing.T, opened bool, before func(string)) (*Browser, *Site) {
	t.Helper()
	b, site := NewSite(t, before)
	b.list = &listing{results: slices.Clone(site.results), loader: "L", query: "mice"}
	site.address = resultsPage
	if opened {
		b.list.loader, b.list.opened = "earlier", article{"L", at(t, second)}
		site.address = second
	}
	return b, site
}

// count is how often the site got a command.
func (s *Site) count(command string) (n int) {
	for _, c := range s.Seen().Commands {
		if c == command {
			n++
		}
	}
	return n
}

// failed checks an error: what it is, that it shows nothing of the page or the query, and
// that nothing is left of the action.
func failed(t *testing.T, b *Browser, site *Site, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%v, want %v", err, want)
	}
	for _, private := range []string{"One", "Two", "mice", "127.0.0.1", "article.", "private"} {
		if err != nil && strings.Contains(err.Error(), private) {
			t.Errorf("the error shows page data: %v", err)
		}
	}
	if seen := site.Seen(); seen.Down || b.permit != nil || b.paused() != errors.Is(want, ErrHandoff) {
		t.Errorf("down %v, permit %v, paused %v", seen.Down, b.permit, b.paused())
	}
}

func TestOpenReadScroll(t *testing.T) {
	b, site := NewSite(t, nil)
	if _, err := b.Search(t.Context(), "mice"); err != nil {
		t.Fatal(err)
	}
	if err := b.Scroll(t.Context(), true); err != nil {
		t.Fatal("results: ", err)
	}
	if _, err := b.Read(t.Context()); !errors.Is(err, ErrStale) {
		t.Error("read the results: ", err)
	}
	presses := site.Seen().Presses
	if err := b.Open(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if seen := site.Seen(); !slices.Equal(seen.Opened, []string{second}) || seen.Presses != presses+1 || b.permit != nil {
		t.Errorf("%+v, permit %v", seen, b.permit)
	}
	if text, err := b.Read(t.Context()); text != "An article." || err != nil {
		t.Errorf("%q, %v", text, err)
	}
	var wheels []map[string]any
	site.change(func() {
		site.spy = func(m sent) {
			if verb(m) == "mouseWheel" {
				wheels = append(wheels, m.Params)
			}
		}
	})
	for i, step := range []struct {
		down bool
		top  float64
		want error
	}{{false, 0, ErrEnd}, {true, 480, nil}, {true, 960, nil}, {true, 1000, nil}, {true, 1000, ErrEnd}, {false, 520, nil}} {
		err := b.Scroll(t.Context(), step.down)
		site.change(func() {
			if !errors.Is(err, step.want) || site.top != step.top {
				t.Errorf("scroll %d: %v at %v", i, err, site.top)
			}
		})
	}
	if len(wheels) != 4 || wheels[0]["x"] != 400.0 || wheels[0]["y"] != 300.0 || wheels[0]["deltaY"] != 480.0 || wheels[3]["deltaY"] != -480.0 {
		t.Error(wheels)
	}
	// The results are gone, so there is nothing to open. The article stays known.
	failed(t, b, site, b.Open(t.Context(), 0), ErrStale)
	if _, err := b.Read(t.Context()); err != nil {
		t.Error(err)
	}
	// Home drops both, even if it then keeps the page that is there.
	if err := b.Home(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err := b.Read(t.Context())
	for _, err := range []error{err, b.Open(t.Context(), 0), b.Scroll(t.Context(), true)} {
		failed(t, b, site, err, ErrStale)
	}
}

// Nothing is pressed unless the page still has exactly the results that Search found.
func TestOpenNeedsTheSameResults(t *testing.T) {
	for _, c := range []struct {
		name   string
		index  int
		want   error
		change func(b *Browser, s *Site)
	}{
		{"never searched", 0, ErrStale, func(b *Browser, _ *Site) { b.list = nil }},
		{"empty list", 0, ErrStale, func(b *Browser, _ *Site) { b.forget() }},
		{"below", -1, ErrAmbiguous, nil},
		{"above", 2, ErrAmbiguous, nil},
		{"private destination", 0, ErrBlocked, func(b *Browser, s *Site) {
			s.results[0].URL = "http://10.0.0.1/"
			b.list.results[0].URL = "http://10.0.0.1/"
		}},
		{"another document", 0, ErrStale, func(_ *Browser, s *Site) { s.loader = "history" }},
		{"another query", 0, ErrStale, func(_ *Browser, s *Site) { s.address = "http://127.0.0.1:1/search?q=rats" }},
		{"title", 0, ErrStale, func(_ *Browser, s *Site) { s.results[0].Title = "One " }},
		{"address", 0, ErrStale, func(_ *Browser, s *Site) { s.results[0].URL += "?" }},
		{"later result", 0, ErrStale, func(_ *Browser, s *Site) { s.results[1].Title = "Other" }},
		{"order", 0, ErrStale, func(_ *Browser, s *Site) { slices.Reverse(s.results) }},
		{"more", 0, ErrStale, func(_ *Browser, s *Site) { s.results = append(s.results, Result{"Three", second}) }},
		{"fewer", 0, ErrStale, func(_ *Browser, s *Site) { s.results = s.results[:1] }},
		{"challenge", 0, ErrHandoff, func(_ *Browser, s *Site) { s.override = gated("state") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, site := showing(t, false, nil)
			if c.change != nil {
				site.change(func() { c.change(b, site) })
			}
			failed(t, b, site, b.Open(t.Context(), c.index), c.want)
			if seen := site.Seen(); seen.Presses != 0 || len(seen.Opened) != 0 {
				t.Errorf("%+v", seen)
			}
		})
	}
}

// gated answers one command as a page with a sign-in would, and leaves the others alone.
func gated(command string) func(string) any { return says(command, "text/html", "a sign-in", 200) }

func says(command, kind, gate string, status int) func(string) any {
	return func(name string) any {
		if name != command {
			return nil
		}
		return value(map[string]any{"ready": "complete", "url": second, "type": kind, "status": status, "gate": gate})
	}
}

// Open succeeds only with the page of that result. After any failure there is no article,
// the click is not repeated, and the results are gone.
func TestOpenVerifiesWhatArrived(t *testing.T) {
	const forward = "http://127.0.0.1:1/url?q=http%3A%2F%2F127.0.0.1%3A1%2F"
	for _, c := range []struct {
		name, detour string
		want         error
		arrived      func(*Site) // as soon as the button is released
	}{
		{"other result", "http://127.0.0.1:1/one", ErrBlocked, nil},
		{"redirect elsewhere", forward + "one", ErrBlocked, nil},
		{"private", "http://10.0.0.1/two", ErrBlocked, nil},
		{"search site's check", "http://127.0.0.1:1/sorry/index", ErrBlocked, nil},
		{"redirect that stays", forward + "two", ErrUnverified, nil},
		{"moved on", "", ErrUnverified, func(s *Site) {
			s.override = func(name string) any {
				if name == "Page.createIsolatedWorld" {
					s.change(func() { s.address = "http://127.0.0.1:1/three" })
				}
				return nil
			}
		}},
		{"download page", "", ErrBlocked, func(s *Site) { s.override = says("state", "application/pdf", "", 200) }},
		{"missing", "", ErrUnverified, func(s *Site) { s.override = says("state", "text/html", "", 404) }},
		{"sign-in", "", ErrHandoff, func(s *Site) { s.override = gated("state") }},
		{"no text", "", ErrUnverified, func(s *Site) {
			s.override = func(name string) any {
				if name == "article" {
					return value(" \u200b\n\t* ")
				}
				return nil
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var site *Site
			b, site := showing(t, false, func(command string) {
				if command == "mouseReleased" && c.arrived != nil {
					site.change(func() { c.arrived(site) })
				}
			})
			site.change(func() { site.detour = c.detour })
			failed(t, b, site, b.Open(t.Context(), 1), c.want)
			if seen := site.Seen(); seen.Presses != 1 || b.list.opened.loader != "" {
				t.Errorf("%+v, opened %+v", seen, b.list.opened)
			}
			if _, err := b.Read(t.Context()); !errors.Is(err, ErrStale) && !b.paused() {
				t.Error("read it: ", err)
			}
		})
	}
}

// An action that fails at its very end leaves no article, although the page is there.
func TestLateFailureOpensNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	frames := 0
	var site *Site
	b, site := showing(t, false, func(command string) {
		if command == "Page.getFrameTree" && site.count("article") > 0 {
			if frames++; frames == 2 { // the first is still part of arrive
				cancel()
			}
		}
	})
	failed(t, b, site, b.Open(ctx, 1), context.Canceled)
	if frames != 2 || len(site.Seen().Opened) != 1 || b.accepted == "" {
		t.Fatalf("%d looks, %+v", frames, site.Seen())
	}
	_, err := b.Read(t.Context())
	for _, err := range []error{err, b.Scroll(t.Context(), true), b.Open(t.Context(), 1)} {
		failed(t, b, site, err, ErrStale)
	}
}

func TestReadNeedsTheArticle(t *testing.T) {
	for _, c := range []struct {
		name string
		on   string // the page changes as this command arrives
		want error
		to   func(*Site)
	}{
		{"another document", "", ErrStale, func(s *Site) { s.loader = "history" }},
		{"another address", "", ErrStale, func(s *Site) { s.address = "http://127.0.0.1:1/one" }},
		{"replaced while read", "article", ErrStale, func(s *Site) { s.loader = "history" }},
		{"moved on while read", "article", ErrStale, func(s *Site) { s.address = "http://127.0.0.1:1/one" }},
		{"sign-in", "", ErrHandoff, func(s *Site) { s.override = gated("state") }},
		{"sign-in while read", "article", ErrHandoff, func(s *Site) { s.override = gated("state") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			var site *Site
			b, site := showing(t, true, func(command string) {
				if command == c.on {
					site.change(func() { c.to(site) })
				}
			})
			if c.on == "" {
				site.change(func() { c.to(site) })
			}
			text, err := b.Read(t.Context())
			failed(t, b, site, err, c.want)
			if text != "" || (site.count("article") > 0) != (c.on != "") {
				t.Errorf("read %q", text)
			}
		})
	}
}

// The wheel turns at most once, on a page that is known, and never during speech.
func TestScrollTurnsTheWheelOnce(t *testing.T) {
	for _, c := range []struct {
		name   string
		want   error
		wheels int
		on     string // the command that the page answers with a change
		to     func(s *Site, hold *turn.Hold, cancel func())
	}{
		{"speech at the last look", nil, 1, "scroll", func(_ *Site, hold *turn.Hold, _ func()) {
			hold.Set(true)
			time.AfterFunc(2*poll, func() { hold.Set(false) })
		}},
		{"stop at the last look", context.Canceled, 0, "scroll", func(_ *Site, _ *turn.Hold, cancel func()) { cancel() }},
		{"replaced under the cursor", ErrStale, 0, "cursor", func(s *Site, _ *turn.Hold, _ func()) { s.loader = "history" }},
		{"moved on under the cursor", ErrStale, 0, "cursor", func(s *Site, _ *turn.Hold, _ func()) { s.address = "http://127.0.0.1:1/one" }},
		{"sign-in under the cursor", ErrHandoff, 0, "cursor", func(s *Site, _ *turn.Hold, _ func()) { s.override = gated("state") }},
		{"at the end by now", ErrEnd, 0, "cursor", func(s *Site, _ *turn.Hold, _ func()) { s.top = 1000 }},
		{"does not move", ErrUnverified, 1, "cursor", func(s *Site, _ *turn.Hold, _ func()) {
			s.override = func(name string) any {
				if name == "mouseWheel" {
					return map[string]any{}
				}
				return nil
			}
		}},
		{"refused", ErrStale, 1, "cursor", func(s *Site, _ *turn.Hold, _ func()) {
			s.override = func(name string) any {
				if name == "mouseWheel" {
					return rejected{}
				}
				return nil
			}
		}},
		{"stop afterwards", context.Canceled, 1, "mouseWheel", func(_ *Site, _ *turn.Hold, cancel func()) { cancel() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			var site *Site
			done := false
			b, site := showing(t, true, func(command string) {
				// The first look at the page comes before the cursor.
				if command == "mouseWheel" {
					if held, _ := turn.State(ctx); held {
						t.Error("turned during speech")
					}
				}
				if !done && command == c.on && (command != "scroll" || site.count("scroll") == 2) {
					done = true
					site.change(func() { c.to(site, hold, cancel) })
				}
			})
			failed(t, b, site, b.Scroll(ctx, true), c.want)
			if n := site.count("mouseWheel"); n != c.wheels || !done {
				t.Errorf("%d wheels, done %v", n, done)
			}
		})
	}
}
