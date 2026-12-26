package companion

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	writeTimeout = 3 * time.Second
	frameGap     = 30 * time.Millisecond
)

// The words the panel can send as they are. "allow" and "decline" carry the
// number of the question they answer, and "start" that of the terms it accepts.
var actions = map[string]bool{"mute": true, "unmute": true, "stop": true, "end": true, "quit": true}

// A caller runs one writeViews and one readActions for each connection, with a
// new question that both share. It must:
//   - call set and then message for each view from a single goroutine
//   - cancel ctx as soon as writeViews returns an error, before anything else
//   - keep the original text with each approval ID. Only the ID comes back, and
//     the question can change after its answer was accepted. Before acting on
//     an answer, check under its own lock that ctx is live and that this ID and
//     text are still the ones being asked.
//   - do the same with each consent ID and its terms, see run.

// writeViews sends the sprites and then each view, one JSON line at a time. It
// returns nil once ctx ends between writes, without sending a view that was
// waiting. An error before that means the panel is gone or stuck, and the
// caller must end the session. The question it failed to send can no longer be
// answered, but an answer may have been accepted during the write.
//
// A write in progress does not notice ctx: close c too, or it can take up to
// writeTimeout. Ignore the error this causes once ctx has ended. Never close
// views, which would read as endless blank views. While views is nil only the
// sprites are sent.
func writeViews(ctx context.Context, c *net.UnixConn, sprites map[string]frame, views <-chan message) error {
	enc := json.NewEncoder(c) // one line per message
	write := func(v any) error {
		_ = c.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := enc.Encode(v); err != nil {
			return errors.New("the Pilot companion stopped responding")
		}
		return nil
	}
	if err := write(map[string]any{"frames": sprites}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case v := <-views:
			// select picks at random when ctx has ended too.
			if ctx.Err() != nil {
				return nil
			}
			if v.sending != nil {
				v.sending()
			}
			if err := write(v); err != nil {
				if v.failed != nil {
					v.failed()
				}
				return err
			}
		}
		// Levels can arrive faster than a screen refresh. The caller keeps
		// only the newest meanwhile.
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(frameGap):
		}
	}
}

// readActions passes the panel's words to action, one call at a time, and
// always returns an error in the end. Run it apart from writeViews, so that a
// slow write never holds up Stop. action must return promptly, because a later
// Stop waits for it.
//
// Every word is a line that ends in LF or CRLF. One that is cut off when the
// connection ends is dropped, even "stop", so the caller must end the session
// when readActions returns.
//
// ctx does not end a read, so close c too. Once ctx ends, no answer or button
// is passed on, but one that was just checked may still arrive.
//
// "shown" does not say which view was drawn, so it never means that a question
// was seen. The first one is passed on even after ctx ends and closes the shown
// channel, which must be open and belong to this call alone. If shown is nil
// the word is ignored. asked must not be nil.
func readActions(ctx context.Context, c *net.UnixConn, shown chan struct{}, asked *question, action func(string)) error {
	in := bufio.NewScanner(c)
	in.Buffer(make([]byte, 64), 64)
	in.Split(func(data []byte, _ bool) (int, []byte, error) {
		// At the end ScanLines would also return a line that was cut off:
		// "allow 7" of "allow 7x".
		return bufio.ScanLines(data, false)
	})
	for in.Scan() {
		word := in.Text()
		if word == "shown" && shown != nil {
			close(shown)
			shown = nil
			action("shown")
		}
		verb, id, ok := strings.Cut(word, " ")
		if ok && ((verb == "allow" || verb == "decline") && asked.answer(verb, id) || verb == "start" && asked.start(id)) {
			if ctx.Err() == nil {
				action(word)
			}
			continue
		}
		if actions[word] && ctx.Err() == nil {
			action(word)
		}
	}
	return errors.New("the Pilot companion disconnected")
}

type message struct {
	View    View       `json:"view"`
	Consent startOffer `json:"consent"`
	Ask     int        `json:"ask"`
	Whole   bool       `json:"whole"` // the approval can be allowed
	// Order repeats an approval that has right-to-left letters or blanks that
	// can go unnoticed, see storedOrder.
	Order string `json:"order"`

	// sending is called just before the write. Afterwards would be too late:
	// a quick answer can arrive before the write returns. failed takes it back
	// if the write fails.
	sending, failed func()
}

// startOffer is what the panel is told about the Start, or Retry, of a view.
type startOffer struct {
	ID    int  `json:"id"`
	Whole bool `json:"whole"` // it can be accepted
}

// offer is what a Start stands for.
type offer struct {
	id                       int
	state, scope, microphone string
	ok                       bool // the view can offer it
}

func offered(v View) offer {
	o := offer{v.ConsentID, v.State, v.Scope, v.Microphone, v.offersStart()}
	if o.state == "" {
		o.state = "Ready"
	}
	return o
}

// consent checks each consent ID the way question checks an approval ID, whose
// lock it shares. An ID stands for one offer without a break: any change to it,
// such as a question or a session in between, ends it for good.
type consent struct {
	first offer // as it was when the ID was new
	now   offer
	last  int  // the highest ID so far
	turn  int  // counts the changes of ID
	sent  int  // the turn last sent to the panel, 0 if that can't be accepted
	ok    bool // it may be accepted, whatever the panel says
}

