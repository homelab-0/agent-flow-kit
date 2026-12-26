package live

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// clicking is a session that opens the second result with a browser that keeps its
// promises: it asks right before the click, and checks again once the page has loaded.
type clicking struct {
	*reader
	press, load chan bool       // what the browser waits for before the click and after it
	clicked     []string        // under talk.mu
	action      context.Context // of the last open
}

func aboutToClick(t *testing.T, parent context.Context) *clicking {
	s := &clicking{reader: readWith(t, parent), press: make(chan bool), load: make(chan bool)}
	s.say("Search for lamps")
	s.act = func(ctx context.Context, call string) ([]string, error) {
		if !strings.HasPrefix(call, "open") {
			return []string{"Cable", "Radio"}, gate.Submit(ctx)
		}
		s.mu.Lock()
		s.action = ctx
		s.mu.Unlock()
		<-s.press
		if err := gate.Submit(ctx); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.clicked = append(s.clicked, call)
		s.mu.Unlock()
		<-s.load
		return nil, gate.Check(ctx)
	}
	s.say("Open the second result")
	s.expect(t, "search lamps, open 1", "lamps")
	s.heard()
	return s
}

// clicks returns the results that were clicked so far, once nothing moves any more.
func (s *clicking) clicks() string {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.clicked, ", ")
}

// words says text as a sound with the given interim words. Every one of them is only
// the start of what is said, so none may let the browser click.
func (s *clicking) words(t *testing.T, text string, interim bool) {
	t.Helper()
	before := s.clicks()
	s.Onset()
	if before == "" {
		close(s.press)
	}
	if interim {
		all := strings.Fields(text)
		for i := range all {
			s.Partial(strings.Join(all[:i+1], " "))
			if now := s.clicks(); now != before {
				t.Fatalf("clicked %q after the interim words %q", now, all[:i+1])
			}
		}
	}
	s.Final(text)
}

// What follows a question in the same sound can be anything, also without a pause that
// a transcript shows. None of it is carried out, because it is not clear.
var runningOn = []string{
	"? Open the first result instead.", "? Actually, open the first result.", "? Search for mice instead.", "? Go back.",
	"? Not that one.", "? I don't want that one.", "? I changed my mind.", "? The other one.", "? No.", "? Wait.", "? What about the first one?",
	", not that one", ", the first one instead", ", actually the first result", ", I changed my mind", ", that's the wrong one",
	" - open the first one", "… search for mice", "; not that one", ". Scroll down",
	" and don't open it", " and go back", " and search for mice", " but not that one", " then open the first result", " but I want the first one",
	" wait no don't open it", " actually don't open that", " open the first result", " open the first result instead",
	" I changed my mind", " ignore that", " make that the first one", " I meant the first one", "\nOpen the first result",
}

func TestQuestionThatRunsOnEndsTheOpen(t *testing.T) {
	for i, rest := range runningOn {
		for _, interim := range []bool{false, true} {
			// Every other one also has an earlier question that waits for the page.
			text, waiting := "What does it say about weight"+rest, i%2 == 0
			t.Run(fmt.Sprint(text, interim), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					if waiting {
						s.listen(summarizeIt)
					}
					s.words(t, text, interim)
					if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, noArticle) || v.Transcript != plain(text) {
						t.Errorf("%+v", v)
					}
					if got := s.clicks(); got != "" {
						t.Errorf("clicked %q", got)
					}
					s.expect(t, "", "") // nor is anything else done
					if questions, said := s.heard(); questions != "" || strings.Contains(said, "page says") {
						t.Error(questions, said)
					}
					// The list is still there, so the person can say it again.
					close(s.load)
					if v := s.say("Open the first result"); v.Detail != "I opened Cable." || s.clicks() != "open 0" {
						t.Errorf("%+v, clicked %q", v, s.clicks())
					}
					s.say(summarizeIt)
					s.expect(t, "open 0, read", "")
				})
			})
		}
	}
}

// Other subjects and pauses, and both ways to ask. Only the decision is checked here.
func TestRunningOnAfterAnySubject(t *testing.T) {
	follows := func(text string) bool { return (&Session{opening: true, query: "lamps"}).follow(text) }
	for _, ask := range []string{"What does it say about ", "Hey ESC, wait, what does this page say about "} {
		for _, subject := range []string{"weight", "battery life", "the U.S. warranty", "having no battery", "size, weight and battery life", "how it works"} {
			if !follows(ask + subject + "?") {
				t.Errorf("%q ended the open", ask+subject)
			}
			for _, pause := range []string{"? ", ". ", "! ", ", ", "; ", ": ", " — ", "… ", "?"} {
				for _, rest := range []string{"Open the first result", "Not that one", "Go back", "Search for mice", "I don't want it", "The first one instead", "No, the other one"} {
					if text := ask + subject + pause + rest; follows(text) {
						t.Errorf("%q kept the open", text)
					}
				}
			}
		}
	}
}

