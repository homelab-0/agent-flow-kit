package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

func unused(t *testing.T) func(context.Context) error {
	return func(context.Context) error { t.Error("the action ran"); return nil }
}

// look is an action that only reads the page.
func look(b *Browser) func(context.Context) error {
	return func(ctx context.Context) error {
		doc, err := b.current(ctx)
		if err == nil {
			_, err = b.state(ctx, doc)
		}
		return err
	}
}

func TestActionsTakeTurns(t *testing.T) {
	b, p := fake(t, nil)
	started, finish, first := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		first <- b.do(t.Context(), false, func(ctx context.Context) error {
			if end, ok := ctx.Deadline(); !ok || time.Until(end) > actionTime {
				t.Error("the action has no time limit")
			}
			close(started)
			<-finish
			return nil
		})
	}()
	receive(t, started)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := b.do(ctx, true, unused(t)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("while another ran: %v", err)
	}
	close(finish)
	if err := receive(t, first); err != nil {
		t.Error(err)
	}
	if err := b.do(t.Context(), false, look(b)); err != nil {
		t.Errorf("after it: %v", err)
	}
	if slices.Contains(p.commands(), "Page.stopLoading") {
		t.Error("stopped a page after a success")
	}
}

// Neither a cancelled action nor a hidden window ends a pause. Close does.
func TestNothingStartsUnseen(t *testing.T) {
	b, p := fake(t, nil)
	p.change(func() { p.state.Gate = "a sign-in" })
	if err := b.do(t.Context(), false, look(b)); !errors.Is(err, ErrHandoff) || !b.paused() {
		t.Fatalf("no pause: %v", err)
	}
	sent := p.commands()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.do(ctx, true, unused(t)); err != context.Canceled {
		t.Error(err)
	}
	desk := b.desk.(fakeDesk)
	b.desk = fakeDesk{desk.restored, true}
	if err := b.do(t.Context(), true, unused(t)); err != ErrHidden {
		t.Error(err)
	}
	if got := p.commands(); !slices.Equal(got, sent) || !b.paused() {
		t.Errorf("sent %q, paused %v", got, b.paused())
	}
	b.Close()
	if err := b.do(t.Context(), false, unused(t)); err != ErrClosed || b.paused() {
		t.Errorf("after Close: %v, paused %v", err, b.paused())
	}
}

// A compositor that cannot tell is not a visible window.
func TestUnknownVisibilitySendsNothing(t *testing.T) {
	b, p := fake(t, nil)
	restore := b.desk
	b.desk = sway(os.DevNull)
	err := b.do(t.Context(), false, unused(t))
	b.desk = restore
	if err == nil || len(p.commands()) != 0 {
		t.Errorf("%v after %q", err, p.commands())
	}
}

