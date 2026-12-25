package browser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Only the number that ask throws means another document, whatever a description says.
func TestOnlyATokenMismatchIsStale(t *testing.T) {
	thrown := ""
	b, _ := fake(t, func(*chromium, string) string { return `"result":{"exceptionDetails":{"exception":` + thrown + `}}` })
	for _, thrown = range []string{
		`{"type":"number","value":0,"description":"0"}`, `{"type":"number","value":0}`,
		`{"type":"object","subtype":"error","description":"private"}`, `{"type":"object","subtype":"null","value":null}`,
		`{"type":"string","value":"0","description":"0"}`, `{"type":"number","value":1,"description":"0"}`,
		`{"type":"number","value":null,"description":"0"}`, `{"type":"number","description":"0"}`, `{"value":0}`,
		`{}`, `null`, `"private"`,
	} {
		stale := strings.HasPrefix(thrown, `{"type":"number","value":0`)
		err := b.ask(t.Context(), page{token: "T", world: 7}, new(state), "state")
		if errors.Is(err, ErrStale) != stale || errors.Is(err, ErrUnverified) == stale || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %v", thrown, err)
		}
	}
}

// visit loads one document and waits for it, as an action does.
func visit(ctx context.Context, t *testing.T, b *Browser, p *chromium, old, id string) error {
	t.Helper()
	permit := b.grant(ctx, anywhere)
	p.document(t, id)
	doc, err := b.arrive(ctx, old, permit, func(page, state) (bool, error) { return true, nil })
	if err == nil && doc.loader != "loader "+id {
		t.Errorf("accepted %+v", doc)
	}
	return err
}

// Once a document is accepted, the action can only succeed with that one or with a
// later one that it accepted too. The next action starts without any.
func TestAcceptedDocumentMustStay(t *testing.T) {
	unawaited := func(id string) func(context.Context, *Browser, *chromium, func()) error {
		return func(ctx context.Context, b *Browser, p *chromium, _ func()) error {
			b.grant(ctx, anywhere)
			p.document(t, id)
			p.decided(t, "continueRequest "+id)
			return nil
		}
	}
	for _, c := range []struct {
		name  string
		want  error
		after func(ctx context.Context, b *Browser, p *chromium, cancel func()) error
	}{
		{"kept", nil, func(context.Context, *Browser, *chromium, func()) error { return nil }},
		{"successor", nil, func(_ context.Context, _ *Browser, p *chromium, _ func()) error {
			p.document(t, "2")
			p.decided(t, "failRequest 2")
			return nil
		}},
		{"replaced without a request", ErrStale, func(_ context.Context, _ *Browser, p *chromium, _ func()) error {
			p.change(func() { p.doc.Loader = "history" })
			return nil
		}},
		{"replaced and cancelled", context.Canceled, func(_ context.Context, _ *Browser, p *chromium, cancel func()) error {
			p.change(func() { p.doc.Loader = "history" })
			cancel()
			return nil
		}},
		{"second accepted", nil, func(ctx context.Context, b *Browser, p *chromium, _ func()) error {
			return visit(ctx, t, b, p, "loader 1", "2")
		}},
		{"second never asked for", nil, func(ctx context.Context, b *Browser, _ *chromium, _ func()) error {
			b.grant(ctx, anywhere)
			return nil
		}},
		{"second not awaited", ErrStale, unawaited("2")},
		{"second not shown yet", ErrStale, unawaited("slow")},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, p := fake(t, func(_ *chromium, command string) string {
				if command == "continueRequest slow" {
					return accepted
				}
				return ""
			})
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			err := b.do(ctx, true, func(ctx context.Context) error {
				if err := visit(ctx, t, b, p, "L", "1"); err != nil || b.permit != nil {
					t.Errorf("first document: %v, permit %v", err, b.permit)
				}
				return c.after(ctx, b, p, cancel)
			})
			if !errors.Is(err, c.want) || b.paused() || b.permit != nil {
				t.Errorf("%v, paused %v, permit %v", err, b.paused(), b.permit)
			}
			if got := slices.Contains(p.commands(), "Page.stopLoading"); got != (err != nil) {
				t.Errorf("stopped loading: %v", got)
			}
			p.change(func() { p.doc.Loader = "elsewhere" })
			if err := b.do(t.Context(), false, func(context.Context) error { return nil }); err != nil {
				t.Errorf("an action without a document: %v", err)
			}
		})
	}
}

// Pilot pauses only once the action's releases are over, and only if the challenge
// is still there then. The page never gets a document out of it.
func TestPauseComesAfterTheReleases(t *testing.T) {
	const asks = "http://127.0.0.3:1/login"
	for _, c := range []struct {
		name   string
		want   error
		during func(b *Browser, p *chromium, cancel func())
	}{
		{"kept", ErrHandoff, func(*Browser, *chromium, func()) {}},
		{"cancelled", context.Canceled, func(_ *Browser, _ *chromium, cancel func()) { cancel() }},
		{"closed", ErrClosed, func(b *Browser, _ *chromium, _ func()) { b.conn.shut() }},
		{"page replaced", ErrStale, func(_ *Browser, p *chromium, _ func()) { p.change(func() { p.doc.Loader = "later" }) }},
		{"challenge gone", ErrStale, func(_ *Browser, p *chromium, _ func()) { p.change(func() { p.state.Gate = "" }) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, p := fake(t, nil)
			p.change(func() { p.doc.URL, p.state.URL, p.state.Gate = asks, asks, "a sign-in" })
			refused := func(when string) {
				t.Helper()
				for i, url := range []string{asks, asks, site, site} {
					id := fmt.Sprint(when, i)
					p.request(t, id, "S", "main", []string{"GET", "POST"}[i%2], url)
					p.decided(t, "failRequest "+id)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			granted, done := make(chan *permit, 1), make(chan error, 1)
			go func() {
				done <- b.do(ctx, true, func(ctx context.Context) error {
					doc, _ := b.current(ctx)
					_, err := b.state(ctx, doc)
					permit := b.grant(ctx, anywhere)
					permit.releases.Add(1) // one that takes its time
					granted <- permit
					return err
				})
			}()
			permit := receive(t, granted)
			receive(t, permit.ctx.Done())
			refused("before")
			if b.paused() {
				t.Error("paused too early")
			}
			c.during(b, p, cancel)
			permit.releases.Done()
			err := receive(t, done)
			handed := c.want == ErrHandoff
			if !errors.Is(err, c.want) || b.paused() != handed || b.permit != nil {
				t.Fatalf("%v, paused %v, permit %v", err, b.paused(), b.permit)
			}
			if !handed {
				return
			}
			refused("after")
			sent := p.commands()
			if err := b.do(ctx, false, func(context.Context) error { t.Error("ran during the pause"); return nil }); err != ErrHandoff || !b.paused() {
				t.Errorf("another action: %v, paused %v", err, b.paused())
			}
			if got := p.commands(); !slices.Equal(got, sent) || slices.Contains(got, "Page.stopLoading") {
				t.Errorf("sent %q", got)
			}
			if err := b.do(ctx, true, func(ctx context.Context) error {
				p.change(func() { p.doc.URL, p.state.URL, p.state.Gate = site, site, "" })
				return visit(ctx, t, b, p, "L", "1")
			}); err != nil || b.paused() {
				t.Errorf("taking over: %v, paused %v", err, b.paused())
			}
		})
	}
}
