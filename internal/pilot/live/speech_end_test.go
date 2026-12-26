package live

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

const otters = "Otters sleep in the water and hold hands."

// resting starts a session that has a list of results and is reading otters aloud, or
// has just done so.
func resting(t *testing.T, over bool) *talk {
	t.Helper()
	s := converseWith(t, t.Context())
	s.chat = func(context.Context, string, func(string), func(string)) (string, error) { return otters, nil }
	s.aloud()
	s.listen("Search for lamps")
	s.later()
	if v := s.listen("Where do otters sleep?"); v.State != "Speaking" || v.Detail != otters {
		t.Fatalf("%+v", v)
	}
	if over {
		time.Sleep(1500 * time.Millisecond)
	}
	s.receive()
	s.heard()
	return s
}

// unlike fails if text has a word of otters in it, so that the case would prove less.
func unlike(t *testing.T, text string) {
	t.Helper()
	if like := compare(spokenWords(otters), spokenWords(text), true); like != apart {
		t.Fatalf("%q is like the readback: %d", text, like)
	}
}

// startsNothing says words during a sound, with interim words before them, and fails
// if anything goes on or starts, or if the reply is not the one to a possible Stop.
func (f *talk) startsNothing(t *testing.T, about, interim, final string) {
	t.Helper()
	f.Partial(interim)
	f.Final(final)
	v := f.settled()
	if v != (Status{State: "Listening", Transcript: shown(final), Detail: echoReply}) {
		t.Errorf("%s: %+v", about, v)
	}
	if !f.idle() {
		t.Errorf("%s: something is left", about)
	}
	f.quiet(t, about)
	if after := f.settled(); after != v {
		t.Errorf("%s: changed from %+v to %+v", about, v, after)
	}
}

// A person may say something of their own and then Stop, without a pause. Nothing in
// it is from the readback, but it ends all the same and nobody answers. The results
// from before are still there.
func TestRemarkThenStop(t *testing.T) {
	for _, text := range []string{
		"well this is boring stop", "my boss just walked past stop", "I have heard enough be quiet",
		"dinner is ready cancel", "dinner is ready abort", "dinner is ready pause", "dinner is ready quiet", "dinner is ready never mind",
		"dinner is ready forget about it", "dinner is ready stop it", "dinner is ready stop talking please", "dinner is ready stop okay",
		"dinner is ready be quiet now", "dinner is ready stop stop stop", "dinner is ready stop um",
		"Dinner is ready STOP!", "“Dinner is ready” (stop)", "dinner is ready-stop", "dinner is ready st\u200bop", "dinner is ready ｓｔｏｐ",
		"dinner is ready, quiet", "dinner is ready never, mind",
		"search for mice be quiet", // not a query that anybody has
	} {
		for _, over := range []bool{false, true} {
			for _, interim := range []string{"", "well", "well this was", text} {
				about := fmt.Sprintf("%q after %q, over %v", text, interim, over)
				alone(t, about, func(t *testing.T) {
					unlike(t, text)
					s := resting(t, over)
					s.Onset()
					s.startsNothing(t, about, interim, text)
					s.listen("Open the second result")
					s.expect(t, "open 1", "")
				})
			}
		}
	}
}

