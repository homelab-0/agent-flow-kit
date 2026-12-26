package live

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The lost words may have been a new search. So "the second result" or "wireless
// ones" can't mean the one before it, and the person learns that words were lost.
func TestLostSoundForgetsTheOldSearch(t *testing.T) {
	const lost = "I missed something"
	for _, tc := range []struct{ text, calls, asked, detail string }{
		{text: "Open the second result.", detail: "Which result?"},
		{text: "Focus on wireless ones.", detail: "What should I search for?"},
		{text: "", detail: lostReply},
		{text: "um", detail: lostReply},
		{text: "hello there", detail: "I can search"},
		{text: "search for " + strings.Repeat("very ", 300) + "long", detail: "too long"},
		{text: "Search for mice.", calls: "search mice", asked: "mice", detail: "I found 2 results for mice."},
		{text: "Open Google.", calls: "home", detail: "Google is open"},
	} {
		for _, heard := range []string{"", "search for headphones"} {
			t.Run(fmt.Sprintf("%.30s/%s", tc.text, heard), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := collect(t)
					s.listen("Search for lamps")
					s.receive()
					s.Onset()
					s.Partial(heard)
					since := len(s.shown)
					s.Onset()
					if v := s.settled(); v.State != "Hearing" || v.Transcript != "" {
						t.Errorf("%+v", v)
					}
					s.Partial(tc.text)
					s.Final(tc.text)
					if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, tc.detail) {
						t.Errorf("%+v", v)
					}
					for _, v := range s.shown[since:] { // up to the reply, also with a question
						if strings.Count(v.Detail, lost) != 1 || !strings.Contains(v.Detail, "ask again") {
							t.Errorf("%+v", v)
						}
					}
					s.expect(t, tc.calls, tc.asked)
					// It is said once, and what was forgotten stays so.
					next, want := "Open the first result", ""
					if tc.calls == "search mice" {
						want = "open 0"
					}
					if v := s.listen(next); strings.Contains(v.Detail, lost) {
						t.Errorf("%+v", v)
					}
					s.expect(t, want, "")
				})
			})
		}
	}
}

// Words that are too long to read may also have been a new search or a Stop. They
// end all work and are not shown, but the next words are a request again.
func TestUnreadableWordsForgetTheOldSearch(t *testing.T) {
	long := strings.Repeat("search for mice ", 100)
	for name, text := range map[string]string{
		"new search":     long,
		"last word":      long + "Stop.",
		"one byte over":  "Open the second result" + strings.Repeat(" ", 1003),
		"few characters": strings.Repeat("é", 513),
		"after spaces":   strings.Repeat(" ", 1024) + "Stop.",
		"hidden":         strings.Repeat("\u200b", 342), // not a space
	} {
		for stage, request := range map[string]string{"results": "", "question": "Search for desks", "search": "Search for desks", "open": "Open the first result"} {
			for _, interim := range []string{"", text} {
				t.Run(fmt.Sprintf("%s/%s/%v", name, stage, interim != ""), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						s := collect(t)
						s.listen("Search for lamps")
						var work context.Context
						late := make(chan bool, 1)
						if stage == "question" {
							s.answer = func(ctx context.Context, _ string) bool { work = ctx; return <-late }
						} else if stage != "results" {
							s.act = func(ctx context.Context, _ string) ([]string, error) {
								work = ctx
								<-late
								return []string{"Late", "Stale"}, nil
							}
						}
						if request != "" {
							s.listen(request)
						}
						s.receive()
						since := len(s.shown)
						s.Onset()
						s.Partial(interim)
						s.JoinedOnset()
						s.Final(text)
						if work != nil && work.Err() == nil {
							t.Fatal("still going on")
						}
						late <- true
						prompt := Status{State: "Listening", Detail: "That was too long. Please say it in fewer words."}
						if v := s.settled(); v != prompt {
							t.Errorf("%+v", v)
						}
						s.act = nil
						s.answer = func(_ context.Context, q string) bool { return q != "socks" }
						s.Onset()
						s.Final(strings.Repeat(" ", 1500)) // a noise, which shows the last reply again
						if v := s.settled(); v != prompt {
							t.Errorf("%+v", v)
						}
						for _, v := range s.shown[since:] {
							if v.Transcript != "" {
								t.Errorf("%+v", v)
							}
						}
						for _, turn := range []struct{ text, calls, asked, detail string }{
							{"Open the second result", "", "", "Which result?"},
							{"Focus on wireless ones", "", "", "What should I search for?"},
							{"Search for socks", "", "socks", "I didn't search."},
							{"Search for mice", "search mice", "mice", "I found 2 results for mice."},
							{"Focus on wireless ones", "search wireless mice", "wireless mice", "2 results"},
							{"Open the second result", "open 1", "", "Radio"},
						} {
							if v := s.listen(turn.text); v.State != "Listening" || !strings.Contains(v.Detail, turn.detail) {
								t.Errorf("%q: %+v", turn.text, v)
							}
							s.expect(t, turn.calls, turn.asked)
						}
					})
				})
			}
		}
	}
}

