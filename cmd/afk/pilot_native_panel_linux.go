package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/live"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/suspend"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
)

// nativeLookTime is how long a look for the microphone may take.
const nativeLookTime = 5 * time.Second

// nativeSetupOrder comes before the prompt of the emergency Stop test.
const nativeSetupOrder = "Press Allow first. It turns on the test of the Stop key and allows nothing else. Press the key only after that.\n"

// nativePanelOptions is what runNativePanel works with.
type nativePanelOptions struct {
	// scope has all the terms that Start agrees to.
	scope string
	// panel is companion.Run, or follows its contract.
	panel func(ctx context.Context, views <-chan companion.View, action func(string)) error
	// input looks for the default microphone, as voice.DefaultInput does, and must
	// return soon after its context ends.
	input func(context.Context) (voice.Input, error)
	// clock is for the time asleep. Nil is the computer's own.
	clock suspend.Clock
	// run is one session. ctx is its grant, and everything it does must end with that.
	// It returns once all of that has ended, with the microphone closed. That includes the
	// cleanup, whose error it returns too. It returns the end of a context itself, not
	// wrapped, and wraps errors in nativeShown if the person should read their text.
	//
	// It can end the grant itself with context.Canceled, to close at once for its own Stop
	// key or a failure. What it returns says which: context.Canceled, alone or joined, is
	// for the key. After browser.ErrLeftover, however it is wrapped, the panel starts no
	// other session.
	run func(ctx context.Context, in voice.Input, c nativeControls) error
}

// nativeControls connects one session to the panel. All of them can be called from
// anywhere, and none has an effect once the session is over. Only Prompt and
// ConfirmSearch wait. The others can be called with the lock of a live.Session held.
type nativeControls struct {
	// Prompt shows how to test the emergency Stop key, and returns true once the person
	// has allowed exactly this text. So by then they have seen it. It allows nothing
	// else, and says nothing about the grant, which can have ended since. Only the grant
	// says whether to go on. Prompt is only for the time before Open, and if it returns
	// false then, the session is over. Its context must come from the grant.
	Prompt func(ctx context.Context, text string) bool
	// Detail shows a remark, until the next one or the next Publish. One from before the
	// first Open is about the setup, as Prompt is. It is shown until then, and never after.
	Detail func(string)
	// Bind sets what Stop and Mute do: live.Session.Stop and nativeListener.SetMuted.
	// They are called one at a time and from one goroutine, never with a lock held. One
	// call can still be going on when the session returns.
	Bind func(stop func(), mute func(bool))
	// Open says whether the microphone may be opened now. Call it right before each
	// recording, with a fresh look for the source, or the zero Input if that failed. If the
	// source is not the one from Start, the session is over. So don't call it with the
	// result of a look that a mute has cut off. It needs Bind first.
	Open func(voice.Input) bool
	// Publish is live.Options.Publish, and Mic is show of a nativeListener. The Detail of a
	// status from before the first Open is shown after it. So a label that should stay, such
	// as the choice of speech, belongs in a first status and in each one without a Detail.
	Publish func(live.Status)
	Mic     func(nativeMic)
	// ConfirmSearch is live.Options.ConfirmSearch. Its context must come from the grant.
	ConfirmSearch func(ctx context.Context, query string) bool
}

// nativeShown is an error with a text that is fit for the person to read. The panel shows
// no text of any other error, except a few that it knows, because it can quote a query,
// a page or a path. The original stays available to errors.Is and errors.As.
type nativeShown struct {
	text string
	err  error
}

func (e nativeShown) Error() string { return e.text }
func (e nativeShown) Unwrap() error { return e.err }

// nativeKnown are the errors whose own text says enough and quotes nothing.
var nativeKnown = []error{errNativeMicChanged, errNativeMicEnded, errOtherGrant, browser.ErrLeftover,
	browser.ErrClosed, browser.ErrNoChromium, browser.ErrHidden}

// nativeLeft is shown for good after browser.ErrLeftover, before anything else. What failed
// besides can say to press Start, which is then only right in a new panel.
const nativeLeft = "The microphone is closed, but this Pilot browser may have left a process or browsing data behind. " +
	"Start and Retry are off in this panel. Quit Pilot and check that its browser is gone. Then open Pilot again and press Start there."

