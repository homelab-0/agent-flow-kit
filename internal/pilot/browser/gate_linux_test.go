package browser

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
	// A redirect has the loader ID of the navigation that it continues. The next
	// permit must not take an older one for its own.
	check("new permit", "S", "main", "GET", site, allow)
	permit = b.grant(t.Context(), anywhere)
	check("new permit", "S", "main", "GET", site, refuse)
	if refused, loader := b.outcome(permit); !refused || loader != "" {
		t.Errorf("after an older navigation: %v %q", refused, loader)
	}
	b.replace(nil)
	check("permit over", "S", "main", "GET", site, refuse)

	// The person may also send forms, but only to the site that asked and the
	// search site.
	if !b.entrust(t.Context(), "", at(t, "http://127.0.0.3:1/login")) {
		t.Fatal("no handoff")
	}
	check("handoff", "S", "main", "GET", "http://127.0.0.3:1/next", allow)
	check("handoff form", "S", "main", "POST", "http://127.0.0.3:1/login", allow)
	check("handoff to the search site", "S", "main", "POST", site, allow)
	check("handoff to another site", "S", "main", "GET", "http://127.0.0.4:1/", refuse)
	check("handoff to a private site", "S", "main", "POST", "http://10.0.0.1/", refuse)
	check("handoff by another method", "S", "main", "PUT", site, refuse)
	check("handoff frame form", "S", "child", "POST", site, refuse)
	p.send(t, `{"method":"Fetch.requestPaused","sessionId":"S","params":{"requestId":"nameless","frameId":"main","resourceType":"Document","request":{"url":%q,"method":"POST"}}}`, site)
	if got := decision(p.next(t)); got != "failRequest nameless" {
		t.Errorf("handoff without a loader: %s", got)
	}
	b.replace(nil)
	check("handoff over", "S", "main", "GET", site, refuse)
}

func TestDownloadIsARefusal(t *testing.T) {
	b, p := piped(t)
	download := func() {
		p.send(t, `{"method":"Browser.downloadWillBegin","params":{}}`)
		p.document(t, "after") // decided once the download was seen
		p.next(t)
	}
	download() // without a permit there is nothing to record
	permit := b.grant(t.Context(), anywhere)
	download()
	if refused, _ := b.outcome(permit); !refused {
		t.Error("a download was not recorded")
	}
}

const detached = `{"method":"Target.detachedFromTarget","params":{"sessionId":%q}}`

