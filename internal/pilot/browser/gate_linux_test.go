package browser

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

func anywhere(*url.URL) bool { return true }

func TestDocumentGate(t *testing.T) {
	b, p := piped(t)
	check := func(name, session, frame, method, url, want string) {
		t.Helper()
		p.request(t, name, session, frame, method, url)
		if got := decision(p.next(t)); got != want+" "+name {
			t.Errorf("%s: %s", name, got)
		}
	}
	const allow, refuse = "continueRequest", "failRequest"
	check("no permit", "S", "main", "GET", site, refuse)
	check("frame", "S", "child", "GET", site, allow)
	check("frame form", "S", "child", "POST", site, refuse)
	check("private frame", "S", "child", "GET", "http://10.0.0.1/", refuse)
	check("local file", "S", "child", "GET", "file:///etc/hostname", refuse)
	check("another page", "P", "child", "GET", site, refuse)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	permit := b.grant(ctx, func(u *url.URL) bool { return u.Path == "/a" })
	check("permitted", "S", "main", "GET", site, allow)
	check("another page's document", "P", "main", "GET", site, refuse)
	if refused, loader := b.outcome(permit); refused || loader != "loader permitted" {
		t.Errorf("after one document: %v %q", refused, loader)
	}
	check("form", "S", "main", "POST", site, refuse)
	check("elsewhere", "S", "main", "GET", "http://127.0.0.1:1/b", refuse)
	if refused, loader := b.outcome(permit); !refused || loader != "loader permitted" {
		t.Errorf("after a refusal: %v %q", refused, loader)
	}

	// No permit reaches further than the session.
	permit = b.grant(ctx, anywhere)
	check("private", "S", "main", "GET", "http://10.0.0.1/a", refuse)
	check("unreadable", "S", "main", "GET", "http://127.0.0.1:1/%zz", refuse)
	cancel()
	check("cancelled", "S", "main", "GET", site, refuse)
	if refused, loader := b.outcome(permit); !refused || loader != "" {
		t.Errorf("nothing was allowed: %v %q", refused, loader)
	}
	b.grant(t.Context(), anywhere)
	check("new permit", "S", "main", "GET", site, allow)
	b.replace(nil)
	check("permit over", "S", "main", "GET", site, refuse)
}

// granted is a driver whose permit covers every document, but can be held.
func granted(t *testing.T) (b *Browser, p *peer, hold *turn.Hold, cancel func()) {
	t.Helper()
	b, p = piped(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ctx, hold = turn.New(ctx)
	b.grant(ctx, anywhere)
	return b, p, hold, cancel
}

// eachEnd runs a test with every way in which a permit stops counting. In the end
// want must be the only decision that the test has not read. If it is a refusal,
// it must count for the permit that ended, and never for a later one.
func eachEnd(t *testing.T, want string, test func(t *testing.T, b *Browser, p *peer, hold *turn.Hold, end func())) {
	for name, end := range map[string]func(b *Browser, cancel func()){
		"over":      func(b *Browser, _ func()) { b.replace(nil) },
		"replaced":  func(b *Browser, _ func()) { b.grant(context.Background(), anywhere) },
		"cancelled": func(_ *Browser, cancel func()) { cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			b, p, hold, cancel := granted(t)
			permit := b.permit
			counted := func() {
				t.Helper()
				if refused, loader := b.outcome(permit); refused != (want != "") || loader != "loader 1" {
					t.Errorf("outcome: %v %q", refused, loader)
				}
			}
			test(t, b, p, hold, func() {
				t.Helper()
				within(t, func() { end(b, cancel) })
				if name != "cancelled" { // only replace waits for the release
					counted()
				}
			})
			eventually(t, func() bool { return !running("browser.(*Browser).release(") })
			if got := strings.Join(p.marked(t, b.conn), ", "); got != want {
				t.Errorf("sent %q", got)
			}
			counted()
			if name == "replaced" && b.permit.refused {
				t.Error("counted for the next permit")
			}
		})
	}
}

// The browser has stopped reading, so the release of a document waits in line.
// Once its permit has ended, that document must not load after all.
func TestQueuedReleaseNeedsItsPermit(t *testing.T) {
	eachEnd(t, "failRequest 1", func(t *testing.T, b *Browser, p *peer, _ *turn.Hold, end func()) {
		stalled := stall(t, t.Context(), b.conn, p)
		joined(t, b.conn, func() { p.document(t, "1") })
		end()
		p.resume(t, stalled)
	})
}