// nativeTexts says what went wrong, in words for the person. It leaves out over, which is
// already known, and the plain end of a context.
func nativeTexts(err, over error) (texts []string) {
	if err == nil || err == over || err == context.Canceled {
		return nil
	}
	if shown, ok := err.(nativeShown); ok {
		return []string{shown.text}
	}
	if err == context.DeadlineExceeded {
		return []string{"Something took too long."}
	}
	if slices.Contains(nativeKnown, err) {
		text := err.Error()
		return []string{strings.ToUpper(text[:1]) + strings.TrimSuffix(text[1:], ".") + "."}
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		for _, part := range e.Unwrap() {
			for _, text := range nativeTexts(part, over) {
				if !slices.Contains(texts, text) {
					texts = append(texts, text)
				}
			}
		}
		return texts
	case interface{ Unwrap() error }:
		texts = nativeTexts(e.Unwrap(), over)
	}
	if len(texts) == 0 { // also for a wrapped end of a context, which may be of something else
		return []string{"Something failed that Pilot can't describe here."}
	}
	return texts
}

// nativeStopped reports whether err is or joins the plain end of a context. One that is
// wrapped may be of something else, such as the cleanup.
func nativeStopped(err error) bool {
	if several, ok := err.(interface{ Unwrap() []error }); ok {
		return slices.ContainsFunc(several.Unwrap(), nativeStopped)
	}
	return err == context.Canceled
}

// nativeOver says why a grant is over, without a word about the microphone.
func nativeOver(why error) string {
	switch why {
	case context.Canceled:
		return "Closing."
	case context.DeadlineExceeded:
		return "The time for this session is up."
	case errGrantSlept:
		return "The computer slept, so the session ended."
	}
	return "Pilot can't tell whether the computer slept, so there is no session."
}

func nativeLines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "\n")
}

// nativeNoted adds a note about the microphone to a remark. It comes after a short one. The
// panel cuts off the end of a long one, and shows even less of it without scrolling, so
// there the note comes first.
func nativeNoted(detail, note string) string {
	if utf8.RuneCountInString(detail) > 300 || strings.Count(detail, "\n") > 5 {
		return nativeLines(note, detail)
	}
	return nativeLines(detail, note)
}

// nativePanel runs sessions for one companion.Run, one at a time.
//
// mu guards everything below it, including the fields of session. Every change goes
// through change. With mu held, nothing waits and nothing outside is called, except for
// the clock and the end of a context.
type nativePanel struct {
	opts  nativePanelOptions
	ctx   context.Context // of the panel
	quit  context.CancelFunc
	views chan companion.View
	work  sync.WaitGroup // only added to with mu held, before consent is closed

	mu      sync.Mutex
	consent *nativeConsent
	current *nativePanelSession // from Start until everything it did has returned
	// How the last session or Start ended, and what failed. They stay until the next
	// Start, whose number shows that the panel had them on screen. After
	// browser.ErrLeftover there is none.
	reason string
	failed error
}

// nativePanelSession is what the panel keeps for one nativeSession.
type nativePanelSession struct {
	*nativeSession
	panel *nativePanel
	grant *grant
	work  sync.WaitGroup // all but opts.run. Only added to before the end, with mu held

	setup  string // shown in place of status.Detail until the microphone may open
	status live.Status
	mic    nativeMic
	why    string // it ended, once it has
	// Its grant was cancelled, but not by a press: the session did that, or the panel is
	// going. Until the session returns, why only says that it closes.
	unsaid bool

	stop  func()
	mute  func(bool)
	wake  chan struct{} // there may be something to relay. It has room for one
	halt  bool          // stop is due
	cut   bool          // mute(true) is due, and comes before
	open  bool          // mute(false), which is due
	muted bool          // what the person wants
	again bool          // Unmute was pressed, and the recorder for that has not started yet
	stale bool          // a mute cuts off the recorder that was looked for last, even if that still starts
	// No recorder runs, because of a mute or because the last one has exited. The next one
	// says so before it starts.
	off bool
}

