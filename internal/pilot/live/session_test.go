package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// conversation is a session with a browser and a person who approves searches. It
// must be used in a synctest bubble. Every call and question is recorded.
type conversation struct {
	*Session
	mu     sync.Mutex
	calls  []string // as they reach the browser
	asked  []string
	shown  []Status
	active int
	// act replaces what the browser does, answer what the person does.
	act    func(ctx context.Context, call string) ([]string, error)
	answer func(ctx context.Context, query string) bool
}

func (f *conversation) Home(ctx context.Context) error { _, err := f.do(ctx, "home"); return err }
func (f *conversation) Search(ctx context.Context, q string) ([]string, error) {
	return f.do(ctx, "search "+q)
}
func (f *conversation) Open(ctx context.Context, index int) error {
	_, err := f.do(ctx, fmt.Sprint("open ", index))
	return err
}

func (f *conversation) do(ctx context.Context, call string) ([]string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.active++
	if f.active > 1 {
		f.calls = append(f.calls, "two at once")
	}
	act := f.act
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	if act != nil {
		return act(ctx, call)
	}
	return []string{"Cable", "Radio"}, gate.Submit(ctx)
}

// collect starts a session whose person approves everything, unless answer says
// otherwise.
func collect(t *testing.T) *conversation { return collectFrom(t, t.Context()) }

func collectFrom(t *testing.T, parent context.Context) *conversation {
	f := &conversation{}
	f.Session = New(parent, Options{Browser: f,
		ConfirmSearch: func(ctx context.Context, q string) bool {
			f.mu.Lock()
			f.asked = append(f.asked, q)
			answer := f.answer
			f.mu.Unlock()
			return answer == nil || answer(ctx, q)
		},
		Publish: func(v Status) { f.mu.Lock(); defer f.mu.Unlock(); f.shown = append(f.shown, v) },
	})
	t.Cleanup(f.Close)
	return f
}

// listen says something, with interim words, and returns what is shown once
// nothing moves any more.
func (f *conversation) listen(text string) Status {
	f.Onset()
	f.Partial(strings.Fields(text)[0])
	f.Final(text)
	return f.settled()
}

func (f *conversation) settled() Status {
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown[len(f.shown)-1]
}

// receive returns the calls and questions since the last time.
func (f *conversation) receive() (calls, asked string) {
	synctest.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, asked = strings.Join(f.calls, ", "), strings.Join(f.asked, ", ")
	f.calls, f.asked = nil, nil
	return calls, asked
}

func (f *conversation) expect(t *testing.T, wantCalls, wantAsked string) {
	t.Helper()
	if calls, asked := f.receive(); calls != wantCalls || asked != wantAsked {
		t.Fatalf("called %q and asked %q, want %q and %q", calls, asked, wantCalls, wantAsked)
	}
}

func TestSpokenBrowser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := collect(t)
		const query, wireless = "the best mechanical keyboards", "the best wireless mechanical keyboards"
		for _, turn := range []struct{ text, calls, asked, detail string }{
			{"Open Google.", "home", "", "Google is open"},
			{"Hey ESC, open Google and search for the best mechanical keyboards.", "search " + query, query, "2 results"},
			{"Actually, focus on wireless ones.", "search " + wireless, wireless, "2 results"},
			{"Open the third result.", "", "", "Which result?"},
			{"Open the second result.", "open 1", "", "Radio"},
			{"Open the first result.", "", "", "Which result?"},      // that list is gone
			{"Can you summarize this for me?", "", "", "open a res"}, // not yet
			{"Search for the best mechanical keyboards.", "search " + query, query, "2 results"},
			{"Search for the best mechanical keyboards.", "search " + query, query, "2 results"}, // asks again
			{"Open Google.", "home", "", "Google is open"},
			{"Open the second result.", "", "", "Which result?"},
			{"Focus on wireless ones.", "", "", "What should I search for?"},
		} {
			if v := s.listen(turn.text); v.State != "Listening" || !strings.Contains(v.Detail, turn.detail) || v.Transcript != turn.text {
				t.Errorf("%q: %+v", turn.text, v)
			}
			s.expect(t, turn.calls, turn.asked)
		}
		if v := s.listen("Stop."); v.State != "Interrupted" {
			t.Error(v)
		}
		s.expect(t, "", "")
	})
}

// A query that was not approved is not sent, remembered or refined, and what was
// approved before it stays as it was.
func TestNoSearchWithoutApproval(t *testing.T) {
	for _, missing := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := collect(t)
			ask := "wool socks"
			if missing {
				ask, s.options.ConfirmSearch = "", nil
			}
			s.answer = func(context.Context, string) bool { return false }
			if v := s.listen("Search for wool socks"); v.State != "Listening" || !strings.Contains(v.Detail, "didn't search") {
				t.Error(v)
			}
			s.expect(t, "", ask)
			s.listen("Focus on wireless ones")
			s.listen("Open the first result")
			s.expect(t, "", "")
		})
	}
	synctest.Test(t, func(t *testing.T) {
		s := collect(t)
		s.listen("Search for keyboards")
		s.answer = func(context.Context, string) bool { return false }
		s.listen("Focus on wireless ones")
		s.expect(t, "search keyboards", "keyboards, wireless keyboards")
		s.answer = nil
		s.listen("Focus on quiet ones")
		s.expect(t, "search quiet keyboards", "quiet keyboards")
	})
}

