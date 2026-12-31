package drive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Event kinds. The last six are states.
const (
	Say      = "say"
	Ask      = "ask"     // reply with Session.Answer
	Confirm  = "confirm" // reply with Session.Approve
	Done     = "done"    // Text is the model's claim, unchecked
	Action   = "action"
	Held     = "held"    // a step was not done, or not whole, although the person said yes; Text says why
	Looking  = "looking" // show what was shown at the turn's first Looking, and nothing about a question
	Thinking = "thinking"
	Checking = "checking" // a line waits for its second look; no picture is taken before the next event
	Acting   = "acting"
	Waiting  = "waiting for you" // Text, if any, is for the person who has the floor
	Stopped  = "stopped"
)

// Event reports progress.
type Event struct {
	Kind, Text string
	Line       string // at Confirm: the exact line a yes will run, whether the model or AFK asks
	ID         int    // of an Ask or Confirm
	Changed    bool   // at Done: the picture differs from the first one
}

// Options bounds a session. A zero value takes the default.
type Options struct {
	MaxTurns   int           // 40
	MaxTime    time.Duration // 10 minutes
	AnswerWait time.Duration // 1 minute; no answer is a no
	CallWait   time.Duration // 1 minute: the model's silence, one look or one action
	Check      Checker       // nil for no second look

	// Refuse says why the model may never press a chord, "" if it may. Nil refuses none.
	Refuse func(chord string) string
}

// Why Run ended without the model saying it was done.
var (
	ErrStopped = errors.New("stopped")
	ErrStuck   = errors.New("stuck")
	ErrTurns   = errors.New("turn limit reached")
	ErrTime    = errors.New("time limit reached")

	errFloor = errors.New("the person has the floor")
)

const (
	releaseGrace = 200 * time.Millisecond // how long Say and Stop wait for a running action
	releaseLimit = 2 * time.Second        // how long Run waits for Release before giving up
	settleLimit  = 1500 * time.Millisecond
	settleStep   = 150 * time.Millisecond
	retryPause   = 500 * time.Millisecond
	maxActing    = 6
	maxLines     = 64
	stuckTurns   = 3
	repeatWarn   = 3 // turns in a row with the same actions
	repeatStop   = 6
	floorTell    = 2 * time.Second // the person is told then that the task waits for them
	floorStep    = 100 * time.Millisecond
	seenKept     = 64 // pictures remembered while actions repeat
)

// Session carries out one task.
type Session struct {
	screen Screen
	hands  Hands
	front  Front // nil if the hands have none
	mind   Mind
	opt    Options
	on     func(Event)   // called from Run only; it may call the Session
	hand   chan struct{} // held while one action runs
	mouse  *image.Point  // where an action last left it; used by Run only
	held   int           // steps that need a yes, held back in a row; used by Run only
	blind  int           // second looks that failed in a row; used by Run only
	denied []refusal     // steps the person did not say yes to, until they correct the goal; used by Run only
	latest refusal       // of those; used by Run only

	mu            sync.Mutex
	run           context.Context // nil until Run
	epoch         context.Context // dies on every correction and on Stop
	cancel        context.CancelFunc
	goal          string
	corrected     bool
	refuses       bool // one of those was the answer to a question about a step, or came right after a yes or no
	decided       bool // they said no to a step since the last picture, or yes and it is not done yet. What they add is about that step and no new goal
	stopped, over bool
	inflight      chan struct{} // closed when the latest action returns
	releasing     chan struct{} // closed when every Release so far has returned
	asked         int           // id of the latest question
	open          string        // its kind, empty when none is open
	reply         chan reply
}

type reply struct {
	text string
	yes  bool
}

// New returns a session that has not started. on may be nil.
func New(screen Screen, hands Hands, mind Mind, opt Options, on func(Event)) *Session {
	if opt.MaxTime <= 0 {
		opt.MaxTime = 10 * time.Minute
	}
	if opt.AnswerWait <= 0 {
		opt.AnswerWait = time.Minute
	}
	if opt.CallWait <= 0 {
		opt.CallWait = time.Minute
	}
	if opt.MaxTurns <= 0 {
		opt.MaxTurns = 40
	}
	if on == nil {
		on = func(Event) {}
	}
	front, _ := hands.(Front)
	return &Session{screen: screen, hands: hands, front: front, mind: mind, opt: opt, on: on, hand: make(chan struct{}, 1)}
}

func (s *Session) report(kind, text string) { s.on(Event{Kind: kind, Text: text}) }

