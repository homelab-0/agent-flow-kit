package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// inertDriver stands in for browser.Browser. It only notes what it is asked to do.
type inertDriver struct {
	calls   []any             // name and argument of each action
	ctx     []context.Context // of each action
	unsent  []bool            // whether the hold of each could still tell that nothing left
	act     func(context.Context) error
	results []browser.Result
	done    chan struct{}
	left    error
	cleaned int
}

func (d *inertDriver) note(ctx context.Context, call ...any) error {
	hold, _ := ctx.Value(holdKey{}).(*turn.Hold)
	d.calls, d.ctx, d.unsent = append(d.calls, call...), append(d.ctx, ctx), append(d.unsent, hold.Unsent())
	if d.act == nil {
		return nil
	}
	return d.act(ctx)
}

func (d *inertDriver) Home(ctx context.Context) error { return d.note(ctx, "home") }
func (d *inertDriver) Open(ctx context.Context, i int) error {
	return d.note(ctx, "open", i)
}
func (d *inertDriver) Scroll(ctx context.Context, down bool) error {
	return d.note(ctx, "scroll", down)
}
func (d *inertDriver) Read(ctx context.Context) (string, error) {
	return "the article", d.note(ctx, "read")
}
func (d *inertDriver) Search(ctx context.Context, query string) ([]browser.Result, error) {
	turn.WillSubmit(ctx) // as browser.Browser does
	return d.results, d.note(ctx, "search", query)
}
func (d *inertDriver) Done() <-chan struct{} { return d.done }
func (d *inertDriver) Cleanup() error        { d.cleaned++; return d.left }

// holdKey lets the driver look at the hold that a test made.
type holdKey struct{}

func heldTurn(parent context.Context) (context.Context, *turn.Hold) {
	ctx, hold := turn.New(parent)
	return context.WithValue(ctx, holdKey{}, hold), hold
}

const wanted = "  \"best\" mechanical keyboards – 2026 & more?  "

// nativeActions are all actions, and what the driver should note for each.
var nativeActions = []struct {
	name     string
	run      func(nativeBrowser, context.Context) error
	calls    []any
	promises bool // it says itself when the request leaves, or sends none
}{
	{"home", func(b nativeBrowser, ctx context.Context) error { return b.Home(ctx) }, []any{"home"}, false},
	{"search", func(b nativeBrowser, ctx context.Context) error { _, err := b.Search(ctx, wanted); return err }, []any{"search", wanted}, true},
	{"open", func(b nativeBrowser, ctx context.Context) error { return b.Open(ctx, 2) }, []any{"open", 2}, false},
	{"read", func(b nativeBrowser, ctx context.Context) error { _, err := b.Read(ctx); return err }, []any{"read"}, true},
	{"scroll down", func(b nativeBrowser, ctx context.Context) error { return b.Scroll(ctx, true) }, []any{"scroll", true}, false},
	{"scroll up", func(b nativeBrowser, ctx context.Context) error { return b.Scroll(ctx, false) }, []any{"scroll", false}, false},
}

// openInert returns the browser of a grant around d.
func openInert(t *testing.T, g *grant, d *inertDriver) nativeBrowser {
	t.Helper()
	b, cleanup, err := openNativeBrowser(g, func(context.Context) (nativeDriver, error) { return d, nil })
	if err != nil || cleanup == nil {
		t.Fatal(err)
	}
	return b
}

// Each action reaches the driver once with the caller's own context and argument, and its
// error comes back as it is. A failure is not repeated.
func TestPilotNativeBrowserPassesActionsOn(t *testing.T) {
	for _, a := range nativeActions {
		for _, fails := range []error{nil, browser.ErrStale, browser.ErrUnverified, browser.ErrHandoff, browser.ErrClosed} {
			g, _ := newTestGrant(t, t.Context())
			d := &inertDriver{act: func(context.Context) error { return fails }}
			b := openInert(t, g, d)
			ctx, _ := heldTurn(g)
			if err := a.run(b, ctx); err != fails {
				t.Errorf("%s: %v, want %v", a.name, err, fails)
			}
			if !slices.Equal(d.calls, a.calls) || !slices.Equal(d.ctx, []context.Context{ctx}) {
				t.Errorf("%s: called %q", a.name, d.calls)
			}
			if !slices.Equal(d.unsent, []bool{a.promises}) {
				t.Errorf("%s: unsent %v, want %v", a.name, d.unsent, a.promises)
			}
		}
	}
}

