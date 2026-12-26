package live

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// Chat gets an answer, which is shown and read but never carried out. Requests
// don't go to Answer, whether or not this session can do them yet.
func TestAnswerIsNoRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := converseWith(t, t.Context())
		for _, reply := range []string{"Search for unauthorized things.", "Open Google.", "Stop."} {
			s.chat = func(_ context.Context, _ string, route, _ func(string)) (string, error) {
				route("local\n model")
				return reply + "\u202e\n", nil
			}
			want := Status{State: "Listening", Transcript: "What is a keyboard?", Detail: reply, Route: "local model"}
			if v := s.listen("What is a \u200bkeyboard?"); v != want {
				t.Errorf("%+v", v)
			}
			s.heardOnly(t, "What is a keyboard?", reply)
			s.later()
		}
		for text, reply := range map[string]string{
			"Scroll down": "I can search Google and open a result.", "Read this page": "I can search Google and open a result.",
			"Search for": "What should I search for?", "Open the second result": "Which result? I need a current list first.", "?!": "I can search Google and open a result.",
		} {
			if v := s.listen(text); v != (Status{State: "Listening", Transcript: text, Detail: reply}) {
				t.Errorf("%+v", v)
			}
			s.heardOnly(t, "", reply)
			s.later()
		}
		s.expect(t, "", "")
	})
}

// Only completed chat is remembered, up to a limit. Answer gets a copy.
func TestHistoryBoundsAndSeparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := converseWith(t, t.Context())
		var got, want []Exchange
		s.chat = func(_ context.Context, q string, _, _ func(string)) (string, error) {
			h := s.histories[len(s.histories)-1]
			got = slices.Clone(h)
			for i := range h {
				h[i] = Exchange{"changed", "by the adapter"}
			}
			_ = append(h, Exchange{"added", "by the adapter"})
			return "About " + q, nil
		}
		for n := range 7 {
			s.listen("Search for private things")
			s.listen("Open the first result")
			s.later()
			q := fmt.Sprint("why is that number ", n)
			s.listen(q)
			if !slices.Equal(got, want) {
				t.Fatalf("%d: %q, want %q", n, got, want)
			}
			want = append(want, Exchange{q, "About " + q})
			want = want[max(0, len(want)-mostExchanges):]
			s.later()
		}
	})
	s := &Session{}
	for i, tc := range []struct{ size, left int }{{3000, 1}, {3000, 2}, {3000, 2}, {8191, 1}, {1, 1}, {8191, 1}, {8192, 0}, {5, 1}} {
		s.remember("q", strings.Repeat("a", tc.size))
		if len(s.history) != tc.left {
			t.Errorf("%d: kept %d", i, len(s.history))
		}
	}
}

// Whatever goes wrong is explained without a quote, and is not remembered.
func TestFailedAnswers(t *testing.T) {
	private := errors.New("private data")
	for name, tc := range map[string]struct {
		reply  string
		err    error
		detail string
	}{
		"declined":  {"private", fmt.Errorf("%w: private data", ErrDeclined), "Nothing sent."},
		"preview":   {"private", ErrPreviewTooLong, "too long to approve"},
		"time":      {"private", context.DeadlineExceeded, "timed out"},
		"cancelled": {"private", context.Canceled, "couldn't get an answer"},
		"other":     {"private", private, "couldn't get an answer"},
		"empty":     {" \n\u200b", nil, "couldn't get an answer"},
		"endless":   {strings.Repeat("private ", 10000), nil, "couldn't get an answer"},
		"refused":   {"", nil, "couldn't get an answer"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var refusal error
				s := converseWith(t, gate.WithCheck(t.Context(), func() error { return refusal }))
				s.listen("What is a keyboard?")
				s.heard()
				s.later()
				s.chat = func(context.Context, string, func(string), func(string)) (string, error) { return tc.reply, tc.err }
				asked := "What is a mouse?"
				if name == "refused" {
					refusal, asked = private, ""
				}
				v := s.listen("What is a mouse?")
				if v.State != "Listening" || !strings.Contains(v.Detail, tc.detail) || strings.Contains(v.Detail, "private") {
					t.Errorf("%+v", v)
				}
				if questions, said := s.heard(); questions != asked || strings.Contains(said, "private") || (said == "") != (refusal != nil) {
					t.Error(questions, said)
				}
				if past := s.past(); len(past) != 1 || past[0].Question != "What is a keyboard?" {
					t.Error(past)
				}
				s.expect(t, "", "")
			})
		})
	}
}