// Up to the limit, words are read. Spaces and hesitation are never too long, but
// they don't bring back what was forgotten either.
func TestLongButReadableWords(t *testing.T) {
	spaces := strings.Repeat(" ", 1500)
	for _, tc := range []struct{ text, detail string }{
		{"hello there" + spaces[:1013], "I can search"},
		{strings.Repeat("é", 512), "I can search"},
		{spaces, "I found 2 results for lamps."},
		{strings.Repeat("um ", 500), "I found 2 results for lamps."},
	} {
		synctest.Test(t, func(t *testing.T) {
			s := collect(t)
			s.listen("Search for lamps")
			s.Onset()
			s.Final(tc.text)
			if v := s.settled(); v.State != "Listening" || !strings.HasPrefix(v.Detail, tc.detail) {
				t.Errorf("%d bytes: %+v", len(tc.text), v)
			}
			s.listen("Open the second result")
			s.expect(t, "search lamps, open 1", "lamps")
		})
	}
	for name, forget := range map[string]func(s *conversation){
		"lost":    func(s *conversation) { s.Onset(); s.Onset() },
		"stopped": func(s *conversation) { s.Stop(); s.Onset() },
	} {
		synctest.Test(t, func(t *testing.T) {
			s := collect(t)
			s.listen("Search for lamps")
			s.receive()
			forget(s)
			s.Final(spaces)
			if v := s.settled(); v.Transcript != "" || v.Detail != lostReply && v.Detail != stopReply {
				t.Errorf("%s: %+v", name, v)
			}
			if v := s.listen("Open the second result"); !strings.Contains(v.Detail, "Which result?") {
				t.Errorf("%s: %+v", name, v)
			}
			s.expect(t, "", "")
		})
	}
}

// Whatever was going on is over at once, not only when the new words are known. A
// late approval or result changes nothing, and nothing is tried again.
func TestLostSoundEndsTheWork(t *testing.T) {
	for _, stage := range []string{"question", "search", "open", "home"} {
		for _, heard := range []string{"", "make that"} {
			t.Run(stage+"/"+heard, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := collect(t)
					s.listen("Search for lamps")
					s.receive()
					var work context.Context
					late := make(chan bool)
					s.act = func(ctx context.Context, _ string) ([]string, error) {
						work = ctx
						<-late
						return []string{"Late"}, nil
					}
					text := map[string]string{"search": "Search for desks", "open": "Open the first result", "home": "Open Google"}[stage]
					if stage == "question" {
						text = "Search for desks"
						s.answer = func(ctx context.Context, _ string) bool { work = ctx; return <-late }
					}
					s.listen(text)
					s.receive()
					s.Onset()
					if work.Err() != nil {
						t.Fatal("one sound ended it")
					}
					s.Partial(heard)
					s.Onset()
					if work.Err() == nil {
						t.Fatal("still going on")
					}
					before := s.settled()
					late <- true
					if v := s.settled(); v != before {
						t.Errorf("changed from %+v to %+v", before, v)
					}
					s.act, s.answer = nil, nil
					s.Final("")
					if v := s.settled(); v != (Status{State: "Listening", Detail: lostReply}) {
						t.Errorf("%+v", v)
					}
					s.listen("Focus on wireless ones")
					s.listen("Open the first result")
					s.expect(t, "", "")
					s.listen("Search for desks") // needs an approval of its own
					s.expect(t, "search desks", "desks")
				})
			})
		}
	}
}