// The first page is ours. Any later one closes without loading anything.
func TestSecondPageIsClosed(t *testing.T) {
	b, p := piped(t)
	b.mu.Lock()
	b.target, b.session = "", ""
	b.mu.Unlock()
	p.request(t, "early", "", "main", "GET", site)
	p.send(t, attached, "W", "worker", "service_worker")
	p.send(t, attached, "S", "main", "page")
	receive(t, b.ready)
	b.grant(t.Context(), anywhere)
	p.send(t, attached, "P", "popup", "page")
	p.request(t, "popup", "P", "popup", "GET", site)
	p.document(t, "ours")
	var got []string
	for range 6 {
		f := p.next(t)
		session := ""
		if f.Session != nil {
			session = *f.Session
		}
		if f.Method == "Target.closeTarget" && string(f.Params) != `{"targetId":"popup"}` {
			t.Errorf("closed %s", f.Params)
		}
		got = append(got, session+": "+decision(f))
	}
	want := []string{": failRequest early", "P: enable", "P: Runtime.runIfWaitingForDebugger", ": Target.closeTarget", "P: failRequest popup"}
	// The release has its own goroutine, so it can be anywhere among them.
	ours := slices.Index(got, "S: continueRequest ours")
	if ours < 0 || !slices.Equal(slices.Delete(slices.Clone(got), ours, ours+1), want) {
		t.Errorf("sent %q", got)
	}
	p.send(t, detached, "P")
	p.document(t, "later")
	if got := decision(p.next(t)); got != "continueRequest later" {
		t.Errorf("after the other page closed: %s", got)
	}
	stillOpen(t, b)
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

// A release that is already written stands. It is not also refused, and nothing
// sends it again.
func TestWrittenReleaseStands(t *testing.T) {
	eachEnd(t, "", func(t *testing.T, _ *Browser, p *peer, _ *turn.Hold, end func()) {
		p.document(t, "1")
		if got := decision(p.next(t)); got != "continueRequest 1" {
			t.Fatalf("sent %s", got)
		}
		end()
	})
}

// The release has reached the front of the line, but the pipe has no room for
// even its first byte. Ending the permit still drops it and costs nothing else.
func TestReleaseStuckAtAFullPipe(t *testing.T) {
	eachEnd(t, "failRequest 1", func(t *testing.T, b *Browser, p *peer, _ *turn.Hold, end func()) {
		filled := 0
		for filled == 0 { // a write that starts in time stops only when the pipe is full
			if err := b.conn.w.SetWriteDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			filled, _ = b.conn.w.Write(make([]byte, 1<<20))
		}
		p.document(t, "1")
		eventually(t, func() bool { return running("browser.(*Browser).release(", "os.(*File).Write(") })
		end()
		// Only replace waits for the write to give up. Cancelling does not.
		eventually(t, func() bool { return !running("browser.(*Browser).release(") })
		if _, err := io.CopyN(io.Discard, p.in, int64(filled)); err != nil {
			t.Fatal(err)
		}
	})
}

// A document that arrives during a hold is released once, after the hold, or not
// at all if its permit ends first.
func TestHeldReleaseLeavesOnce(t *testing.T) {
	held := func(t *testing.T, b *Browser, p *peer, hold *turn.Hold) {
		t.Helper()
		hold.Set(true)
		p.document(t, "1")
		eventually(t, func() bool { return running("browser.(*Browser).release(", "turn.Wait(") })
		if sent := p.marked(t, b.conn); len(sent) != 0 {
			t.Fatalf("sent %q during the hold", sent)
		}
	}
	eachEnd(t, "failRequest 1", func(t *testing.T, b *Browser, p *peer, hold *turn.Hold, end func()) {
		held(t, b, p, hold)
		end()
		hold.Set(false)
	})
	b, p, hold, _ := granted(t)
	held(t, b, p, hold)
	stalled := stall(t, t.Context(), b.conn, p)
	joined(t, b.conn, func() { hold.Set(false) })
	hold.Set(true) // too late
	p.resume(t, stalled)
	if got := p.marked(t, b.conn); !slices.Equal(got, []string{"continueRequest 1"}) {
		t.Errorf("sent %q", got)
	}
}

// Half a release cannot be taken back or finished. The connection closes before
// anything can follow it, and before the permit counts as ended.
func TestPartialReleaseClosesTheConnection(t *testing.T) {
	b, p := piped(t)
	permit := b.grant(t.Context(), anywhere)
	p.document(t, strings.Repeat("1", 1<<20)) // larger than the pipe
	if _, err := p.in.Peek(1); err != nil {
		t.Fatal(err)
	}
	b.replace(nil)
	if refused, _ := b.outcome(permit); !refused {
		t.Error("half a release did not count as a refusal")
	}
	select {
	case <-b.conn.done:
	default:
		t.Error("the release was still being written")
	}
	if err := b.conn.call(t.Context(), "", "Test.next", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("next call: %v", err)
	}
	if rest, err := io.ReadAll(p.in); err != nil || bytes.IndexByte(rest, 0) >= 0 || bytes.Contains(rest, []byte("failRequest")) {
		t.Errorf("something followed half a release: %v", err)
	}
}

// Events are answered in order, but neither the answers nor a document's release
// keep the reader from the reply behind them.
func TestEventsDoNotWaitForWrites(t *testing.T) {
	b, p := piped(t)
	permit := b.grant(t.Context(), anywhere)
	answered := start(t.Context(), b.conn, "Test.answered")
	id := p.next(t).ID
	stalled := stall(t, t.Context(), b.conn, p)
	p.document(t, "document")
	p.request(t, "frame", "S", "child", "GET", site)
	p.send(t, `{"method":"Page.javascriptDialogOpening","sessionId":"S","params":{"type":"beforeunload"}}`)
	p.send(t, `{"method":"Page.javascriptDialogOpening","sessionId":"S","params":{"type":"confirm"}}`)
	p.request(t, "form", "S", "main", "POST", site)
	p.send(t, `{"id":%d}`, id)
	if err := receive(t, answered); err != nil {
		t.Error(err)
	}
	within(t, func() {
		if _, loader := b.outcome(permit); loader != "loader document" {
			t.Errorf("loader %q", loader)
		}
	})
	p.resume(t, stalled)
	var got []string
	released := 0
	for range 5 {
		f := p.next(t)
		switch d := decision(f); d {
		case "Page.handleJavaScriptDialog":
			got = append(got, string(f.Params))
		case "continueRequest document":
			released++ // its own goroutine, so anywhere among them
		default:
			got = append(got, d)
		}
	}
	want := []string{"continueRequest frame", `{"accept":true}`, `{"accept":false}`, "failRequest form"}
	if !slices.Equal(got, want) || released != 1 {
		t.Errorf("%q and %d releases", got, released)
	}
}

// With 256 answers in line the reader has to wait. Ending a permit and Close do
// not, although the browser never reads again.
func TestCloseDoesNotWaitForEvents(t *testing.T) {
	b, p := piped(t)
	b.grant(t.Context(), anywhere)
	stalled := stall(t, t.Context(), b.conn, p)
	for range 300 {
		p.send(t, `{"method":"Page.javascriptDialogOpening","sessionId":"S","params":{"type":"alert"}}`)
	}
	eventually(t, func() bool { return running("browser.(*Browser).event(", "browser.(*conn).post(", "chan send") })
	within(t, func() { b.replace(nil) })
	within(t, b.Close)
	if err := receive(t, stalled); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
}

// Whatever ends the browser, a release in line is dropped, and every Close
// returns only once the process and its files are gone.
func TestCloseCleansUp(t *testing.T) {
	for name, event := range map[string]string{
		"closed":   "",
		"crashed":  `{"method":"Inspector.targetCrashed","sessionId":%q}`,
		"detached": detached,
	} {
		t.Run(name, func(t *testing.T) {
			b, p := piped(t)
			permit := b.grant(t.Context(), anywhere)
			stalled := stall(t, t.Context(), b.conn, p)
			joined(t, b.conn, func() { p.document(t, "1") })
			if event == "" {
				go b.Close()
			} else {
				p.send(t, event, "S")
			}
			if err := receive(t, stalled); !errors.Is(err, ErrClosed) {
				t.Error(err)
			}
			for range 2 {
				within(t, b.Close)
				if err := b.Cleanup(); err != nil {
					t.Error(err)
				}
				select {
				case <-b.exited:
				default:
					t.Error("the process is still running")
				}
				if _, err := os.Stat(b.dir); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the profile is still there: %v", err)
				}
			}
			if permit.ctx.Err() == nil {
				t.Error("the permit outlived the browser")
			}
			restored := b.desk.(fakeDesk).restored
			if len(restored) != 1 || <-restored != "app" {
				t.Error("the window rule was not turned off once")
			}
			// An event may still be on its way. Not even a new permit helps it.
			late := b.grant(t.Context(), anywhere)
			b.event(message{Method: "Fetch.requestPaused", Session: "S", Params: []byte(`{"requestId":"2","networkId":"loader 2","frameId":"main","resourceType":"Document","request":{"url":"` + site + `","method":"GET"}}`)})
			within(t, late.releases.Wait)
			if refused, loader := b.outcome(late); !refused || loader != "loader 2" {
				t.Errorf("late document: refused %v, loader %q", refused, loader)
			}
			if rest, err := io.ReadAll(p.in); err != nil || bytes.IndexByte(rest, 0) >= 0 {
				t.Errorf("a whole command was sent, or the pipe is open: %v", err)
			}
		})
	}
}
