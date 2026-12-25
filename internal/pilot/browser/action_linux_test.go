package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The action is over once do returns. Its document, still in line behind a stuck
// write, never loads, and the page is told to stop.
func TestCancelledActionDropsItsDocument(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprint("held ", held), func(t *testing.T) {
			b, p := piped(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			granted, done := make(chan *permit, 1), make(chan error, 1)
			go func() {
				done <- b.do(ctx, false, func(ctx context.Context) error {
					granted <- b.grant(ctx, anywhere)
					<-ctx.Done()
					return nil // even an action that did not notice was cancelled
				})
			}()
			permit := receive(t, granted)
			stalled := stall(t, t.Context(), b.conn, p)
			if held {
				hold.Set(true)
				p.document(t, "1")
				eventually(t, func() bool { return running("browser.(*Browser).release(", "turn.Wait(") })
			} else {
				joined(t, b.conn, func() { p.document(t, "1") })
			}
			cancel()
			eventually(t, func() bool { return running("browser.(*Browser).stopLoading(", "browser.(*conn).send(") })
			refused, _ := b.outcome(permit)
			b.mu.Lock()
			if !refused || b.permit != nil {
				t.Error("the permit was still there when the page was told to stop")
			}
			b.mu.Unlock()
			p.resume(t, stalled)
			var got []string
			for range 2 { // the refusal has its own goroutine
				f := p.next(t)
				got = append(got, decision(f))
				if f.Method == "Page.stopLoading" {
					p.send(t, `{"id":%d}`, f.ID)
				}
			}
			slices.Sort(got)
			if want := []string{"Page.stopLoading", "failRequest 1"}; !slices.Equal(got, want) {
				t.Errorf("held %v: sent %q", held, got)
			}
			if err := receive(t, done); err != context.Canceled {
				t.Error(err)
			}
			if got := p.marked(t, b.conn); len(got) != 0 {
				t.Errorf("then sent %q", got)
			}
		})
	}
}

// Chromium refuses commands during a page swap. That is no reason to close it.
func TestStopLoadingIsRepeatedAcrossAPageSwap(t *testing.T) {
	n := 0
	b, p := fake(t, func(_ *chromium, command string) string {
		if n++; n < 3 && command == "Page.stopLoading" {
			return refusal
		}
		return ""
	})
	failure := errors.New("failed")
	if err := b.do(t.Context(), false, func(ctx context.Context) error { b.grant(ctx, anywhere); return failure }); err != failure {
		t.Error(err)
	}
	if got := p.commands(); len(got) != 3 || b.permit != nil || b.ended() {
		t.Errorf("sent %q, permit %v, ended %v", got, b.permit, b.ended())
	}
}

// The person's form is still in line when another action looks at the page. That
// action does not run, and the form still leaves.
func TestHandoffOutlastsAnotherQuestion(t *testing.T) {
	b, p := piped(t)
	if !b.entrust(t.Context(), "L", at(t, site)) {
		t.Fatal("no handoff")
	}
	stalled := stall(t, t.Context(), b.conn, p)
	joined(t, b.conn, func() { p.request(t, "1", "S", "main", "POST", site) })
	err := b.do(t.Context(), false, func(context.Context) error { t.Error("the action ran"); return nil })
	if err != ErrHandoff || !b.paused() {
		t.Error(err)
	}
	p.resume(t, stalled)
	if got := p.marked(t, b.conn); !slices.Equal(got, []string{"continueRequest 1"}) {
		t.Errorf("sent %q", got)
	}
}

// An action succeeds only with its own document, once that is in the page and can be
// read. A challenge on it gives the page to the person. Any other failure stops it.
func TestActionNeedsItsDocument(t *testing.T) {
	waits := context.Canceled // never accepted, and never a final failure
	becomes := func(loader string) func(*chromium, string) string {
		return func(p *chromium, command string) string {
			if command != "continueRequest 1" {
				return ""
			}
			p.doc.Loader = loader
			return accepted
		}
	}
	for _, c := range []struct {
		name, method string
		want         error
		change       func(p *chromium)
		answer       func(p *chromium, command string) string
	}{
		{"loaded", "GET", nil, func(*chromium) {}, nil},
		{"refused", "POST", ErrBlocked, func(*chromium) {}, nil},
		{"released only", "GET", waits, func(*chromium) {}, becomes("L")},
		{"another document", "GET", waits, func(*chromium) {}, becomes("history")},
		{"no loader", "GET", ErrUnverified, func(*chromium) {}, becomes("")},
		{"another main frame", "GET", ErrUnverified, func(p *chromium) { p.doc.ID = "child" }, nil},
		{"unreachable", "GET", ErrUnverified, func(p *chromium) { p.doc.Unreachable = site }, nil},
		{"not found", "GET", ErrUnverified, func(p *chromium) { p.state.Status = 404 }, nil},
		{"challenge", "GET", ErrHandoff, func(p *chromium) { p.state.Gate = "a sign-in" }, nil},
		{"challenge replaced", "GET", ErrStale, func(p *chromium) { p.state.Gate = "a sign-in" }, func(p *chromium, command string) string {
			if command == "Runtime.evaluate" && p.token != "" { // the challenge is being read
				p.doc.Loader = "later"
			}
			return ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			if c.want == waits {
				c.answer = patient(cancel, c.answer)
			}
			b, p := fake(t, c.answer)
			c.change(p) // before the first command
			err := b.do(ctx, true, func(ctx context.Context) error {
				permit := b.grant(ctx, anywhere)
				p.request(t, "1", "S", "main", c.method, site)
				doc, err := b.arrive(ctx, "L", permit, func(page, state) (bool, error) { return true, nil })
				if err == nil && doc.loader != "loader 1" {
					t.Errorf("accepted %+v", doc)
				}
				return err
			})
			handed := c.want == ErrHandoff
			if !errors.Is(err, c.want) || b.paused() != handed || (b.permit != nil) != handed {
				t.Errorf("%v, paused %v, permit %v", err, b.paused(), b.permit)
			}
			if got := slices.Contains(p.commands(), "Page.stopLoading"); got != (err != nil && !handed) {
				t.Errorf("stopped loading: %v", got)
			}
			want := "failRequest form"
			if handed {
				want = "continueRequest form"
			}
			p.request(t, "form", "S", "main", "POST", site)
			eventually(t, func() bool { return slices.Contains(p.commands(), want) })
		})
	}
}
