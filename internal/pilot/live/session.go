package live

import (
	"context"
	"strings"
	"sync"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Browser carries out one action at a time. The session never calls it again
// before the last call has returned, not even to replace a cancelled action, and
// Close waits for it too. So every method must return soon after ctx ends.
//
// ctx carries the hold and any permission check of the turn package. An action
// must pass turn.Wait or turn.Submit right before each input that it sends, and
// turn.Check if it has to wait after that. Once ctx ends it sends nothing more. It
// must not repeat an action that failed. An error says that the result was not
// observed, not that nothing happened.
type Browser interface {
	// Home returns nil only once the search page is verified.
	Home(context.Context) error
	// Search submits exactly this query. It returns the plain titles of the
	// verified results, in the order shown. The slice must be a copy that the
	// adapter does not change later. No results is an error.
	Search(context.Context, string) ([]string, error)
	// Open opens a result of the last list that Search returned, counted from
	// zero. An action since then may have left that page, even one that was
	// cancelled or failed. So the adapter must compare the document and the ordered
	// results with its own copy from that Search, and return browser.ErrStale
	// if anything differs. It returns nil only for the verified destination.
	Open(context.Context, int) error
}

// Status is what a panel shows. State is a state of companion.View. Detail can
// quote a page, so both texts are only for display.
type Status struct{ State, Transcript, Detail string }

type Options struct {
	Browser Browser // required
	// ConfirmSearch asks the person to approve this exact query and reports
	// whether they did. Without it, nothing is searched. Every search asks again,
	// even for the same words, and the answer counts only for that one search.
	//
	// It is called without the state lock. It should take the question back once
	// ctx ends. An answer that comes later counts for nothing, and the next
	// question does not wait for it, so two calls can overlap briefly.
	ConfirmSearch func(ctx context.Context, query string) bool
	// Publish gets every new status, in order. It is called under the state lock,
	// so it must return at once and must not call the session.
	Publish func(Status)
}

type turn struct {
	ctx    context.Context
	plan   intent
	missed string // comes before everything that is shown about this turn
}

// Session turns what a person says into browser actions. There is one writer to
// the browser and one replaceable pending turn. Cancellation never queues behind
// recognition, an approval or the browser.
//
// Onset, JoinedOnset, Partial and Final must come from one source, in order. Every
// sound starts with Onset and ends with one Final, which is empty if the sound held
// no words, unless another Onset replaces it. JoinedOnset continues it instead. If
// its words are lost in any other way, call Stop, because they may have been a Stop.
//
// A turn is current until its context ends. That only happens under mu, or when
// the whole session ends.
type Session struct {
	ctx     context.Context
	end     context.CancelFunc
	options Options
	next    chan turn
	done    chan struct{}

	mu      sync.Mutex
	cancel  context.CancelFunc // ends the current turn, nil if there is none
	hold    *gate.Hold         // of the current turn
	hearing bool               // a sound has no final words yet
	stopped bool               // the next final words are not a request
	missed  string             // what to say about a sound that the current one replaced
	asking  bool               // the current turn is a search that nobody has approved
	before  Status             // what to show again if the sound is only a noise
	status  Status
	query   string   // the last approved search, which a correction refers to
	titles  []string // its verified results, unless they are known to be gone
}

// New starts a session that ends with parent. Its turns keep the values of parent,
// such as a permission check, but have a hold of their own.
func New(parent context.Context, o Options) *Session {
	if o.Browser == nil {
		panic("live: no browser")
	}
	ctx, end := context.WithCancel(parent)
	s := &Session{ctx: ctx, end: end, options: o, next: make(chan turn, 1), done: make(chan struct{})}
	s.status.State = "Listening"
	go s.run()
	return s
}

// Close cancels everything and waits until the browser action has returned.
// Nothing is published after it. A call of ConfirmSearch that ignores its
// context can still be running.
func (s *Session) Close() {
	s.end()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidate()
	s.hearing, s.missed, s.query, s.titles = false, "", "", nil
	s.before, s.status = Status{}, Status{}
}

// invalidate ends the current turn, whether it is waiting, being approved or in
// the browser.
func (s *Session) invalidate() {
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel, s.hold = nil, nil
	select {
	case <-s.next:
	default:
	}
	if s.asking {
		// "The second result" or "wireless ones" may now mean the search that
		// was never made. It must not reach the one before it.
		s.asking, s.query, s.titles = false, "", nil
	}
}

func (s *Session) publish(state, detail string) {
	s.status.State, s.status.Detail = state, detail
	if s.options.Publish != nil && s.ctx.Err() == nil {
		s.options.Publish(s.status)
	}
}

const (
	longest   = 1024 // bytes of text that are read as a request
	stopReply = "Stopped. A submitted search can't be recalled."
	lostReply = "I missed something you said, so I dropped the earlier request and its results. Please ask again if you still need them."
)

// Stop cancels everything and forgets the last search and its results. The next
// final words are no request, even if a sound starts in between, because they can
// include what was said before the Stop. They may have been a new search, so what
// comes after them can't refer to the old one.
//
// The same goes for a Stop that is found only in final words, such as "never
// mind". Nothing from before it can follow then, so the next request is discarded
// without need. That is on the safe side, and the reply asks to say it again.
func (s *Session) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
}

