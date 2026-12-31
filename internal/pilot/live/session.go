package live

import (
	"context"
	"strings"
	"sync"
	"time"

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
// quote a page or an answer, so all texts are only for display. Route is what
// Answer named, or empty.
type Status struct{ State, Transcript, Detail, Route string }

type Options struct {
	Browser Browser // required. It can also be a PageBrowser
	// ConfirmSearch asks the person to approve this exact query and reports
	// whether they did. Without it, nothing is searched. Every search asks again,
	// even for the same words, and the answer counts only for that one search.
	//
	// It is called without the state lock. It should take the question back once
	// ctx ends. An answer that comes later counts for nothing, and the next
	// question does not wait for it, so two calls can overlap briefly.
	ConfirmSearch func(ctx context.Context, query string) bool
	// Answer is for words that are not a request. Without it, the session says what
	// it can do instead.
	Answer Answer
	// Speak reads replies and answers aloud. Without it, they are only shown. It gets
	// plain prose, which can quote a page or an answer, and must not interpret it. It
	// must stay on this machine, unless the person has agreed to that before.
	//
	// It is called without the state lock, and never again before the last call has
	// returned. It must be silent for as long as turn.State reports the hold of ctx,
	// go on after it, and stop and return soon after ctx ends. It returns nil only
	// if it has read all of text.
	Speak func(ctx context.Context, text string) error
	// Publish gets every new status, in order. It is called under the state lock,
	// so it must return at once and must not call the session.
	Publish func(Status)
}

type turn struct {
	ctx    context.Context
	plan   intent
	text   string // as it is shown
	missed string // comes before everything that is shown about this turn
}

// Session turns what a person says into browser actions. There is one writer to
// the browser and one replaceable pending turn. Cancellation never queues behind
// recognition, an approval, the browser, an answer or a readback.
//
// The microphone can pick up a readback. So words that are heard during one, or soon
// after, are compared with it, and may only be a request if they are clearly not an
// echo. A clear Stop always counts. A possible one, such as an echo and then "stop"
// without a pause, ends the turn too and starts nothing.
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
	pages   PageBrowser // the same browser, nil if it can't read pages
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
	history []Exchange

	// Only a PageBrowser needs these.
	article  bool  // the result of query that was opened last is still open. Counts only with a query
	opening  bool  // the current turn opens a result and has not ended or verified it yet
	followup *turn // what to do with that page then, nil if nothing
	unsure   bool  // interim words may end that turn, but only the final ones can tell

	playing   bool      // Speak has not returned
	reading   bool      // the current turn has started to read aloud
	voice     []string  // the words that were read aloud last
	tail      time.Time // until then, a new sound can be an echo of them
	reference []string  // what the sound being heard can be an echo of
	halts     halts     // what may be a Stop in the interim words of that sound
}

// New starts a session that ends with parent. Its turns keep the values of parent,
// such as a permission check, but have a hold of their own.
func New(parent context.Context, o Options) *Session {
	if o.Browser == nil {
		panic("live: no browser")
	}
	ctx, end := context.WithCancel(parent)
	s := &Session{ctx: ctx, end: end, options: o, next: make(chan turn, 1), done: make(chan struct{})}
	s.pages, _ = o.Browser.(PageBrowser)
	s.status.State = "Listening"
	go warm() // before the person has asked for anything
	go s.run()
	return s
}

// Close cancels everything and waits until Browser, Answer and Speak have returned.
// Nothing is published after it. A call of ConfirmSearch that ignores its
// context can still be running.
func (s *Session) Close() {
	s.end()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidate()
	s.hearing, s.missed, s.query, s.titles, s.history = false, "", "", nil, nil
	s.voice, s.reference, s.halts = nil, nil, halts{}
	s.before, s.status = Status{}, Status{}
}

// invalidate ends the current turn, whether it is waiting, being approved, in the
// browser, being answered or read aloud.
func (s *Session) invalidate() {
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel, s.hold, s.reading = nil, nil, false
	s.opening, s.followup, s.unsure = false, nil, false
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
// comes after them can't refer to the old one. Answers that were already complete
// stay in the history, which can start nothing.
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
	s.status.Route = ""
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
	if s.hearing && joined {
		s.halts.join()
	} else {
		s.halts = halts{} // it is only about its own sound
	}
	if !s.hearing {
		s.before, s.reference = s.status, nil
		if s.playing || time.Now().Before(s.tail) {
			s.reference = s.voice
		}
	} else if !joined {
		s.invalidate()
		s.query, s.titles = "", nil
		s.missed = lostReply
		s.status.Route = ""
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
		s.status.Route = "" // before keeps it if it keeps the text that came from there
	}
	if s.reading { // what was shown until now is still true
		s.invalidate()
		s.before.State = "Listening"
		s.before.Detail += brokeOff
	} else if s.cancel != nil {
		s.invalidate()
		s.before = Status{State: "Listening", Detail: "I stopped because I heard something else. Please ask again."}
	}
}

// resume goes on as before a sound that meant nothing.
func (s *Session) resume() {
	s.status = s.before
	s.publish(s.status.State, s.status.Detail)
	s.hold.Set(false)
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
	// Later words of the sound may lack a Stop that these end in. The last ones do
	// whenever the final ones do, because those come here first.
	if len(text) <= longest {
		s.halts.hear(text, s.status.Transcript)
	}
	switch {
	case s.familiar(text):
	case s.opening:
		// They may become a question about that page. Until that is known, the
		// sound holds the turn, so it can't start anything.
		s.unsure = true
	default:
		s.revoke()
	}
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
// without words, or an echo of its own readback, lets it go on. With a PageBrowser, so
// does a request about a page that is still opening, which waits for that page. Words
// that are too long to read also forget the last search and its results.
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
	hearing, missed, unsure := s.hearing, s.missed, s.unsure
	s.hearing, s.missed, s.unsure = false, "", false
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
		if words || unsure {
			s.revoke()
		}
		s.resume()
	case !stops && s.overheard(text, missed):
	case s.follow(text):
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
	if plan.op == open { // even if it fails, "this page" no longer means the last one
		s.article, s.opening = false, s.pages != nil
	}
	s.publish("Thinking", missed)
	s.next <- turn{ctx, plan, s.status.Transcript, missed} // invalidate has made room
}

// after returns detail, following what has to be said about missed words, if anything.
func after(missed, detail string) string { return strings.TrimSpace(missed + " " + detail) }
