package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

const attached = `{"method":"Target.attachedToTarget","params":{"sessionId":%q,"targetInfo":{"targetId":%q,"type":%q}}}`

// stillOpen fails if an event so far has made the browser close. The event starts
// Close before the reader goes on, so once an answer to a later event was read, a
// Close is either among these goroutines or finished.
func stillOpen(t *testing.T, b *Browser) {
	t.Helper()
	eventually(t, func() bool { return !running("created by ", "browser.(*Browser).event in goroutine") })
	select {
	case <-b.conn.done:
		t.Fatal("the browser was closed")
	default:
	}
}

// A page that cannot be named is never ours and gets no command, so it stays
// paused. Nor does a message without a session end the browser.
func TestAttachmentNeedsItsIDs(t *testing.T) {
	b, p := piped(t)
	b.mu.Lock()
	b.target, b.session = "", ""
	b.mu.Unlock()
	malformed := func() {
		t.Helper()
		p.send(t, `{"method":"Target.attachedToTarget","params":{"targetInfo":{"type":"page"}}}`)
		p.send(t, attached, "X", "", "page")
		p.send(t, attached, "Y", "", "page")
		p.send(t, attached, "", "nameless", "page")
		p.send(t, detached, "")
		p.request(t, "unattached", "X", "main", "GET", site)
		if got := decision(p.next(t)); got != "failRequest unattached" {
			t.Errorf("sent %s", got)
		}
		stillOpen(t, b)
	}
	malformed()
	select {
	case <-b.ready:
		t.Fatal("a page without an ID became ours")
	default:
	}
	p.send(t, attached, "S", "main", "page")
	receive(t, b.ready)
	malformed()
	b.grant(t.Context(), anywhere)
	p.document(t, "ours")
	if got := decision(p.next(t)); got != "continueRequest ours" {
		t.Errorf("sent %s", got)
	}
}

// The gate cannot tell which frame such a request is for, so not even a permit for
// every document lets it through.
func TestRequestNeedsItsFrame(t *testing.T) {
	b, p := piped(t)
	try := func() {
		t.Helper()
		p.request(t, "empty", "S", "", "GET", site)
		p.send(t, `{"method":"Fetch.requestPaused","sessionId":"S","params":{"requestId":"absent","networkId":"n","resourceType":"Document","request":{"url":%q,"method":"GET"}}}`, site)
		for _, want := range []string{"failRequest empty", "failRequest absent"} {
			if got := decision(p.next(t)); got != want {
				t.Errorf("sent %s, want %s", got, want)
			}
		}
	}
	try()
	permit := b.grant(t.Context(), anywhere)
	try()
	if refused, loader := b.outcome(permit); refused || loader != "" {
		t.Errorf("counted as the page's own: %v %q", refused, loader)
	}
}

// What the page itself loads needs only the site check, with or without a permit,
// and tells nothing about the document that the permit is for.
func TestOnlyDocumentsUseThePermit(t *testing.T) {
	b, p := piped(t)
	try := func() {
		t.Helper()
		for _, c := range [][5]string{
			{"main", "Script", "GET", site, "continueRequest"},
			{"main", "Image", "GET", site, "continueRequest"},
			{"main", "XHR", "POST", site, "failRequest"},
			{"main", "Script", "GET", "http://10.0.0.1/", "failRequest"},
			{"main", "Script", "GET", "http://127.0.0.1:1/%zz", "failRequest"},
			{"child", "Script", "GET", site, "continueRequest"},
			{"", "Script", "GET", site, "failRequest"},
			{"main", "", "GET", site, "failRequest"},
			{"child", "", "GET", site, "failRequest"},
		} {
			p.resource(t, "1", "S", c[0], c[1], c[2], c[3])
			if got := decision(p.next(t)); got != c[4]+" 1" {
				t.Errorf("%q: sent %s", c, got)
			}
		}
		p.send(t, `{"method":"Fetch.requestPaused","sessionId":"S","params":{"requestId":"absent","frameId":"main","request":{"url":%q,"method":"GET"}}}`, site)
		if got := decision(p.next(t)); got != "failRequest absent" {
			t.Errorf("without a type: sent %s", got)
		}
	}
	try()
	asked := 0 // guarded by b.mu, like every use of allow
	permit := b.grant(t.Context(), func(*url.URL) bool { asked++; return true })
	p.document(t, "page")
	p.next(t)
	try()
	if refused, loader := b.outcome(permit); refused || loader != "loader page" {
		t.Errorf("%v %q", refused, loader)
	}
	b.replace(nil)
	if asked != 1 {
		t.Errorf("the permit was asked %d times", asked)
	}
}