// runNativePanel opens the panel and runs the sessions that are started there, until the
// person quits or parent ends, which returns nil. All sessions have returned by then.
//
// It returns an error if the panel is lost. It also returns what a session failed with,
// including its cleanup, unless the person has pressed Start again since it was shown.
// They can't after browser.ErrLeftover, so that is always returned. Its text is fit to
// print, and errors.Is finds the original.
func runNativePanel(parent context.Context, opts nativePanelOptions) error {
	if strings.TrimSpace(opts.scope) == "" || opts.panel == nil || opts.input == nil || opts.run == nil {
		return errors.New("the Pilot panel needs terms, a window, an input and a session")
	}
	ctx, quit := context.WithCancel(parent)
	defer quit()
	p := &nativePanel{opts: opts, ctx: ctx, quit: quit, views: make(chan companion.View, 1), consent: newNativeConsent(ctx, 0)}
	p.change(func() {
		p.consent.shown.Detail = "Checking for a microphone. Mic off."
		p.work.Go(p.look)
	})
	err := opts.panel(ctx, p.views, p.action)
	if err == nil && ctx.Err() == nil {
		err = errors.New("the Pilot panel closed without a reason")
	}
	p.change(p.consent.close)
	quit()
	p.work.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	return errors.Join(err, p.failed)
}

// change makes one change, brings the session in line with it and sends the view.
func (p *nativePanel) change(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
	if s := p.current; s != nil {
		s.settle()
	}
	p.consent.send(p.views)
}

// action gets each word from the panel. It never waits for a session.
func (p *nativePanel) action(word string) {
	var do nativeDo
	p.change(func() {
		var g *grant
		var refused error
		asked := false
		var started *nativeSession
		var key *nativeQuestion // the key test, if that is open
		if s := p.current; s != nil && !s.active {
			key = p.consent.asked
		}
		do, started = p.consent.press(word, func() (context.Context, context.CancelFunc, error) {
			asked = true
			if g, refused = newGrant(p.ctx, p.opts.clock); refused != nil {
				return nil, nil, refused
			}
			return g, func() { g.end(context.Canceled) }, nil
		})
		if asked {
			p.reason, p.failed = "", nil
			if started == nil {
				if g != nil {
					refused = context.Cause(g)
				}
				p.reason = nativeLines(nativeOver(refused), "Mic off.")
				p.consent.shown.Detail = p.reason
			}
		}
		s := p.current
		if key != nil && !key.allowed && p.consent.asked != key {
			s.unset("The Stop key was not set up.")
		}
		switch {
		case do == nativeSetUp:
			s = &nativePanelSession{nativeSession: started, panel: p, grant: g, wake: make(chan struct{}, 1),
				setup: "Starting. Mic off.", status: live.Status{State: "Listening"}}
			p.current = s
			s.work.Go(func() { g.watch(); p.change(func() {}) })
			s.work.Go(s.relay)
			p.work.Go(s.live)
		case do == nativeLook:
			p.consent.shown.Detail = nativeLines(p.reason, "Looking for a microphone. Mic off.")
			p.work.Go(p.look)
		case do == nativeInterrupt:
			s.halt = true
			s.poke()
		case s == nil || !s.active || s.ended:
		case word == "mute":
			s.muted, s.again, s.stale, s.cut, s.open = true, false, true, true, false
			s.off = s.off || s.mic.State == nativeMicOff
			s.poke()
		case word == "unmute" && s.muted:
			s.muted, s.again, s.open = false, true, true
			s.poke()
		}
	})
	if do == nativeQuit {
		p.quit()
	}
}

// look finds the microphone and offers exactly that one. Only one look runs at a time,
// because each begins while there is neither an offer nor a session.
func (p *nativePanel) look() {
	ctx, stop := context.WithTimeout(p.ctx, nativeLookTime)
	defer stop()
	in, err := p.opts.input(ctx)
	problem := ""
	switch {
	case err != nil && ctx.Err() != nil:
		in, problem = voice.Input{}, "Looking for a microphone took too long. Press Retry."
	case err != nil:
		in = voice.Input{}
		problem = "Pilot found no microphone to use. Check your sound settings, then press Retry."
		var shown nativeShown
		if errors.As(err, &shown) {
			problem = shown.text
		}
	case in.ID == "" || in.Name == "":
		problem = "There is no default microphone. Connect one, then press Retry."
	}
	p.change(func() { p.consent.offer(p.opts.scope, in, nativeLines(p.reason, problem)) })
}