func TestUnresponsiveBrowserIsClosed(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, _ := fake(t, func(*chromium, string) string { cancel(); return silent })
	if err := b.do(ctx, false, look(b)); err != context.Canceled {
		t.Error(err)
	}
	receive(t, b.exited)
	if err := b.do(t.Context(), true, unused(t)); err != ErrClosed {
		t.Error(err)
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

// Only the caller's own limit is reported as such.
func TestActionOutOfTimeIsUnverified(t *testing.T) {
	b, _ := fake(t, nil)
	err := b.do(t.Context(), false, func(context.Context) error { return context.DeadlineExceeded })
	if !errors.Is(err, ErrUnverified) || errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}

// Whatever ends the browser, the running action cleans up after it and reports what
// it could not, without saying where. Not even a hold delays that.
func TestActionEndsWithTheBrowser(t *testing.T) {
	for name, end := range map[string]func(b *Browser, p *peer) error{
		"pipe":    func(_ *Browser, p *peer) error { return p.out.Close() },
		"garbage": func(_ *Browser, p *peer) error { _, err := p.out.WriteString("{\x00"); return err },
		// Its child lives on.
		"process": func(b *Browser, _ *peer) error { return syscall.Kill(b.cmd.Process.Pid, syscall.SIGKILL) },
	} {
		t.Run(name, func(t *testing.T) {
			b, p := piped(t)
			lock(t, b)
			ctx, hold := turn.New(t.Context())
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				done <- b.do(ctx, false, func(ctx context.Context) error {
					b.grant(ctx, anywhere)
					hold.Set(true)
					close(started)
					return b.call(ctx, "Test.held", nil, nil)
				})
			}()
			receive(t, started)
			eventually(t, func() bool { return running("browser.(*Browser).call(", "turn.Wait(") })
			if sent := p.marked(t, b.conn); len(sent) != 0 {
				t.Errorf("sent %q during the hold", sent)
			}
			if err := end(b, p); err != nil {
				t.Fatal(err)
			}
			err := receive(t, done)
			if !errors.Is(err, ErrClosed) || !errors.Is(err, ErrLeftover) || strings.Contains(err.Error(), "/") {
				t.Error(err)
			}
			receive(t, b.exited)
			if b.permit != nil || len(b.desk.(fakeDesk).restored) != 1 {
				t.Error("not cleaned up")
			}
		})
	}
}

// Only a challenge that is read again from the page still in place pauses Pilot. No
// outcome leaves a permit.
func TestHandoffNeedsAVerifiedChallenge(t *testing.T) {
	for _, c := range []struct {
		name   string
		want   error
		change func(p *chromium)
		// asked runs after the challenge was read, before it can be handed off.
		asked func(b *Browser, p *chromium, cancel func())
	}{
		{name: "sign-in", want: ErrHandoff},
		{"another address", ErrUnverified, func(p *chromium) { p.state.URL = "http://127.0.0.9:1/a" }, nil},
		{"no address", ErrUnverified, func(p *chromium) { p.state.URL = "" }, nil},
		{"still loading", context.Canceled, func(p *chromium) { p.state.Ready = "loading" }, nil},
		{"out of scope", ErrBlocked, func(p *chromium) { p.doc.URL, p.state.URL = "https://example.com/", "https://example.com/" }, nil},
		{"another challenge", ErrHandoff, nil, func(_ *Browser, p *chromium, _ func()) { p.state.Gate = "a site check" }},
		{"loading again", ErrStale, nil, func(_ *Browser, p *chromium, _ func()) { p.state.Ready = "loading" }},
		{"another token", ErrStale, nil, func(_ *Browser, p *chromium, _ func()) { p.token = "another" }},
		{"page replaced", ErrStale, nil, func(_ *Browser, p *chromium, _ func()) { p.doc.Loader = "later" }},
		{"site replaced", ErrStale, nil, func(_ *Browser, p *chromium, _ func()) { p.doc.URL = "http://127.0.0.9:1/a" }},
		{"page unnamed", ErrUnverified, nil, func(_ *Browser, p *chromium, _ func()) { p.doc.Loader = "" }},
		{"another main frame", ErrUnverified, nil, func(_ *Browser, p *chromium, _ func()) { p.doc.ID = "child" }},
		{"next one on its way", ErrStale, nil, func(b *Browser, _ *chromium, _ func()) {
			b.mu.Lock()
			b.permits(true, "loader 2", "GET", site)
			b.mu.Unlock()
		}},
		{"cancelled", context.Canceled, nil, func(_ *Browser, _ *chromium, cancel func()) { cancel() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			var answer func(*chromium, string) string
			if c.name == "still loading" {
				answer = patient(cancel, nil)
			}
			b, p := fake(t, answer)
			p.change(func() {
				p.state.Gate = "a sign-in"
				if c.change != nil {
					c.change(p)
				}
			})
			err := b.do(ctx, true, func(ctx context.Context) error {
				err := visit(ctx, t, b, p, "L", "1")
				if c.asked != nil {
					if !errors.Is(err, ErrHandoff) {
						t.Errorf("no challenge: %v", err)
					}
					p.change(func() { c.asked(b, p, cancel) })
				}
				return err
			})
			handed := c.want == ErrHandoff
			if !errors.Is(err, c.want) || errors.Is(err, ErrHandoff) != handed || handed && !strings.HasSuffix(err.Error(), p.state.Gate) {
				t.Error(err)
			}
			if b.paused() != handed || b.permit != nil || slices.Contains(p.commands(), "Page.stopLoading") == handed {
				t.Errorf("paused %v, permit %v after %q", b.paused(), b.permit, p.commands())
			}
			p.request(t, "form", "S", "main", "POST", site)
			p.decided(t, "failRequest form")
		})
	}

	// A control that something covers also needs the person, but pauses nothing.
	b, p := fake(t, nil)
	if err := b.do(t.Context(), false, func(context.Context) error { return ErrHandoff }); err != ErrHandoff || b.permit != nil || b.paused() {
		t.Errorf("without a challenge: %v, permit %v, paused %v", err, b.permit, b.paused())
	}
	if got := p.commands(); !slices.Equal(got, []string{"Page.stopLoading"}) {
		t.Errorf("sent %q", got)
	}
}

// The refusal of a form can wait in line while other actions come and go. One that
// does not take over never runs. Neither kind lets the form leave.
func TestNoActionReleasesTheForm(t *testing.T) {
	for _, takeOver := range []bool{false, true} {
		t.Run(fmt.Sprint("take over ", takeOver), func(t *testing.T) {
			b, p := piped(t)
			b.pause = true
			stalled := stall(t, t.Context(), b.conn, p)
			joined(t, b.conn, func() { p.request(t, "1", "S", "main", "POST", site) })
			ran := false
			err := b.do(t.Context(), takeOver, func(context.Context) error {
				if ran = true; b.permit != nil || b.paused() {
					t.Error("the action began with a permit or a pause")
				}
				return nil
			})
			if ran != takeOver || b.paused() == takeOver || errors.Is(err, ErrHandoff) == takeOver {
				t.Errorf("ran %v, paused %v, %v", ran, b.paused(), err)
			}
			p.resume(t, stalled)
			if got := p.marked(t, b.conn); !slices.Equal(got, []string{"failRequest 1"}) {
				t.Errorf("sent %q", got)
			}
		})
	}
}

// A document that is still in line when the page asks for the person never loads.
func TestChallengeDropsTheDocumentInLine(t *testing.T) {
	b, p := piped(t)
	granted, proceed, done := make(chan *permit, 1), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- b.do(t.Context(), true, func(ctx context.Context) error {
			granted <- b.grant(ctx, anywhere)
			<-proceed
			return &challenge{page{loader: "loader 1", url: site, token: "T", world: 7}, "a sign-in"}
		})
	}()
	permit := receive(t, granted)
	stalled := stall(t, t.Context(), b.conn, p)
	joined(t, b.conn, func() { p.document(t, "1") })
	joined(t, b.conn, func() { close(proceed); receive(t, permit.ctx.Done()) })
	if b.paused() {
		t.Error("paused before the page was read again")
	}
	p.resume(t, stalled)
	var got []string
	for range 3 { // the refusal has its own goroutine
		f := p.next(t)
		got = append(got, decision(f))
		switch f.Method {
		case "Runtime.evaluate":
			p.send(t, `{"id":%d,"result":{"result":{"value":{"ready":"complete","url":%q,"type":"text/html","gate":"a sign-in"}}}}`, f.ID, site)
		case "Page.getFrameTree":
			p.send(t, `{"id":%d,"result":{"frameTree":{"frame":{"id":"main","loaderId":"loader 1","url":%q}}}}`, f.ID, site)
		}
	}
	if slices.Sort(got); !slices.Equal(got, []string{"Page.getFrameTree", "Runtime.evaluate", "failRequest 1"}) {
		t.Errorf("sent %q", got)
	}
	if err := receive(t, done); !errors.Is(err, ErrHandoff) || !b.paused() || b.permit != nil {
		t.Errorf("%v, paused %v, permit %v", err, b.paused(), b.permit)
	}
}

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

