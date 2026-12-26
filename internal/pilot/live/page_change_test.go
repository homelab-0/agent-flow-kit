package live

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// What people say right after a question when they want something else, without any
// pause that a transcript shows.
var reversals = map[string][]string{
	"no": {
		"not that one", "not this one", "not that", "not the second one", "not now", "don't open it", "do not open that", "don't click", "don't", "please don't open it",
		"don't do that", "no", "nope", "nah", "no thanks", "no wait", "no not that one", "no the first one", "wrong one", "wrong result", "the wrong link", "that's wrong", "that's not it",
		"go back", "wait", "hold on", "wait the first one", "sorry the first one", "actually the first one", "actually not that one", "I changed my mind", "I don't want that one", "leave it", "skip that", "close the tab", "that isn't it", "not what I asked for", "oops", "start over", "I want to go back", "hold on a second",
		"nevermind that", "never mind about that one", "that's the wrong one", "don't click it", "I don't want it", "actually no", "hang on",
	},
	"another result": {
		"open first result", "open second link", "click the first result", "click first result", "follow the first link", "click on the first result", "open up the first one", "open number one",
		"instead click the first result", "I said the first one", "I meant the first", "I want the first one", "I'd rather have the first one", "I asked for the first one", "the first one", "the other one", "first result",
		"on the first result", "try the next one", "show me the first one", "pick another one", "give me a different result", "open it", "can you open the first result", "let's open the first one",
		"what about the first one", "instead of that the first one", "the first one instead", "um open first result", "okay click first link", "go to the first one", "back to the results", "open result one", "link two", "make it the first one",
		"open the other one", "open the third one instead", "try the first one", "use the first result instead", "pick the first one",
	},
	"another request": {
		"open google", "go to google", "search for mice", "search google for mice", "google mice", "look up mice", "focus on wireless ones", "only wireless ones", "show me wireless options", "mice instead",
		"scroll down", "summarize this", "read this page", "find me mice", "search for mice instead",
	},
}

func eachChange(f func(rest string)) {
	for _, kind := range []string{"no", "another result", "another request"} {
		for _, rest := range reversals[kind] {
			f(rest)
		}
	}
}

// None of it is carried out. The unsent click stays unsent, and the list is still there.
func TestChangeOfMindWithoutAPause(t *testing.T) {
	eachChange(func(rest string) {
		for i, before := range []string{"weight ", "weight\n", "the U.S. "} {
			text, interim := "What does it say about "+before+rest, i == 0
			t.Run(text, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					s.listen(summarizeIt) // waits for the page, and must not get another one
					s.words(t, text, interim)
					if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, noArticle) || s.clicks() != "" {
						t.Errorf("%+v, clicked %q", v, s.clicks())
					}
					s.expect(t, "", "")
					if questions, said := s.heard(); questions != "" || strings.Contains(said, "page says") {
						t.Error(questions, said)
					}
					close(s.load)
					if v := s.say("Open the first result"); v.Detail != "I opened Cable." || s.clicks() != "open 0" {
						t.Errorf("%+v, clicked %q", v, s.clicks())
					}
					s.expect(t, "open 0", "") // and the old question is not answered from it
					s.say(summarizeIt)
					s.expect(t, "read", "")
				})
			})
		}
	})
}

// These mean Stop without a pause too. They also forget the list, so they are not in
// reversals.
func TestStopWithoutAPauseEndsTheOpen(t *testing.T) {
	for _, rest := range []string{"never mind", "forget it", "forget that", "scratch that", "cancel that", "cancel"} {
		for _, interim := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				s := aboutToClick(t, t.Context())
				s.words(t, "What does it say about weight "+rest, interim)
				if v := s.settled(); v.State != "Interrupted" || s.clicks() != "" {
					t.Errorf("%q, interim %v: %+v, clicked %q", rest, interim, v, s.clicks())
				}
				s.expect(t, "", "")
			})
		}
	}
}