func (s *Session) stopLocked() {
	s.invalidate()
	s.hearing, s.stopped, s.missed = false, true, ""
	s.query, s.titles = "", nil
	s.publish("Interrupted", stopReply)
}

// Onset starts a sound. Current work pauses until its words, or their absence,
// are known. If the sound before it has no Final yet, its words are lost. They may
// have been a Stop, a correction or a new search. So that ends all work and forgets
// the last search and its results, and the person is asked to repeat the request.
func (s *Session) Onset() { s.onset(false) }

// JoinedOnset is for a voice.Event whose Onset is Joined: the words of the sound
// before it will come again, along with the new ones. Nothing is lost, so work that
// waits for that sound goes on waiting. If no sound is unresolved, for example after
// a Stop, it is the same as Onset.
func (s *Session) JoinedOnset() { s.onset(true) }

func (s *Session) onset(joined bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	if !s.hearing {
		s.before = s.status
	} else if !joined {
		s.invalidate()
		s.query, s.titles = "", nil
		s.missed = lostReply
		s.before = Status{State: "Listening", Detail: lostReply}
	}
	s.hearing = true
	s.hold.Set(true)
	s.status.Transcript = ""
	s.publish("Hearing", s.missed)
}

// revoke ends the current turn because of what is being heard.
func (s *Session) revoke() {
	if s.cancel != nil {
		s.invalidate()
		s.before = Status{State: "Listening", Detail: "I stopped because I heard something else. Please ask again."}
	}
}

// Partial gets the words so far. They can only end work, never start it.
func (s *Session) Partial(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || strings.TrimSpace(text) == "" {
		return
	}
	if len(text) <= longest && clearStop(text) {
		s.status.Transcript = plain(text)
		s.stopLocked()
		return
	}
	if !s.hearing {
		return
	}
	s.revoke()
	s.status.Transcript = shown(text)
	s.publish("Hearing", s.missed)
}

func shown(text string) string {
	if len(text) > longest {
		return ""
	}
	return plain(text)
}

// Final gets all words of a sound. Any words end the current turn. Only a sound
// without words lets it go on. Words that are too long to read also forget the last
// search and its results.
func (s *Session) Final(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	words := strings.TrimSpace(text) != ""
	// The parser gets the original text, because plain hides what it looks for.
	// Too many words to read count as a Stop here. So if they come after a Stop,
	// the reply doesn't mention that they were ignored.
	stops := len(text) > longest || parse(text, "").op == stop
	hearing, missed := s.hearing, s.missed
	s.hearing, s.missed = false, ""
	switch {
	case s.stopped:
		s.stopped = false
		detail := stopReply
		if words && !stops {
			detail += " I did nothing with these words. If they were a request, please say it again."
		}
		if missed != "" {
			detail += " " + missed
		}
		s.status.Transcript = shown(text)
		s.publish("Interrupted", detail)
	case !hearing:
		if stops { // it counts whenever it comes
			s.status.Transcript = shown(text)
			s.stopLocked()
		}
	case !words || filler(text):
		if words {
			s.revoke()
		}
		s.status = s.before
		s.publish(s.status.State, s.status.Detail)
		s.hold.Set(false)
	default:
		s.request(text, missed)
	}
}

// request replaces the current turn with what final words ask for. missed is what
// to say about words before them, if any were lost.
func (s *Session) request(text, missed string) {
	s.invalidate() // also decides what a correction can refer to
	s.status = Status{Transcript: shown(text)}
	if len(text) > longest {
		// Like lost words, these may have been a new search or a Stop.
		s.query, s.titles = "", nil
		s.publish("Listening", after(missed, "That was too long. Please say it in fewer words."))
		return
	}
	plan := parse(text, s.query)
	if plan.op == stop {
		s.stopLocked()
		return
	}
	if plan.op == home {
		s.query, s.titles = "", nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	ctx, s.hold = gate.New(ctx)
	s.cancel, s.asking = cancel, plan.op == search
	s.publish("Thinking", missed)
	s.next <- turn{ctx, plan, missed} // invalidate has made room
}

// after returns detail, following what has to be said about missed words, if anything.
func after(missed, detail string) string { return strings.TrimSpace(missed + " " + detail) }