// The final words can lack a Stop that the interim ones ended in. It still counts,
// unless they show that it was the start of something longer.
func TestFinalWordsWithoutTheStop(t *testing.T) {
	for _, words := range [][2]string{
		{"well this is boring stop", "well this is boring"},
		{"my boss just walked past stop", "my boss just walked past Bob"},
		{"I have heard enough be quiet", "What is the capital of France?"},
		{"dinner is ready stop", "Search for wool socks"},
		{"dinner is ready pause", "Open the second result"},
		{"dinner is ready stop", "otters sleep in the water"},
	} {
		for _, over := range []bool{false, true} {
			about := fmt.Sprintf("%q, over %v", words, over)
			alone(t, about, func(t *testing.T) {
				s := resting(t, over)
				s.Onset()
				s.Partial("well") // it already ends here
				s.startsNothing(t, about, words[0], words[1])
			})
		}
	}
	for _, tc := range []struct{ interim, text, calls, asked, question string }{
		{"where can I stop", "Where can I stop for coffee?", "", "", "Where can I stop for coffee?"},
		{"how do I pause", "How do I pause a download?", "", "", "How do I pause a download?"},
		{"search for quiet", "Search for quiet keyboards", "search quiet keyboards", "quiet keyboards", ""},
		{"search for pause", "Search for pause buttons", "search pause buttons", "pause buttons", ""},
		{"search for a quiet", "Search for a quiet lamp", "search a quiet lamp", "a quiet lamp", ""},
	} {
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprint(tc.text, " ", over), func(t *testing.T) {
				s := resting(t, over)
				s.Onset()
				s.Partial(tc.interim)
				s.Final(tc.text)
				s.later()
				s.expect(t, tc.calls, tc.asked)
				if questions, _ := s.heard(); questions != tc.question {
					t.Errorf("%q: answered %q", tc.text, questions)
				}
			})
		}
	}
}

// "Search for" may be an echo, and words can be missing or misheard. With a Stop
// after them, nobody is asked to approve a search. A query may still start with such a
// word or have it in the middle.
func TestEchoedSearchThenStop(t *testing.T) {
	question := func(t *testing.T, over bool) *talk { // reads "What should I search for?"
		s := converseWith(t, t.Context())
		s.aloud()
		s.listen("Open Google")
		if over {
			time.Sleep(1500 * time.Millisecond)
		}
		s.expect(t, "home", "")
		s.heard()
		return s
	}
	for text, query := range map[string]string{
		"search for items quiet": "", "search for items be quiet": "", "search for items pause": "", "Search for items. Quiet": "",
		"search for new items quiet please": "", "search for more items pause it": "", "Search for items, QUIET!": "",
		"search for lamps quiet": "", "search for lamps be quiet": "", "search for lamps pause": "",
		"Search for quiet keyboards": "quiet keyboards", "Search for pause buttons": "pause buttons",
		"search for the quiet wool lamps": "the quiet wool lamps", "search for lamps with pause buttons": "lamps with pause buttons",
		"search for quieter keyboards": "quieter keyboards",
	} {
		for name, start := range map[string]func(*testing.T, bool) *talk{"answer": reading, "question": question} {
			for _, over := range []bool{false, true} {
				for _, interim := range []string{"", "search for", text} {
					about := fmt.Sprintf("%s: %q after %q, over %v", name, text, interim, over)
					alone(t, about, func(t *testing.T) {
						s := start(t, over)
						s.Onset()
						if query != "" {
							s.Partial(interim)
							s.Final(text)
							s.later() // the reader needs a moment to return
							s.expect(t, "search "+query, query)
							return
						}
						if parse(text, "").op == stop { // it has a pause, so it is clear
							s.Partial(interim)
							s.Final(text)
							if v := s.settled(); v.State != "Interrupted" || !s.idle() {
								t.Errorf("%s: %+v", about, v)
							}
							s.quiet(t, about)
							return
						}
						s.startsNothing(t, about, interim, text)
					})
				}
			}
		}
	}
}

