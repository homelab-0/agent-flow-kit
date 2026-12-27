package main

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// nativeConsent decides what a press in the ESC panel counts for. It keeps the
// source and terms behind each Start, the session that came of one, and the
// question that is open, as companion.Run asks of its caller.
//
// It has no lock of its own. Its owner guards every method with one lock, the
// same for all of them, and holds it for the whole call. No method waits, and
// none calls back except grant and update's f, which run under that lock. Only
// nativeQuestion.wait blocks, so call it without the lock.
//
// Permission checks (turn.WithCheck) and the end that grant returns run under
// the lock too. They must return at once and must not take it.
//
// Once permission is lost, nothing can be opened, updated or approved, but nothing
// here watches for that. The panel goes on showing the session and its question until
// the owner calls stop with the reason. So the owner must wait for the end of the
// session's ctx, and a check that refuses for good must also end that ctx, or nobody
// is woken, neither the owner nor nativeQuestion.wait.
type nativeConsent struct {
	ctx    context.Context // of companion.Run
	closed bool            // the panel is gone or was told to quit
	serial int             // the last ID, for a Start or a question

	scope   string
	input   voice.Input // the actual source, zero if there is none
	offered int         // the ID that Start or Retry has now, 0 if it is off
	retired bool        // see retire

	session *nativeSession  // from its Start until finish, even if it has ended
	asked   *nativeQuestion // open, or allowed and not used yet
	shown   companion.View  // only what update may change counts, see view
}

// nativeSession is what came of one Start. Every later call names it, so that work
// left over from an older one changes nothing.
type nativeSession struct {
	ctx    context.Context // the grant. All work of the session must end with it
	input  voice.Input     // the only source that may be opened
	end    context.CancelFunc
	ended  bool
	active bool // the microphone may be open
}

// nativeQuestion is one search to approve.
type nativeQuestion struct {
	id          int
	query, text string // as it is searched for, and as it is asked
	ctx         context.Context
	start       *nativeSession
	decided     chan struct{} // closed when it is allowed or taken back
	allowed     bool          // but only use says whether that still counts
}

// nativeDo is what is left for the owner to do about a press, without the lock.
type nativeDo int

const (
	nativeNothing   nativeDo = iota
	nativeLook               // look for a microphone, open none, then call offer
	nativeSetUp              // set up the session, and call finish when it is over
	nativeInterrupt          // stop the current work of the session, which goes on if it still has permission
	nativeQuit               // cancel the context of companion.Run
)

// newNativeConsent is for one companion.Run with ctx. last is the serial of the
// state before it, or 0, because no ID may ever be used twice.
func newNativeConsent(ctx context.Context, last int) *nativeConsent {
	return &nativeConsent{ctx: ctx, serial: last}
}

// next returns a new ID, or 0 if there are none left that the panel can hold.
func (c *nativeConsent) next() int {
	if c.serial >= math.MaxInt32 {
		return 0
	}
	c.serial++
	return c.serial
}

// offer sets what Start would agree to: scope, with all terms, and in, the
// source that was just found, or the zero Input if none was. Then there is only
// a Retry, which can do no more than look. detail is a remark, not a term.
//
// The offer gets a new ID, unless the same one is still there unused. Another
// source with the same name is another offer. offer reports whether there is one.
// There is none while a session exists. If the terms or the source differ from
// what that session was started with, this ends it. Offer again after finish.
func (c *nativeConsent) offer(scope string, in voice.Input, detail string) bool {
	if in.ID == "" || in.Name == "" {
		in = voice.Input{} // nothing that can be opened, or nothing to show
	}
	same := scope == c.scope && in == c.input
	if c.session != nil {
		if !same {
			c.stop("The microphone or the terms changed. Check them before you start again.")
		}
		return false
	}
	if c.closed || c.retired || c.ctx.Err() != nil || strings.TrimSpace(scope) == "" {
		c.offered = 0
		return false
	}
	c.shown = companion.View{Detail: detail}
	if c.offered == 0 || !same {
		c.scope, c.input, c.offered = scope, in, c.next()
	}
	return c.offered != 0
}

