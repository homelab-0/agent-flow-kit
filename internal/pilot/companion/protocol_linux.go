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

// The words the panel can send. "allow" and "decline" carry the number of
// the question they answer.
var actions = map[string]bool{"start": true, "mute": true, "unmute": true, "stop": true, "end": true, "quit": true}

// writeViews sends the sprites and then each view, one JSON line at a time. It
// returns nil once ctx ends between writes. An error before that means the
// panel is gone or stuck, and the caller must end the session.
//
// A write in progress does not notice ctx: close c too, or it can take up to
// writeTimeout. Never close views, which would read as endless blank views.
// While views is nil only the sprites are sent.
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
			if v.sending != nil {
				v.sending()
			}
			if err := write(v); err != nil {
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
// Only closing c ends a read. Once ctx ends, no answer or button is passed on,
// but a first "shown" still is. That closes the shown channel, which must be
// open and belong to this call alone. If shown is nil the word is ignored.
func readActions(ctx context.Context, c *net.UnixConn, shown chan struct{}, asked *question, action func(string)) error {
	in := bufio.NewScanner(c)
	in.Buffer(make([]byte, 64), 64)
	for in.Scan() {
		word := in.Text()
		if word == "shown" && shown != nil {
			close(shown)
			shown = nil
			action("shown")
		}
		if verb, id, ok := strings.Cut(word, " "); ok && (verb == "allow" || verb == "decline") && asked.answer(verb, id) {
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
	View  View `json:"view"`
	Ask   int  `json:"ask"`
	Whole bool `json:"whole"` // the approval can be allowed
	// Order repeats an approval with right-to-left letters, see storedOrder.
	Order string `json:"order"`

	// sending is called just before the write. Afterwards would be too late:
	// a quick answer can arrive before the write returns.
	sending func()
}

// question checks each approval ID, so an answer pressed for one can
// never count for the next, nor for other words under the same ID.
//
// Give every question a higher ApprovalID than the one before, even if it is
// the same again. Only text that passes FitsApproval and was the only text
// under that ID can be allowed. Any other question can just be declined. No
// answer counts before the question is handed to the writer, and only one after.
//
// The zero value is ready to use. answer may run at the same time as the rest.
type question struct {
	mu    sync.Mutex
	first string // the original, as it was when the ID was new
	text  string // the original now
	id    int
	last  int  // the highest ID so far
	turn  int  // counts the changes of ID
	sent  int  // the turn last sent to the panel, 0 if that had no text
	ok    bool // it may be allowed, whatever the panel says
	done  bool
}

func (q *question) set(v View) {
	q.mu.Lock()
	defer q.mu.Unlock()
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

// message is what the panel gets for v, the view last passed to set.
func (q *question) message(v View) message {
	q.mu.Lock()
	defer q.mu.Unlock()
	turn := q.turn
	if q.text == "" {
		turn = 0
	}
	v = v.clean()
	return message{View: v, Ask: q.id, Whole: q.ok, Order: storedOrder(v.Approval), sending: func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.sent = turn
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

// rightToLeft covers the blocks for right-to-left letters and Arabic digits.
var rightToLeft = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x0590, Hi: 0x08ff, Stride: 1}, {Lo: 0xfb1d, Hi: 0xfdff, Stride: 1}, {Lo: 0xfe70, Hi: 0xfeff, Stride: 1}},
	R32: []unicode.Range32{{Lo: 0x10800, Hi: 0x10fff, Stride: 1}, {Lo: 0x1e800, Hi: 0x1efff, Stride: 1}},
}

// storedOrder writes a cleaned approval in ASCII, which is always laid out in
// the order it is stored: "1 \u05d0" and "\u05d0 1" can look the same, but their
// codes can't. It is empty for text that has no right-to-left letters.
//
// Codes typed out in the text have a doubled backslash by now, so they differ
// from these. A line break also gets a code, to tell it from a wrapped line.
// So does each space at either end or after another space: a wrap can hide
// any number of them.
func storedOrder(shown string) string {
	if !strings.ContainsFunc(shown, func(r rune) bool { return unicode.Is(rightToLeft, r) }) {
		return ""
	}
	var out strings.Builder
	for i, r := range shown {
		switch {
		case r == '\n':
			out.WriteString("\\n\n")
		case r == ' ' && (i == 0 || i == len(shown)-1 || shown[i-1] == ' '):
			out.WriteString(`\x20`)
		case r < utf8.RuneSelf:
			out.WriteRune(r)
		default:
			q := strconv.QuoteRuneToASCII(r)
			out.WriteString(q[1 : len(q)-1])
		}
	}
	return out.String()
}
