package live

import (
	"context"
	"errors"
	"fmt"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

func (s *Session) run() {
	defer close(s.done)
	for {
		select {
		case <-s.ctx.Done():
			return
		case t := <-s.next:
			s.execute(t)
		}
	}
}

// update waits until no sound is being heard and then calls f under the state
// lock. It returns false, without calling f, once t is no longer current. That is
// the only way for a turn to change the state, so nothing late or stale can.
func (s *Session) update(t turn, f func()) bool {
	for {
		s.mu.Lock()
		if t.ctx.Err() != nil {
			s.mu.Unlock()
			return false
		}
		if !s.hearing {
			f()
			s.mu.Unlock()
			return true
		}
		_, changed := gate.State(t.ctx) // set for as long as something is heard
		s.mu.Unlock()
		select {
		case <-t.ctx.Done():
			return false
		case <-changed:
		}
	}
}

// finish ends t with a reply. keep, if any, records what t has verified.
func (s *Session) finish(t turn, reply string, keep func()) {
	reply = after(t.missed, reply)
	s.tell(t, reply, reply, keep)
}

// execute carries out one turn. A browser action is tried once, whatever comes of it.
func (s *Session) execute(t turn) {
	switch t.plan.op {
	case home:
		if !s.update(t, func() { s.publish("Working", after(t.missed, "Opening Google")) }) {
			return
		}
		if err := act(t.ctx, s.options.Browser.Home); err != nil {
			s.finish(t, explain(err, "I couldn't open Google."), nil)
			return
		}
		s.finish(t, "Google is open. What should I search for?", nil)
	case search:
		s.search(t)
	case open:
		s.open(t)
	case clarify:
		s.finish(t, "What should I search for?", nil)
	default:
		if t.plan.aboutPage() && s.pages != nil {
			s.page(t)
			return
		}
		// Only chat goes to Answer, not a request for something this can't do.
		if t.plan.op == ask && s.options.Answer != nil && len(spokenWords(t.text)) > 0 {
			s.converse(t)
			return
		}
		s.finish(t, "I can search Google and open a result.", nil)
	}
}

// act calls something outside once the turn is not on hold and still permitted.
func act(ctx context.Context, action func(context.Context) error) error {
	if err := gate.Wait(ctx); err != nil {
		return err
	}
	return action(ctx)
}

func (s *Session) search(t turn) {
	query := t.plan.query
	if s.options.ConfirmSearch == nil {
		s.finish(t, "I can't ask you to confirm a search, so I didn't search.", nil)
		return
	}
	if !s.update(t, func() {
		s.publish("Thinking", after(t.missed, fmt.Sprintf("Waiting for your approval to search Google for %q", query)))
	}) {
		return
	}
	if !s.confirm(t) {
		s.finish(t, "I didn't search.", nil)
		return
	}
	// The approval may have come late, or during a sound that takes it back.
	if !s.update(t, func() {
		s.asking, s.query, s.titles, s.article = false, query, nil, false
		s.publish("Working", after(t.missed, "Searching Google for "+query))
	}) {
		return
	}
	var found []string
	err := act(t.ctx, func(ctx context.Context) (err error) {
		found, err = s.options.Browser.Search(ctx, query)
		return err
	})
	if err != nil || len(found) == 0 {
		s.finish(t, explain(err, "I couldn't verify the results. Check the Pilot browser before trying again."), nil)
		return
	}
	count := "1 result"
	if len(found) > 1 {
		count = fmt.Sprint(len(found), " results")
	}
	s.finish(t, "I found "+count+" for "+query+".", func() { s.titles = found })
}

// confirm asks for approval of exactly the query of t. It doesn't wait for an
// answer that nobody needs any more, so that neither the next turn nor Close has to.
func (s *Session) confirm(t turn) bool {
	answer := make(chan bool, 1)
	go func() {
		// Stop or Close may have come first. Then don't show the question at all.
		answer <- t.ctx.Err() == nil && s.options.ConfirmSearch(t.ctx, t.plan.query)
	}()
	select {
	case yes := <-answer:
		return yes
	case <-t.ctx.Done():
		return false
	}
}

func (s *Session) open(t turn) {
	var title string
	listed := false
	if !s.update(t, func() {
		if listed = t.plan.index < len(s.titles); listed {
			title = plain(s.titles[t.plan.index])
			s.publish("Working", after(t.missed, "Opening "+title))
		}
	}) {
		return
	}
	// However this ends, no request waits for the page after it. One that did is only
	// carried out if the page is verified.
	over := func() { s.opening, s.followup = false, nil }
	if !listed {
		s.finish(t, "Which result? I need a current list first.", over)
		return
	}
	err := act(t.ctx, func(ctx context.Context) error { return s.options.Browser.Open(ctx, t.plan.index) })
	gone := func() { over(); s.titles = nil }
	switch {
	case err == nil:
		var next *turn
		if !s.update(t, func() { next = s.followup; gone(); s.article = true }) {
			return
		}
		if next != nil { // it takes the place of the reply, in the same turn
			s.page(turn{t.ctx, next.plan, next.text, t.missed})
			return
		}
		s.finish(t, "I opened "+title+".", nil)
	case errors.Is(err, browser.ErrStale), errors.Is(err, browser.ErrClosed):
		s.finish(t, explain(err, ""), gone)
	default:
		// The list stays, but only a new request can use it, and the browser
		// checks it again then.
		s.finish(t, explain(err, "I couldn't verify that link. Please check the results."), over)
	}
}

// explain says what an error means for the person. It never quotes the error.
func explain(err error, otherwise string) string {
	switch {
	case errors.Is(err, browser.ErrHandoff):
		return "The page needs you. Check for consent, sign-in or a challenge in Pilot Chromium. Ask me to search again when ready."
	case errors.Is(err, browser.ErrHidden):
		return "Bring the Pilot browser into view and ask again."
	case errors.Is(err, browser.ErrClosed):
		return "The Pilot browser closed. Start a new session."
	case errors.Is(err, browser.ErrStale):
		return "The page changed. Please repeat your search."
	case errors.Is(err, browser.ErrBlocked):
		return "That destination or redirect is outside this session's permissions."
	case errors.Is(err, browser.ErrAmbiguous):
		return "I couldn't identify a unique target."
	case errors.Is(err, browser.ErrUnverified):
		return "I couldn't verify the result. Check the browser before repeating the request."
	}
	return otherwise
}
