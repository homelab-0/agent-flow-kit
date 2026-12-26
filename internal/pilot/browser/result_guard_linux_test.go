package browser

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func open(ctx context.Context, b *Browser) error   { return b.Open(ctx, 1) }
func scroll(ctx context.Context, b *Browser) error { return b.Scroll(ctx, true) }
func read(ctx context.Context, b *Browser) error   { _, err := b.Read(ctx); return err }

// The browser and the page's script each give an address. If either is another one, the
// page is not what the action is about, although its document is the same.
func TestEitherAddressRefusesThePage(t *testing.T) {
	const other = "http://127.0.0.1:1/search?q=rats"
	for _, c := range []struct {
		name   string
		opened bool
		act    func(context.Context, *Browser) error
	}{{"open", false, open}, {"scroll the results", false, scroll}, {"read", true, read}, {"scroll the article", true, scroll}} {
		for _, wrong := range []string{"browser", "script"} {
			t.Run(c.name+", "+wrong, func(t *testing.T) {
				b, site := showing(t, c.opened, nil)
				right := site.address
				frame, script := other, right
				if wrong == "script" {
					frame, script = right, other
				}
				site.change(func() { site.address, site.script = frame, script })
				// Unless the site really gives both, this would show nothing.
				doc, err := b.current(t.Context())
				s, stateErr := b.state(t.Context(), doc)
				if err != nil || stateErr != nil || doc.url != frame || s.URL != script {
					t.Fatalf("the site gives %q and %q, %v, %v", doc.url, s.URL, err, stateErr)
				}
				failed(t, b, site, c.act(t.Context(), b), ErrStale)
				if n := site.count("mousePressed") + site.count("mouseWheel") + site.count("article"); n != 0 {
					t.Errorf("used the page: %q", site.Seen().Commands)
				}
				site.change(func() { site.address, site.script = right, "" })
				if err := c.act(t.Context(), b); err != nil {
					t.Error("refused for something else: ", err)
				}
			})
		}
	}
}

// Both addresses count for the page that a click opened, too.
func TestEitherAddressRefusesTheArrival(t *testing.T) {
	const other = "http://127.0.0.1:1/three"
	for _, c := range []struct {
		name, frame, script string
		want                error
	}{{"both right", second, second, nil}, {"browser", other, second, ErrUnverified}, {"script", second, other, ErrUnverified}} {
		t.Run(c.name, func(t *testing.T) {
			var site *Site
			b, site := showing(t, false, func(command string) {
				if command == "Page.getFrameTree" && site.count("Fetch.continueRequest") == 1 {
					site.change(func() { site.address, site.script = c.frame, c.script })
				}
			})
			failed(t, b, site, open(t.Context(), b), c.want)
			if seen := site.Seen(); seen.Presses != 1 || !slices.Equal(seen.Opened, []string{second}) || (b.list.opened.loader != "") != (c.want == nil) {
				t.Errorf("%+v, opened %+v", seen, b.list.opened)
			}
		})
	}
}

// An action is about what was there when it was called. If it had to wait, the article of
// an Open before it is not that, and neither is a page that Home has kept.
func TestWaitingActionsKeepTheirArticle(t *testing.T) {
	for _, first := range []string{"Open", "Home"} {
		t.Run(first, func(t *testing.T) {
			b, site := showing(t, first == "Home", nil)
			b.turn <- struct{}{} // whoever comes first gets it next
			wait := func(name string, act func(context.Context, *Browser) error) <-chan error {
				done := make(chan error, 1)
				go func() { done <- act(t.Context(), b) }()
				eventually(t, func() bool { return running("[select", "browser.(*Browser)."+name+"(", "browser.(*Browser).do(") })
				return done
			}
			before := wait(first, map[string]func(context.Context, *Browser) error{
				"Open": open, "Home": func(ctx context.Context, b *Browser) error { return b.Home(ctx) }}[first])
			scrolled, got := wait("Scroll", scroll), wait("Read", read)
			<-b.turn
			if err := receive(t, before); err != nil {
				t.Fatal(err)
			}
			errs := []error{receive(t, scrolled), receive(t, got)} // both, before looking at b
			for _, err := range errs {
				failed(t, b, site, err, ErrStale)
			}
			looks := 0
			if first == "Open" {
				looks = 1 // its own
			}
			if site.count("mouseWheel") != 0 || site.count("article") != looks {
				t.Errorf("used the page: %q", site.Seen().Commands)
			}
			if first == "Home" {
				if b.page.loader != "L" || len(site.Seen().Opened) != 0 {
					t.Error("the page did not stay, so this showed nothing")
				}
				return
			}
			for _, act := range []func(context.Context, *Browser) error{read, scroll} {
				if err := act(t.Context(), b); err != nil {
					t.Error("asked about the article: ", err)
				}
			}
		})
	}
}