// Whatever ends a turn also ends its question. An approval that comes after that
// searches for nothing, and nothing refers to its query.
func TestLateApproval(t *testing.T) {
	for name, tc := range map[string]struct {
		end   func(s *conversation)
		calls string // of the turn that took its place
		over  bool   // so is the session
	}{
		"stop":     {end: func(s *conversation) { s.Stop(); s.listen("search for mice") }}, // discarded
		"spoken":   {end: func(s *conversation) { s.listen("Stop.") }},
		"words":    {end: func(s *conversation) { s.Onset(); s.Partial("um"); s.Final("") }},
		"sounds":   {end: func(s *conversation) { s.Onset(); s.Onset(); s.Final("") }},
		"replaced": {end: func(s *conversation) { s.listen("open Google") }, calls: "home"},
		"chat":     {end: func(s *conversation) { s.listen("hello there") }},
		"close":    {end: func(s *conversation) { s.Close() }, over: true},
		"parent":   {end: func(s *conversation) { s.end() }, over: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := collect(t)
				s.listen("Search for lamps") // must not become the subject either
				s.expect(t, "search lamps", "lamps")
				late := make(chan bool)
				var turn context.Context
				s.answer = func(ctx context.Context, _ string) bool { turn = ctx; return <-late }
				if v := s.listen("Search for wool socks"); !strings.Contains(v.Detail, `approval to search Google for "wool socks"`) {
					t.Error(v)
				}
				s.expect(t, "", "wool socks")
				tc.end(s) // none of these waits for the answer
				if turn.Err() == nil {
					t.Error("the question is still open")
				}
				before := s.settled()
				late <- true
				if v := s.settled(); v != before {
					t.Errorf("changed from %+v to %+v", before, v)
				}
				s.expect(t, tc.calls, "")
				if !tc.over {
					s.answer = nil
					s.listen("Focus on wireless ones")
					s.listen("Open the second result")
					s.expect(t, "", "")
				}
			})
		})
	}
}

// Words from before Stop can still be on their way, and come after a new sound.
func TestStopDiscardsTheNextFinal(t *testing.T) {
	for name, stop := range map[string]func(s *conversation){
		"idle":              func(s *conversation) { s.Stop(); s.Onset() },
		"during a sound":    func(s *conversation) { s.Onset(); s.Stop() },
		"then a new sound":  func(s *conversation) { s.Onset(); s.Stop(); s.Onset(); s.Partial("search for") },
		"then two of them":  func(s *conversation) { s.Onset(); s.Stop(); s.Onset(); s.Onset() },
		"interim":           func(s *conversation) { s.Onset(); s.Partial("Stop") },
		"interim, repeated": func(s *conversation) { s.Onset(); s.Partial("Stop"); s.Partial("Stop."); s.Partial("Stop. Search") },
		"final":             func(s *conversation) { s.Onset(); s.Final("Open the second result stop"); s.Onset() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := collect(t)
				stop(s)
				s.Final("Search for mice")
				if v := s.settled(); v.State != "Interrupted" || !strings.Contains(v.Detail, "say it again") {
					t.Error(v)
				}
				s.expect(t, "", "")
				s.listen("Search for mice")
				s.expect(t, "search mice", "mice")
			})
		})
	}
}

// Opening Google is tried once. A failure is neither quoted nor called a success.
func TestFailedHomeIsNotRepeated(t *testing.T) {
	for _, err := range []error{browser.ErrHandoff, browser.ErrUnverified, context.Canceled, errors.New("private data")} {
		synctest.Test(t, func(t *testing.T) {
			s := collect(t)
			s.act = func(context.Context, string) ([]string, error) { return nil, err }
			if v := s.listen("Open Google"); v.State != "Listening" || v.Detail == "" || strings.Contains(v.Detail, "is open") || strings.Contains(v.Detail, "private") || strings.Contains(v.Detail, err.Error()) {
				t.Errorf("%v: %+v", err, v)
			}
			s.expect(t, "home", "")
		})
	}
}

// Permission can end while a sound holds an approved search. The noise lets the
// search go on, but the check is asked again before the browser is called.
func TestPermissionEndsDuringASound(t *testing.T) {
	for _, refused := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var refusal error
			s := collectFrom(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			approved := make(chan bool)
			s.answer = func(context.Context, string) bool { return <-approved }
			s.listen("Search for lamps")
			s.Onset()
			approved <- true
			s.expect(t, "", "lamps")
			want := "search lamps"
			if refused {
				refusal, want = errors.New("private data"), ""
			}
			s.Final("")
			if v := s.settled(); v.State != "Listening" || strings.Contains(v.Detail, "I found") == refused || strings.Contains(v.Detail, "private") {
				t.Errorf("%v: %+v", refused, v)
			}
			s.expect(t, want, "")
		})
	}
}
