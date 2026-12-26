package live

import (
	"context"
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
