package live

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// alone runs a case as a test of its own, so that one failure doesn't hide the others.
func alone(t *testing.T, name string, f func(t *testing.T)) {
	t.Helper()
	t.Run(name, func(t *testing.T) { synctest.Test(t, f) })
}

// idle reports whether no turn is left and nobody is reading aloud, even though the
// sound may not be over yet.
func (f *talk) idle() bool {
	time.Sleep(time.Second) // the reader needs a moment to return
	synctest.Wait()
	f.Session.mu.Lock()
	defer f.Session.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.voices == 0 && f.cancel == nil && !f.playing && !f.reading
}

// quiet fails if anything was started, asked or read since the last time.
func (f *talk) quiet(t *testing.T, about string) {
	t.Helper()
	f.later()
	questions, said := f.heard()
	if calls, asked := f.receive(); questions+said+calls+asked != "" {
		t.Errorf("%s: answered %q, read %q, called %q, asked %q", about, questions, said, calls, asked)
	}
}

// What is left of an echo can come right before a Stop, without a pause. The parser
// can't tell then, so the readback ends and the person is asked, without a voice.
// Nothing else comes of it, whether the words are interim, final or both.
func TestPossibleStopAfterAnEcho(t *testing.T) {
	const all = "The page says that this battery lasts very long. You can search for new items"
	for text, clear := range map[string]bool{
		// some echo, then the word, and the same with a pause
		"battery stop": false, "says stop": false, "very long stop": false, "the page says stop": false,
		"this battery lasts very long stop": false, "The page says that this battery lasts stop": false,
		"this battery lasts very long cancel": false, "battery be quiet": false, "this battery lasts very long be quiet": false,
		"The page says. Stop.": true, "the page says, stop": true, "battery please stop": true, "stop": true,
		// other ways to say it
		"battery abort": false, "battery pause": false, "battery pause it": false, "battery quiet": false, "battery stop it": false,
		"battery never mind": false, "battery nevermind": false, "battery scratch that": false, "battery forget it": false,
		"battery forget that": false, "battery forget about it": false, "battery stop talking": false, "battery make it stop": false,
		"battery stop now please": false, "the page says that never mind": false, "this battery lasts very long forget about that": false,
		// punctuation and what the recognizer may add
		"BATTERY STOP!": false, "battery, quiet": false, "battery-stop": false, "“battery” (stop)": false, "battery st\u200bop": false,
		"battery ｓｔｏｐ": false, "battery never, mind": false, "battery\nstop": true, "battery… stop": true, "battery. Never mind.": true,
		"[noise] stop": false, "um battery stop": false, "stop [noise]": false,
		// the echo is long, misheard or goes on
		all + " stop": false, all + " or open the first result cancel": false, all + " never mind": false,
		"the paid set that stop": false, "patrick stop": false, "the page says stop that this": false, "stop this battery": false,
		"the page stop says stop": false, "open the stop": false, "battery don't stop": false,
		// the echo looks like the start of a request
		"search for stop": false, "search for quiet": false, "search for cancel": false, "search for never mind": false,
		"search for stop now": false, "What should I search for stop": false, "open the first result stop": true,
	} {
		for _, over := range []bool{false, true} {
			for _, words := range [][2]string{{"", text}, {text, text}, {text, ""}, {text, "um"}, {text, "battery"}, {"battery", text}} {
				about := fmt.Sprintf("%q then %q, over %v", words[0], words[1], over)
				alone(t, about, func(t *testing.T) {
					s := reading(t, over)
					s.Onset()
					s.Partial(words[0])
					if words[0] == text && !s.idle() {
						t.Errorf("%s: still going on", about)
					}
					s.Final(words[1])
					v := s.settled()
					// Some are clear only as final words. Interim ones just end the turn.
					stopped := clear && words[1] == text || words[0] == text && clearStop(text)
					switch {
					case stopped != (v.State == "Interrupted"):
						t.Errorf("%s: Stop should be %v: %+v", about, stopped, v)
					case !clear && words[1] == text && v != (Status{State: "Listening", Transcript: shown(text), Detail: echoReply}):
						t.Errorf("%s: %+v", about, v)
					case v.State == "Speaking" || v.State == "Thinking" || v.State == "Working":
						t.Errorf("%s: went on: %+v", about, v)
					}
					if !s.idle() {
						t.Errorf("%s: something is left", about)
					}
					s.quiet(t, about)
					if after := s.settled(); after != v {
						t.Errorf("%s: changed from %+v to %+v", about, v, after)
					}
				})
			}
		}
	}
}