// release starts a Release. The caller holds mu.
func (s *Session) release() <-chan struct{} {
	earlier, done := s.releasing, make(chan struct{})
	s.releasing = done
	go func() {
		defer close(done)
		_ = s.hands.Release()
		if earlier != nil {
			<-earlier
		}
	}()
	return done
}

// quiet waits until no Release is running, nor any action that may still make
// one. A Release can cancel whatever call is running, so nothing new may start
// before this. It returns early, with nil, when ctx dies.
func (s *Session) quiet(ctx context.Context) error {
	s.mu.Lock()
	waits := []chan struct{}{s.releasing, s.inflight}
	s.mu.Unlock()
	limit := time.After(releaseLimit)
	for _, c := range waits {
		if c == nil {
			continue
		}
		select {
		case <-c:
		case <-limit:
			return fmt.Errorf("%w: the hands did not let go", ErrStuck)
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// Run carries out goal. It returns nil when the model says it is done.
func (s *Session) Run(ctx context.Context, goal string) (err error) {
	run, end := context.WithCancel(ctx)
	defer end()
	s.after(run, s.opt.MaxTime, end)
	s.mu.Lock()
	if s.run != nil {
		s.mu.Unlock()
		return errors.New("session already used")
	}
	s.run, s.goal = run, goal
	s.epoch, s.cancel = context.WithCancel(run)
	if s.stopped {
		s.cancel()
	}
	s.mu.Unlock()
	var claimed *Event // the Done to report once the hands are quiet
	defer func() {
		s.mu.Lock()
		s.over, s.open = true, ""
		switch {
		case err == nil:
		case s.stopped || ctx.Err() != nil:
			err = ErrStopped
		case run.Err() != nil:
			err = ErrTime
		}
		s.release()
		s.mu.Unlock()
		if stuck := s.quiet(context.Background()); stuck != nil {
			err = errors.Join(err, stuck)
		} else if claimed != nil { // done counts only once the hands have let go
			s.on(*claimed)
		}
		s.report(Stopped, "")
	}()

	// previous is the picture the last turn saw, empty when there is nothing
	// to compare with.
	var first, previous Frame
	var last outcome
	var repeated string
	// Pictures seen since the same actions began to repeat, and how many action
	// turns in a row brought back one of them. A caret only brings back old
	// pictures; a page that scrolls brings new ones.
	var seen [][sha256.Size]byte
	flat, repeats, stale, lookFails, modelFails := 0, 0, 0, 0, 0
	for turn := 0; ; turn++ {
		s.mu.Lock()
		epoch, goal, stopped := s.epoch, s.goal, s.stopped
		s.mu.Unlock()
		if stopped || run.Err() != nil {
			return ErrStopped // the defer tells a stop from the time limit
		}
		if err := s.quiet(epoch); err != nil {
			return err
		}
		if !s.ready(epoch, false) {
			continue
		}
		s.mu.Lock() // only now, as they may have corrected it more than once
		corrected, refuses, gone := s.corrected, s.refuses, epoch.Err() != nil
		if !gone {
			s.corrected, s.refuses, s.decided = false, false, false
		}
		s.mu.Unlock()
		if gone {
			continue
		}
		if corrected {
			flat, repeats, s.held, s.denied, last.claim, previous = 0, 0, 0, nil, nil, Frame{}
			if refuses {
				s.denied = []refusal{s.latest}
			}
			last.note("the person corrected the goal; lines not yet run were dropped")
		}
		s.report(Looking, "")
		var before Frame // an action should change it
		if last.reacts {
			before = previous
		}
		frame, err := s.observe(epoch, last.acted, before)
		if epoch.Err() != nil {
			continue
		}
		if errors.Is(err, errFloor) {
			turn--
			continue
		}
		if err != nil {
			if errors.Is(err, ErrStuck) || lookFails > 0 {
				return err
			}
			lookFails++
			_ = pause(epoch, retryPause)
			continue
		}
		lookFails = 0
		if first.PNG == nil {
			first = frame
		}
		if previous.PNG != nil && last.claim == nil {
			unchanged := same(previous, frame)
			switch {
			case last.answered:
				flat, repeats = 0, 0
			case last.held && last.did == "":
			case last.waited && last.did == "" && !last.failed && unchanged: // only waiting is not stuck
			default:
				if unchanged || (last.lines > 0 && last.ran == 0) {
					flat++
				} else {
					flat = 0
				}
				if last.did != "" && last.did == repeated && repeats > 0 {
					repeats++
				} else if last.did != "" {
					repeated, repeats, stale = last.did, 1, 0
					seen = append(seen[:0], sha256.Sum256(previous.PNG))
				}
				if last.did != "" {
					if sum := sha256.Sum256(frame.PNG); slices.Contains(seen, sum) {
						stale++
					} else {
						stale, seen = 0, append(seen[max(0, len(seen)-seenKept+1):], sum)
					}
				}
			}
			if last.reacts && unchanged {
				last.note("the picture did not change after those actions")
			}
			if last.did != "" && repeats >= repeatWarn {
				last.note("the same actions have run %d turns in a row; if they are not getting anywhere, try something else", repeats)
			}
		}
		if last.claim != nil {
			s.mu.Lock()
			s.over = epoch.Err() == nil // a correction that beat this lock wins
			over := s.over
			s.mu.Unlock()
			if !over {
				continue
			}
			claimed = &Event{Kind: Done, Text: *last.claim, Changed: !same(first, frame)}
			return nil
		}
		if flat >= stuckTurns || (repeats >= repeatStop && stale >= stuckTurns) {
			return fmt.Errorf("%w: no progress", ErrStuck)
		}
		if turn >= s.opt.MaxTurns {
			return ErrTurns
		}
		previous = frame
		prior := last.results
		last, err = s.turn(epoch, Turn{Goal: goal, Frame: frame, Results: prior})
		switch {
		case err == nil:
			if modelFails = 0; !last.held {
				s.held = 0
			}
		case epoch.Err() != nil:
		case errors.Is(err, ErrStuck) || modelFails > 0:
			return err
		default:
			modelFails++
			if last.did == "" { // nothing ran, so this turn does not count
				last.results, previous = append(prior, last.results...), Frame{}
			}
			last.note("the model call failed; lines that ran will not be repeated")
			for _, text := range last.said {
				last.note("the person already heard you say %s", quoted(text))
			}
			_ = pause(epoch, retryPause)
		}
	}
}

// ready waits until the person does not have the floor, and lets the focus go
// back to the model's program. It is false when epoch dies, and after a yes as
// soon as they do more than that.
func (s *Session) ready(epoch context.Context, yes bool) bool {
	told, began := "", time.Now()
	for waits := false; ; waits = true {
		taken, again := s.floor(epoch)
		if epoch.Err() != nil || yes && again {
			return false
		} else if !taken {
			break
		}
		if !waits {
			s.report(Waiting, "")
		} else if told == "" && time.Since(began) >= floorTell {
			told = "AFK waits while you are in this window. Press Enter to let it go on."
			s.report(Waiting, told)
		}
		_ = pause(epoch, 20*time.Millisecond)
	}
	if s.front != nil {
		s.front.Return(epoch)
	}
	return epoch.Err() == nil
}

func (s *Session) floor(ctx context.Context) (taken, again bool) {
	if s.front == nil {
		return false, false
	}
	return s.front.Floor(ctx)
}

// after calls up once d has passed, not counting when the person has the floor,
// unless ctx is done first.
func (s *Session) after(ctx context.Context, d time.Duration, up func()) {
	step := d
	if s.front != nil {
		step = floorStep
	}
	go func() {
		for left := d; left > 0; {
			if pause(ctx, min(step, left)) != nil {
				return
			}
			if taken, _ := s.floor(ctx); !taken {
				left -= step
			}
		}
		up()
	}()
}

func same(a, b Frame) bool {
	return a.Width == b.Width && a.Height == b.Height && bytes.Equal(a.PNG, b.PNG)
}

// call runs f, giving up after CallWait or when the epoch dies. With hands set
// it first records the action under the lock that Say and Stop take, so that no action
// starts in a dead epoch.
func (s *Session) call(epoch context.Context, hands bool, f func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(epoch, s.opt.CallWait)
	stuck := fmt.Errorf("%w: a look or action did not return", ErrStuck)
	finished := make(chan struct{})
	if hands {
		select {
		case s.hand <- struct{}{}:
		case <-ctx.Done():
			cancel()
			return stuck
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			<-s.hand
			cancel()
			return ctx.Err()
		}
		s.inflight = finished
		s.mu.Unlock()
	}
	result := make(chan error, 1)
	go func() {
		defer cancel()
		err := f(ctx)
		if hands {
			if ctx.Err() != nil {
				_ = s.hands.Release() // it may have pressed something after the first release
			}
			close(finished)
			<-s.hand
		}
		result <- err
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-result: // it may be a moment behind the cancel
		return err
	case <-time.After(releaseGrace):
		if hands {
			s.mu.Lock()
			s.release()
			s.mu.Unlock()
		}
		return stuck
	}
}

// observe looks once. To settle, it looks until the picture differs from
// before (if given) and then until two pictures match, each for at most
// settleLimit. It takes no picture while the person has the floor, and fails.
func (s *Session) observe(epoch context.Context, settle bool, before Frame) (frame Frame, err error) {
	var changed time.Time
	for start := time.Now(); ; {
		var next Frame
		if taken, _ := s.floor(epoch); taken {
			return Frame{}, errFloor
		}
		if err = s.call(epoch, false, func(ctx context.Context) (err error) {
			next, err = s.screen.Look(ctx)
			if err == nil && (next.Width <= 0 || next.Height <= 0 || len(next.PNG) == 0) {
				err = errors.New("empty picture")
			}
			return err
		}); err != nil {
			return Frame{}, fmt.Errorf("look: %w", err)
		}
		if taken, _ := s.floor(epoch); taken {
			return Frame{}, errFloor
		}
		switch {
		case !settle:
			return next, nil
		case changed.IsZero() && same(before, next):
			if time.Since(start) >= settleLimit {
				return next, nil
			}
		case changed.IsZero():
			changed = time.Now()
		case same(frame, next) || time.Since(changed) >= settleLimit:
			return next, nil
		}
		frame = next
		if err = pause(epoch, settleStep); err != nil {
			return frame, err
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	return ctx.Err()
}

// outcome is what one turn did.
type outcome struct {
	results      []string
	claim        *string // set by done
	acted        bool    // an action or wait was started
	waited       bool    // one of them was a wait
	did          string  // the action lines started, to notice repeats
	reacts       bool    // one of them should change the picture; a move need not
	said         []string
	failed       bool   // a line was rejected or failed
	answered     bool   // the person replied
	held         bool   // a step that needs a yes was held back, which counts on its own
	confirm      string // waits for the action line it describes
	lines, hands int
	ran          int // lines that were carried out
}

func (o *outcome) note(format string, args ...any) {
	o.results = append(o.results, fmt.Sprintf(format, args...))
}

// plain makes outside text one short line.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return s
}

// quoted makes outside text read as data.
func quoted(s string) string { return strconv.Quote(plain(s)) }

// turn runs the model once and carries out its lines as they arrive.
func (s *Session) turn(epoch context.Context, t Turn) (o outcome, err error) {
	ctx, cancel := context.WithCancel(epoch)
	defer cancel()
	defer func() {
		if o.confirm != "" {
			o.note("no action line followed confirm, so nothing was asked or done")
		}
	}()
	var flooded atomic.Bool // a line was dropped, so no later one may enter
	lines := make(chan arrival, maxLines)
	looking, giveUp := context.WithCancel(ctx) // once a line needs the person, no later one runs
	defer giveUp()
	looks := &looks{check: s.opt.Check, ctx: looking, frame: t.Frame, refused: s.denied}
	returned := make(chan error, 1)
	s.report(Thinking, "")
	go func() {
		returned <- s.mind.Next(ctx, t, func(line string) {
			if ctx.Err() == nil && !flooded.Load() {
				select {
				case lines <- looks.arrived(line):
				default:
					flooded.Store(true)
				}
			}
		})
	}()
	ended := false
	var mindErr error
	for epoch.Err() == nil {
		var next arrival
		select {
		case next = <-lines:
		default:
			if flooded.Load() {
				o.note("too many lines at once; the rest were not run")
				return o, nil
			}
			if ended {
				return o, mindErr
			}
			waits, heard := context.WithCancel(epoch)
			s.after(waits, s.opt.CallWait, heard)
			select {
			case next = <-lines:
			case e := <-returned:
				if ended = true; e != nil {
					mindErr = fmt.Errorf("model: %w", e)
				}
			case <-waits.Done():
				if epoch.Err() == nil {
					err = fmt.Errorf("%w: the model went silent", ErrStuck)
				}
				return o, err
			}
			if heard(); ended {
				continue
			}
		}
		more, err := s.line(epoch, t.Frame, strings.TrimSpace(next.line), next.look, giveUp, &o)
		if err != nil || !more {
			return o, err
		}
	}
	return o, nil
}

// line carries out one line. more is false when the turn's other lines must
// not run. giveUp ends the looks at them.
func (s *Session) line(epoch context.Context, f Frame, line string, look *look, giveUp func(), o *outcome) (more bool, err error) {
	if line == "" || strings.HasPrefix(line, "```") || epoch.Err() != nil {
		return true, nil
	}
	if o.lines++; o.lines > maxLines {
		return false, nil
	}
	c, err := parse(line, f.Width, f.Height)
	if err != nil {
		o.failed = true
		o.note("rejected %s: %s; later lines were not run", quoted(line), plain(err.Error()))
		return false, nil
	}
	if c.verb == "press" && s.opt.Refuse != nil { // before any question, as no yes allows it
		if why := s.opt.Refuse(c.chord); why != "" {
			o.confirm, o.failed = "", true
			o.note("refused %s: %s; later lines were not run", quoted(line), why)
			return false, nil
		}
	}
	described := o.confirm // non-empty: this line needs the person's yes
	o.confirm = ""
	if described != "" && c.do == nil {
		o.failed = true
		o.note("confirm must be followed by one action line; nothing was asked or done")
		return false, nil
	}
	switch c.verb {
	case Say:
		s.report(Say, plain(c.text))
		o.said = append(o.said, c.text)
		o.ran++
	case Ask:
		if !s.ready(epoch, false) { // what they are writing may answer it
			return false, nil
		}
		r, ok := s.wait(epoch, s.question(epoch, Ask, plain(c.text), ""))
		if !ok {
			o.note("asked %s: no answer, which means no", quoted(c.text))
			return false, nil
		}
		o.answered = true
		o.ran++
		s.mu.Lock()
		if epoch.Err() == nil {
			s.goal += "\nYou asked " + quoted(c.text) + " and the person answered: " + r.text
		}
		s.mu.Unlock()
		o.note("the person answered; their words are in the goal")
		return false, nil
	case Confirm:
		o.confirm = plain(c.text) // ask once the line it describes is here
	case Done:
		if o.acted {
			o.note("done refused: look at the result of this turn's actions first")
			return false, nil
		}
		claim := plain(c.text)
		o.claim = &claim
		o.ran++
		return false, nil
	default:
		if o.hands++; o.hands > maxActing {
			o.note("only %d acting lines run in a turn; the rest were not run", maxActing)
			return false, nil
		}
		why := ""
		if described == "" {
			if why = refusedBefore(s.denied, c); why == "" {
				why = mustAsk(c, o.said)
			}
			if why == "" && s.opt.Check != nil && activates(c) {
				if why, err = s.checked(epoch, look); err != nil || epoch.Err() != nil {
					return false, err
				}
			}
			if why != "" {
				giveUp()
			}
		}
		// The person is shown the line as it is, so nothing in it may hide.
		hidden := strings.IndexFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0
		switch {
		case described == "" && entered(c) && s.opt.Check == nil: // nobody else would judge it
			o.failed = true
			o.note("rejected %s: a newline presses Enter. Type without it and use press enter, or keep it: %s", quoted(line), askedAlone(c))
			return false, nil
		case why != "" && c.what != "":
			described = plain(c.what) + " (" + why + ")"
		case why != "":
			described = why
		}
		switch {
		case described != "" && hidden:
			o.failed = true
			o.note("rejected %s: write unprintable characters as escapes", quoted(line))
			return false, nil
		case described != "":
			if ok, err := s.approve(epoch, f, c, described, line, o); !ok {
				return false, err
			}
		}
		if s.report(Acting, ""); described == "" {
			began := time.Now()
			if c.do != nil && s.ready(epoch, false) && time.Since(began) >= floorTell {
				if why, err := s.changed(epoch, f, c); err != nil || epoch.Err() != nil {
					return false, err
				} else if why != "" {
					o.held = true
					o.note("not run %s: before it the person was busy with you or AFK was still speaking, and meanwhile %s. Look at the new picture and choose again. If you say something, do it after the step, which then need not wait", quoted(line), why)
					return false, nil
				}
			}
			s.report(Action, plain(line))
		}
		if epoch.Err() != nil {
			return false, nil
		}
		o.acted = true
		if c.do == nil {
			o.waited = true
			err = pause(epoch, c.pause)
		} else {
			o.did += c.bare + "\n"
			o.reacts = o.reacts || c.verb != "move"
			err = s.call(epoch, true, func(ctx context.Context) error { return c.do(ctx, s.hands) })
			if c.verb != "press" && c.verb != "type" {
				s.mouse = &c.at[len(c.at)-1]
			}
		}
		if described != "" && err != nil && epoch.Err() == nil {
			s.report(Held, "You said yes, but that step did not work, or only in part")
		} else if described != "" { // telling of it can change the screen, so the step came first
			s.report(Action, plain(line))
		}
		switch {
		case epoch.Err() != nil:
			o.note("interrupted during %s; it may be partly done", quoted(line))
			return false, nil
		case errors.Is(err, ErrStuck):
			return false, err
		case err != nil:
			o.failed = true
			o.note("failed %s: %s; later lines were not run", quoted(line), quoted(err.Error()))
			return false, nil
		}
		o.ran++
		o.note("ran %s", quoted(line))
		if described != "" {
			o.note("the yes covered that one step; later lines were not run")
			return false, nil
		}
	}
	return true, nil
}