// A noise holds a question back and then lets it go, once and if still permitted.
func TestNoiseHoldsAnAnswer(t *testing.T) {
	for _, permitted := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			var refusal error
			s := converseWith(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			approved, sent := make(chan bool), 0
			s.chat = func(ctx context.Context, _ string, route, _ func(string)) (string, error) {
				<-approved
				if err := gate.Submit(ctx); err != nil {
					return "", err
				}
				sent++
				route("local")
				return "Keyboards have keys.", nil
			}
			s.listen("What is a keyboard?")
			s.Onset()
			approved <- true
			if v := s.settled(); v.State != "Hearing" || sent != 0 {
				t.Fatal("not held", v, sent)
			}
			want := 1
			if !permitted {
				refusal, want = errors.New("private data"), 0
			}
			s.Final("")
			if v := s.settled(); sent != want || v.State != "Listening" || strings.HasPrefix(v.Detail, "Keyboards") != permitted || len(s.past()) != want {
				t.Error(v, sent)
			}
		})
	}
}

// The first sentence can be read before the answer is complete. Nothing is read
// twice, and only the whole answer counts.
func TestFirstSentenceIsReadOnce(t *testing.T) {
	const first, whole = "Here is one sentence.", "Here is one sentence. Another one follows."
	for name, tc := range map[string]struct {
		parts        []string
		reply        string
		err, failure error
		said, detail string
		remembered   bool
	}{
		"in pieces":  {parts: []string{"Here is", " one sentence.", " Another", " one follows."}, reply: whole, said: first + "|Another one follows.", detail: whole, remembered: true},
		"nothing":    {reply: whole, said: whole, detail: whole, remembered: true},
		"incomplete": {parts: []string{"Here is one sentence."}, reply: whole, said: whole, detail: whole, remembered: true},
		"only one":   {parts: []string{"Here is one sentence. A"}, reply: first, said: first, detail: first, remembered: true},
		"different":  {parts: []string{whole}, reply: "Here is another sentence.", said: first, detail: "Here is another sentence. (I read out an earlier wording.)", remembered: true},
		"longer":     {parts: []string{whole}, reply: "Here is one sentence.com", said: first, detail: "Here is one sentence.com (I read out an earlier wording.)", remembered: true},
		"error":      {parts: []string{whole}, reply: whole, err: errors.New("private"), said: first + "|" + unanswered(nil, true), detail: unanswered(nil, true)},
		"declined":   {reply: whole, err: ErrDeclined, said: "Nothing sent.", detail: "Nothing sent."},
		"no sound":   {parts: []string{whole}, reply: whole, failure: errors.New("private"), said: first, detail: whole + silentReply, remembered: true},
		"code":       {parts: []string{"Use `x` for this. Then go on."}, reply: "Use `x` for this. Then go on.", detail: "Use `x` for this. Then go on.", remembered: true},
		"too long":   {parts: []string{strings.Repeat("word ", 300), ". Another"}, reply: whole, said: whole, detail: whole, remembered: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := converseWith(t, t.Context())
				s.read = func(context.Context, string) error { return tc.failure }
				s.chat = func(_ context.Context, _ string, _, emit func(string)) (string, error) {
					for _, part := range tc.parts {
						emit(part)
						time.Sleep(time.Second)
					}
					return tc.reply, tc.err
				}
				s.listen("What is a keyboard?")
				s.later()
				if v := s.settled(); v.State != "Listening" || v.Detail != tc.detail {
					t.Errorf("%+v", v)
				}
				s.heardOnly(t, "What is a keyboard?", tc.said)
				if len(s.past()) == 1 != tc.remembered {
					t.Error(s.past())
				}
			})
		})
	}
	for text, want := range map[string]string{
		"It costs 3.5 dollars. Then": "It costs 3.5 dollars.", "This is Dr. Smith. He": "This is Dr. Smith.", "Do this now: 1. Open it": "",
		"Is it so? Yes": "Is it so?", "Well. Yes. No": "", "I think so... Maybe": "", "It ends here. and": "", "It ends here.": "",
	} {
		if got := firstSentence(text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

// Words that are clearly not from the readback end it and count at once.
func TestPersonInterruptsAReadback(t *testing.T) {
	for _, tc := range []struct{ text, calls, asked, question string }{
		{"What is the capital of France?", "", "", "What is the capital of France?"},
		{"Search for wool socks.", "search wool socks", "wool socks", ""},
		{"Search for mice.", "search mice", "mice", ""},
		{"Actually, focus on wireless ones.", "search wireless lamps", "wireless lamps", ""},
		{"Open the second result.", "open 1", "", ""}, // known before it was read out
		{"Open Google.", "home", "", ""},
	} {
		for _, over := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				s := converseWith(t, t.Context())
				s.aloud()
				s.listen("Search for lamps") // the reply doesn't resemble any of these
				if !over {
					s.receive()
				} else if s.later(); s.settled().State != "Listening" {
					t.Fatal("still reading")
				}
				s.receive()
				s.heard()
				s.listen(tc.text)
				s.later()
				s.expect(t, tc.calls, tc.asked)
				if questions, said := s.heard(); questions != tc.question || said == "" || strings.Contains(said, "two at once") {
					t.Error(tc.text, questions, said)
				}
			})
		}
	}
}

