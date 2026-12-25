package browser

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Browser is one Chromium process with one page. The page loads a document only
// while an action has a permit for it.
type Browser struct {
	scope  scope
	desk   compositor
	app    string
	dir    string // holds the profile, and is deleted by Close
	cmd    *exec.Cmd
	exited chan struct{}
	conn   *conn
	once   sync.Once
	ready  chan struct{} // closed when the page is attached

	mu      sync.Mutex
	target  string // the page, and also the ID of its main frame
	session string
	permit  *permit
}

// permit lets one action load documents in the main frame. Without one, nothing
// may navigate the page.
type permit struct {
	ctx      context.Context // ends with the permit
	end      context.CancelFunc
	allow    func(*url.URL) bool
	releases sync.WaitGroup // allowed documents whose release is not yet written or dropped
	refused  bool
	loader   string // the last document allowed, whether or not its release was written
}

// Close kills the browser and deletes its profile. It is safe to call at any
// time and more than once. Every call returns only after the cleanup.
func (b *Browser) Close() {
	b.once.Do(func() {
		b.conn.shut()
		_ = syscall.Kill(-b.cmd.Process.Pid, syscall.SIGKILL)
		<-b.exited
		b.replace(nil)
		b.restore()
		// Sandboxed children may still be exiting.
		for range 50 {
			if os.RemoveAll(b.dir) == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

func (b *Browser) restore() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b.desk.restore(ctx, b.app)
}

// event runs on the reader goroutine, so it never waits for a reply or for the
// release of a document. It also never posts with mu held, because a post can wait
// for a stuck browser, and replace needs mu.
func (b *Browser) event(m message) {
	var p struct {
		SessionID  string
		RequestID  string
		NetworkID  string
		FrameID    string
		Type       string
		TargetInfo struct{ TargetID, Type string }
		Request    struct{ URL, Method string }
	}
	if len(m.Params) > 0 && json.Unmarshal(m.Params, &p) != nil {
		return // a request in it stays paused
	}
	switch m.Method {
	case "Target.attachedToTarget":
		if p.TargetInfo.Type != "page" {
			return
		}
		b.mu.Lock()
		if b.target == "" {
			b.target, b.session = p.TargetInfo.TargetID, p.SessionID
			close(b.ready)
		}
		other := p.TargetInfo.TargetID != b.target
		b.mu.Unlock()
		if other {
			// It arrives paused and must be resumed before it can close. Until
			// then its requests stop here too, and all of them are refused.
			b.conn.post(p.SessionID, "Fetch.enable", nil)
			b.conn.post(p.SessionID, "Runtime.runIfWaitingForDebugger", nil)
			b.conn.post("", "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID})
		}
	case "Target.detachedFromTarget":
		b.mu.Lock()
		ours := p.SessionID == b.session
		b.mu.Unlock()
		if ours {
			go b.Close()
		}
	case "Inspector.targetCrashed":
		go b.Close()
	case "Browser.downloadWillBegin":
		b.mu.Lock()
		if b.permit != nil {
			b.permit.refused = true
		}
		b.mu.Unlock()
	case "Page.javascriptDialogOpening":
		// Leaving a page is ours to decide. Every other dialog is dismissed.
		b.conn.post(m.Session, "Page.handleJavaScriptDialog", map[string]any{"accept": p.Type == "beforeunload"})
	case "Fetch.requestPaused":
		b.mu.Lock()
		main := p.FrameID == b.target
		ok := b.target != "" && m.Session == b.session && b.permits(main, p.NetworkID, p.Request.Method, p.Request.URL)
		if ok && main {
			b.permit.releases.Add(1)
			go b.release(b.permit, m.Session, p.RequestID)
		}
		b.mu.Unlock()
		switch {
		case !ok:
			b.refuse(m.Session, p.RequestID)
		case !main:
			b.conn.post(m.Session, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID})
		}
	}
}

// permits is called with mu held.
func (b *Browser) permits(main bool, loader, method, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || method != "GET" {
		return false
	}
	if !main {
		return b.scope.site(u)
	}
	p := b.permit
	if p == nil || p.ctx.Err() != nil {
		return false
	}
	if !b.scope.site(u) || !p.allow(u) {
		p.refused = true
		return false
	}
	// A navigation request carries the loader ID of the document it becomes.
	p.loader = loader
	return true
}

// release lets one document load unless its permit ends first. It waits for a
// hold on the action to end and for its place in the pipe, so the reader must not
// run it.
func (b *Browser) release(p *permit, session, id string) {
	err := turn.Wait(p.ctx)
	if err == nil {
		var q *command
		if q, err = b.conn.queue(session, "Fetch.continueRequest", map[string]any{"requestId": id}, nil); err == nil {
			err = b.conn.send(p.ctx, q)
		}
	}
	p.releases.Done()
	// An error from send means that no whole command was written. Without one,
	// the release has left, even if the permit ended meanwhile.
	if err != nil {
		b.refuse(session, id)
	}
}

// refuse aborts a request, which leaves the current page in place instead of an
// error page.
func (b *Browser) refuse(session, id string) {
	b.conn.post(session, "Fetch.failRequest", map[string]any{"requestId": id, "errorReason": "Aborted"})
}

// grant replaces the current permit with one that ends with ctx at the latest.
// allow narrows the session's scope. It is called with mu held. Cancelling ctx
// drops waiting releases too, but only replace waits until they are gone.
func (b *Browser) grant(ctx context.Context, allow func(*url.URL) bool) *permit {
	p := &permit{allow: allow}
	p.ctx, p.end = context.WithCancel(ctx)
	b.replace(p)
	return p
}

// replace ends the current permit. Once it returns, no release under the old one
// can still be written, however long it was held or stuck in line. Those that
// were already written stand. Do not call it with mu held.
func (b *Browser) replace(p *permit) {
	b.mu.Lock()
	old := b.permit
	b.permit = p
	b.mu.Unlock()
	if old != nil {
		old.end()
		old.releases.Wait()
	}
}

// outcome reports whether a permit refused anything, and the last document that
// it allowed.
func (b *Browser) outcome(p *permit) (refused bool, loader string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return p.refused, p.loader
}