// The words of joined sounds come together. So a noise in several parts is still
// a noise: it holds the request and then lets it go on, once.
func TestJoinedNoiseReleasesTheRequest(t *testing.T) {
	for _, stage := range []string{"question", "browser"} {
		for _, permitted := range []bool{true, false} {
			t.Run(fmt.Sprint(stage, permitted), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var refusal error
					s := collectFrom(t, gate.WithCheck(t.Context(), func() error { return refusal }))
					ready, sent := make(chan bool), 0
					if stage == "question" {
						s.answer = func(context.Context, string) bool { return <-ready }
					}
					s.act = func(ctx context.Context, _ string) ([]string, error) {
						if stage == "browser" {
							<-ready
						}
						err := gate.Submit(ctx)
						if err == nil {
							sent++
						}
						return []string{"Cable"}, err
					}
					s.listen("Search for cables")
					s.Onset()
					s.JoinedOnset()
					ready <- true
					s.JoinedOnset()
					if v := s.settled(); v.State != "Hearing" || v.Detail != "" || sent != 0 {
						t.Fatal("not paused", v, sent)
					}
					want, detail := 1, "I found 1 result for cables."
					if !permitted {
						refusal, want, detail = fmt.Errorf("private data"), 0, "I couldn't verify the results"
					}
					s.Final("")
					if v := s.settled(); v.State != "Listening" || !strings.HasPrefix(v.Detail, detail) || sent != want {
						t.Error(v, sent)
					}
					if _, asked := s.receive(); asked != "cables" {
						t.Error(asked)
					}
				})
			})
		}
	}
}

// A joined sound can go on after interim words. The final words still refer to
// the search before, and any words still take back an approval.
func TestJoinedWordsKeepTheOldSearch(t *testing.T) {
	for _, tc := range []struct{ first, second, all, calls, asked string }{
		{"open the", "second result", "Open the second result.", "open 1", ""},
		{"focus on", "wireless ones", "Focus on wireless ones.", "search wireless lamps", "wireless lamps"},
		{"search for", "mice", "Search for mice.", "search mice", "mice"},
		{"", "open the second result", "Open the second result.", "open 1", ""},
		{"search", "", "", "", ""}, // no words after all
	} {
		t.Run(tc.all, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := collect(t)
				s.listen("Search for lamps")
				s.receive()
				s.Onset()
				s.Partial(tc.first)
				s.JoinedOnset()
				s.Partial(tc.second)
				s.Final(tc.all)
				if v := s.settled(); v.State != "Listening" || strings.Contains(v.Detail, "missed") {
					t.Errorf("%+v", v)
				}
				s.expect(t, tc.calls, tc.asked)
				if tc.all == "" {
					s.listen("Open the second result")
					s.expect(t, "open 1", "")
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		s := collect(t)
		approve := make(chan bool)
		s.answer = func(context.Context, string) bool { return <-approve }
		s.listen("Search for desks")
		s.Onset()
		s.Partial("no")
		s.JoinedOnset()
		approve <- true // for a turn that the words have ended
		s.Final("")
		if v := s.settled(); !strings.Contains(v.Detail, "heard something else") {
			t.Errorf("%+v", v)
		}
		s.expect(t, "", "desks")
	})
}

// Joining says nothing about a sound that was already lost, and doesn't protect a
// joined sound from being replaced.
func TestJoinedAndReplacedSounds(t *testing.T) {
	for name, sounds := range map[string]func(s *conversation){
		"replaced, then joined":    func(s *conversation) { s.Onset(); s.Onset(); s.JoinedOnset() },
		"joined, then replaced":    func(s *conversation) { s.Onset(); s.JoinedOnset(); s.Onset() },
		"with words":               func(s *conversation) { s.Onset(); s.Partial("a"); s.JoinedOnset(); s.Partial("b"); s.Onset() },
		"joined to nothing before": func(s *conversation) { s.JoinedOnset(); s.Onset() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := collect(t)
				s.listen("Search for lamps")
				s.receive()
				sounds(s)
				s.Final("Open the second result")
				if v := s.settled(); !strings.Contains(v.Detail, "ask again") {
					t.Errorf("%+v", v)
				}
				s.expect(t, "", "")
			})
		})
	}
}

