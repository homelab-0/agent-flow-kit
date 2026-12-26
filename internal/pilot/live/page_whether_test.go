package live

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
)

const askWhether = "What does it say about whether it works with a Mac"

// Requests, remarks and unclear Stops that follow without a pause. "How" and "if"
// questions may hold these words, but a "whether" question must not.
var afterWhether = []string{"strike that", "disregard that", "stop calling me", "stop my boss just left", "open my email"}

// The click that is not sent yet stays unsent, and the extra words do nothing.
func TestWhetherQuestionThatRunsOnEndsTheOpen(t *testing.T) {
	for _, rest := range afterWhether {
		for _, interim := range []bool{false, true} {
			t.Run(fmt.Sprint(rest, interim), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					s.listen(summarizeIt) // waits for the page, and must not get another one
					s.words(t, askWhether+" "+rest, interim)
					if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, noArticle) || s.clicks() != "" {
						t.Errorf("%+v, clicked %q", v, s.clicks())
					}
					s.expect(t, "", "")
					if questions, said := s.heard(); questions != "" || strings.Contains(said, "page says") {
						t.Error(questions, said)
					}
					close(s.load) // the list is still there
					if v := s.say("Open the first result"); v.Detail != "I opened Cable." || s.clicks() != "open 0" {
						t.Errorf("%+v, clicked %q", v, s.clicks())
					}
					s.expect(t, "open 0", "")
				})
			})
		}
	}
}

// A click that was sent before these words counts once. Its page is not read, and the
// list from before it is refused and then forgotten.
func TestWhetherQuestionThatRunsOnAfterTheClick(t *testing.T) {
	for _, rest := range afterWhether {
		synctest.Test(t, func(t *testing.T) {
			s := aboutToClick(t, t.Context())
			s.listen(summarizeIt)
			close(s.press)
			if got := s.clicks(); got != "open 1" {
				t.Fatalf("clicked %q", got)
			}
			s.words(t, askWhether+" "+rest, true)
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
			s.act = func(context.Context, string) ([]string, error) { return nil, browser.ErrStale }
			s.say("Open the first result")
			s.expect(t, "open 0", "")
			if v := s.say("Open the first result"); !strings.Contains(v.Detail, "Which result") {
				t.Errorf("%q: %+v", rest, v)
			}
			s.expect(t, "", "")
		})
	}
}

func TestWhetherQuestionThatRunsOnAfterAnySubject(t *testing.T) {
	for _, subject := range []string{
		"it works with a Mac", "it is waterproof", "I can return it", "it has a warranty", "it is quiet and light", "it works the way it should", "the battery life is good",
		"my phone is supported", "I need my old charger", "it can open my files", "it works when my phone is off",
	} {
		ask := "What does it say about whether " + subject
		if !keepsOpen(ask + "?") {
			t.Errorf("%q ended the open", ask)
		}
		for _, rest := range []string{
			"strike that", "strike it", "strike this", "disregard that", "disregard this", "disregard it", "ignore that", "don't search that", "don't search for that",
			"open my email", "open my calendar", "open John's page", "open the second result", "read my messages", "check my email", "check my calendar", "send my report", "call my wife", "call the second number", "text John's wife",
			"my phone is ringing", "my boss is here", "my old phone battery life is low", "my life is hard", "the password is hunter", "the code is wrong", "make that the first one", "I meant the first one", "I meant number three", "I meant Cable", "I lost my place", "I hate my mouse",
			"and I think not", "and I need the other one", "and I don't want it", "because I need the first one", "but I want the first one", "so I need another", "please stop now", "wait cancel now",
			"um stop calling me", "um stop texting my wife", "um stop my boss just left", "um stop someone is here",
		} {
			for _, pause := range []string{" ", " um ", ", ", ". "} {
				if text := ask + pause + rest; keepsOpen(text) {
					t.Errorf("%q kept the open", text)
				}
			}
		}
	}
}

// The same words can be a part of the question.
func TestPlainWhetherQuestionKeepsTheOpen(t *testing.T) {
	for i, subject := range []string{
		"it works with a Mac", "it works with Mac and Windows", "it is quiet and light", "it is light, quiet and durable", "it comes in black or white", "the build quality is good", "you can return it",
		"my old charger is compatible", "our router is supported", "the code is open source", "I need my old charger", "I lose my warranty",
		"it can open my files", "it will read my messages", "they read my messages", "it lets me open my files", "I can check my email on it", "I can use it to read my email", "it can call the first contact", "it can make that noise again",
		"it works when my phone is off", "it works if I use my own cable", "it explains how my data is used", "connecting it to my phone is easy",
		"it can stop calling me", "I can cancel my order", "it stops working",
	} {
		text := "What does it say about whether " + subject + "?"
		t.Run(text, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := aboutToClick(t, t.Context())
				s.words(t, text, i%2 == 0)
				if got := s.clicks(); got != "open 1" {
					t.Fatalf("clicked %q", got)
				}
				close(s.load)
				if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, "I can only quote") {
					t.Errorf("%+v", v)
				}
				s.expect(t, "", "")
			})
		})
	}
}

// The longest words that are read at all, with or without a change at the end.
func TestLongWhetherQuestion(t *testing.T) {
	for _, word := range []string{" very", " can open my", " my", " to", " when my phone is"} {
		for _, rest := range afterWhether {
			end := " on a Mac " + rest
			text := askWhether + strings.Repeat(word, (longest-len(askWhether)-len(end))/len(word)) + end
			if len(text) > longest || keepsOpen(text) {
				t.Errorf("%d bytes of %q before %q kept the open", len(text), word, rest)
			}
		}
	}
	if !keepsOpen(askWhether + strings.Repeat(" very", 190) + " quiet keys") {
		t.Error("a long subject ended the open")
	}
}
