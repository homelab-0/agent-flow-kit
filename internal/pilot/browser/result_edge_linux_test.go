package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The search site can redirect with a page that then goes to the result.
func TestOpenFollowsTheSitesRedirect(t *testing.T) {
	var site *Site
	b, site := showing(t, false, func(command string) {
		if command == "state" && site.count("mouseReleased") == 1 {
			site.change(func() {
				if strings.Contains(site.address, "/url?") {
					site.detour = ""
					site.request(second)
				}
			})
		}
	})
	site.change(func() { site.detour = "http://127.0.0.1:1/url?q=http%3A%2F%2F127.0.0.1%3A1%2Ftwo" })
	if err := b.Open(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if text, err := b.Read(t.Context()); text != "An article." || err != nil {
		t.Errorf("%q, %v", text, err)
	}
}

// Speech or Stop before the press keeps the result closed. Once the button is down, it is
// let go off target instead, and nothing presses it again.
func TestOpenIsInterrupted(t *testing.T) {
	refusal := errors.New("no longer permitted")
	for _, c := range []struct {
		name, on string
		presses  int
		end      func(hold *turn.Hold, cancel, revoke func())
		want     error
	}{
		{"stop on the way", "cursor", 0, func(_ *turn.Hold, cancel, _ func()) { cancel() }, context.Canceled},
		{"stop at the last look", "mouseMoved", 0, func(_ *turn.Hold, cancel, _ func()) { cancel() }, context.Canceled},
		{"no permission", "mouseMoved", 0, func(_ *turn.Hold, _, revoke func()) { revoke() }, refusal},
		{"stop when pressed", "mousePressed", 1, func(_ *turn.Hold, cancel, _ func()) { cancel() }, context.Canceled},
		{"speech when pressed", "mousePressed", 1, func(hold *turn.Hold, _, _ func()) { hold.Set(true) }, ErrUnverified},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, over := expiring(t, false, refusal)
			ctx, stop := context.WithCancel(ctx)
			defer stop()
			ctx, hold := turn.New(ctx)
			b, site := showing(t, false, func(command string) {
				if command == c.on {
					c.end(hold, stop, func() { over.Store(true) })
				}
			})
			failed(t, b, site, b.Open(ctx, 1), c.want)
			if seen := site.Seen(); seen.Presses != c.presses || seen.Away != c.presses || seen.Clicks != 0 || len(seen.Opened) != 0 {
				t.Errorf("%+v", seen)
			}
		})
	}
}

// Only Home and Search may take the page back from the person, and a Stop, a hidden
// window or a stuck browser ends all three.
func TestResultActionsNeedTheirTurn(t *testing.T) {
	each := map[string]func(context.Context, *Browser) error{
		"open":   func(ctx context.Context, b *Browser) error { return b.Open(ctx, 0) },
		"read":   func(ctx context.Context, b *Browser) error { _, err := b.Read(ctx); return err },
		"scroll": func(ctx context.Context, b *Browser) error { return b.Scroll(ctx, true) },
	}
	for name, act := range each {
		t.Run(name, func(t *testing.T) {
			b, site := showing(t, name != "open", nil)
			b.pause = true
			failed(t, b, site, act(t.Context(), b), ErrHandoff)
			b.pause = false
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			failed(t, b, site, act(ctx, b), context.Canceled)
			desk := b.desk.(fakeDesk)
			b.desk = fakeDesk{restored: desk.restored, hidden: true}
			failed(t, b, site, act(t.Context(), b), ErrHidden)
			b.desk = desk
			if got := site.Seen().Commands; len(got) != 0 {
				t.Errorf("sent %q", got)
			}
			ctx, cancel = context.WithCancel(t.Context())
			defer cancel()
			site.change(func() { site.override = func(string) any { cancel(); return unanswered{} } })
			if err := act(ctx, b); !errors.Is(err, context.Canceled) || !b.ended() {
				t.Errorf("%v, ended %v", err, b.ended())
			}
			if err := act(t.Context(), b); !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
		})
	}
}

