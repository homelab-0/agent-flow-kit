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

const aboutIt = "What does it say about "

// Each of them is one question, although a part of it can also take an open back.
var wholeQuestions = []string{
	"whether that is the right size", "whether that's the correct cable",
	"how to use the first one", "how to use the first result", "how to pick another one", "how you open the first one", "how to use the first one when my phone is off",
	"whether it could open my files", "whether my phone could read my messages", "whether this app could call my wife", "whether I could send my report",
}

func TestWholeQuestionKeepsTheOpen(t *testing.T) {
	for _, subject := range append([]string{
		"battery life", "build quality", "weight and build quality", "weight and U.S. limits", "size, node.js support and battery life", "weight and our policy", "the U.S. life expectancy",
		"whether you can open my files", "whether it works when you can open my files",
	}, wholeQuestions...) {
		for _, interim := range []bool{false, true} {
			text := aboutIt + subject + "?"
			t.Run(fmt.Sprint(text, interim), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					s.words(t, text, interim)
					if got := s.clicks(); got != "open 1" {
						t.Fatalf("clicked %q", got)
					}
					close(s.load)
					if v := s.settled(); battery != parse(text, "").op && !strings.Contains(v.Detail, "I can only quote") || v.State != "Listening" || v.Transcript != text {
						t.Errorf("%+v", v)
					}
					s.receive()
					s.say(summarizeIt)
					s.expect(t, "read", "")
					if got := s.clicks(); got != "open 1" {
						t.Errorf("clicked %q", got)
					}
				})
			})
		}
	}
}

// Another sentence, clause or request, or the wrong thing. "Life" and the like must not
// hide where it begins.
var boundaries = []string{
	"weight. Life is hard", "weight! Speed is fine", "weight? Quality is bad", "weight: life is hard", "weight; time is up", "weight … life is hard", `"weight." Life is hard`, "vitamin C. Life is hard", "battery life. Speed is fine",
	"weight, life is hard", "weight and life is hard", "weight or life is hard", "weight but life is hard", "weight then life is hard", "weight also life is hard", "weight because life is hard",
	"weight my life is hard", "weight our policy is bad", "whether it works. Life is hard", "whether it works because life is hard",
	"weight that's the wrong one", "weight that is the right one", "whether that is wrong", "whether that is the wrong size", "whether that's the wrong one", "whether that's the second result", "whether that's the other one", "whether that is not the right size", "whether it works that is the right size",
	"weight use the first one", "weight use the first result", "weight I want to use the first one", "how to open the case use the first one", "how to use it use the first result", "how to use the wrong one",
	"whether it works open my email", "whether it works could you open the first result", "whether it works could open my email", "whether this works could open my email", "whether you could open my email",
	"whether it works you could open my email", "whether it works you can open my email", "whether it works if you could open my email",
}

// The click that is not sent yet stays unsent, and the extra words do nothing.
func TestBoundaryEndsTheOpen(t *testing.T) {
	for i, subject := range boundaries {
		for _, interim := range []bool{false, true} {
			// Every other one also has an earlier question that waits for the page.
			text, waiting := aboutIt+subject, i%2 == 0
			t.Run(fmt.Sprint(text, interim), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := aboutToClick(t, t.Context())
					if waiting {
						s.listen(summarizeIt)
					}
					s.words(t, text, interim)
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

// A click that was sent before these words counts once, and its page is not read.
func TestBoundaryAfterTheClick(t *testing.T) {
	for _, subject := range boundaries {
		synctest.Test(t, func(t *testing.T) {
			s := aboutToClick(t, t.Context())
			s.listen(summarizeIt)
			close(s.press)
			if got := s.clicks(); got != "open 1" {
				t.Fatalf("clicked %q", got)
			}
			s.words(t, aboutIt+subject, true)
			close(s.load)
			if v := s.settled(); !strings.Contains(v.Detail, noArticle) || s.clicks() != "open 1" {
				t.Errorf("%q: %+v, clicked %q", subject, v, s.clicks())
			}
			s.say(summarizeIt)
			s.expect(t, "", "")
		})
	}
}

// Every name with every pause and joining word.
func TestNameAfterABoundary(t *testing.T) {
	for _, name := range strings.Fields("life quality time times limit limits range size speed level policy support") {
		for _, subject := range []string{"weight", "battery life", "how it works", "whether it works", "size, weight and build quality"} {
			if text := aboutIt + subject + " and " + name; subject == "weight" && !keepsOpen(text) {
				t.Errorf("%q ended the open", text)
			}
			for _, pause := range []string{". ", "! ", "? ", ".", "… ", " - ", "; ", ": ", ", ", `." `, " and ", " but ", " then ", " also ", " because "} {
				if text := aboutIt + subject + pause + name + " is bad"; keepsOpen(text) {
					t.Errorf("%q kept the open", text)
				}
			}
		}
	}
}

// A question that keeps the open must not carry another request along.
func TestChangeOfMindAfterAWholeQuestion(t *testing.T) {
	appended := append([]string{
		"you can open my email", "could you open my email", "could you open the first result", "could open my email", "if you could open my email", "use the first one", "use the second result", "that's the wrong one", "that is wrong", "my life is hard",
	}, afterWhether...)
	for _, subject := range wholeQuestions {
		check := func(rest string) {
			for _, pause := range []string{" ", " um ", ", ", ". ", " and "} {
				if text := aboutIt + subject + pause + rest; keepsOpen(text) {
					t.Errorf("%q kept the open", text)
				}
			}
		}
		eachChange(check)
		for _, rest := range appended {
			check(rest)
		}
	}
}

// Nor does it approve or permit anything, and Stop still counts in it.
func TestWholeQuestionGivesNoPermission(t *testing.T) {
	for _, subject := range wholeQuestions {
		synctest.Test(t, func(t *testing.T) { // a search that waits for approval
			s := readWith(t, t.Context())
			late := make(chan bool)
			s.answer = func(context.Context, string) bool { return <-late }
			s.say("Search for mice")
			s.expect(t, "", "mice")
			s.Onset()
			s.Final(aboutIt + subject)
			late <- true
			s.settled()
			s.expect(t, "", "")
		})
		synctest.Test(t, func(t *testing.T) { // an open that is no longer permitted
			var refusal error
			s := aboutToClick(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			refusal = errors.New("refused here")
			s.words(t, aboutIt+subject, false)
			if s.settled(); s.clicks() != "" {
				t.Errorf("%q: clicked %q", subject, s.clicks())
			}
			s.expect(t, "", "")
		})
		synctest.Test(t, func(t *testing.T) { // an open that was taken back before
			s := aboutToClick(t, t.Context())
			s.listen(aboutIt + "weight. Life is hard")
			s.words(t, aboutIt+subject, true)
			if v := s.settled(); !strings.Contains(v.Detail, noArticle) || s.clicks() != "" {
				t.Errorf("%q: %+v, clicked %q", subject, v, s.clicks())
			}
			s.expect(t, "", "")
		})
		for _, stop := range []string{" stop", ". Stop.", " never mind"} {
			synctest.Test(t, func(t *testing.T) {
				s := aboutToClick(t, t.Context())
				s.words(t, aboutIt+subject+stop, false)
				if v := s.settled(); v.State != "Interrupted" || s.clicks() != "" {
					t.Errorf("%q: %+v, clicked %q", subject+stop, v, s.clicks())
				}
				s.expect(t, "", "")
			})
		}
	}
}