// A click that was sent before these words counts once, and its page is not read.
func TestChangeOfMindAfterTheClick(t *testing.T) {
	eachChange(func(rest string) {
		synctest.Test(t, func(t *testing.T) {
			s := aboutToClick(t, t.Context())
			s.listen(summarizeIt)
			close(s.press)
			if got := s.clicks(); got != "open 1" {
				t.Fatalf("clicked %q", got)
			}
			s.words(t, "What does it say about weight "+rest, true)
			synctest.Wait()
			if s.action.Err() == nil {
				t.Errorf("%q: still waits for the page", rest)
			}
			close(s.load)
			if v := s.settled(); !strings.Contains(v.Detail, noArticle) || s.clicks() != "open 1" {
				t.Errorf("%q: %+v, clicked %q", rest, v, s.clicks())
			}
			s.say(summarizeIt)
			s.expect(t, "", "")
		})
	})
}

func keepsOpen(text string) bool {
	return (&Session{opening: true, query: "lamps"}).follow(text)
}

// The subject before it can be a question, a list or end in any word.
func TestChangeOfMindAfterAnySubject(t *testing.T) {
	for _, subject := range []string{
		"battery life", "size, weight and build quality", "having no battery", "how it works", "how loud it is", "whether it works with my phone", "what it weighs", "using it", "open source firmware",
		"not working with Linux", "people who don't like it", "how to open the case", "Google Home", "shipping to Canada", "the first generation", "the U.S. warranty", "Bluetooth 5.3",
	} {
		if !keepsOpen("What does it say about " + subject) {
			t.Errorf("%q ended the open", subject)
		}
		eachChange(func(rest string) {
			for _, pause := range []string{" ", " um ", ". "} {
				if text := "hey esc what does this page say about " + subject + pause + rest; keepsOpen(text) {
					t.Errorf("%q kept the open", text)
				}
			}
		})
	}
}

// The same words can be a part of what is asked about.
var plainSubjects = []string{
	"weight", "having no battery", "having no open ports", "the no return policy", "not having a numpad", "not working with Linux", "people who don't like it", "keys that don't click",
	"why no one likes it", "the weight, size and color", "the U.S. warranty", "the warranty in the U.S.", "no. 5",
	"weight and size", "weight and build quality", "size, weight and build quality", "battery life and charging time", "price and battery life", "size and weight limits", "the warranty and return policy",
	"weight or battery life", "noise, battery life, and weight", "Mac or Windows support", "sound, feel and build quality", "wireless range and battery life",
	"open source firmware", "opening the case", "how to open the case", "how to open it", "how you open it", "whether you can open it", "how to open the first drawer", "click force", "how to click on the first link", "a follow focus",
	"search", "the search for parts", "how to search for parts", "Google Home", "working with Google Assistant", "Mac and Windows support", "scroll wheel", "scroll down speed", "how to scroll down", "how to go back",
	"the first result", "the first generation", "the first one", "what is new since the first one", "how it compares to the last one", "the difference from the other one", "wait times", "the wait", "how long to wait",
	"what I need", "things I don't need", "the switches", "what makes it loud", "how to make it quiet", "what I want", "if I want the first one", "whether my phone is supported", "whether I need my old charger", "what it actually weighs", "how loud it actually is", "what to use instead", "what is wrong with it", "a price that's not bad",
	"apps that show me the next page", "its focus on quality", "reading it aloud", "what you can use it for", "um, weight", "the hold on the button",
	"the Nevermind album", "how to never mind that noise", "people who never mind it", "keeping that in mind",
}

func TestPlainSubjectKeepsTheOpen(t *testing.T) {
	for i, subject := range plainSubjects {
		text := "What does it say about " + subject + "?"
		t.Run(text, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := aboutToClick(t, t.Context())
				s.words(t, text, i%2 == 0)
				if got := s.clicks(); got != "open 1" {
					t.Fatalf("clicked %q", got)
				}
				close(s.load)
				if v := s.settled(); v.State != "Listening" || v.Transcript != text || !strings.Contains(v.Detail, "I can only quote") {
					t.Errorf("%+v", v)
				}
				s.expect(t, "", "")
				s.say(summarizeIt)
				s.expect(t, "read", "")
			})
		})
	}
}

