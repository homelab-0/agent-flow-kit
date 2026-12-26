package live

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Exchange is a question that was put to Answer and its whole answer, both as they
// were shown. Nothing else gets into the history: no page text, search results or
// browser actions, and no answer that failed, was declined or came too late.
type Exchange struct{ Question, Answer string }

// Answer replies to words that are not a request for the browser. Nothing in the
// reply is ever read as a request. history is a copy of the last exchanges.
//
// The session asks nobody before it calls Answer. So Answer must send nothing off
// this machine, and use no tool, until the person has approved exactly this
// question and history for a named destination. Every call needs an approval of its
// own. Without one, it returns ErrDeclined, or ErrPreviewTooLong if they could not
// all be shown.
//
// As for Browser, ctx carries the hold and any permission check. Answer must pass
// turn.Submit right before it sends anything, return soon after ctx ends, and send
// nothing more then. It is not called again before it has returned. An approval
// that comes after the end of ctx counts for nothing.
//
// route names what answers, only for display. emit takes the answer piece by piece,
// so that its first sentence can be read early. It must be validated text of the
// answer: no reasoning, tool events or raw output. Both can wait while something is
// heard, and do nothing once ctx has ended or Answer has returned. The answer that
// Answer returns is the one that counts, and it must be complete and validated too.
type Answer func(ctx context.Context, question string, history []Exchange, route, emit func(string)) (string, error)

var (
	ErrDeclined       = errors.New("send declined")
	ErrPreviewTooLong = errors.New("send preview too long")
)

const (
	mostExchanges = 4
	mostHistory   = 8 << 10 // bytes
	mostAnswer    = 64 << 10
	mostEarly     = 1024 // bytes in which the first sentence must end
	mostRoute     = 160
)

// converse gets an answer. Its first sentence can be read aloud before the rest is
// there. Nothing is queued: the rest is read after it, in one piece.
func (s *Session) converse(t turn) {
	var history []Exchange
	if !s.update(t, func() { history = slices.Clone(s.history) }) {
		return
	}
	var (
		// These need the state lock until Answer has returned.
		text, first string
		closed      bool // to emit
		returned    bool
		early       = make(chan error, 1)
	)
	route := func(name string) {
		s.update(t, func() {
			if name = plain(name); !returned && len(name) <= mostRoute {
				s.status.Route = name
				s.publish(s.status.State, s.status.Detail)
			}
		})
	}
	emit := func(part string) {
		begun := false
		s.update(t, func() {
			if closed || s.options.Speak == nil {
				return
			}
			if closed = len(text)+len(part) > mostEarly || strings.TrimSpace(part) != "" && !speakable(part); closed {
				return
			}
			text += part
			if first = firstSentence(text); first != "" {
				closed, begun = true, true
				s.begin(after(t.missed, first))
				s.publish("Speaking", after(t.missed, first))
			}
		})
		if begun {
			go func() { early <- s.play(t, after(t.missed, first)) }()
		}
	}
	var reply string
	err := act(t.ctx, func(ctx context.Context) (err error) {
		reply, err = s.options.Answer(ctx, t.text, history, route, emit)
		return err
	})
	s.mu.Lock()
	closed, returned = true, true
	begun := first != ""
	s.mu.Unlock()

	reply = plain(reply)
	if err != nil || reply == "" || len(reply) > mostAnswer {
		if begun {
			<-early
		}
		s.finish(t, unanswered(err, begun), nil)
		return
	}
	reply, whole := after(t.missed, reply), reply
	keep := func() { s.remember(t.text, whole) }
	if !begun {
		s.tell(t, reply, reply, keep)
		return
	}
	current := s.update(t, func() {
		keep()
		s.publish(s.status.State, reply)
	})
	err = <-early // even for a turn that is over, so that no two are read at once
	if !current {
		return
	}
	// The whole answer can differ from what was emitted. Then nobody can tell which
	// words to repeat, so it is only shown.
	rest, ok := strings.CutPrefix(reply, after(t.missed, first))
	switch {
	case err != nil:
		rest, reply = "", reply+silentReply
	case !ok || rest != "" && rest[0] != ' ':
		rest, reply = "", reply+" (I read out an earlier wording.)"
	}
	s.tell(t, strings.TrimSpace(rest), reply, nil)
}

// unanswered says why there is no answer. It never quotes the error.
func unanswered(err error, begun bool) string {
	switch {
	case begun: // whatever the reason, what was heard is not the whole answer
		return "The answer broke off. Please don't rely on what I read out."
	case errors.Is(err, ErrDeclined):
		return "Nothing sent."
	case errors.Is(err, ErrPreviewTooLong):
		return "The preview is too long to approve. Try a shorter question."
	case errors.Is(err, context.DeadlineExceeded):
		return "The request timed out."
	}
	return "I couldn't get an answer. You can still ask me to search Google."
}

// firstSentence returns the first sentence of text once the next one has begun, or
// "" if it can't tell. A very short one goes together with the next.
func firstSentence(text string) string {
	words := strings.Fields(plain(text))
	for i := 3; i < len(words); i++ {
		last := words[i-1]
		if !strings.ContainsFunc(last, unicode.IsLetter) {
			continue // "1." can be the number of an item
		}
		next, _ := utf8.DecodeRuneInString(words[i])
		asks := strings.HasSuffix(last, "?") || strings.HasSuffix(last, "!")
		if asks && unicode.IsUpper(next) || pageSentenceEnds(words[:i], words[i]) {
			return strings.Join(words[:i], " ")
		}
	}
	return ""
}

// remember adds a completed exchange and drops the oldest ones beyond the limits.
// One that is too long on its own leaves none, because older ones would mislead.
func (s *Session) remember(question, answer string) {
	history := append(slices.Clone(s.history), Exchange{question, answer})
	size, from := 0, len(history)
	for from > 0 && len(history)-from < mostExchanges {
		size += len(history[from-1].Question) + len(history[from-1].Answer)
		if size > mostHistory {
			break
		}
		from--
	}
	s.history = slices.Clone(history[from:])
}