// live runs the session and looks for a microphone again once all of it has returned,
// unless the browser may have left something behind.
func (s *nativePanelSession) live() {
	p := s.panel
	err := p.opts.run(s.ctx, s.input, s.controls())
	var over error
	p.change(func() {
		if over = granted(s.grant); p.ctx.Err() != nil {
			over = p.ctx.Err()
		}
		switch {
		case over != nil: // settle says why
		case errors.Is(err, context.Canceled): // such as by its own Stop key
			p.consent.stop("Stopped.")
		default:
			p.consent.stop("The session ended.")
		}
	})
	s.work.Wait()
	left := errors.Is(err, browser.ErrLeftover)
	p.change(func() {
		texts := nativeTexts(err, over)
		if len(texts) > 0 {
			p.failed = nativeShown{strings.Join(texts, " "), err}
		}
		if s.unsaid {
			if s.why = "The session ended."; nativeStopped(err) {
				s.why = "Stopped."
			}
		}
		p.current = nil
		if left {
			said := nativeSentence(browser.ErrLeftover) // so does nativeLeft
			texts = slices.DeleteFunc(texts, func(text string) bool { return text == said })
			p.consent.retire(s.nativeSession, nativeLines(nativeLeft, s.why, nativeLines(texts...), "Mic off."))
			return
		}
		p.reason = nativeLines(s.why, nativeLines(texts...), "Mic off.")
		p.consent.finish(s.nativeSession, nativeLines(p.reason, "Looking for a microphone."))
	})
	if !left {
		p.look()
	}
}

// settle ends the session if its permission has, and updates what is shown of it.
func (s *nativePanelSession) settle() {
	c := s.panel.consent
	if !s.ended {
		if over := granted(s.grant); over != nil {
			s.unsaid = over == context.Canceled
			c.stop(nativeOver(over))
		}
	}
	v := companion.View{State: s.status.State, Transcript: s.status.Transcript, Detail: s.status.Detail, Route: s.status.Route,
		Muted: s.off, Working: s.status.State == "Working"}
	note, state := "", "" // state replaces one that claims to listen
	switch {
	case s.ended:
		if s.why == "" {
			s.why = c.shown.Detail
		}
		note = "Mic off. Closing the rest."
		if s.active && !s.off {
			note = "The microphone is still closing."
		}
		c.shown = companion.View{Detail: nativeLines(s.why, note), Muted: s.off}
		return
	case !s.active:
		v.Detail = s.setup
	case s.muted && !s.off:
		note = "Muting. The microphone is still closing."
	case s.muted:
	case s.off && !s.again:
		note = "The microphone is closed."
	case s.mic.State == nativeMicOff || s.mic.State == nativeMicStarting:
		note, state = "The microphone is opening.", "Starting"
	case s.again: // the recorder that the mute cuts off can still be open, but its words are lost
		note, state = "The microphone is restarting. Wait before you speak.", "Starting"
	case s.mic.State == nativeMicStopping:
		note, state = "The microphone is closing.", "Interrupted"
	}
	if state != "" && (v.State == "Listening" || v.State == "Hearing") {
		v.State = state
	}
	if s.mic.State == nativeMicOn {
		v.Level = s.mic.Level
	}
	v.Detail = nativeNoted(v.Detail, note)
	c.shown = v
}

// poke wakes relay.
func (s *nativePanelSession) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// relay calls what Bind has set, so that a slow one can't keep End or Quit from the panel.
func (s *nativePanelSession) relay() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		}
		for f := s.due(); f != nil; f = s.due() {
			f()
		}
	}
}

// due takes the next call to make, if there is any. After the end there is none.
func (s *nativePanelSession) due() func() {
	s.panel.mu.Lock()
	defer s.panel.mu.Unlock()
	mute := s.mute
	switch {
	case s.ended:
	case s.halt:
		s.halt = false
		return s.stop
	case s.cut:
		s.cut = false
		return func() { mute(true) }
	case s.open:
		s.open = false
		return func() { mute(false) }
	}
	return nil
}