// Ordinary questions keep the open, also with words that could take it back elsewhere.
func TestPlainQuestionKeepsTheOpen(t *testing.T) {
	const unknown = "I can only quote"
	for text, want := range map[string]struct{ calls, reply string }{
		summarizeIt:                                               {"read", "made for travel"},
		"How much does it cost?":                                  {"read", "$49"},
		"Scroll down":                                             {"scroll true", "Scrolled."},
		"What does it say about the price?":                       {"read", "$49"},
		"What does it say about battery life?":                    {"read", "90 hours"},
		"What does it say about having no battery?":               {"", unknown},
		"What does it say about weight, size and color?":          {"", unknown},
		"What does it say about the U.S. warranty?":               {"", unknown},
		"What does it say about price and battery life?":          {"", unknown},
		"What does it say about noise, weight, and battery life?": {"", unknown},
		"What does it say about shipping, returns and refunds?":   {"", unknown},
		"What does it say about the no return policy?":            {"", unknown},
		"What does it say about not having a numpad?":             {"", unknown},
		"What does it say about people who don't like it?":        {"", unknown},
		"What does it say about open source firmware?":            {"", unknown},
		"What does it say about how to open the case?":            {"", unknown},
		"What does it say about the first generation?":            {"", unknown},
		"What does it say about keys that stop working?":          {"", unknown},
		"What does it say about how to cancel an order?":          {"", unknown},
		"What does it say about iPhone 15, 16 and 17?":            {"", unknown},
		"Hey ESC, wait, what does it say about weight, please?":   {"", unknown},
		"What does this page say about Bluetooth 5.3 on node.js?": {"", unknown},
	} {
		for _, interim := range []bool{false, true} {
			t.Run(fmt.Sprint(text, interim), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					s.words(t, text, interim)
					if got := s.clicks(); got != "open 1" {
						t.Fatalf("clicked %q", got)
					}
					close(s.load)
					if v := s.settled(); v.State != "Listening" || v.Transcript != text || !strings.Contains(v.Detail, want.reply) {
						t.Errorf("%+v", v)
					}
					s.expect(t, want.calls, "")
					s.say(summarizeIt)
					s.expect(t, "read", "")
				})
			})
		}
	}
}

// A click that was sent before these words is not recalled or repeated. Its page is not
// the one that the person wants, so nothing is read from it.
func TestRunningOnAfterTheClick(t *testing.T) {
	for _, rest := range runningOn {
		synctest.Test(t, func(t *testing.T) {
			s := aboutToClick(t, t.Context())
			close(s.press)
			if got := s.clicks(); got != "open 1" {
				t.Fatalf("clicked %q", got)
			}
			s.words(t, "What does it say about weight"+rest, true)
			synctest.Wait()
			if s.action.Err() == nil {
				t.Errorf("%q: still waits for the page", rest)
			}
			close(s.load)
			if v := s.settled(); !strings.Contains(v.Detail, noArticle) || s.clicks() != "open 1" {
				t.Errorf("%q: %+v, clicked %q", rest, v, s.clicks())
			}
			if v := s.say(summarizeIt); !strings.Contains(v.Detail, noArticle) {
				t.Errorf("%q: %+v", rest, v)
			}
			s.expect(t, "", "")
		})
	}
	synctest.Test(t, func(t *testing.T) { // nor does it close a page that is already open
		s := article(t, t.Context())
		for _, rest := range runningOn {
			if v := s.say("What does it say about weight" + rest); !strings.Contains(v.Detail, "I can only quote") {
				t.Errorf("%q: %+v", rest, v)
			}
		}
		s.expect(t, "", "")
		s.say(summarizeIt)
		s.expect(t, "read", "")
	})
}

// Stop is still Stop: it also forgets the list, and discards what comes next.
func TestStopInARunningQuestion(t *testing.T) {
	const asked = "What does it say about weight"
	for name, end := range map[string]func(s *clicking){
		"final":       func(s *clicking) { s.Onset(); s.Final(asked + "? Stop.") },
		"never mind":  func(s *clicking) { s.Onset(); s.Partial(asked); s.Final(asked + "? Never mind.") },
		"no pause":    func(s *clicking) { s.Onset(); s.Final(asked + " stop") },
		"interim":     func(s *clicking) { s.Onset(); s.Partial(asked + "? Stop.") },
		"button":      func(s *clicking) { s.Onset(); s.Partial(asked); s.Stop() },
		"after it":    func(s *clicking) { s.listen(asked + "?"); s.Onset(); s.Final("Stop.") },
		"after a run": func(s *clicking) { s.listen(asked + "? Not that one."); s.Onset(); s.Final("Stop.") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := aboutToClick(t, t.Context())
				end(s)
				close(s.press)
				if v := s.settled(); v.State != "Interrupted" {
					t.Errorf("%+v", v)
				}
				s.Onset()
				s.Final(asked + "? Open the first result instead.")
				if v := s.say("Open the first result"); !strings.Contains(v.Detail, "Which result?") {
					t.Errorf("%+v", v)
				}
				if got := s.clicks(); got != "" {
					t.Errorf("clicked %q", got)
				}
				s.expect(t, "", "")
			})
		})
	}
}

// Such a question approves nothing and permits nothing, whether it is clear or not.
func TestQuestionGivesNoPermission(t *testing.T) {
	for _, rest := range []string{"?", "? Search for desks instead.", "? Yes, do that."} {
		synctest.Test(t, func(t *testing.T) { // a search that waits for approval
			s := readWith(t, t.Context())
			late := make(chan bool)
			s.answer = func(context.Context, string) bool { return <-late }
			s.say("Search for mice")
			s.expect(t, "", "mice")
			s.Onset()
			s.Final("What does it say about weight" + rest) // without interim words, which end it too
			late <- true
			if v := s.settled(); !strings.Contains(v.Detail, noArticle) {
				t.Errorf("%q: %+v", rest, v)
			}
			s.expect(t, "", "")
		})
		synctest.Test(t, func(t *testing.T) { // an open that is no longer permitted
			var refusal error
			s := aboutToClick(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			refusal = errors.New("refused here")
			s.words(t, "What does it say about weight"+rest, false)
			if v := s.settled(); v.State != "Listening" || strings.Contains(v.Detail, "refused") || s.clicks() != "" {
				t.Errorf("%q: %+v, clicked %q", rest, v, s.clicks())
			}
			s.expect(t, "", "")
		})
	}
}
