package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The driver waits for speech to end and then asks the caller's context again. Whatever
// ends the permission meanwhile also keeps the action from being sent.
func TestPilotNativeBrowserWaits(t *testing.T) {
	for _, a := range nativeActions {
		for _, tc := range []struct {
			name  string
			watch bool
			do    func(*sleeper, *turn.Hold)
			sent  bool
		}{
			{"speech ends", false, func(_ *sleeper, h *turn.Hold) { h.Set(false) }, true},
			{"slept, then speech ends", false, func(c *sleeper, h *turn.Hold) { c.sleep(time.Second); h.Set(false) }, false},
			{"slept during speech", true, func(c *sleeper, _ *turn.Hold) { c.sleep(time.Second) }, false},
		} {
			t.Run(a.name+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					g, clock := newTestGrant(t, t.Context())
					if tc.watch {
						go g.watch()
					}
					ctx, hold := heldTurn(g)
					sent := false
					d := &inertDriver{act: func(ctx context.Context) error {
						err := turn.Submit(ctx)
						sent = err == nil
						return err
					}}
					b := openInert(t, g, d)
					hold.Set(true)
					done := make(chan error, 1)
					go func() { done <- a.run(b, ctx) }()
					synctest.Wait()
					if len(d.calls) != len(a.calls) || len(done) != 0 || hold.Unsent() != a.promises {
						t.Fatalf("while held: called %q, returned %d, unsent %v", d.calls, len(done), hold.Unsent())
					}
					tc.do(clock, hold)
					err := <-done
					if sent != tc.sent || (err == nil) != tc.sent || hold.Unsent() != (a.promises && !tc.sent) {
						t.Errorf("sent %v, %v, unsent %v", sent, err, hold.Unsent())
					}
				})
			})
		}
	}
}

// An action asks for permission twice. Whichever question finds that the session is over,
// the caller learns why, and the clock is not asked again after a refusal.
func TestPilotNativeBrowserSaysWhy(t *testing.T) {
	for _, end := range lateEnds {
		for _, a := range nativeActions {
			for _, at := range []int{6, 7} { // one reading for the start, and four for the launch
				t.Run(fmt.Sprint(end.name, "/", a.name, "/", at), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						g, clock := newLateGrant(t, at, end.do)
						d := new(inertDriver)
						b := openInert(t, g, d)
						time.Sleep(grantTime - 500*ms)
						ctx, hold := heldTurn(g)
						err := a.run(b, ctx)
						if !errors.Is(err, end.want) || err != granted(ctx) || clock.asked != at {
							t.Errorf("%v after %d readings, want %v", err, clock.asked, granted(ctx))
						}
						if len(d.calls) != 0 || !hold.Unsent() {
							t.Errorf("called %q, unsent %v", d.calls, hold.Unsent())
						}
					})
				})
			}
		}
	}
}

// The same goes for the two questions before a launch and the two after it. What the
// cleanup leaves behind is told on a line of its own, after the reason.
func TestPilotNativeBrowserLaunchSaysWhy(t *testing.T) {
	for _, end := range lateEnds {
		for at := 2; at <= 5; at++ {
			for _, left := range []error{nil, browser.ErrLeftover} {
				t.Run(fmt.Sprint(end.name, "/", at, "/", left != nil), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						g, clock := newLateGrant(t, at, end.do)
						time.Sleep(grantTime - 500*ms)
						d, launched := &inertDriver{left: left}, 0
						b, cleanup, err := openNativeBrowser(g, func(context.Context) (nativeDriver, error) { launched++; return d, nil })
						late := 0
						if at > 3 {
							late = 1
						}
						if b != nil || cleanup != nil || launched != late || d.cleaned != late || clock.asked != at {
							t.Errorf("%v, launched %d, cleaned %d times, %d readings", b, launched, d.cleaned, clock.asked)
						}
						why := granted(g)
						if !errors.Is(err, end.want) || !errors.Is(err, why) {
							t.Fatalf("%v, want %v", err, why)
						}
						text, shown := why.Error(), []string(nil)
						if late == 1 && left != nil {
							text += "\n" + left.Error()
							shown = []string{"The Pilot browser may have left a process or browsing data behind."}
						}
						if err.Error() != text || errors.Is(err, browser.ErrLeftover) != (shown != nil) {
							t.Errorf("%q, want %q", err, text)
						}
						if got := nativeTexts(err, why); !slices.Equal(got, shown) {
							t.Errorf("the panel shows %q, want %q", got, shown)
						}
					})
				})
			}
		}
	}
}