// press takes a word from the action callback of companion.Run. It checks the
// word against what is current now, uses it up in the same step and says what is
// left to do. It leaves mute, unmute and shown to the owner, and ignores
// everything that is stale, repeated or malformed.
//
// grant is called only for a Start with a source. It makes the permission for
// that session, which begins with this press. Its context must come from the one
// of companion.Run, and the function that it returns must end it.
func (c *nativeConsent) press(word string, grant func() (context.Context, context.CancelFunc, error)) (nativeDo, *nativeSession) {
	verb, id, _ := strings.Cut(word, " ")
	switch {
	case word == "quit":
		c.close()
		return nativeQuit, nil
	case word == "end":
		c.stop("Ended.")
	case word == "stop":
		if s := c.session; s != nil && s.active && !s.ended {
			c.withdraw()
			return nativeInterrupt, s
		}
		c.stop("Stopped.")
	case c.closed || c.ctx.Err() != nil:
	case verb == "start" && c.offered != 0 && id == strconv.Itoa(c.offered):
		return c.start(grant)
	case (verb == "allow" || verb == "decline") && c.asked != nil && id == strconv.Itoa(c.asked.id):
		c.answer(verb == "allow")
	}
	return nativeNothing, nil
}

// start uses up the offer. There is one only while there is no session, and so no
// question either.
func (c *nativeConsent) start(grant func() (context.Context, context.CancelFunc, error)) (nativeDo, *nativeSession) {
	c.offered = 0
	if c.input == (voice.Input{}) {
		c.shown = companion.View{Detail: "Looking for a microphone. Mic off."}
		return nativeLook, nil
	}
	ctx, end, err := grant()
	if err == nil {
		if err = turn.Check(ctx); err != nil {
			end()
		}
	}
	if err != nil {
		c.shown = companion.View{Detail: err.Error()}
		c.offered = c.next()
		return nativeNothing, nil
	}
	c.shown = companion.View{Detail: "Starting. Mic off."}
	c.session = &nativeSession{ctx: ctx, input: c.input, end: end}
	return nativeSetUp, c.session
}

// live reports whether s is the current session and still has permission.
func (c *nativeConsent) live(s *nativeSession) bool {
	return s != nil && s == c.session && !s.ended && !c.closed && c.ctx.Err() == nil && turn.Check(s.ctx) == nil
}

// open reports whether the microphone of s may be opened now. found is what a
// new look for the source gave, the zero Input if that failed. Anything but the
// very source that Start was pressed for ends s. Call it right before every
// opening, also after a mute, and open s.input with s.ctx.
//
// The first time, the panel starts to show the session as active, and nothing that
// was displayed before is left. Later calls leave the display as it is, so clear
// Muted with update.
func (c *nativeConsent) open(s *nativeSession, found voice.Input) bool {
	if !c.live(s) {
		return false
	}
	if found != s.input {
		c.stop("The microphone changed. Check it before you start again.")
		return false
	}
	if !s.active {
		s.active, c.shown = true, companion.View{State: "Listening"}
	}
	return true
}

// update lets f change what is displayed about s: Transcript, Detail and Route,
// and once it is active also State, Level, Muted and Working. view ignores all
// else, and the first open drops what was set before it. update reports false,
// without calling f, if s is over or has lost its permission.
func (c *nativeConsent) update(s *nativeSession, f func(*companion.View)) bool {
	if !c.live(s) {
		return false
	}
	f(&c.shown)
	return true
}

// stop ends the session, if there is one, and shows detail as the reason. Only the
// first reason counts. The session still exists until finish.
func (c *nativeConsent) stop(detail string) {
	if s := c.session; s != nil && !s.ended {
		s.ended = true
		s.end()
		c.withdraw()
		c.shown = companion.View{Detail: detail}
	}
}

// finish ends s, if nothing has yet, and forgets it. Call it once everything that
// s started has returned, with the microphone closed. Then look for the source
// again and call offer. It reports false if s is not the session that exists.
func (c *nativeConsent) finish(s *nativeSession, detail string) bool {
	if s == nil || s != c.session {
		return false
	}
	c.stop("")
	c.session, c.shown = nil, companion.View{Detail: detail}
	return true
}