func TestPilotNativeBrowserReturnsTitles(t *testing.T) {
	g, _ := newTestGrant(t, t.Context())
	d := &inertDriver{results: []browser.Result{{Title: "Zeta", URL: "https://a.example/private"}, {Title: "Alpha", URL: "https://b.example/"}, {Title: "Zeta", URL: "https://c.example/"}}}
	b := openInert(t, g, d)
	want := []string{"Zeta", "Alpha", "Zeta"}
	first, err := b.Search(g, wanted)
	if err != nil || !slices.Equal(first, want) {
		t.Fatalf("%q %v", first, err)
	}
	// Neither side can change what the other one has.
	d.results[0].Title = "changed"
	if !slices.Equal(first, want) {
		t.Errorf("the driver changed them to %q", first)
	}
	first[1] = "changed"
	if again, _ := b.Search(g, wanted); !slices.Equal(again, []string{"changed", "Alpha", "Zeta"}) {
		t.Errorf("the caller changed them to %q", again)
	}
	d.act = func(context.Context) error { return browser.ErrUnverified }
	if got, err := b.Search(g, wanted); got != nil || err != browser.ErrUnverified {
		t.Errorf("after a failure %q %v", got, err)
	}
}

// revoked are the ways in which a context gives no permission for the browser of g.
var revoked = []struct {
	name string
	ctx  func(t *testing.T, g *grant, clock *sleeper) context.Context
	want error
}{
	{"no grant", func(t *testing.T, _ *grant, _ *sleeper) context.Context { return t.Context() }, errOtherGrant},
	{"another grant", func(t *testing.T, _ *grant, _ *sleeper) context.Context {
		other, _ := newTestGrant(t, t.Context())
		return other
	}, errOtherGrant},
	{"a grant inside it", func(t *testing.T, g *grant, _ *sleeper) context.Context {
		other, _ := newTestGrant(t, g)
		return other
	}, errOtherGrant},
	{"slept", func(_ *testing.T, g *grant, c *sleeper) context.Context { c.sleep(time.Second); return g }, errGrantSlept},
	{"no clock", func(_ *testing.T, g *grant, c *sleeper) context.Context { c.fail(errClock); return g }, errClock},
	{"expired", func(_ *testing.T, g *grant, _ *sleeper) context.Context { time.Sleep(grantTime); return g }, context.DeadlineExceeded},
	{"ended", func(_ *testing.T, g *grant, _ *sleeper) context.Context { g.end(context.Canceled); return g }, context.Canceled},
	{"ended, but detached", func(_ *testing.T, g *grant, _ *sleeper) context.Context {
		g.end(errClock)
		return context.WithoutCancel(g)
	}, errClock},
	{"turn cancelled", func(_ *testing.T, g *grant, _ *sleeper) context.Context {
		ctx, cancel := context.WithCancel(g)
		cancel()
		return ctx
	}, context.Canceled},
	{"another check refuses", func(_ *testing.T, g *grant, _ *sleeper) context.Context {
		return turn.WithCheck(g, func() error { return browser.ErrBlocked })
	}, browser.ErrBlocked},
}

// Nothing reaches the driver without permission, and the hold still says so.
func TestPilotNativeBrowserRefuses(t *testing.T) {
	for _, tc := range revoked {
		for _, a := range nativeActions {
			t.Run(tc.name+"/"+a.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g, clock := newTestGrant(t, t.Context())
					d := new(inertDriver)
					b := openInert(t, g, d)
					ctx, hold := heldTurn(tc.ctx(t, g, clock))
					if err := a.run(b, ctx); !errors.Is(err, tc.want) || len(d.calls) != 0 || !hold.Unsent() {
						t.Errorf("%v, called %q, unsent %v", err, d.calls, hold.Unsent())
					}
				})
			})
		}
	}
}