// Stop comes first. What was joined to words from before it is discarded with them.
func TestStopAmongLostAndJoinedSounds(t *testing.T) {
	const again, lost = "say it again", "I missed something"
	for name, tc := range map[string]struct {
		sounds func(s *conversation)
		final  string
		want   []string // besides stopReply
	}{
		"button, joined":      {func(s *conversation) { s.Onset(); s.Stop(); s.JoinedOnset() }, "Search for mice", []string{again}},
		"interim, joined":     {func(s *conversation) { s.Onset(); s.Partial("Stop."); s.JoinedOnset() }, "Stop. Search for mice", nil},
		"in the joined sound": {func(s *conversation) { s.Onset(); s.Partial("search for mice"); s.JoinedOnset() }, "Search for mice. Stop.", nil},
		"in the last sound":   {func(s *conversation) { s.Onset(); s.Onset() }, "Stop.", nil},
		"button, lost before": {func(s *conversation) { s.Onset(); s.Onset(); s.Stop() }, "", nil},
		"button, lost after":  {func(s *conversation) { s.Stop(); s.Onset(); s.Onset() }, "", []string{lost}},
		"both":                {func(s *conversation) { s.Stop(); s.Onset(); s.Onset() }, "Search for mice", []string{again, lost}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := collect(t)
				s.answer = func(ctx context.Context, _ string) bool { <-ctx.Done(); return true }
				s.listen("Search for lamps")
				s.receive()
				tc.sounds(s)
				s.Final(tc.final)
				v := s.settled()
				if v.State != "Interrupted" || !strings.HasPrefix(v.Detail, stopReply) || len(tc.want) == 0 && v.Detail != stopReply {
					t.Errorf("%+v", v)
				}
				for _, want := range tc.want {
					if !strings.Contains(v.Detail, want) {
						t.Errorf("no %q in %+v", want, v)
					}
				}
				s.expect(t, "", "")
			})
		})
	}
}

// Every way to stop. The next final words are discarded after each of them.
var waysToStop = map[string]func(s *conversation){
	"button":             func(s *conversation) { s.Stop() },
	"button, in a sound": func(s *conversation) { s.Onset(); s.Partial("search for headphones"); s.Stop() },
	"button, repeated":   func(s *conversation) { s.Onset(); s.Stop(); s.Stop() },
	"partial":            func(s *conversation) { s.Onset(); s.Partial("Stop.") },
	"partial, no sound":  func(s *conversation) { s.Partial("Stop.") },
	"final":              func(s *conversation) { s.Onset(); s.Final("Stop.") },
	"final, no sound":    func(s *conversation) { s.Final("Stop.") },
	"final, never mind":  func(s *conversation) { s.Onset(); s.Partial("never"); s.Final("Never mind.") },
	"final, last word":   func(s *conversation) { s.Onset(); s.Final("Open the second result stop") },
}

// The words that a Stop discards may have been a new search. So nothing can mean
// the search before it, whether or not there were any words.
func TestStopForgetsTheOldSearch(t *testing.T) {
	for name, stop := range waysToStop {
		for _, discarded := range []string{"", "um", "Search for headphones", "Open the second result", "Focus on wireless ones"} {
			for _, joined := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/%v", name, discarded, joined), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						s := collect(t)
						if v := s.listen("Search for lamps"); v.Detail != "I found 2 results for lamps." {
							t.Fatalf("%+v", v)
						}
						s.expect(t, "search lamps", "lamps")
						stop(s)
						if joined {
							s.JoinedOnset()
						} else {
							s.Onset()
						}
						s.Final(discarded)
						if v := s.settled(); v.State != "Interrupted" || !strings.HasPrefix(v.Detail, stopReply) {
							t.Errorf("%+v", v)
						}
						for _, turn := range []struct{ text, calls, asked, detail string }{
							{"Open the second result", "", "", "Which result?"},
							{"Focus on wireless ones", "", "", "What should I search for?"},
							{"Search for mice", "search mice", "mice", "I found 2 results for mice."},
							{"Focus on wireless ones", "search wireless mice", "wireless mice", "2 results"},
							{"Open the second result", "open 1", "", "Radio"},
						} {
							if v := s.listen(turn.text); v.State != "Listening" || !strings.Contains(v.Detail, turn.detail) {
								t.Errorf("%q: %+v", turn.text, v)
							}
							s.expect(t, turn.calls, turn.asked)
						}
					})
				})
			}
		}
	}
}

// An approval or a result that comes after a Stop brings nothing back.
func TestStopForgetsWorkThatEndsLate(t *testing.T) {
	for name, stop := range waysToStop {
		for stage, text := range map[string]string{"question": "Search for desks", "search": "Search for desks", "open": "Open the first result", "home": "Open Google"} {
			t.Run(name+"/"+stage, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := collect(t)
					s.listen("Search for lamps")
					var work context.Context
					late := make(chan bool)
					if stage == "question" {
						s.answer = func(ctx context.Context, _ string) bool { work = ctx; return <-late }
					} else {
						s.act = func(ctx context.Context, _ string) ([]string, error) {
							work = ctx
							<-late
							return []string{"Late", "Stale"}, nil
						}
					}
					s.listen(text)
					s.receive()
					stop(s)
					if work.Err() == nil {
						t.Fatal("still going on")
					}
					before := s.settled()
					late <- true
					if v := s.settled(); v != before || v.State != "Interrupted" {
						t.Errorf("changed from %+v to %+v", before, v)
					}
					s.act, s.answer = nil, nil
					s.Onset()
					s.Final("") // discarded
					s.listen("Focus on wireless ones")
					s.listen("Open the second result")
					s.expect(t, "", "")
					s.listen("Search for desks") // needs an approval of its own
					s.listen("Open the second result")
					s.expect(t, "search desks, open 1", "desks")
				})
			})
		}
	}
}