// Permission is asked for again as the last input gets its turn in the pipe, and speech
// that begins after the last look counts as well.
func TestLastInputNeedsPermission(t *testing.T) {
	over := errors.New("no longer permitted")
	for _, c := range []struct {
		name, last, input string // the last look before the input, and which one that is
		nth               int
		act               func(context.Context, *Browser) error
	}{
		{"open", "arm", "mousePressed", 3, func(ctx context.Context, b *Browser) error { return b.Open(ctx, 1) }},
		{"scroll", "scroll", "mouseWheel", 2, func(ctx context.Context, b *Browser) error { return b.Scroll(ctx, true) }},
	} {
		for _, speech := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, speech %v", c.name, speech), func(t *testing.T) {
				ctx, ended := expiring(t, false, over)
				ctx, hold := turn.New(ctx)
				var site *Site
				b, site := showing(t, false, func(command string) {
					if command != c.last || site.count(c.last) != c.nth {
						return
					}
					if !speech {
						ended.Store(true)
						return
					}
					hold.Set(true)
					time.AfterFunc(2*poll, func() { ended.Store(true); hold.Set(false) })
				})
				failed(t, b, site, c.act(ctx, b), over)
				if n := site.count(c.input); n != 0 || site.count(c.last) < c.nth {
					t.Errorf("%d inputs after %q", n, site.Seen().Commands)
				}
			})
		}
	}
}

// After speech that was noise, Open goes on by itself, but only with the same result.
func TestOpenGoesOnAfterSpeech(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint("changed ", changed), func(t *testing.T) {
			ctx, hold := turn.New(t.Context())
			var site *Site
			b, site := showing(t, false, func(command string) {
				if command == "mouseMoved" {
					hold.Set(true)
					time.AfterFunc(2*poll, func() {
						if changed {
							site.change(func() { site.results[1].URL = "http://127.0.0.1:1/ad" })
						}
						hold.Set(false)
					})
				}
			})
			err, presses := b.Open(ctx, 1), 1
			if changed {
				failed(t, b, site, err, ErrStale)
				presses = 0
			} else if err != nil {
				t.Error(err)
			}
			if seen := site.Seen(); seen.Presses != presses || len(seen.Opened) != presses {
				t.Errorf("%+v", seen)
			}
		})
	}
}

// The number that the person said is about the list they saw. An action that had to wait
// for a Home or Search must not use what that one leaves behind, even if Home keeps the
// same page.
func TestWaitingActionsKeepTheirList(t *testing.T) {
	for _, first := range []string{"Home", "Search"} {
		t.Run(first, func(t *testing.T) {
			b, site := showing(t, false, nil)
			b.turn <- struct{}{} // whoever comes first gets it next
			var results []chan error
			wait := func(name string, act func() error) {
				done := make(chan error, 1)
				results = append(results, done)
				go func() { done <- act() }()
				eventually(t, func() bool { return running("[select", "browser.(*Browser)."+name+"(", "browser.(*Browser).do(") })
			}
			wait(first, func() error {
				if first == "Home" {
					return b.Home(t.Context())
				}
				_, err := b.Search(t.Context(), "mice")
				return err
			})
			wait("Open", func() error { return b.Open(t.Context(), 1) })
			wait("Scroll", func() error { return b.Scroll(t.Context(), true) })
			wait("Read", func() error { _, err := b.Read(t.Context()); return err })
			<-b.turn
			var got []error
			for _, done := range results {
				got = append(got, receive(t, done))
			}
			if got[0] != nil {
				t.Error(got[0])
			}
			for _, err := range got[1:] {
				failed(t, b, site, err, ErrStale)
			}
			if seen := site.Seen(); len(seen.Opened) != 0 || site.count("mouseWheel") != 0 || first == "Home" && b.page.loader != "L" {
				t.Errorf("%+v", seen)
			}
		})
	}
}

// Whatever the order, every success is about the page that is really there.
func TestActionsShareTheList(t *testing.T) {
	b, site := NewSite(t, nil)
	var all sync.WaitGroup
	try := func(act func() error) {
		all.Go(func() {
			for range 3 {
				err := act()
				if err != nil && !errors.Is(err, ErrStale) && !errors.Is(err, ErrEnd) {
					t.Error(err)
				}
			}
		})
	}
	var successes atomic.Int32
	openSecond := func() error {
		err := b.Open(t.Context(), 1)
		if err == nil {
			successes.Add(1)
		}
		return err
	}
	try(func() error { return b.Home(t.Context()) })
	try(func() error {
		_, err := b.Search(t.Context(), "mice")
		if err == nil {
			err = openSecond()
		}
		return err
	})
	try(openSecond)
	try(func() error {
		text, err := b.Read(t.Context())
		if (text == "An article.") != (err == nil) {
			t.Errorf("%q, %v", text, err)
		}
		return err
	})
	try(func() error { return b.Scroll(t.Context(), true) })
	all.Wait()
	seen := site.Seen()
	articles := 0
	for _, to := range seen.Opened {
		if to == second {
			articles++
		} else if to != "http://127.0.0.1:1/" {
			t.Error("opened ", to)
		}
	}
	if n := int(successes.Load()); b.permit != nil || seen.Down || articles < n {
		t.Errorf("%d successful opens, permit %v, %+v", n, b.permit, seen)
	}
}

