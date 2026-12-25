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

// arrive accepts one document only: the one that its permit let through, once it is
// in the main frame, readable and still the last.
func TestArrive(t *testing.T) {
	waits := context.Canceled // never accepted, and never a final failure
	looks := 0
	swap := func(p *chromium, command string) string {
		if command == "Page.getFrameTree" && p.doc.Loader == "loader 1" {
			if looks++; looks == 2 {
				p.doc.Loader = "later"
			}
		}
		return ""
	}
	for _, c := range []struct {
		name   string
		want   error
		change func(p *chromium)                        // before the request
		answer func(p *chromium, command string) string // see fake
		check  func(b *Browser, p *chromium)            // while the caller looks at the page
	}{
		{name: "arrived"},
		{name: "status unknown", change: func(p *chromium) { p.state.Status = 0 }},
		{name: "still loading", want: waits, change: func(p *chromium) { p.state.Ready = "loading" }},
		{name: "no main frame", want: ErrUnverified, change: func(p *chromium) { p.doc.ID = "" }},
		{name: "no address", want: ErrUnverified, change: func(p *chromium) { p.doc.URL = "" }},
		{name: "no answer to use", want: ErrUnverified, answer: func(_ *chromium, command string) string {
			if command == "Page.getFrameTree" {
				return `"result":["private"]`
			}
			return ""
		}},
		{name: "unknown readiness", want: ErrUnverified, change: func(p *chromium) { p.state.Ready = "" }},
		{name: "no type", want: ErrUnverified, change: func(p *chromium) { p.state.Type = "" }},
		{name: "script of another document", want: ErrUnverified, change: func(p *chromium) { p.state.URL = "http://127.0.0.9:1/a" }},
		{name: "no world", want: ErrUnverified, answer: func(_ *chromium, command string) string {
			if command == "Page.createIsolatedWorld" {
				return accepted
			}
			return ""
		}},
		{name: "always swapped", want: waits, answer: func(_ *chromium, command string) string {
			if command == "Page.createIsolatedWorld" {
				return refusal
			}
			return ""
		}},
		{name: "replaced before the script ran", want: waits, answer: func(p *chromium, command string) string {
			if command == "Page.createIsolatedWorld" {
				p.doc.Loader = "later"
			}
			return ""
		}},
		{name: "replaced after the first look", want: waits, answer: swap},
		{name: "replaced meanwhile", want: waits, check: func(_ *Browser, p *chromium) {
			p.change(func() { p.doc.Loader = "later" })
		}},
		{name: "another token", want: waits, answer: func(p *chromium, command string) string {
			if command == "Page.getFrameTree" && p.token != "" {
				p.token = "another"
			}
			return ""
		}},
		{name: "next one on its way", want: waits, check: func(b *Browser, _ *chromium) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.permits(true, "loader 2", "GET", site)
		}},
		{name: "permit replaced", want: ErrUnverified, check: func(b *Browser, _ *chromium) { b.grant(t.Context(), anywhere) }},
		{name: "refused to leave", check: func(b *Browser, _ *chromium) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.permits(true, "loader 2", "POST", site)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			if c.want == waits {
				c.answer = patient(cancel, c.answer)
			}
			b, p := fake(t, c.answer)
			if c.change != nil {
				p.change(func() { c.change(p) })
			}
			permit := b.grant(ctx, anywhere)
			p.document(t, "1")
			checked := false
			doc, err := b.arrive(ctx, "L", permit, func(page, state) (bool, error) {
				if checked = true; c.check != nil {
					c.check(b, p)
				}
				return true, nil
			})
			if !errors.Is(err, c.want) || err != nil && strings.Contains(err.Error(), "private") {
				t.Errorf("%v", err)
			}
			if err == nil && (doc.loader != "loader 1" || doc.token != p.token || doc.world != 7 || b.accepted != doc.loader || b.permit != nil) {
				t.Errorf("accepted %+v, permit %v", doc, b.permit)
			}
			if checked != (err == nil || c.check != nil) {
				t.Errorf("checked: %v", checked)
			}
		})
	}
}