func (c *consent) set(v View) {
	c.now = offered(v)
	switch {
	case c.now.id != c.first.id:
		c.first = c.now
		c.turn++
		c.ok = c.now.ok && c.now.id > c.last
		c.last = max(c.last, c.now.id)
	case c.now != c.first:
		c.ok = false // for good, even if the first terms come back
	}
}

// question checks each approval ID, so an answer pressed for one can
// never count for the next, nor for other words under the same ID.
//
// Give every question a higher ApprovalID than the one before, even if it is
// the same again. Only text that passes FitsApproval and was the only text
// under that ID can be allowed. Any other question can just be declined. No
// answer counts before the question is handed to the writer, and only one after.
// That does not mean that the panel received or drew it.
//
// It checks each Start as well, see consent. Neither kind of ID counts for the
// other, and a Start counts only while there is no question.
//
// The zero value is ready to use. Never use it for a second connection, whose
// panel was sent nothing. answer may run at the same time as the rest.
type question struct {
	mu    sync.Mutex
	first string // the original, as it was when the ID was new
	text  string // the original now
	id    int
	last  int  // the highest ID so far
	turn  int  // counts the changes of ID
	sent  int  // the turn last sent to the panel, 0 if that can't be answered
	ok    bool // it may be allowed, whatever the panel says
	done  bool

	terms consent
}

func (q *question) set(v View) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.terms.set(v)
	q.text = v.Approval
	switch {
	case v.ApprovalID != q.id:
		q.first, q.done, q.id = q.text, false, v.ApprovalID
		q.turn++
		q.ok = q.id > q.last && q.text != "" && FitsApproval(q.text)
		q.last = max(q.last, q.id)
	case q.text != q.first:
		q.ok = false // for good, even if the first text comes back
	}
}

// message is what the panel gets for v, the view last passed to set. A view with
// another approval keeps its own ID and text, and nothing can be answered while
// it is the last one sent. The same goes for one with other terms and Start.
func (q *question) message(v View) message {
	q.mu.Lock()
	defer q.mu.Unlock()
	turn, whole := q.turn, q.ok
	if v.ApprovalID != q.id || v.Approval != q.text || q.text == "" {
		turn, whole = 0, false
	}
	start := startOffer{v.ConsentID, q.terms.ok}
	terms := q.terms.turn
	if offered(v) != q.terms.now {
		start.Whole, terms = false, 0
	}
	v = v.clean()
	return message{View: v, Consent: start, Ask: v.ApprovalID, Whole: whole, Order: storedOrder(v.Approval), sending: func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.sent, q.terms.sent = turn, terms
	}, failed: func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.sent == turn { // not a newer question
			q.sent = 0
		}
		if q.terms.sent == terms {
			q.terms.sent = 0
		}
	}}
}

// answer reports whether a reply counts, which uses up the question.
func (q *question) answer(verb, id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.id <= 0 || q.text == "" || q.sent != q.turn || q.done || id != strconv.Itoa(q.id) || verb == "allow" && !q.ok {
		return false
	}
	q.done = true
	return true
}

// start reports whether a Start counts, which uses up the offer.
func (q *question) start(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	c := &q.terms
	if !c.ok || c.sent != c.turn || id != strconv.Itoa(c.now.id) {
		return false
	}
	c.ok = false
	return true
}

// rightToLeft covers the blocks for right-to-left letters and Arabic digits.
var rightToLeft = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x0590, Hi: 0x08ff, Stride: 1}, {Lo: 0xfb1d, Hi: 0xfdff, Stride: 1}, {Lo: 0xfe70, Hi: 0xfeff, Stride: 1}},
	R32: []unicode.Range32{{Lo: 0x10800, Hi: 0x10fff, Stride: 1}, {Lo: 0x1e800, Hi: 0x1efff, Stride: 1}},
}

// storedOrder writes a cleaned approval in ASCII, which is always laid out in
// the order it is stored: "1 \u05d0" and "\u05d0 1" can look the same, but their
// codes can't. It is empty for text that has no right-to-left letters, no space
// that gets a code, no line break at either end and no two in a row: a long run
// can push the words around it out of view.
//
// Codes typed out in the text have a doubled backslash by now, so they differ
// from these. A line break also gets a code, to tell it from a wrapped line.
// So does each space at either end or next to a line break or another space: a
// wrap can hide any number of them, even one before a code. Only a single space
// between words is written as it is.
func storedOrder(shown string) string {
	blank := func(i int) bool { return i < 0 || i == len(shown) || shown[i] == ' ' || shown[i] == '\n' }
	needed := false
	var out strings.Builder
	for i, r := range shown {
		switch {
		case r == '\n':
			needed = needed || i == 0 || i == len(shown)-1 || shown[i+1] == '\n'
			out.WriteString("\\n\n")
		case r == ' ' && (blank(i-1) || blank(i+1)):
			needed = true
			out.WriteString(`\x20`)
		case r < utf8.RuneSelf:
			out.WriteRune(r)
		default:
			needed = needed || unicode.Is(rightToLeft, r)
			q := strconv.QuoteRuneToASCII(r)
			out.WriteString(q[1 : len(q)-1])
		}
	}
	if !needed {
		return ""
	}
	return out.String()
}