// A word counts as a whole only. So an echo of longer words that contain it still
// lets the readback go on, as any likely echo does.
func TestEchoWithoutAStop(t *testing.T) {
	const answer = "Nonstop flights are quieter and cancellations stopped. The stopwatch paused quietly, forget items, scratch them, mind the gap."
	for _, text := range []string{
		"nonstop", "nonstop flights", "are quieter", "cancellations stopped", "the stopwatch paused", "paused quietly", "stopwatch",
		"forget items", "scratch them", "mind the gap", "nonstop flights are quieter and cancellations stopped",
		"the stopwatch paused quietly forget items scratch them mind the gap",
	} {
		alone(t, text, func(t *testing.T) {
			s := converseWith(t, t.Context())
			s.chat = func(context.Context, string, func(string), func(string)) (string, error) { return answer, nil }
			s.aloud()
			before := s.listen("What is a keyboard?")
			s.heard()
			s.Onset()
			s.Partial(text)
			s.Final(text)
			if v := s.settled(); v != before || v.State != "Speaking" {
				t.Errorf("%q: changed to %+v", text, v)
			}
			s.quiet(t, text)
			if v := s.settled(); v.State != "Listening" || v.Detail != answer {
				t.Errorf("%q: %+v", text, v)
			}
		})
	}
}

// A readback can contain such a word itself. Nobody can tell its echo from a Stop,
// so it counts as one that is possible.
func TestEchoOfAStop(t *testing.T) {
	for _, text := range []string{"the bus stop", "bus stop is near", "is near the quiet park"} {
		alone(t, text, func(t *testing.T) {
			s := converseWith(t, t.Context())
			s.chat = func(context.Context, string, func(string), func(string)) (string, error) {
				return "The bus stop is near the quiet park.", nil
			}
			s.aloud()
			s.listen("Where can I sit?")
			s.heard()
			s.Onset()
			s.Final(text)
			if v := s.settled(); v.Detail != echoReply || !s.idle() {
				t.Errorf("%q: %+v", text, v)
			}
			s.quiet(t, text)
		})
	}
}

// "Search for" is in a question that is read aloud. Its echo and a Stop are no
// search, but a person can still search for things with such a word in them.
func TestStopAfterAnEchoOfTheQuestion(t *testing.T) {
	for text, query := range map[string]string{
		"search for stop": "", "Search for quiet.": "", "search for cancel": "", "search for abort": "", "search for pause": "",
		"search for never mind": "", "search for forget it": "", "Google stop": "", "google quiet": "", "google never mind": "", "google is open stop": "",
		"what should stop": "", "Search for stop signs": "stop signs", "Search for quiet lamps": "quiet lamps", "Search for pause buttons": "pause buttons",
	} {
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprint(text, " ", over), func(t *testing.T) {
				s := converseWith(t, t.Context())
				s.aloud()
				s.listen("Open Google")
				if over {
					time.Sleep(1500 * time.Millisecond)
				}
				s.expect(t, "home", "")
				s.heard()
				s.Onset()
				s.Partial(text)
				if !s.idle() && !over {
					t.Errorf("%q: still reading", text)
				}
				s.Final(text)
				if query != "" {
					s.expect(t, "search "+query, query)
					return
				}
				if v := s.settled(); v != (Status{State: "Listening", Transcript: text, Detail: echoReply}) {
					t.Errorf("%q: %+v", text, v)
				}
				s.quiet(t, text)
			})
		}
	}
}

// Words with nothing of the readback in them are a person's, even with such a word.
func TestQuestionAboutStopping(t *testing.T) {
	for _, over := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			const question = "Where does Netflix let people cancel subscriptions?"
			s := reading(t, over)
			s.listen(question)
			s.later()
			s.heardOnly(t, question, longAnswer)
			s.expect(t, "", "")
		})
	}
}

// Other sounds may follow a possible Stop, take its place or join it. None of them
// brings back what it ended.
func TestSoundsAfterAPossibleStop(t *testing.T) {
	const possible = "the page says stop"
	for name, then := range map[string]func(s *talk){
		"noise":             func(s *talk) { s.Final("") },
		"thinking":          func(s *talk) { s.Final("um") },
		"echo":              func(s *talk) { s.Final("The page says that this battery lasts") },
		"lost":              func(s *talk) { s.Onset(); s.Final("") },
		"lost, echo":        func(s *talk) { s.Onset(); s.Partial("battery"); s.Final("battery") },
		"lost, again":       func(s *talk) { s.Onset(); s.Final(possible) },
		"lost twice":        func(s *talk) { s.Onset(); s.Onset(); s.Final("um") },
		"joined, noise":     func(s *talk) { s.JoinedOnset(); s.Final("") },
		"joined, echo":      func(s *talk) { s.JoinedOnset(); s.Partial("battery"); s.Final("battery") },
		"joined, again":     func(s *talk) { s.JoinedOnset(); s.Final(possible + " that this battery") },
		"joined, clear":     func(s *talk) { s.JoinedOnset(); s.Final(possible + ". Stop.") },
		"joined, a request": func(s *talk) { s.JoinedOnset(); s.Final(possible + " search for mice") },
		"final, noise":      func(s *talk) { s.Final(possible); s.Onset(); s.Final("") },
		"final, echo":       func(s *talk) { s.Final(possible); s.Onset(); s.Partial("battery"); s.Final("battery") },
		"button":            func(s *talk) { s.Stop(); s.Final(possible); s.Onset(); s.Final("") },
		"clear":             func(s *talk) { s.Partial("the page says. Stop."); s.Final("search for mice") },
	} {
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprint(name, " ", over), func(t *testing.T) {
				s := reading(t, over)
				s.Onset()
				s.Partial(possible)
				if !s.idle() {
					t.Errorf("%s: still going on", name)
				}
				then(s)
				v := s.settled()
				if v.State != "Listening" && v.State != "Interrupted" || !s.idle() {
					t.Errorf("%s: went on: %+v", name, v)
				}
				s.quiet(t, name)
				if after := s.settled(); after != v {
					t.Errorf("%s: changed from %+v to %+v", name, v, after)
				}
			})
		}
	}
}

