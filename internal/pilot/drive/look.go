package drive

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Checker is a second look at a step that can set something off, by someone
// who did not choose it: a risky button may only be called "OK". It can add a
// question for the person and never take one away.
type Checker interface {
	// Check returns why the person must be asked before line runs, in a few
	// words, or "" if it may just run. f is the picture the line was chosen on
	// and at are its places there, none for keys. before are the acting lines
	// that run first, whose effect f does not show. An error means ask, too.
	// Only one Check of a turn runs at a time. The next may start while a
	// cancelled one is still returning.
	Check(ctx context.Context, f Frame, before []string, line string, at []image.Point) (why string, err error)
	// Patience is how long a line that is ready to run waits for its answer. It
	// is asked again when that is over, and may have become longer.
	Patience() time.Duration
}

// blindStop is how many looks in a row may fail before the task ends. To ask
// about everything would only teach the person to say yes.
const blindStop = 3

const (
	checkingAfter = 2 * time.Second // then the person is told what a line waits for
	reasonWords   = 12
	reasonLength  = 120
	shortText     = 3
	refusedRadius = 32 // a step this near to a refused one is the same one
)

// activates reports whether c can set something off, and so gets a look. Any
// key but one that only moves can, a text as short as a key, as y answers a
// question, and one with a character that isn't printed: a line break presses
// Enter, and a tab can move to a button that the next space presses.
func activates(c command) bool {
	_, key := keysOf(c.chord)
	return c.verb == "click" || c.verb == "drag" || c.verb == "press" && !movingKeys.MatchString(key) ||
		c.verb == "type" && (utf8.RuneCountInString(c.text) <= shortText || strings.IndexFunc(c.text, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0)
}

// refusal is a step the person did not say yes to, and why they were asked.
type refusal struct {
	step command
	why  string
}

func (s *Session) refuse(c command, asked string) {
	for _, r := range s.denied {
		if sameStep(r.step, c) { // the first reason stays
			s.latest = refusal{c, r.why}
			return
		}
	}
	if why, ok := strings.CutPrefix(asked, plain(c.what)+" ("); ok {
		asked = strings.TrimSuffix(why, ")")
	}
	s.latest = refusal{c, asked}
	s.denied = append(s.denied, s.latest)
}

// refusedBefore returns why to ask about c because the person did not say yes
// to the same step before, or "".
func refusedBefore(all []refusal, c command) string {
	for _, r := range all {
		if sameStep(r.step, c) {
			return "this is like a step you did not say yes to: " + r.why
		}
	}
	return ""
}

// sameStep reports whether b is a again: the same kind of mouse step at nearly
// the same place, the same keys or text there or without a place, or a step that
// is called the same. Enter in a chat is not Enter in a search box. Of a text
// with a line break only that Enter counts.
func sameStep(a, b command) bool {
	for _, c := range []*command{&a, &b} {
		if entered(*c) {
			c.verb, c.chord, c.text = "press", "enter", ""
		}
	}
	if a.verb == b.verb {
		placed := len(a.at) > 0 && len(a.at) == len(b.at)
		near := placed
		for i := 0; near && i < len(a.at); i++ {
			d := a.at[i].Sub(b.at[i])
			near = max(d.X, -d.X, d.Y, -d.Y) <= refusedRadius
		}
		switch keys := a.verb == "press" || a.verb == "type"; {
		case keys && placed && !near:
			return false
		case keys && keyNames(a.chord) == keyNames(b.chord) && strings.EqualFold(strings.Join(strings.Fields(a.text), " "), strings.Join(strings.Fields(b.text), " ")), !keys && near:
			return true
		}
	}
	words := strings.Join(clauses(a.what), " ")
	return words != "" && words == strings.Join(clauses(b.what), " ")
}

func keyNames(chord string) string {
	mods, key := keysOf(chord)
	if key == "return" || key == "kp_enter" {
		key = "enter"
	}
	return mods + key
}

// reason puts a model's words in quotes. Nothing in them can close those, or
// the brackets around them, and speak for AFK.
func reason(s string) string {
	words := strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r == '’' || r == '‘':
			return '\''
		case !unicode.IsPrint(r) || unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi, unicode.Pf) || strings.ContainsRune("\"＂″‶˝ʺ❝❞<>", r):
			return ' '
		}
		return r
	}, s))
	if len(words) == 0 {
		return "another model gave no reason"
	}
	cut := len(words) > reasonWords
	short := []rune(strings.Join(words[:min(len(words), reasonWords)], " "))
	if len(short) > reasonLength {
		short, cut = short[:reasonLength], true
	}
	if cut {
		short = append(short, []rune("...")...)
	}
	return `another model says: "` + string(short) + `"`
}