// renew notes that the next recorder to start is one that no mute has cut off, because
// the last one is gone or another one is looked for. That takes an unmute that relay has
// passed on: the listener looks for a mute once more after Open, before it reports a start.
func (s *nativePanelSession) renew() {
	s.stale = s.stale && (s.muted || s.open)
}

func (s *nativePanelSession) controls() nativeControls {
	p, c := s.panel, s.panel.consent
	// Each change is only for the time that the session has permission.
	change := func(f func()) {
		p.change(func() {
			if c.live(s.nativeSession) {
				f()
			}
		})
	}
	return nativeControls{
		Prompt:        s.prompt,
		ConfirmSearch: s.confirm,
		Publish:       func(now live.Status) { change(func() { s.status = now }) },
		Detail: func(text string) {
			change(func() {
				if s.active {
					s.status.Detail = text
				} else {
					s.setup = text
				}
			})
		},
		Bind: func(stop func(), mute func(bool)) {
			change(func() {
				if !s.active && stop != nil && mute != nil {
					s.stop, s.mute = stop, mute
				}
			})
		},
		Open: func(found voice.Input) (ok bool) {
			change(func() {
				if s.stop != nil && (s.active || c.asked == nil) {
					if ok = c.open(s.nativeSession, found); ok {
						s.renew()
					}
				}
			})
			return ok
		},
		Mic: func(now nativeMic) {
			p.change(func() {
				if p.current == s { // it also counts while the session ends
					// A late level is of the recorder that the mute cuts off. So is a stale start, and
					// any from before relay has passed on the mute and the unmute.
					switch {
					case s.open:
					case now.State == nativeMicStarting && !s.stale, now.State == nativeMicOn && s.mic.State == nativeMicOff:
						s.again = false
					}
					if s.mic, s.off = now, now.State == nativeMicOff; s.off {
						s.renew()
					}
				}
			})
		},
	}
}

// unset ends the setup without a Stop key. If something else has ended the permission
// already, settle says that instead. A reason that is shown stays.
func (s *nativePanelSession) unset(why string) {
	if !s.ended && granted(s.grant) == nil {
		s.panel.consent.stop(why)
	}
}

// prompt asks with the question of the consent state, but not for a search: its query is
// empty, which no search can have, and it is only there before the session is active.
//
// It returns the person's own answer. If that can't be used any more, the session is over
// before prompt returns, so a late true allows nothing.
func (s *nativePanelSession) prompt(ctx context.Context, text string) (ok bool) {
	p, c := s.panel, s.panel.consent
	var q *nativeQuestion
	p.change(func() {
		if s.active || s.ended {
			return
		}
		full := nativeSetupOrder + text
		if c.asked == nil && s.grant.permits(ctx) == nil && strings.TrimSpace(text) != "" && companion.FitsApproval(full) {
			if id := c.next(); id != 0 {
				q = &nativeQuestion{id: id, text: full, ctx: ctx, start: s.nativeSession, decided: make(chan struct{})}
				c.asked = q
				s.work.Add(1)
				return
			}
		}
		s.unset("The Stop key could not be set up.")
	})
	if q == nil {
		return false
	}
	defer s.work.Done()
	q.wait()
	p.change(func() {
		ok = q.allowed
		if c.use(q, "") {
			s.setup = text
		} else {
			s.unset("The Stop key was not set up.")
		}
	})
	return ok
}

// confirm asks for one search and uses up the answer.
func (s *nativePanelSession) confirm(ctx context.Context, query string) (ok bool) {
	p, c := s.panel, s.panel.consent
	var q *nativeQuestion
	p.change(func() {
		if s.grant.permits(ctx) != nil {
			return
		}
		if q = c.ask(ctx, s.nativeSession, query); q != nil {
			s.work.Add(1)
		}
	})
	if q == nil {
		return false
	}
	defer s.work.Done()
	q.wait()
	p.change(func() { ok = c.use(q, query) })
	return ok
}