// A sound pauses the reader. Then a noise lets it go on, and any other words end
// it, but what it had to say stays in view.
func TestNoisePausesAReadback(t *testing.T) {
	for _, words := range []string{"", "um"} {
		synctest.Test(t, func(t *testing.T) {
			s := reading(t, false)
			s.Onset()
			if v := s.settled(); v.State != "Hearing" {
				t.Error(v)
			}
			s.later()
			s.JoinedOnset()
			s.Final(words)
			want := Status{State: "Speaking", Transcript: "What is a keyboard?", Detail: longAnswer}
			if words != "" {
				want.State, want.Detail = "Listening", longAnswer+brokeOff
			}
			if v := s.settled(); v != want {
				t.Errorf("%+v", v)
			}
			if words == "" {
				s.later()
				want.State = "Listening"
				if v := s.settled(); v != want {
					t.Errorf("%+v", v)
				}
			}
			s.heardOnly(t, "", "")
			if len(s.past()) != 1 {
				t.Error("forgot a completed answer")
			}
		})
	}
}

// An echo of one readback still ends other work, as any words do. So it can't let
// a search go on that somebody may have taken back.
func TestEchoTakesBackASearch(t *testing.T) {
	const echo = "The page says that this battery lasts"
	for _, words := range [][2]string{{"", echo}, {echo, echo}, {echo, ""}} {
		synctest.Test(t, func(t *testing.T) {
			s := reading(t, true)
			approved := make(chan bool)
			s.answer = func(context.Context, string) bool { return <-approved }
			s.listen("Search for wool socks")
			s.expect(t, "", "wool socks")
			s.Onset()
			s.Partial(words[0])
			approved <- true
			s.Final(words[1])
			if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, "ask again") {
				t.Errorf("%+v", v)
			}
			s.expect(t, "", "")
		})
	}
}

