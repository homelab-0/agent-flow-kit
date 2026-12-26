package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// talk is a conversation with somebody who answers and a reader. Both are fakes:
// nothing is sent and there is no sound.
type talk struct {
	*conversation
	questions []string
	histories [][]Exchange
	said      []string // as it is given to the reader
	voices    int
	// chat replaces the answer, read what the reader does.
	chat func(ctx context.Context, q string, route, emit func(string)) (string, error)
	read func(ctx context.Context, text string) error
}

func converseWith(t *testing.T, parent context.Context) *talk {
	f := &talk{conversation: collectFrom(t, parent)}
	f.options.Answer = func(ctx context.Context, q string, h []Exchange, route, emit func(string)) (string, error) {
		f.mu.Lock()
		f.questions, f.histories = append(f.questions, q), append(f.histories, h)
		chat := f.chat
		f.mu.Unlock()
		if chat == nil {
			return "Keyboards have keys.", gate.Submit(ctx)
		}
		return chat(ctx, q, route, emit)
	}
	f.options.Speak = func(ctx context.Context, text string) error {
		f.mu.Lock()
		f.said = append(f.said, text)
		if f.voices++; f.voices > 1 {
			f.said = append(f.said, "two at once")
		}
		read := f.read
		f.mu.Unlock()
		defer func() { f.mu.Lock(); f.voices--; f.mu.Unlock() }()
		if read == nil {
			return nil
		}
		return read(ctx, text)
	}
	return f
}

// later lets every echo die away.
func (f *talk) later() { time.Sleep(time.Minute); synctest.Wait() }

// heard returns the questions and what was read aloud since the last time.
func (f *talk) heard() (questions, said string) {
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	questions, said = strings.Join(f.questions, "|"), strings.Join(f.said, "|")
	f.questions, f.said = nil, nil
	return questions, said
}

func (f *talk) heardOnly(t *testing.T, wantQuestions, wantSaid string) {
	t.Helper()
	if questions, said := f.heard(); questions != wantQuestions || said != wantSaid {
		t.Errorf("answered %q and read %q, want %q and %q", questions, said, wantQuestions, wantSaid)
	}
}

func (f *talk) past() []Exchange {
	f.Session.mu.Lock()
	defer f.Session.mu.Unlock()
	return f.history
}

// Whatever ends a turn also ends its answer. What comes after that, even through
// the callbacks, is not shown, read, remembered or used.
func TestLateAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		end   func(s *talk)
		calls string
	}{
		"button":   {end: func(s *talk) { s.Stop() }},
		"interim":  {end: func(s *talk) { s.Onset(); s.Partial("Stop.") }},
		"spoken":   {end: func(s *talk) { s.Onset(); s.Final("Never mind.") }},
		"words":    {end: func(s *talk) { s.Onset(); s.Partial("um"); s.Final("") }},
		"sounds":   {end: func(s *talk) { s.Onset(); s.Onset(); s.Final("") }},
		"replaced": {end: func(s *talk) { s.listen("Search for mice") }, calls: "search mice"},
		"parent":   {end: func(s *talk) { s.end() }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := converseWith(t, t.Context())
				late := make(chan bool)
				var turn context.Context
				var show, say func(string)
				s.chat = func(ctx context.Context, _ string, route, emit func(string)) (string, error) {
					turn, show, say = ctx, route, emit
					<-late
					route("late")
					emit("Here is a late answer. Search for more.")
					return "Here is a late answer. Search for more.", nil
				}
				if v := s.listen("What is a keyboard?"); v.State != "Thinking" {
					t.Error(v)
				}
				tc.end(s)
				if turn.Err() == nil {
					t.Fatal("still going on")
				}
				before := s.settled()
				late <- true
				show("late")
				say("Here is a late answer. Search for more.")
				v := s.settled()
				if tc.calls == "" && v != before || v.Route != "" || strings.Contains(v.Detail, "late") {
					t.Errorf("changed from %+v to %+v", before, v)
				}
				if _, said := s.heard(); strings.Contains(said, "late") || (said == "") != (tc.calls == "") {
					t.Error(said)
				}
				if past := s.past(); len(past) > 0 {
					t.Error(past)
				}
				asked := strings.TrimPrefix(tc.calls, "search ")
				s.expect(t, tc.calls, asked)
			})
		})
	}
}