// The sound that ends an earlier readback can also end the turn after it. What
// comes late then, be it an approval, results or an answer, changes nothing.
func TestPossibleStopLeavesNothingBehind(t *testing.T) {
	for name, tc := range map[string]struct{ request, calls, asked, question string }{
		"approval": {request: "Search for wool socks", asked: "wool socks"},
		"browser":  {request: "Search for wool socks", asked: "wool socks", calls: "search wool socks"},
		"answer":   {request: "Where do otters sleep?", question: "Where do otters sleep?"},
		"sentence": {request: "Where do otters sleep?", question: "Where do otters sleep?"},
	} {
		for _, text := range []string{"battery stop", "this battery lasts very long stop", "battery make it stop"} {
			for _, words := range [][2]string{{"", text}, {text, text}, {text, ""}} {
				about := fmt.Sprintf("%s: %q", name, words)
				alone(t, about, func(t *testing.T) {
					s := reading(t, true)
					late := make(chan bool)
					defer close(late) // also if the test fails first
					var turn context.Context
					wait := func(ctx context.Context) error { turn = ctx; <-late; return gate.Check(ctx) }
					switch name {
					case "approval":
						s.answer = func(ctx context.Context, _ string) bool { _ = wait(ctx); return true }
					case "browser":
						s.act = func(ctx context.Context, _ string) ([]string, error) { return []string{"Sock"}, wait(ctx) }
					default:
						s.chat = func(ctx context.Context, _ string, route, emit func(string)) (string, error) {
							if name == "sentence" {
								emit("This battery lasts very long. Then ")
							}
							_ = wait(ctx)
							route("late")
							emit("This battery lasts very long. Then it ends.")
							return "This battery lasts very long. Then it ends.", nil
						}
					}
					past := len(s.past())
					s.listen(tc.request)
					s.expect(t, tc.calls, tc.asked)
					if questions, _ := s.heard(); questions != tc.question {
						t.Fatalf("%s: answered %q", about, questions)
					}
					s.Onset()
					s.Partial(words[0])
					s.Final(words[1])
					if turn.Err() == nil {
						t.Fatalf("%s: still going on", about)
					}
					before := s.settled()
					if before.State != "Listening" || words[1] != "" && before.Detail != echoReply {
						t.Errorf("%s: %+v", about, before)
					}
					late <- true
					s.quiet(t, about)
					if v := s.settled(); v != before || !s.idle() || len(s.past()) != past {
						t.Errorf("%s: changed from %+v to %+v", about, before, v)
					}
					// A search took the place of the list before it. It found nothing, and can
					// be refined only if it was approved, which asks again.
					s.answer, s.act, s.chat = nil, nil, nil
					first, refined, again := "", "", ""
					switch name {
					case "answer", "sentence": // that list is still there
						first, refined, again = "open 0", "search wireless lamps", "wireless lamps"
					case "browser":
						refined, again = "search wireless wool socks", "wireless wool socks"
					}
					s.listen("Open the first result")
					s.later()
					s.expect(t, first, "")
					s.listen("Focus on wireless ones")
					s.expect(t, refined, again)
				})
			}
		}
	}
}

// Without a readback, words with a Stop in them mean what they did before.
func TestPossibleStopWithoutAReadback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := collect(t)
		for text, calls := range map[string]string{"battery stop": "", "Search for stop": "search stop", "Search for quiet lamps": "search quiet lamps"} {
			if v := s.listen(text); v.State != "Listening" || strings.Contains(v.Detail, echoReply) {
				t.Errorf("%q: %+v", text, v)
			}
			s.expect(t, calls, strings.TrimPrefix(calls, "search "))
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s := reading(t, true)
		s.later() // no echo is left
		s.listen("battery stop")
		s.heardOnly(t, "battery stop", longAnswer)
	})
}