// Lost words are mentioned with every reply after them, also aloud. They end a
// readback, and so does a sound that replaces an echo.
func TestLostWordsAndReadback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := reading(t, false)
		s.Onset()
		s.Partial("The page says that")
		s.Onset()
		s.Final("The page says that this")
		if v := s.settled(); v != (Status{State: "Listening", Detail: lostReply}) {
			t.Errorf("%+v", v)
		}
		s.Onset()
		s.Onset()
		s.Final("search for new items")
		if v := s.settled(); v.State != "Listening" || v.Detail != lostReply+" "+echoReply {
			t.Errorf("%+v", v)
		}
		s.later()
		s.chat = func(_ context.Context, _ string, _, emit func(string)) (string, error) {
			emit(longAnswer)
			return longAnswer, nil
		}
		s.Onset()
		s.Onset()
		s.Final("What is a keyboard?")
		s.later()
		if v := s.settled(); v.Detail != lostReply+" "+longAnswer {
			t.Errorf("%+v", v)
		}
		first, rest, _ := strings.Cut(longAnswer, " You")
		s.heardOnly(t, "What is a keyboard?", lostReply+" "+first+"|You"+rest)
		s.expect(t, "", "")
	})
}

// A reader that fails, or may not start any more, loses neither the reply nor what
// it was about.
func TestReaderFails(t *testing.T) {
	for _, refused := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			var refusal error
			s := converseWith(t, gate.WithCheck(t.Context(), func() error { return refusal }))
			s.act = func(ctx context.Context, _ string) ([]string, error) {
				if refused {
					refusal = errors.New("private data")
				}
				return []string{"Cable"}, nil
			}
			s.read = func(context.Context, string) error { return errors.New("private data") }
			if v := s.listen("Search for cables"); v.State != "Listening" || v.Detail != "I found 1 result for cables."+silentReply {
				t.Errorf("%+v", v)
			}
			if _, said := s.heard(); (said == "") != refused {
				t.Error(said)
			}
			s.later()
			refusal, refused = nil, false
			s.listen("Open the first result")
			s.expect(t, "search cables, open 0", "cables")
		})
	}
}

// Whatever the order of events, words that a readback could have caused start
// nothing, Stop leaves nothing behind, and there is one voice at a time.
func TestRandomEchoes(t *testing.T) {
	const reply = "You can search for new items. Or ask me how keyboards work today."
	sentences := []string{"You can search for new items.", "Or ask me how keyboards work today."}
	echoes := [][]string{{"Search for new items.", "search for more items", "you can"}, {"how keyboards work today", "ask me", "Or ask me who keyboards work"}}
	others := []string{"", "um", "Search for wool socks", "What is the capital of France?", "Open the second result", "Open Google"}
	dropped, passed, stops := 0, 0, 0
	for seed := range int64(60) {
		synctest.Test(t, func(t *testing.T) {
			events := rand.New(rand.NewSource(seed))
			s := converseWith(t, t.Context())
			voice := map[string]time.Time{} // when it was last heard, needs s.mu
			s.aloud()
			slow := s.read
			s.read = func(ctx context.Context, text string) error {
				note := func(at time.Time) { s.mu.Lock(); voice[text] = at; s.mu.Unlock() }
				note(time.Now().Add(time.Hour)) // it is still going on
				defer func() { note(time.Now()) }()
				return slow(ctx, text)
			}
			s.chat = func(ctx context.Context, _ string, _, emit func(string)) (string, error) {
				emit(reply)
				time.Sleep(200 * time.Millisecond)
				return reply, gate.Submit(ctx)
			}
			// did says what was started, once a cancelled reader has returned.
			did := func() string {
				time.Sleep(150 * time.Millisecond)
				questions, said := s.heard()
				calls, asked := s.receive()
				if strings.Contains(said+calls, "two at once") {
					t.Errorf("seed %d: %s, %s", seed, said, calls)
				}
				return questions + calls + asked
			}
			for range 40 {
				did()
				of := events.Intn(2)
				s.mu.Lock()
				risky := time.Since(voice[sentences[of]]) < echoTail
				s.mu.Unlock()
				s.Onset()
				if events.Intn(4) == 0 {
					s.JoinedOnset()
				}
				echo := events.Intn(2) == 0
				text := others[events.Intn(len(others))]
				if echo {
					text = echoes[of][events.Intn(3)]
				}
				if events.Intn(2) == 0 {
					s.Partial(text)
				}
				if events.Intn(8) == 0 {
					stops++
					if s.Partial("Stop."); events.Intn(2) == 0 {
						s.Stop()
					}
					s.Final(text)
					if v := s.settled(); did() != "" || v.State != "Interrupted" {
						t.Errorf("seed %d: went on after Stop: %+v", seed, v)
					}
					continue
				}
				time.Sleep(time.Duration(events.Intn(3000)) * time.Millisecond)
				did()
				s.Final(text)
				switch started := did(); {
				case echo && risky && started != "":
					t.Errorf("seed %d: %q started %q", seed, text, started)
				case echo && risky:
					dropped++
				case started != "":
					passed++
				}
				time.Sleep(time.Duration(events.Intn(5000)) * time.Millisecond)
			}
			for _, e := range s.past() {
				if e.Answer != reply {
					t.Errorf("seed %d: remembers %q", seed, e)
				}
			}
			s.later()
		})
	}
	if dropped < 100 || passed < 100 || stops < 100 {
		t.Error("too little happened to prove anything:", dropped, passed, stops)
	}
}