// A list may hold names of two words, but no request and nothing else that is unclear.
func TestListThatIsNoList(t *testing.T) {
	for _, rest := range []string{
		"and open options", "and close support", "and search options", "and cancel time", "and not quality", "and that quality", "and go back", "and undo that", "and wrong one", "and the first one",
		"and John is calling", "and build quality and open it", "and build quality not that one", "and it's the wrong size", ", wrong size", ", John", "but not that size", "and stop time is now",
	} {
		if text := "What does it say about weight " + rest; keepsOpen(text) {
			t.Errorf("%q kept the open", text)
		}
	}
}

// The longest words that are read at all, with the change at either end or nowhere.
func TestChangeOfMindInLongWords(t *testing.T) {
	const ask, change = "What does it say about ", " not that one"
	for _, word := range []string{"keys ", "to open it ", "that don't click ", "I ", "google ", "the ", "actually "} {
		filled := func(n int) string { return strings.TrimSpace(strings.Repeat(word, n/len(word))) }
		room := longest - len(ask) - len(change)
		for _, text := range []string{ask + filled(room) + change, ask + "weight" + change + " " + filled(room-7)} {
			if len(text) > longest || keepsOpen(text) {
				t.Errorf("%d bytes of %q kept the open", len(text), word)
			}
		}
	}
	if !keepsOpen(ask + strings.Repeat("very ", 190) + "quiet keys") {
		t.Error("a long subject ended the open")
	}
	if keepsOpen(ask + strings.Repeat("very ", 250) + "quiet keys") {
		t.Error("too many words kept the open")
	}
}

// A question while "I opened ..." is read aloud, or while an earlier question is
// answered, is a request of its own. Nothing is still opening then, so it must not wait
// for a page that is already there. It is answered once.
func TestQuestionDuringTheReadback(t *testing.T) {
	for _, first := range []string{"", "How much does it cost?"} {
		for _, tc := range []struct{ text, calls, reply string }{
			{summarizeIt, "read", "made for travel"},
			{"Scroll down", "scroll true", "Scrolled."},
			{"What does it say about weight?", "", "I can only quote"},
			{"What does it say about weight not that one", "", "I can only quote"}, // too late, and nothing else is done
		} {
			t.Run(first+tc.text, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s, release := opening(t, false)
					want, said := "", "I opened Radio."
					if first != "" {
						s.listen(first)
						want, said = "read", "$49"
					}
					s.aloud()
					release(nil)
					if v := s.settled(); v.State != "Speaking" || !strings.Contains(v.Detail, said) {
						t.Fatalf("%+v", v)
					}
					s.expect(t, want, "")
					s.listen(tc.text)
					s.later()
					if v := s.settled(); v.State != "Listening" || v.Transcript != tc.text || !strings.Contains(v.Detail, tc.reply) {
						t.Errorf("%+v", v)
					}
					s.expect(t, tc.calls, "")
				})
			})
		}
	}
}

// Whether it is a change of mind or not, a question approves and permits nothing, and
// Stop still counts in it.
func TestChangeOfMindGivesNoPermission(t *testing.T) {
	const asked = "What does it say about weight"
	for _, rest := range []string{"", " not that one", " and build quality", " search for desks", " yes open it"} {
		synctest.Test(t, func(t *testing.T) { // a search that waits for approval
			s := readWith(t, t.Context())
			late := make(chan bool)
			s.answer = func(context.Context, string) bool { return <-late }
			s.say("Search for mice")
			s.expect(t, "", "mice")
			s.Onset()
			s.Final(asked + rest)
			late <- true
			s.settled()
			s.expect(t, "", "")
		})
		synctest.Test(t, func(t *testing.T) { // an open that is no longer permitted
			var refusal error
			s := aboutToClick(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			refusal = errors.New("refused here")
			s.words(t, asked+rest, false)
			if v := s.settled(); v.State != "Listening" || strings.Contains(v.Detail, "refused") || s.clicks() != "" {
				t.Errorf("%q: %+v, clicked %q", rest, v, s.clicks())
			}
			s.expect(t, "", "")
		})
		synctest.Test(t, func(t *testing.T) {
			s := aboutToClick(t, t.Context())
			s.words(t, asked+rest+" stop", false)
			if v := s.settled(); v.State != "Interrupted" || s.clicks() != "" {
				t.Errorf("%q: %+v, clicked %q", rest, v, s.clicks())
			}
			s.expect(t, "", "")
		})
	}
}