// Neither a refusal nor silence is an arrival. The first is final at once.
func TestArriveWithoutADocument(t *testing.T) {
	b, p := fake(t, nil)
	accept := func(page, state) (bool, error) { return true, nil }
	permit := b.grant(t.Context(), anywhere)
	for _, old := range []string{"L", ""} {
		start := len(p.commands())
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := b.arrive(ctx, old, permit, accept)
		cancel()
		if err != context.DeadlineExceeded || !slices.Contains(p.commands()[start:], "Page.getFrameTree") {
			t.Errorf("old %q: got %v after %q", old, err, p.commands()[start:])
		}
	}
	p.request(t, "1", "S", "main", "POST", site)
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	if _, err := b.arrive(ctx, "L", permit, accept); err != ErrBlocked {
		t.Errorf("refused: %v", err)
	}
}

// Permission can end after a document was allowed and before its release is written. The
// action learns that, even if the browser closes next. Whatever else keeps a document
// from loading is still ErrBlocked, and none of them ever leaves.
func TestRefusedReleaseIsReported(t *testing.T) {
	for _, c := range []struct {
		name, method string
		at           int  // the check of the release that refuses
		closes       bool // instead it sees the browser close, and allows the release
		ends         bool // it also ends the permit
		gone         bool // the browser closes before the page is looked at
		wants        []error
	}{
		{"before the line", "GET", 1, false, false, false, []error{errOver}},
		{"before the first byte", "GET", 2, false, false, false, []error{errOver}},
		{"before the line, then closed", "GET", 1, false, false, true, []error{errOver, ErrClosed}},
		{"before the first byte, then closed", "GET", 2, false, false, true, []error{errOver, ErrClosed}},
		{"permit ended", "GET", 1, false, true, false, []error{ErrBlocked}},
		{"permit ended, then closed", "GET", 2, false, true, true, []error{ErrClosed}},
		{"closed", "GET", 2, true, false, true, []error{ErrClosed}},
		{"form", "POST", 1, false, false, false, []error{ErrBlocked}},
		{"form, then closed", "POST", 1, false, false, true, []error{ErrClosed}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, p := fake(t, nil)
			err := b.do(t.Context(), true, func(ctx context.Context) error {
				// Not from ctx, which also ends once the browser closes.
				limited, cancel := context.WithCancel(t.Context())
				defer cancel()
				checks := 0
				permit := b.grant(turn.WithCheck(limited, func() error {
					if checks++; checks < c.at {
						return nil
					}
					if c.closes {
						go b.conn.shut() // it waits for this check
						<-b.conn.done
						return nil
					}
					if c.ends {
						cancel()
					}
					return errOver
				}), anywhere)
				p.request(t, "1", "S", "main", c.method, site)
				eventually(t, func() bool { refused, _ := b.outcome(permit); return refused })
				if !c.closes {
					p.decided(t, "failRequest 1")
				}
				if c.gone {
					b.conn.shut()
				}
				_, err := b.arrive(ctx, "L", permit, func(page, state) (bool, error) { return true, nil })
				return err
			})
			for _, e := range []error{errOver, ErrClosed, ErrBlocked, ErrUnverified, context.Canceled} {
				if errors.Is(err, e) != slices.Contains(c.wants, e) {
					t.Errorf("got %v, want %v", err, c.wants)
				}
			}
			if c.gone && len(c.wants) == 1 && err != ErrClosed {
				t.Errorf("got %v, want only %v", err, ErrClosed)
			}
			if got := p.commands(); slices.Contains(got, "continueRequest 1") || !c.gone && got[len(got)-1] != "Page.stopLoading" {
				t.Errorf("sent %q", got)
			}
		})
	}
}