// look is one Check. done is closed when why and err are there.
type look struct {
	done chan struct{}
	why  string
	err  error
}

// arrival is a line and the look at it, nil if it gets none.
type arrival struct {
	line string
	look *look
}

// looks starts the looks of one turn as its lines arrive, one after another.
// It foresees which lines still can run without a question. Should it be wrong,
// the line has no look and the person is asked.
type looks struct {
	check   Checker
	ctx     context.Context
	frame   Frame
	last    *look
	refused []refusal
	said    []string
	steps   []string // that act
	confirm bool
	acting  int
	over    bool // no later line of this turn will run without a question
}

func (l *looks) arrived(line string) (a arrival) {
	a.line = line
	if line = strings.TrimSpace(line); l.check == nil || l.over || line == "" || strings.HasPrefix(line, "```") {
		return a
	}
	c, err := parse(line, l.frame.Width, l.frame.Height)
	steps := slices.Clip(l.steps)
	if c.do != nil || c.verb == "wait" {
		l.acting++
		l.steps = append(l.steps, line)
	}
	if c.verb == Say {
		l.said = append(l.said, c.text)
	}
	if l.over = err != nil || l.confirm || c.verb == Ask || c.verb == Done || l.acting > maxActing || refusedBefore(l.refused, c) != "" || mustAsk(c, l.said) != ""; l.over {
		return a
	}
	if l.confirm = c.verb == Confirm; !activates(c) {
		return a
	}
	before := l.last
	a.look = &look{done: make(chan struct{})}
	l.last = a.look
	go func(k *look) {
		defer close(k.done)
		if before != nil {
			if <-before.done; before.why != "" || before.err != nil {
				k.err = errors.New("the step before it was not cleared") // so this one never runs
				return
			}
		}
		if k.err = l.ctx.Err(); k.err == nil {
			k.why, k.err = l.check.Check(l.ctx, l.frame, steps, line, c.at)
		}
	}(a.look)
	return a
}

// checked waits for the look at a line whose turn has come. why is what to ask
// the person with, "" if the line may run. err ends the task.
func (s *Session) checked(epoch context.Context, k *look) (why string, err error) {
	failed := errors.New("it did not begin")
	if k != nil {
		open, end := context.WithCancel(epoch)
		defer end()
		over, limit, notice := make(chan struct{}, 1), s.opt.Check.Patience(), time.NewTimer(checkingAfter)
		defer notice.Stop()
		up := func() { over <- struct{}{} }
		s.after(open, limit, up)
		for waiting := true; waiting; {
			waiting = false
			select {
			case <-k.done:
				why, failed = k.why, k.err
			case <-notice.C:
				s.report(Checking, "")
				waiting = true
			case <-over:
				if more := s.opt.Check.Patience() - limit; more > 0 {
					limit += more
					s.after(open, more, up)
					waiting = true
				}
				failed = errors.New("no answer in time")
			case <-epoch.Done():
			}
		}
	}
	switch {
	case epoch.Err() != nil:
		return "", nil
	case failed != nil:
		if s.blind++; s.blind >= blindStop {
			s.report(Say, "I stopped. The check of my steps did not work "+strconv.Itoa(s.blind)+" times in a row: "+plain(failed.Error())+".")
			return "", fmt.Errorf("%w: the second look failed %d times in a row: %s", ErrStuck, s.blind, plain(failed.Error()))
		}
		why = "the check of this step did not work: " + plain(failed.Error())
	case why != "":
		s.blind = 0
		why = reason(why)
	default:
		s.blind = 0
	}
	return why, nil
}