// retire is finish for a session after which nothing may start here any more. There is
// never another offer, and the panel goes on showing detail until it is closed.
func (c *nativeConsent) retire(s *nativeSession, detail string) bool {
	if !c.finish(s, detail) {
		return false
	}
	c.retired = true
	return true
}

// close ends everything for good. Call it on every return of companion.Run and
// when quitting for any other reason. A session still needs its finish.
func (c *nativeConsent) close() {
	c.stop("Closing.")
	c.closed, c.offered = true, 0
}

// ask opens a question for one Google search with exactly this query, in place of
// any question before it, whose answer no longer counts. ctx is of the request
// that asks and must come from that of s. ask returns nil if there is nobody to
// ask or the query can't be shown exactly. Otherwise wait without the lock, and
// then always call use.
func (c *nativeConsent) ask(ctx context.Context, s *nativeSession, query string) *nativeQuestion {
	if !c.live(s) || !s.active || turn.Check(ctx) != nil {
		return nil
	}
	c.withdraw()
	// The rest of the text after the first line is the query.
	text := "Search Google for exactly this?\n" + query
	if query == "" || !companion.FitsApproval(query) || !companion.FitsApproval(text) {
		return nil
	}
	id := c.next()
	if id == 0 {
		return nil
	}
	c.asked = &nativeQuestion{id: id, query: query, text: text, ctx: ctx, start: s, decided: make(chan struct{})}
	return c.asked
}

// wait returns once q is decided or no longer needed. It takes no lock and says
// nothing about the answer.
func (q *nativeQuestion) wait() {
	select {
	case <-q.decided:
	case <-q.ctx.Done():
	case <-q.start.ctx.Done():
	}
}

// answer decides the open question. Only the first answer counts.
func (c *nativeConsent) answer(allow bool) {
	q := c.asked
	switch {
	case q.allowed:
	case allow && c.live(q.start) && turn.Check(q.ctx) == nil:
		q.allowed = true
		close(q.decided)
	default:
		c.withdraw()
	}
}

// use reports whether query may be searched for now, and only this once: q is
// still the last question, it was allowed for this very query, and both its
// request and its session still have permission. Either way q is over.
func (c *nativeConsent) use(q *nativeQuestion, query string) bool {
	if q == nil || q != c.asked {
		return false
	}
	ok := q.allowed && q.query == query && c.live(q.start) && turn.Check(q.ctx) == nil
	c.withdraw()
	return ok
}

// withdraw takes the question back, also if it was allowed but not used.
func (c *nativeConsent) withdraw() {
	if q := c.asked; q != nil {
		c.asked = nil
		if !q.allowed {
			close(q.decided)
		}
	}
}

// view is what the panel should show now. Everything that a press refers to comes
// from the state itself, whatever update has written.
func (c *nativeConsent) view() companion.View {
	v, s := c.shown, c.session
	v.Scope, v.Microphone, v.ConsentID = c.scope, c.input.Name, c.offered
	v.Active = s != nil && s.active
	if !v.Active {
		v.Level, v.Muted, v.Working = 0, false, false
	}
	v.ApprovalID, v.Approval = 0, ""
	if q := c.asked; q != nil && !q.allowed {
		v.ApprovalID, v.Approval = q.id, q.text
	}
	switch {
	case s != nil && s.ended:
		v.State = "Interrupted"
	case v.Active:
	case c.retired:
		v.State, v.Scope = "Unavailable", "" // the panel would put terms before detail, as if Retry took them
	case c.offered == 0:
		v.State = "Starting" // or looking for a microphone
	case c.input == (voice.Input{}):
		v.State = "Unavailable"
	default:
		v.State = "Ready"
	}
	return v
}

// send leaves the current view in views, which must have room for one and no other
// sender. It replaces a view that nobody took, so it never waits, not even after
// companion.Run has returned. Call it after every change, under the same lock.
func (c *nativeConsent) send(views chan companion.View) {
	if c.closed || c.ctx.Err() != nil {
		return
	}
	select {
	case <-views:
	default:
	}
	select {
	case views <- c.view():
	default:
	}
}