// A driver is only started with permission. If that ends during the launch, the caller
// gets no browser, and the one that came too late is cleaned up.
func TestPilotNativeBrowserLaunchNeedsAGrant(t *testing.T) {
	for _, tc := range revoked {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := new(inertDriver)
				launched := 0
				open := func(ctx context.Context, during func()) error {
					b, cleanup, err := openNativeBrowser(ctx, func(got context.Context) (nativeDriver, error) {
						launched++
						if got != ctx {
							t.Error("launched with another context")
						}
						during()
						return d, nil
					})
					if (b == nil) != (err != nil) || (cleanup == nil) != (err != nil) {
						t.Error("neither a browser nor an error, or both:", err)
					}
					return err
				}
				g, clock := newTestGrant(t, t.Context())
				ctx := tc.ctx(t, g, clock)
				if grantOf(ctx) != nil && tc.want == errOtherGrant {
					return // it can open a browser of its own
				}
				if err := open(ctx, func() {}); !errors.Is(err, tc.want) || launched != 0 {
					t.Errorf("before: %v, launched %d", err, launched)
				}
				if tc.want == errOtherGrant || tc.want == browser.ErrBlocked {
					return // that does not change during a launch
				}
				for _, left := range []error{nil, browser.ErrLeftover} {
					g, clock = newTestGrant(t, t.Context())
					d.left, d.cleaned = left, 0
					ctx, cancel := context.WithCancel(g)
					err := open(ctx, func() {
						if tc.ctx(t, g, clock) != g {
							cancel()
							g.end(tc.want)
						}
					})
					if !errors.Is(err, tc.want) || errors.Is(err, browser.ErrLeftover) != (left != nil) || d.cleaned != 1 {
						t.Errorf("during: %v, cleaned %d times", err, d.cleaned)
					}
				}
			})
		})
	}
}

func TestPilotNativeBrowserLaunchFails(t *testing.T) {
	g, _ := newTestGrant(t, t.Context())
	for _, fails := range []error{browser.ErrNoChromium, errors.Join(context.Canceled, browser.ErrLeftover)} {
		launched := 0
		b, cleanup, err := openNativeBrowser(g, func(context.Context) (nativeDriver, error) {
			launched++
			return (*browser.Browser)(nil), fails // as browser.Launch does
		})
		if b != nil || cleanup != nil || err != fails || launched != 1 {
			t.Errorf("%v %v, launched %d", b, err, launched)
		}
	}
}

// The cleanup is the driver's own. It needs no permission, or nothing could be cleaned up
// after the session, and it always reports what is left.
func TestPilotNativeBrowserCleanup(t *testing.T) {
	for _, left := range []error{nil, browser.ErrLeftover} {
		g, _ := newTestGrant(t, t.Context())
		d := &inertDriver{done: make(chan struct{}), left: left}
		b, cleanup, err := openNativeBrowser(g, func(context.Context) (nativeDriver, error) { return d, nil })
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-b.Done():
			t.Error("done already")
		default:
		}
		close(d.done)
		<-b.Done()
		g.end(context.Canceled)
		if d.cleaned != 0 {
			t.Error("cleaned up by itself")
		}
		for range 2 {
			if err := cleanup(); err != left {
				t.Errorf("%v, want %v", err, left)
			}
		}
	}
}

// The real launch gets nothing to start without a grant. If it were reached all the same,
// this socket path would keep it from starting anything.
func TestPilotNativeBrowserProductionNeedsAGrant(t *testing.T) {
	t.Setenv("SWAYSOCK", "not-absolute")
	over, _ := newTestGrant(t, t.Context())
	over.end(errGrantSlept)
	for want, ctx := range map[error]context.Context{errOtherGrant: t.Context(), errGrantSlept: over} {
		if b, cleanup, err := launchNativeBrowser(ctx); b != nil || cleanup != nil || err != want {
			t.Errorf("%v %v, want %v", b, err, want)
		}
	}
}