// The wheel needs a page that can go further, in the window that was looked at first.
func TestScrollNeedsTheSameWindow(t *testing.T) {
	says := func(y, w, h float64) func(*Site) {
		return func(s *Site) {
			s.override = func(name string) any {
				if name != "scroll" {
					return nil
				}
				return value(map[string]any{"y": y, "max": 1000, "w": w, "h": h})
			}
		}
	}
	for _, c := range []struct {
		name  string
		moves int         // of the cursor: with none, the page is like this from the start
		to    func(*Site) // or else as the cursor moves
		want  error
	}{
		{"never a width", 0, says(0, 0, 600), ErrUnverified},
		{"never a height", 0, says(0, 800, 0), ErrUnverified},
		{"rounded end", 0, says(999, 800, 600), ErrEnd},
		{"wider", 1, says(0, 900, 600), ErrStale},
		{"narrower", 1, says(0, 700, 600), ErrStale},
		{"higher", 1, says(0, 800, 700), ErrStale},
		{"lower", 1, says(0, 800, 500), ErrStale},
		{"no width", 1, says(0, 0, 600), ErrUnverified},
		{"no height", 1, says(0, 800, 0), ErrUnverified},
		{"back at the results", 1, func(s *Site) { s.loader, s.address = "earlier", resultsPage }, ErrStale},
	} {
		t.Run(c.name, func(t *testing.T) {
			var site *Site
			b, site := showing(t, true, func(command string) {
				if command == "cursor" {
					site.change(func() { c.to(site) })
				}
			})
			if c.moves == 0 {
				site.change(func() { c.to(site) })
			}
			failed(t, b, site, scroll(t.Context(), b), c.want)
			if site.count("cursor") != c.moves || site.count("mouseWheel") != 0 {
				t.Errorf("%d wheels after %q", site.count("mouseWheel"), site.Seen().Commands)
			}
		})
	}
}

// A window that goes out of view on the way gets no input.
func TestResultInputNeedsTheWindow(t *testing.T) {
	for name, act := range map[string]func(context.Context, *Browser) error{"open": open, "scroll": scroll} {
		t.Run(name, func(t *testing.T) {
			var hidden atomic.Bool
			b, site := showing(t, false, func(command string) {
				if command == "cursor" {
					hidden.Store(true)
				}
			})
			b.desk = looking{b.desk.(fakeDesk), func() bool { return !hidden.Load() }}
			failed(t, b, site, act(t.Context(), b), ErrHidden)
			if site.count("cursor") != 1 || site.count("mousePressed")+site.count("mouseWheel") != 0 {
				t.Errorf("%q", site.Seen().Commands)
			}
		})
	}
}

// Scroll succeeds at the first look that finds the page where the last one did, and only
// if that is further in the right direction. The wheel is never repeated.
func TestScrollWaitsForRest(t *testing.T) {
	for _, c := range []struct {
		name string
		down bool
		from float64
		tops []float64 // at each look after the wheel, over and over
		want error
	}{
		{"down", true, 0, []float64{120, 260, 390, 480, 480}, nil},
		{"up", false, 900, []float64{800, 610, 420, 420}, nil},
		{"up, but it goes down", false, 500, []float64{600}, ErrUnverified},
		{"never rests", true, 0, []float64{300, 310}, ErrUnverified},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, site := showing(t, true, nil)
			looks := 0
			site.change(func() {
				site.override = func(name string) any {
					if name != "scroll" {
						return nil
					}
					top := c.from
					if site.count("mouseWheel") > 0 {
						site.change(func() { top = c.tops[looks%len(c.tops)]; looks++ })
					}
					return value(map[string]any{"y": top, "max": 1000, "w": 800, "h": 600})
				}
			})
			failed(t, b, site, b.Scroll(t.Context(), c.down), c.want)
			site.change(func() {
				if c.want == nil && looks != len(c.tops) {
					t.Errorf("returned after %d looks, but it rested at %d", looks, len(c.tops))
				}
			})
			if n := site.count("mouseWheel"); n != 1 {
				t.Errorf("%d wheels", n)
			}
		})
	}
}