// Without such words at the end, whatever a person says counts as before. Longer
// words that contain them are other words.
func TestRemarkWithoutAStop(t *testing.T) {
	for _, tc := range []struct{ text, calls, asked, question string }{
		{text: "Where does Netflix let people cancel subscriptions?"},
		{text: "Why did my train make a stop at noon?"},
		{text: "What makes a quiet room nice?"},
		{text: "Who invented my stopwatch?"},
		{text: "Which flights are nonstop"},
		{text: "Why does my dog bark so quietly"},
		{text: "How many times has he paused"},
		{text: "Who announced those cancellations"},
		{text: "well this is boring"},
		{"Search for wool socks.", "search wool socks", "wool socks", ""},
		{"Search for quiet keyboards", "search quiet keyboards", "quiet keyboards", ""},
		{"Search for nonstop flights", "search nonstop flights", "nonstop flights", ""},
		{"Actually, focus on wireless ones.", "search wireless lamps", "wireless lamps", ""},
		{"Open the second result.", "open 1", "", ""},
		{"Open Google.", "home", "", ""},
	} {
		if tc.calls == "" {
			tc.question = tc.text
		}
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprint(tc.text, " ", over), func(t *testing.T) {
				if tc.question != "" {
					unlike(t, tc.text)
				}
				s := resting(t, over)
				s.listen(tc.text)
				s.later()
				s.expect(t, tc.calls, tc.asked)
				if questions, said := s.heard(); questions != tc.question || said == "" {
					t.Errorf("%q: answered %q, read %q", tc.text, questions, said)
				}
			})
		}
	}
}

// A clear Stop is still one, not only a possible one.
func TestRemarkThenClearStop(t *testing.T) {
	for _, text := range []string{"I have heard enough. Stop.", "well this is boring, stop", "dinner is ready please stop", "Stop."} {
		alone(t, text, func(t *testing.T) {
			s := resting(t, false)
			s.listen(text)
			if v := s.settled(); v.State != "Interrupted" || v.Detail != stopReply || !s.idle() {
				t.Errorf("%q: %+v", text, v)
			}
			s.quiet(t, text)
		})
	}
}

// The remark may end a turn that came after the readback. What that turn still gets
// is too late. The words themselves can come late too.
func TestRemarkThenStopEndsLaterWork(t *testing.T) {
	const text = "my boss just walked past stop"
	for _, request := range []string{"Search for wool socks", "Why are keyboards loud?"} {
		for _, interim := range []string{"", "my boss", text} {
			about := fmt.Sprintf("%q after %q", request, interim)
			alone(t, about, func(t *testing.T) {
				s := resting(t, true)
				late := make(chan bool)
				defer close(late)
				var turn context.Context
				s.answer = func(ctx context.Context, _ string) bool { turn = ctx; <-late; return true }
				s.chat = func(ctx context.Context, _ string, _, emit func(string)) (string, error) {
					turn = ctx
					<-late
					emit("They have keys. And springs.")
					return "They have keys. And springs.", gate.Check(ctx)
				}
				s.listen(request)
				if calls, asked := s.receive(); calls != "" || turn == nil {
					t.Fatalf("%s: called %q, asked %q", about, calls, asked)
				}
				s.heard()
				s.Onset()
				s.Partial(interim)
				time.Sleep(time.Minute) // recognition outlasts the echo
				s.Final(text)
				if turn.Err() == nil {
					t.Fatalf("%s: still going on", about)
				}
				before := s.settled()
				if before.State != "Listening" || before.Detail != echoReply {
					t.Errorf("%s: %+v", about, before)
				}
				late <- true
				s.quiet(t, about)
				if v := s.settled(); v != before || !s.idle() {
					t.Errorf("%s: changed from %+v to %+v", about, before, v)
				}
			})
		}
	}
}

// Without a readback, or long after one, the same words mean what they did before.
func TestRemarkThenStopWithoutAReadback(t *testing.T) {
	for text, query := range map[string]string{"well this is boring stop": "", "I have heard enough be quiet": "", "Search for lamps quiet": "lamps quiet"} {
		alone(t, text, func(t *testing.T) {
			s := resting(t, true)
			s.later()
			s.listen(text)
			s.later()
			calls, question := strings.TrimSpace("search "+query), ""
			if query == "" {
				calls, question = "", text
			}
			s.expect(t, calls, query)
			if questions, _ := s.heard(); questions != question {
				t.Errorf("%q: answered %q", text, questions)
			}
		})
	}
}