// Close needs no final words, and still waits for the browser.
func TestCloseDuringLostAndJoinedSounds(t *testing.T) {
	for _, joined := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := collect(t)
			returned, closed := make(chan bool), make(chan struct{})
			s.act = func(context.Context, string) ([]string, error) { <-returned; return []string{"Late"}, nil }
			s.listen("Search for lamps")
			s.Onset()
			if joined {
				s.JoinedOnset()
			} else {
				s.Onset()
			}
			go func() { s.Close(); close(closed) }()
			synctest.Wait()
			select {
			case <-closed:
				t.Error("left the browser behind")
			default:
			}
			last := len(s.shown)
			returned <- true
			<-closed
			s.JoinedOnset()
			s.Onset()
			s.Final("Search for mice")
			if s.expect(t, "search lamps", "lamps"); len(s.shown) != last {
				t.Error("still shows", s.shown[last:])
			}
		})
	}
}

// Whatever the order of events, nothing refers to a search from before a lost
// sound, and every search has an approval of its own turn.
func TestRandomLostAndJoinedSounds(t *testing.T) {
	texts := []string{"", "", "um", "Stop.", "Never mind.", "Search for lamps", "Search for desks", "Focus on wireless ones", "Open the second result", "Open the second result"}
	losses, joins, opens := 0, 0, 0
	for seed := range int64(60) {
		synctest.Test(t, func(t *testing.T) {
			events := rand.New(rand.NewSource(seed))
			s := collect(t)
			approved := map[context.Context]string{}
			known := false // a search was approved since the last loss. Needs s.mu, like approved
			s.answer = func(ctx context.Context, q string) bool {
				time.Sleep(time.Millisecond)
				s.mu.Lock()
				defer s.mu.Unlock()
				if strings.Contains(q, "wireless") && !known && ctx.Err() == nil {
					t.Errorf("seed %d: %q refers to a forgotten search", seed, q)
				}
				if ctx.Err() == nil {
					approved[ctx], known = q, true
				}
				return true
			}
			s.act = func(ctx context.Context, call string) ([]string, error) {
				s.mu.Lock()
				if q, ok := strings.CutPrefix(call, "search "); ok {
					if approved[ctx] != q {
						t.Errorf("seed %d: %q was not approved", seed, q)
					}
					delete(approved, ctx)
				} else if opens++; !known {
					t.Errorf("seed %d: opened a forgotten result", seed)
				}
				s.mu.Unlock()
				time.Sleep(time.Millisecond)
				return []string{"Cable", "Radio"}, gate.Submit(ctx)
			}
			hearing := false
			for range 80 {
				text := texts[events.Intn(len(texts))]
				switch events.Intn(8) {
				case 0, 1:
					s.Onset()
					if hearing {
						losses++
						s.mu.Lock()
						known = false
						s.mu.Unlock()
						if v := s.settled(); !strings.Contains(v.Detail, "ask again") {
							t.Errorf("seed %d: %+v", seed, v)
						}
					}
					hearing = true
				case 2:
					if hearing {
						joins++
					}
					s.JoinedOnset()
					hearing = true
				case 3:
					s.Partial(text)
					hearing = hearing && text != "Stop."
				case 7:
					if events.Intn(4) == 0 {
						s.Stop()
						hearing = false
					}
				default:
					if !hearing {
						s.Onset()
					}
					s.Final(text)
					hearing = false
				}
				time.Sleep(time.Duration(events.Intn(5)) * time.Millisecond)
			}
			// Close doesn't wait for the person, so the last question must be answered
			// before the bubble ends. The last event may only be asking it now.
			time.Sleep(20 * time.Millisecond)
			if calls, _ := s.receive(); strings.Contains(calls, "two at once") {
				t.Errorf("seed %d: %s", seed, calls)
			}
		})
	}
	if losses < 100 || joins < 100 || opens < 20 {
		t.Error("too little happened to prove anything:", losses, joins, opens)
	}
}