// Open waits until the page has finished loading, and then until it has text.
func TestOpenWaitsForTheText(t *testing.T) {
	const story = "The whole story."
	b, site := showing(t, false, nil)
	states, articles, early := 0, 0, 0
	site.change(func() {
		site.override = func(name string) (reply any) {
			if site.count("mouseReleased") == 0 {
				return nil
			}
			site.change(func() {
				switch name {
				case "state":
					if states++; states <= 3 {
						reply = value(map[string]any{"ready": "interactive", "url": second, "type": "text/html", "status": 200})
					}
				case "article":
					if states <= 3 {
						early++
					}
					if articles++; articles <= 3 {
						reply = value("")
					} else {
						reply = value(story)
					}
				}
			})
			return reply
		}
	})
	failed(t, b, site, open(t.Context(), b), nil)
	site.change(func() {
		if states <= 3 || articles != 4 || early != 0 {
			t.Errorf("%d states, %d looks at the text, %d of them too early", states, articles, early)
		}
	})
	if text, err := b.Read(t.Context()); text != story || err != nil {
		t.Errorf("%q, %v", text, err)
	}
}

// A page that never finishes counts as it is, but only after it has had time to.
func TestOpenAcceptsAPageThatNeverFinishes(t *testing.T) {
	b, site := showing(t, false, nil)
	var first time.Time
	early := 0
	site.change(func() {
		site.override = func(name string) (reply any) {
			if site.count("mouseReleased") == 0 {
				return nil
			}
			site.change(func() {
				if name == "state" {
					if first.IsZero() {
						first = time.Now() // Open cannot start to wait before this
					}
					reply = value(map[string]any{"ready": "interactive", "url": second, "type": "text/html", "status": 200})
				}
				if name == "article" && time.Since(first) < patience {
					early++
				}
			})
			return reply
		}
	})
	failed(t, b, site, open(t.Context(), b), nil)
	seen := site.Seen()
	site.change(func() {
		if early != 0 || seen.Presses != 1 {
			t.Errorf("%d looks at the text were too early, %+v", early, seen)
		}
	})
	if text, err := b.Read(t.Context()); text != "An article." || err != nil {
		t.Errorf("%q, %v", text, err)
	}
}

func TestOpenAcceptsReadableTypes(t *testing.T) {
	for kind, want := range map[string]error{
		"text/plain": nil, "application/xhtml+xml": nil,
		"application/json": ErrBlocked, "image/svg+xml": ErrBlocked,
	} {
		t.Run(kind, func(t *testing.T) {
			var site *Site
			b, site := showing(t, false, func(command string) {
				if command == "mouseReleased" {
					site.change(func() { site.override = says("state", kind, "", 200) })
				}
			})
			failed(t, b, site, open(t.Context(), b), want)
			text, err := b.Read(t.Context())
			if want == nil && (text != "An article." || err != nil) || want != nil && (text != "" || !errors.Is(err, ErrStale)) {
				t.Errorf("then read %q, %v", text, err)
			}
			if n := site.Seen().Presses; n != 1 {
				t.Errorf("%d presses", n)
			}
		})
	}
}

// The search site's own redirect page may go on to the chosen result, but nowhere else.
func TestRedirectGoesNowhereElse(t *testing.T) {
	const redirect = "http://127.0.0.1:1/url?q=http%3A%2F%2F127.0.0.1%3A1%2Ftwo"
	var site *Site
	asked := false
	b, site := showing(t, false, func(command string) {
		site.change(func() {
			if command == "state" && strings.Contains(site.address, "/url?") && !asked {
				asked, site.detour = true, ""
				site.request("http://127.0.0.1:1/one")
			}
		})
	})
	site.change(func() { site.detour = redirect })
	failed(t, b, site, open(t.Context(), b), ErrUnverified)
	if seen := site.Seen(); !slices.Equal(seen.Opened, []string{redirect}) || site.count("Fetch.failRequest") != 1 || site.count("article") != 0 || seen.Presses != 1 {
		t.Errorf("%+v", seen)
	}
	failed(t, b, site, read(t.Context(), b), ErrStale)
}
