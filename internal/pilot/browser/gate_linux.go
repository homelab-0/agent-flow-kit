package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Browser is one Chromium process with one page. The page loads a document only
// while an action has a permit for it. Neither the end of the process nor that of
// the connection closes it. So the driver that starts it must watch exited and
// conn.done, call Close as soon as either closes, and let Close return before it
// starts another.
type Browser struct {
	scope scope
	desk  compositor
	app   string
	dir   string // holds the profile, and is deleted by Close

	// cmd must have been started as the leader of a new process group. Close kills
	// that group by number, so it misses a descendant that has left the group. The
	// number stays taken while any member is left. After that another group can get
	// it, which is why Close must follow the exit promptly.
	cmd *exec.Cmd
	// exited is closed by the only caller of cmd.Wait, once that has returned.
	// Output must go to files, or Wait also waits for every descendant that has
	// inherited a pipe.
	exited chan struct{}

	conn  *conn // set before the browser can cause an event
	once  sync.Once
	clean bool          // written inside once
	ready chan struct{} // closed when the page is attached

	mu      sync.Mutex
	target  string // the page, and also the ID of its main frame
	session string
	permit  *permit
	older   string   // the last document allowed under a permit that has ended
	pause   bool     // a challenge has the page until an action takes over
	list    *listing // what the last Home or Search that began has found. Nil before the first.

	// These are about the running action, and only change while it has a permit.
	// latest is the last document allowed, and accepted the last one that arrive
	// returned.
	latest, accepted string

	turn chan struct{} // holds one entry while an action runs
	page page          // the document that has our script. It need not be accepted.
}

// permit lets one action load documents in the main frame. Without one, nothing
// may navigate the page.
type permit struct {
	ctx      context.Context // ends with the permit
	end      context.CancelFunc
	allow    func(*url.URL) bool
	releases sync.WaitGroup // allowed documents whose release is not yet written or dropped
	refused  bool           // see outcome
	denied   error          // the first denial by the check of ctx that kept a release back
	loader   string         // the last document allowed, whether or not its release was written
}

// ErrLeftover: a process of the browser or part of its profile may remain. The text
// never says where, so that it can be shown and logged.
var ErrLeftover = errors.New("the Pilot browser may have left a process or browsing data behind")

// exitLimit is how long Close waits for a killed browser to be gone.
const exitLimit = 5 * time.Second