// Only the context of the launch ends, while its grant goes on. There is still no browser,
// and the one that came too late is cleaned up once.
func TestPilotNativeBrowserLaunchCancelled(t *testing.T) {
	for _, left := range []error{nil, browser.ErrLeftover} {
		g, _ := newTestGrant(t, t.Context())
		ctx, cancel := context.WithCancel(g)
		d := &inertDriver{left: left}
		b, cleanup, err := openNativeBrowser(ctx, func(context.Context) (nativeDriver, error) { cancel(); return d, nil })
		if b != nil || cleanup != nil || d.cleaned != 1 || !errors.Is(err, context.Canceled) || errors.Is(err, browser.ErrLeftover) != (left != nil) {
			t.Errorf("%v %v, cleaned %d times", b, err, d.cleaned)
		}
		if granted(g) != nil {
			t.Error("the launch ended the grant:", granted(g))
		}
	}
}

// earlyDriver refuses a query before it promises anything, as browser.Browser does with
// one that is not valid.
type earlyDriver struct{ *inertDriver }

func (d earlyDriver) Search(ctx context.Context, query string) ([]browser.Result, error) {
	return nil, d.note(ctx, "search", query)
}

// Search must not hand the request over by itself. Otherwise one that the driver never
// began to send would count as possibly sent.
func TestPilotNativeBrowserSearchRefusedEarly(t *testing.T) {
	invalid := errors.New("not a query")
	g, _ := newTestGrant(t, t.Context())
	d := earlyDriver{&inertDriver{act: func(context.Context) error { return invalid }}}
	b, _, err := openNativeBrowser(g, func(context.Context) (nativeDriver, error) { return d, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, hold := heldTurn(g)
	if got, err := b.Search(ctx, wanted); got != nil || err != invalid || !slices.Equal(d.calls, []any{"search", wanted}) {
		t.Errorf("%q %v, called %q", got, err, d.calls)
	}
	if !slices.Equal(d.unsent, []bool{true}) || !hold.Unsent() {
		t.Errorf("unsent %v in the driver, and %v after it", d.unsent, hold.Unsent())
	}
}

// In a real session, whatever ends the permission while a search waits for approval also
// keeps a late approval from sending it. Nothing watches the grant here.
func TestPilotNativeBrowserLateApproval(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(*live.Session, *grant, *sleeper)
		want []any
	}{
		{"approved", func(*live.Session, *grant, *sleeper) {}, []any{"search", "mechanical keyboards"}},
		{"slept", func(_ *live.Session, _ *grant, c *sleeper) { c.sleep(time.Second) }, nil},
		{"no clock", func(_ *live.Session, _ *grant, c *sleeper) { c.fail(errClock) }, nil},
		{"Stop", func(s *live.Session, _ *grant, _ *sleeper) { s.Stop() }, nil},
		{"end", func(_ *live.Session, g *grant, _ *sleeper) { g.end(context.Canceled) }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g, clock := newTestGrant(t, t.Context())
				d := &inertDriver{results: []browser.Result{{Title: "Zeta"}}}
				asked, answer := 0, make(chan bool)
				s := live.New(g, live.Options{Browser: openInert(t, g, d), ConfirmSearch: func(context.Context, string) bool {
					asked++
					return <-answer
				}})
				defer s.Close()
				s.Onset()
				s.Final("search for mechanical keyboards")
				synctest.Wait()
				if asked != 1 || len(d.calls) != 0 {
					t.Fatalf("asked %d times, called %q", asked, d.calls)
				}
				tc.do(s, g, clock)
				answer <- true
				synctest.Wait()
				if !slices.Equal(d.calls, tc.want) {
					t.Errorf("called %q, want %q", d.calls, tc.want)
				}
			})
		})
	}
}