// A permit stays in place when its context ends, so what it refuses then still counts.
func TestCancelledPermitCountsItsRefusals(t *testing.T) {
	b, p := piped(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	old := b.grant(ctx, anywhere)
	p.document(t, "1")
	if got := decision(p.next(t)); got != "failRequest 1" {
		t.Errorf("sent %s", got)
	}
	next := b.grant(t.Context(), anywhere)
	if refused, loader := b.outcome(old); !refused || loader != "" || next.refused {
		t.Errorf("%v %q, next %v", refused, loader, next.refused)
	}
}

func TestCancelledPermitCountsDocumentWithoutLoader(t *testing.T) {
	b, p := piped(t)
	ctx, cancel := context.WithCancel(t.Context())
	permit := b.grant(ctx, anywhere)
	p.document(t, "first")
	if got := decision(p.next(t)); got != "continueRequest first" {
		t.Fatal(got)
	}
	cancel()
	p.send(t, `{"method":"Fetch.requestPaused","sessionId":"S","params":{"requestId":"late","frameId":"main","resourceType":"Document","request":{"url":%q,"method":"GET"}}}`, site)
	if got := decision(p.next(t)); got != "failRequest late" {
		t.Fatal(got)
	}
	if refused, loader := b.outcome(permit); !refused || loader != "loader first" {
		t.Errorf("after cancellation: refused %v, loader %q", refused, loader)
	}
}

// A document of the page without a loader ID could never be reported, so it is
// refused. Nothing else needs the ID.
func TestDocumentNeedsItsLoader(t *testing.T) {
	for name, field := range map[string]string{"absent": "", "empty": `"networkId":"",`} {
		t.Run(name, func(t *testing.T) {
			b, p := piped(t)
			try := func(frame, kind, want string) {
				t.Helper()
				p.send(t, `{"method":"Fetch.requestPaused","sessionId":"S","params":{"requestId":"1",`+field+`"frameId":%q,"resourceType":%q,"request":{"url":%q,"method":"GET"}}}`, frame, kind, site)
				if got := decision(p.next(t)); got != want+" 1" {
					t.Errorf("%s %s: sent %s", frame, kind, got)
				}
			}
			try("main", "Script", "continueRequest")
			try("child", "Document", "continueRequest")
			for _, last := range []string{"", "loader A"} {
				before, permit := b.grant(t.Context(), anywhere), b.grant(t.Context(), anywhere)
				if last != "" {
					p.document(t, "A")
					p.next(t)
				}
				try("main", "Document", "failRequest")
				after := b.grant(t.Context(), anywhere)
				if refused, loader := b.outcome(permit); !refused || loader != last || before.refused || after.refused {
					t.Errorf("%v %q, before %v, after %v", refused, loader, before.refused, after.refused)
				}
			}
		})
	}
}

// Each case has a fresh permit, so no earlier refusal can hide a missing one.
func TestOutcomeCountsOnlyThePage(t *testing.T) {
	b, p := piped(t)
	for _, c := range []struct {
		name, session, frame, method, url string
		refused                           bool
	}{
		{"allowed", "S", "main", "GET", site, false},
		{"form", "S", "main", "POST", site, true},
		{"other method", "S", "main", "HEAD", site, true},
		{"unreadable", "S", "main", "GET", "http://127.0.0.1:1/%zz", true},
		{"out of scope", "S", "main", "GET", "http://10.0.0.1/", true},
		{"not permitted", "S", "main", "GET", "http://127.0.0.1:1/b", true},
		{"frame form", "S", "child", "POST", site, false},
		{"frame unreadable", "S", "child", "GET", "http://127.0.0.1:1/%zz", false},
		{"popup", "P", "popup", "GET", site, false},
		{"popup with our frame", "P", "main", "POST", site, false},
	} {
		permit := b.grant(t.Context(), func(u *url.URL) bool { return u.String() == site })
		p.request(t, "1", c.session, c.frame, c.method, c.url)
		want, loader := "failRequest 1", ""
		if c.name == "allowed" {
			want, loader = "continueRequest 1", "loader 1"
		}
		if got := decision(p.next(t)); got != want {
			t.Errorf("%s: sent %s", c.name, got)
		}
		if refused, got := b.outcome(permit); refused != c.refused || got != loader {
			t.Errorf("%s: %v %q", c.name, refused, got)
		}
	}

	// Nor does closing a popup count.
	permit := b.grant(t.Context(), anywhere)
	p.send(t, attached, "P", "popup", "page")
	for range 3 {
		p.next(t)
	}
	if refused, loader := b.outcome(permit); refused || loader != "" {
		t.Errorf("after a popup: %v %q", refused, loader)
	}
}

// With 256 refusals in line the reader has to wait, but not with mu held. Each
// request is still refused exactly once, whatever permit comes next.
func TestFullLineOfRefusals(t *testing.T) {
	for _, end := range []string{"read", "closed"} {
		t.Run(end, func(t *testing.T) {
			b, p := piped(t)
			permit := b.grant(t.Context(), anywhere)
			stalled := stall(t, t.Context(), b.conn, p)
			var want []string
			for i := range cap(b.conn.posts) + 10 { // the last ones fit the smallest pipe
				p.request(t, fmt.Sprint(i), "S", "main", "POST", site)
				want = append(want, fmt.Sprint("failRequest ", i))
			}
			eventually(t, func() bool {
				return running("browser.(*Browser).event(", "browser.(*Browser).refuse(", "browser.(*conn).post(", "chan send")
			})
			within(t, func() {
				if refused, loader := b.outcome(permit); !refused || loader != "" {
					t.Errorf("%v %q", refused, loader)
				}
			})
			within(t, func() { b.grant(t.Context(), anywhere) })
			if end == "closed" {
				within(t, b.Close)
				if err := receive(t, stalled); !errors.Is(err, ErrClosed) {
					t.Error(err)
				}
				return
			}
			p.resume(t, stalled)
			var got []string
			for range want {
				got = append(got, decision(p.next(t)))
			}
			if got = append(got, p.marked(t, b.conn)...); !slices.Equal(got, want) {
				t.Errorf("sent %q", got)
			}
		})
	}
}

// lock puts a file in the profile that cannot be deleted before the test ends.
func lock(t *testing.T, b *Browser) (file string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can delete the file")
	}
	locked := filepath.Join(b.dir, "profile", "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	return filepath.Join(locked, "file")
}

// Files that cannot be deleted are reported by every Cleanup, without saying where
// they are. Everything else is still cleaned up.
func TestLeftoverProfileIsReported(t *testing.T) {
	b, _ := piped(t)
	permit := b.grant(t.Context(), anywhere)
	file := lock(t, b)
	reports := make(chan error, 4)
	for range cap(reports) {
		go b.Close()
		go func() { reports <- b.Cleanup() }()
	}
	for range cap(reports) {
		if err := receive(t, reports); err != ErrLeftover || strings.Contains(err.Error(), "/") {
			t.Errorf("reported %v", err)
		}
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("nothing was left over: %v", err)
	}
	receive(t, b.exited)
	receive(t, b.conn.done)
	receive(t, permit.ctx.Done())
	if n := len(b.desk.(fakeDesk).restored); n != 1 {
		t.Errorf("the window rule was turned off %d times", n)
	}
}

// A permit ends with the connection, not with the process. One that is granted in
// between does not outlive Close either.
func TestPermitsEndBeforeTheProcess(t *testing.T) {
	b, _ := piped(t)
	reaped := make(chan struct{})
	exit := sync.OnceFunc(func() { close(reaped) })
	defer exit() // or a failure would wait for it
	b.exited = reaped
	permit := b.grant(t.Context(), anywhere)
	done := make(chan error, 1)
	go func() { done <- b.Cleanup() }()
	receive(t, permit.ctx.Done())
	permit = b.grant(t.Context(), anywhere)
	exit()
	if err := receive(t, done); err != nil {
		t.Error(err)
	}
	if permit.ctx.Err() == nil {
		t.Error("a permit outlived the browser")
	}
}

// The process can exit by itself while the rest of its group could not be killed.
func TestUnkilledGroupIsReported(t *testing.T) {
	for _, c := range []struct {
		kill   error
		exited bool
		want   bool
	}{
		{nil, true, true},
		{syscall.ESRCH, true, true}, // everything had already exited
		{syscall.EPERM, true, false},
		{syscall.EACCES, true, false},
		{syscall.EINVAL, true, false},
		{nil, false, false},
		{syscall.ESRCH, false, false},
		{syscall.EPERM, false, false},
	} {
		if got := gone(c.kill, c.exited); got != c.want {
			t.Errorf("kill %v, exited %v: %v", c.kill, c.exited, got)
		}
	}
}

// Without word that the process has exited, Close still returns, after deleting
// what it can. That is never reported as clean.
func TestUnreapedProcessIsReported(t *testing.T) {
	b, _ := piped(t)
	b.exited = make(chan struct{})
	defer close(b.exited) // or a failure would wait for it
	reports := make(chan error, 1)
	go func() { reports <- b.Cleanup() }()
	if err := receive(t, reports); err != ErrLeftover {
		t.Errorf("reported %v", err)
	}
	if _, err := os.Stat(b.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the profile is still there: %v", err)
	}
	if n := len(b.desk.(fakeDesk).restored); n != 1 {
		t.Errorf("the window rule was turned off %d times", n)
	}
}