// What page.js returns is cleaned and bounded again, and no odd answer is an article.
func TestArticleText(t *testing.T) {
	long := strings.Repeat("é", articleLimit+5)
	for _, c := range []struct {
		name  string
		reply any
		want  string
		err   error
	}{
		{"cleaned", value("\u202eOne\x00\r\ntwo\u200b \n"), "One\ntwo", nil},
		{"bounded", value(long), long[:2*articleLimit], nil},
		{"empty", value(""), "", ErrUnverified},
		{"no words", value("\u00a0--\n\u200b"), "", ErrUnverified},
		{"nothing", value(nil), "", ErrUnverified},
		{"not text", value(map[string]any{"text": "private"}), "", ErrUnverified},
		{"script failed", map[string]any{"exceptionDetails": map[string]any{"exception": map[string]any{"type": "object", "description": "private"}}}, "", ErrUnverified},
		{"refused", rejected{}, "", ErrStale},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, site := showing(t, true, nil)
			site.change(func() {
				site.spy = func(m sent) {
					var limit float64
					if e, _ := m.Params["expression"].(string); verb(m) == "article" {
						if arguments(e, &limit); limit != articleLimit {
							t.Error("limit ", limit)
						}
					}
					if strings.HasPrefix(m.Method, "Input.") {
						t.Error("reading sent ", verb(m))
					}
				}
				site.override = func(name string) any {
					if name == "article" {
						return c.reply
					}
					return nil
				}
			})
			text, err := b.Read(t.Context())
			failed(t, b, site, err, c.err)
			if text != c.want || !utf8.ValidString(text) {
				t.Errorf("%d bytes, want %d", len(text), len(c.want))
			}
		})
	}
}

// The wheel needs a page that says where it is, in a window that stays the same.
func TestScrollNeedsItsMeasures(t *testing.T) {
	for _, c := range []struct {
		name   string
		down   bool
		says   [2]string // before the cursor moves, and from then on
		want   error
		wheels int
	}{
		{"no size", true, [2]string{`{"y":0,"max":1000}`}, ErrUnverified, 0},
		{"nothing", true, [2]string{`null`}, ErrUnverified, 0},
		{"rounded end", true, [2]string{`{"y":999,"max":1000,"w":800,"h":600}`}, ErrEnd, 0},
		{"fits the window", true, [2]string{`{"y":0,"max":0,"w":800,"h":600}`}, ErrEnd, 0},
		{"top", false, [2]string{`{"y":0,"max":1000,"w":800,"h":600}`}, ErrEnd, 0},
		{"resized", true, [2]string{`{"y":0,"max":1000,"w":800,"h":600}`, `{"y":0,"max":1000,"w":700,"h":600}`}, ErrStale, 0},
		{"stays", false, [2]string{`{"y":500,"max":1000,"w":800,"h":600}`, `{"y":500,"max":1000,"w":800,"h":600}`}, ErrUnverified, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, site := showing(t, true, nil)
			site.change(func() {
				site.override = func(name string) any {
					if name != "scroll" {
						return nil
					}
					return value(json.RawMessage(c.says[min(site.count("cursor"), 1)]))
				}
			})
			failed(t, b, site, b.Scroll(t.Context(), c.down), c.want)
			if n := site.count("mouseWheel"); n != c.wheels {
				t.Errorf("%d wheels", n)
			}
		})
	}
}

// A page that goes the wrong way has not done what was asked.
func TestScrollTheWrongWay(t *testing.T) {
	b, site := showing(t, true, nil)
	site.change(func() {
		site.top = 500
		site.override = func(name string) any {
			if name != "mouseWheel" {
				return nil
			}
			site.change(func() { site.top = 100 })
			return map[string]any{}
		}
	})
	failed(t, b, site, b.Scroll(t.Context(), true), ErrUnverified)
	if site.count("mouseWheel") != 1 {
		t.Error("repeated")
	}
}

// The article cannot lead anywhere else once it is open, and stays the one to read.
func TestOpenedArticleStays(t *testing.T) {
	b, site := showing(t, false, nil)
	if err := b.Open(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{second, "http://127.0.0.1:1/one"} {
		site.change(func() { site.request(to) })
	}
	eventually(t, func() bool { return site.count("Fetch.failRequest") == 2 })
	if text, err := b.Read(t.Context()); text != "An article." || err != nil || len(site.Seen().Opened) != 1 {
		t.Errorf("%q, %v, %+v", text, err, site.Seen())
	}
}