// Close revokes the permit, kills the browser and deletes its profile. It is safe
// to call at any time and more than once. Every call returns only after the one
// attempt at this, which gives up after a few seconds. Cleanup tells whether it
// succeeded.
func (b *Browser) Close() {
	b.once.Do(func() {
		b.conn.shut()
		kill := syscall.Kill(-b.cmd.Process.Pid, syscall.SIGKILL)
		b.replace(nil) // however long the exit takes
		b.mu.Lock()
		b.pause = false // for good, because handOff looks for the end of conn
		b.mu.Unlock()
		exited := false
		select {
		case <-b.exited:
			exited = true
		case <-time.After(exitLimit):
		}
		b.replace(nil) // one may have been granted meanwhile
		b.restore()
		// Sandboxed children may still be exiting.
		for range 50 {
			if os.RemoveAll(b.dir) == nil {
				// A process that may still run could write there again.
				b.clean = gone(kill, exited)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// gone tells whether the browser has ended, from the result of killing its group and
// whether the process was reaped. ESRCH means that the group was already empty.
// After any other error a member may live on, even if the process itself is gone.
func gone(kill error, exited bool) bool {
	return exited && (kill == nil || errors.Is(kill, syscall.ESRCH))
}

// Cleanup is Close for a caller that can report ErrLeftover, its only error. Every
// call gives the same answer, whoever closed the browser first. Without an error
// the process was reaped, its group was killed or already empty, and the profile is
// gone. The kernel reports success if it could signal any member, so the driver must
// not put a process in the group that it has no right to kill.
//
// There is no second attempt. The group's number and the profile's path may belong
// to something else by then, and only whoever created the profile can tell. That
// code must never reuse the path, and can delete the rest later through a handle
// that it has kept since creating the directory.
func (b *Browser) Cleanup() error {
	b.Close()
	if !b.clean {
		return ErrLeftover
	}
	return nil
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
		SessionID    string
		RequestID    string
		NetworkID    string
		FrameID      string
		ResourceType string
		Type         string
		TargetInfo   struct{ TargetID, Type string }
		Request      struct{ URL, Method string }
	}
	if len(m.Params) > 0 && json.Unmarshal(m.Params, &p) != nil {
		return // a request in it stays paused
	}
	switch m.Method {
	case "Target.attachedToTarget":
		// Without both IDs a page can be neither ours nor closed. It gets no
		// command, so it stays paused.
		if p.TargetInfo.Type != "page" || p.TargetInfo.TargetID == "" || p.SessionID == "" {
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
		// A popup that closes, by itself or because of us, ends nothing else.
		b.mu.Lock()
		ours := p.SessionID != "" && p.SessionID == b.session
		b.mu.Unlock()
		if ours {
			go b.Close()
		}
	case "Inspector.targetCrashed":
		// Any crash ends the browser, even that of a popup.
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
		// Only a document for the main frame needs the permit. Any other named frame
		// counts as a child. Without a frame or a type the request could be such a
		// document, so it is refused.
		main := p.FrameID == b.target && p.ResourceType == "Document"
		ok := b.target != "" && p.FrameID != "" && p.ResourceType != "" && m.Session == b.session &&
			b.permits(main, p.NetworkID, p.Request.Method, p.Request.URL)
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

// permits is called with mu held. main means a document for the main frame. A
// permit whose context has ended stays in place until replaced, and still counts it.
func (b *Browser) permits(main bool, loader, method, raw string) bool {
	u, err := url.Parse(raw)
	ok := err == nil && method == "GET" && b.scope.site(u)
	if !main {
		return ok
	}
	p := b.permit
	if p == nil {
		return false
	}
	// Without a loader ID, outcome could not report the document. An older one is
	// a redirect of a navigation that an earlier permit let through.
	if p.ctx.Err() != nil || !ok || loader == "" || loader == b.older || !p.allow(u) {
		p.refused = true
		return false
	}
	// A navigation request carries the loader ID of the document it becomes.
	p.loader, b.latest = loader, loader
	return true
}

// release lets one document load unless its permit ends first. It waits for a
// hold on the action to end and for its place in the pipe, so the reader must not
// run it.
func (b *Browser) release(p *permit, session, id string) {
	err := wait(p.ctx)
	if err == nil {
		var q *command
		if q, err = b.conn.queue(session, "Fetch.continueRequest", map[string]any{"requestId": id}, nil); err == nil {
			err = b.conn.send(p.ctx, q)
			// send has no other error than these and a refusal.
			if err != nil && err != p.ctx.Err() && !errors.Is(err, ErrClosed) {
				err = denial{err}
			}
		}
	}
	if err != nil {
		// p, because b.permit may be a later one. This comes before Done, so the
		// outcome is final once replace has returned.
		b.mu.Lock()
		p.refused = true
		if why, ok := err.(denial); ok && p.denied == nil {
			p.denied = why
		}
		b.mu.Unlock()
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
	b.replaceIf(p, func(*permit) bool { return true })
}

// replaceIf is replace if ok accepts the current permit, which can be nil. Otherwise
// it changes nothing and returns false. It calls ok with mu held.
func (b *Browser) replaceIf(p *permit, ok func(old *permit) bool) bool {
	b.mu.Lock()
	old := b.permit
	if !ok(old) {
		b.mu.Unlock()
		return false
	}
	b.permit = p
	if old != nil && old.loader != "" {
		b.older = old.loader
	}
	b.mu.Unlock()
	if old != nil {
		old.end()
		old.releases.Wait()
	}
	return true
}

// outcome reports whether a document for the main frame was refused under this
// permit, for any reason, or a download started. A document that was allowed but
// dropped before its release was written counts too. It also reports the last
// document allowed. Nothing else is a refusal: not a child frame, a subresource, a
// request without its frame or type, or a popup that was closed. So without a
// refusal or a document, a caller knows only that nothing was observed.
func (b *Browser) outcome(p *permit) (refused bool, loader string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return p.refused, p.loader
}