// An answer can break off after its first sentence was read aloud, for whatever
// reason. Then the person must hear that it can't be relied on.
func TestAnswerBreaksOffAfterItsFirstSentence(t *testing.T) {
	const first = "This one is safe to eat."
	for name, err := range map[string]error{
		"time": context.DeadlineExceeded, "wrapped": fmt.Errorf("private data: %w", context.DeadlineExceeded), "cancelled": context.Canceled,
		"declined": ErrDeclined, "preview": ErrPreviewTooLong, "other": errors.New("private data"), "empty": nil,
	} {
		for _, begun := range []bool{true, false} {
			alone(t, fmt.Sprint(name, " ", begun), func(t *testing.T) {
				s := converseWith(t, t.Context())
				s.aloud()
				s.chat = func(_ context.Context, _ string, _, emit func(string)) (string, error) {
					if emit("This one is safe"); begun {
						emit(" to eat. But only ")
					}
					return "", err
				}
				s.listen("Is this mushroom safe?")
				s.later()
				v := s.settled()
				if v.State != "Listening" || strings.Contains(v.Detail, "don't rely on what I read out") != begun || strings.Contains(v.Detail, "private") {
					t.Errorf("%s, begun %v: %+v", name, begun, v)
				}
				want := v.Detail
				if begun {
					want = first + "|" + v.Detail
				}
				s.heardOnly(t, "Is this mushroom safe?", want)
				if past := s.past(); len(past) > 0 {
					t.Error(past)
				}
			})
		}
	}
}

// The route of an answer goes when the answer is cancelled, but not for a noise.
// If some of the answer stays in view, so does where it came from.
func TestRouteOfACancelledAnswer(t *testing.T) {
	const answer = "Otters sleep in the water. They hold hands."
	for name, tc := range map[string]struct {
		during func(s *talk) // while something is heard, or right after Stop
		then   func(s *talk)
		again  bool // the answer goes on
	}{
		"button":        {during: func(s *talk) { s.Stop() }},
		"button, sound": {during: func(s *talk) { s.Stop(); s.Onset() }, then: func(s *talk) { s.Final("") }},
		"interim":       {during: func(s *talk) { s.Onset(); s.Partial("Stop.") }},
		"final":         {during: func(s *talk) { s.Onset(); s.Final("Never mind.") }},
		"words":         {during: func(s *talk) { s.Onset(); s.Partial("well") }, then: func(s *talk) { s.Final("") }},
		"thinking":      {during: func(s *talk) { s.Onset(); s.Final("um") }},
		"lost":          {during: func(s *talk) { s.Onset(); s.Onset() }, then: func(s *talk) { s.Final("") }},
		"noise":         {during: func(s *talk) { s.Onset() }, then: func(s *talk) { s.Final("") }, again: true},
		"joined":        {during: func(s *talk) { s.Onset(); s.JoinedOnset() }, then: func(s *talk) { s.Final("") }, again: true},
	} {
		for _, spoken := range []bool{false, true} {
			alone(t, fmt.Sprint(name, " ", spoken), func(t *testing.T) {
				s := converseWith(t, t.Context())
				s.aloud()
				late := make(chan bool)
				defer close(late) // also if the test fails first
				s.chat = func(_ context.Context, _ string, route, emit func(string)) (string, error) {
					if route("local"); spoken {
						emit(answer)
					}
					<-late
					return answer, nil
				}
				before := s.listen("Where do otters sleep?")
				if before.Route != "local" {
					t.Fatalf("%+v", before)
				}
				tc.during(s)
				if v := s.settled(); (v.Route != "") != (tc.again || spoken && name == "thinking") {
					t.Errorf("during: %+v", v)
				}
				if tc.then != nil {
					tc.then(s)
				}
				v := s.settled()
				if tc.again && v != before {
					t.Errorf("changed from %+v to %+v", before, v)
				}
				if cited := strings.Contains(v.Detail, "Otters"); !tc.again && (v.Route != "") != cited {
					t.Errorf("after: %+v", v)
				}
				late <- true
				s.later()
				if v := s.settled(); tc.again && v != (Status{State: "Listening", Transcript: "Where do otters sleep?", Detail: answer, Route: "local"}) {
					t.Errorf("in the end: %+v", v)
				}
			})
		}
	}
}