// An action succeeds only with its own document, once that is in the page and can be
// read. A challenge on it pauses Pilot. Any other failure stops the page. No permit
// is left in any case, whatever the page asks for.
func TestActionNeedsItsDocument(t *testing.T) {
	waits := context.Canceled // never accepted, and never a final failure
	looks := 0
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
		{"last look refused", "GET", ErrStale, func(*chromium) {}, func(p *chromium, command string) string {
			if command == "Page.getFrameTree" && p.token != "" {
				if looks++; looks == 3 { // arrive has accepted it after two
					return refusal
				}
			}
			return ""
		}},
		{"another token", "GET", waits, func(*chromium) {}, func(p *chromium, command string) string {
			if command == "Page.getFrameTree" && p.token != "" {
				p.token = "another"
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
			stopped := slices.Contains(p.commands(), "Page.stopLoading")
			if !errors.Is(err, c.want) || b.paused() != handed || b.permit != nil || stopped != (err != nil && !handed) {
				t.Errorf("%v, paused %v, permit %v, stopped %v", err, b.paused(), b.permit, stopped)
			}
			p.request(t, "link", "S", "main", "GET", site)
			p.request(t, "form", "S", "main", "POST", site)
			p.decided(t, "failRequest link")
			p.decided(t, "failRequest form")
		})
	}
}