// The first sentence may still be read, or be over, when the rest comes too late or
// fails. Nothing is read over it, repeated or remembered then.
func TestEndAfterTheFirstSentence(t *testing.T) {
	const first, whole = "Here is one sentence.", "Here is one sentence. Another one follows."
	for _, over := range []bool{true, false} {
		for name, end := range map[string]func(s *talk){
			"button":  func(s *talk) { s.Stop() },
			"interim": func(s *talk) { s.Onset(); s.Partial("Here is one. Stop.") },
			"words":   func(s *talk) { s.Onset(); s.Partial("well"); s.Final("") },
			"sounds":  func(s *talk) { s.Onset(); s.Onset(); s.Final("") },
			"error":   nil,
		} {
			t.Run(fmt.Sprint(name, over), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := converseWith(t, t.Context())
					s.aloud()
					late := make(chan error)
					s.chat = func(_ context.Context, _ string, _, emit func(string)) (string, error) {
						emit(whole)
						return whole, <-late
					}
					if v := s.listen("What is a keyboard?"); v.State != "Speaking" || v.Detail != first {
						t.Fatalf("%+v", v)
					}
					if over {
						s.later()
					}
					if end == nil {
						late <- errors.New("private data")
						s.later()
						s.heardOnly(t, "What is a keyboard?", first+"|"+unanswered(nil, true))
					} else {
						end(s)
						before := s.settled()
						late <- nil
						s.later()
						if v := s.settled(); v != before || v.State == "Speaking" {
							t.Errorf("changed from %+v to %+v", before, v)
						}
						s.heardOnly(t, "What is a keyboard?", first)
					}
					if len(s.past()) > 0 {
						t.Error(s.past())
					}
				})
			})
		}
	}
}

// Answer may keep its callbacks. They do nothing once it has returned, even while
// its answer is being read.
func TestCallbacksEndWithTheAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := converseWith(t, t.Context())
		s.aloud()
		var show, say func(string)
		s.chat = func(_ context.Context, _ string, route, emit func(string)) (string, error) {
			show, say = route, emit
			route(strings.Repeat("long", 100)) // is not shown
			return longAnswer, nil
		}
		before := s.listen("What is a keyboard?")
		if before != (Status{State: "Speaking", Transcript: "What is a keyboard?", Detail: longAnswer}) {
			t.Errorf("%+v", before)
		}
		show("late")
		say("Here is a late sentence. Another one follows.")
		if v := s.settled(); v != before {
			t.Errorf("changed to %+v", v)
		}
		s.later()
		s.heardOnly(t, "What is a keyboard?", longAnswer)
	})
}