// Retry a refused read and a loading page in one world until the caller fails.
func TestArriveLooksAgain(t *testing.T) {
	refused, reads := false, 0
	b, p := fake(t, func(p *chromium, command string) string {
		if command == "Page.getFrameTree" && !refused {
			refused = true
			return refusal
		}
		if command == "Runtime.evaluate" && p.token != "" {
			if reads++; reads == 2 {
				p.state.Ready = "interactive"
			}
		}
		return ""
	})
	permit := b.grant(t.Context(), anywhere)
	p.document(t, "1")
	p.change(func() { p.state.Ready = "loading" })
	failure := errors.New("failed")
	asked := 0
	if _, err := b.arrive(t.Context(), "L", permit, func(_ page, s state) (bool, error) {
		if s.Ready != "interactive" {
			t.Errorf("asked about a page that is %s", s.Ready)
		}
		switch asked++; asked {
		case 1:
			return false, nil
		case 2:
			return true, ErrStale
		}
		return false, failure
	}); err != failure || asked != 3 {
		t.Errorf("%v after %d checks", err, asked)
	}
	worlds := slices.DeleteFunc(p.commands(), func(c string) bool { return c != "Page.createIsolatedWorld" })
	if len(worlds) != 1 {
		t.Errorf("%d worlds", len(worlds))
	}
}

// The context number can pass to the next document before the page is read. Then
// arrive looks again, and accepts that document if its permit let it through.
func TestArriveFollowsAReplacedDocument(t *testing.T) {
	asked := 0
	b, p := fake(t, func(p *chromium, command string) string {
		if command == "Runtime.evaluate" && p.token != "" { // the page is being read
			if asked++; asked == 1 {
				p.token = ""
				p.document(t, "2")
			}
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	permit := b.grant(ctx, anywhere)
	p.document(t, "1")
	doc, err := b.arrive(ctx, "L", permit, func(page, state) (bool, error) { return true, nil })
	if err != nil || doc.loader != "loader 2" || doc.token != p.token || asked != 2 {
		t.Errorf("accepted %+v after %d questions: %v", doc, asked, err)
	}
}

// A script exception wins over a value and never discloses page data.
func TestPageErrorsHidePageData(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		want   error
	}{
		"swapped":      {refusal, ErrStale},
		"token":        {mismatch, ErrStale},
		"failed":       {`"result":{"result":{},"exceptionDetails":{"exception":{"type":"object","subtype":"error","description":"private"}}}`, ErrUnverified},
		"no exception": {`"result":{"result":{"value":{"ready":"complete","url":"` + site + `","type":"private"}},"exceptionDetails":{"text":"private"}}`, ErrUnverified},
		"no value":     {accepted, ErrUnverified},
		"zero":         {`"result":{"result":{"type":"number","value":0,"description":"0"}}`, ErrUnverified},
		"wrong type":   {`"result":{"result":{"value":{"url":["private"]}}}`, ErrUnverified},
		"null":         {`"result":{"result":{"value":null}}`, ErrUnverified},
	} {
		t.Run(name, func(t *testing.T) {
			b, _ := fake(t, func(_ *chromium, command string) string {
				if command == "Runtime.evaluate" {
					return c.answer
				}
				return ""
			})
			_, err := b.state(t.Context(), page{loader: "L", url: site, token: "T", world: 7})
			if !errors.Is(err, c.want) || strings.Contains(err.Error(), "private") {
				t.Errorf("%s: %v", name, err)
			}
			if _, err := b.current(t.Context()); err == nil || b.page != (page{}) {
				t.Errorf("%s: kept a page without the script: %v", name, err)
			}
		})
	}
}

// Without a page, a command would go to the browser itself.
func TestCommandNeedsAPage(t *testing.T) {
	b, p := fake(t, nil)
	b.mu.Lock()
	b.session = ""
	b.mu.Unlock()
	if _, err := b.current(t.Context()); !errors.Is(err, ErrUnverified) || len(p.commands()) != 0 {
		t.Errorf("%v after %q", err, p.commands())
	}
}
