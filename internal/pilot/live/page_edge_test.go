package live

import (
	"context"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// The page can be there before the question is. Only the final words decide what
// happens then, and nothing starts before them.
func TestPageArrivesDuringTheQuestion(t *testing.T) {
	for _, tc := range []struct{ interim, final, calls, detail, next string }{
		{"can you", summarizeIt, "read", "The page says", "read"},
		{"", summarizeIt, "read", "The page says", "read"},
		{"", "", "", "I opened Radio.", "read"},
		{"can you", "", "", "heard something else", ""},
		{"can you", "um", "", "heard something else", ""},
		{"can you", "Can you tell me a joke?", "", "Keyboards have keys.", ""},
	} {
		for _, queued := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				s, release := opening(t, queued)
				s.Onset()
				s.Partial(tc.interim)
				release(nil)
				if v := s.settled(); v.State != "Hearing" {
					t.Errorf("%+v", v)
				}
				s.expect(t, "", "")
				s.Final(tc.final)
				if v := s.settled(); v.State != "Listening" || !strings.Contains(v.Detail, tc.detail) {
					t.Errorf("%q, %q: %+v", tc.interim, tc.final, v)
				}
				want := tc.calls
				if queued && tc.next != "" {
					want = strings.TrimSuffix("open 1, "+want, ", ")
				}
				s.expect(t, want, "")
				s.say(summarizeIt)
				s.expect(t, tc.next, "")
			})
		}
	}
}

// People interrupt a readback to ask for the next thing, and go on at once. What may
// be an echo of it still ends the open instead of waiting for the page.
func TestQuestionSoonAfterAReadback(t *testing.T) {
	for text, want := range map[string]string{
		summarizeIt:   "read",
		"Scroll down": "", // was just read aloud
		"I found two results for scroll down mice": "",
	} {
		synctest.Test(t, func(t *testing.T) {
			s := readWith(t, t.Context())
			s.aloud()
			if v := s.listen("Search for scroll down mice"); v.State != "Speaking" {
				t.Fatalf("%+v", v)
			}
			s.receive()
			ready := make(chan bool)
			s.act = func(context.Context, string) ([]string, error) { <-ready; return nil, nil }
			s.listen("Open the second result")
			time.Sleep(200 * time.Millisecond) // the reader takes a moment to end
			s.expect(t, "open 1", "")
			s.listen(text)
			s.act = nil
			ready <- true
			s.expect(t, want, "")
			s.later()
			if v := s.settled(); v.State != "Listening" || strings.Contains(v.Detail, "The page says") != (want != "") {
				t.Errorf("%+v", v)
			}
		})
	}
}

// The browser gets the hold of the turn, also for a question that waited. So a sound
// can stop it right before its input, and a noise lets it go on.
func TestNoiseHoldsThePageAction(t *testing.T) {
	for text, call := range map[string]string{summarizeIt: "read", "Scroll down": "scroll true"} {
		for _, waited := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				var s *reader
				release := func(error) {}
				if waited {
					s, release = opening(t, false)
				} else {
					s = article(t, t.Context())
				}
				before, ready, sent := s.act, make(chan bool), 0
				s.act = func(ctx context.Context, now string) ([]string, error) {
					if now != call {
						return before(ctx, now)
					}
					<-ready
					err := gate.Submit(ctx)
					if err == nil {
						sent++
					}
					return nil, err
				}
				s.say(text)
				release(nil)
				s.expect(t, call, "")
				s.Onset()
				ready <- true
				if v := s.settled(); v.State != "Hearing" || sent != 0 {
					t.Errorf("not paused: %+v %d", v, sent)
				}
				s.Final("")
				if v := s.settled(); v.State != "Listening" || !strings.HasPrefix(v.Detail, "The page says") && v.Detail != "Scrolled." || sent != 1 {
					t.Errorf("%+v %d", v, sent)
				}
				s.expect(t, "", "")
			})
		}
	}
}

// Stop, Close and words can come from several goroutines at once. Nothing is read
// after them, whichever comes first.
func TestStopAndCloseAmongPageQuestions(t *testing.T) {
	for _, queued := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			s, release := opening(t, queued)
			s.listen(summarizeIt)
			s.Onset()
			start := make(chan struct{})
			var all sync.WaitGroup
			for _, f := range []func(){
				func() { s.Partial("how much") },
				func() { s.Final("How much does it cost?") },
				s.Stop, s.Session.Close, s.Session.Close,
				func() { release(nil) },
			} {
				all.Go(func() { <-start; f() })
			}
			close(start)
			all.Wait()
			if calls, _ := s.receive(); strings.Count(calls, "read") > 1 || strings.Contains(calls, "two at once") {
				t.Error(calls)
			}
			s.heard()
			last := len(s.shown)
			s.listen(summarizeIt)
			s.expect(t, "", "")
			if s.heardOnly(t, "", ""); len(s.shown) != last {
				t.Error("still shows", s.shown[last:])
			}
		})
	}
}

// Whatever the order of events, a page is read or scrolled only if it is the last one
// that was opened and nothing has been lost or stopped since, at most once for each
// request, and never together with anything else.
func TestRandomPageEvents(t *testing.T) {
	questions := []string{summarizeIt, "How much does it cost?", "Scroll down"}
	others := []string{"", "", "um", "Stop.", "Search for mice", "Open Google", "What is a lamp?", strings.Repeat("too long ", 200)}
	reads, waited, failed := 0, 0, 0
	for seed := range int64(16) {
		synctest.Test(t, func(t *testing.T) {
			events, random := rand.New(rand.NewSource(seed)), rand.New(rand.NewSource(-seed)) // random needs s.mu
			s := readWith(t, t.Context())
			// What the browser knows, under s.mu.
			listed, opened := false, false
			asked, used := 0, 0
			forget := func() { s.mu.Lock(); listed, opened = false, false; s.mu.Unlock() }
			s.act = func(ctx context.Context, call string) ([]string, error) {
				s.mu.Lock()
				live := ctx.Err() == nil // or it is only on its way out
				switch verb, _, _ := strings.Cut(call, " "); verb {
				case "read", "scroll":
					if live && !opened && !(verb == "scroll" && listed) {
						t.Errorf("seed %d: %s without a page", seed, call)
					}
					if used++; used > asked {
						t.Errorf("seed %d: %d page actions for %d requests", seed, used, asked)
					}
					reads++
				case "open":
					if live && !listed {
						t.Errorf("seed %d: opened a forgotten result", seed)
					}
					opened = false
				default:
					listed, opened = false, false
				}
				wait, fail := time.Duration(random.Intn(6))*time.Millisecond, random.Intn(5) == 0
				s.mu.Unlock()
				time.Sleep(wait)
				err := gate.Submit(ctx)
				s.mu.Lock()
				defer s.mu.Unlock()
				if fail && err == nil {
					failed++
					listed = listed && !strings.HasPrefix(call, "read") && !strings.HasPrefix(call, "scroll")
					opened = false
					return nil, browser.ErrStale
				}
				if err == nil {
					listed = strings.HasPrefix(call, "search") || listed && strings.HasPrefix(call, "scroll")
					opened = strings.HasPrefix(call, "open") || opened
				}
				return []string{"Cable", "Radio"}, err
			}
			hearing := false
			say := func(text string) {
				if !hearing {
					s.Onset()
				}
				if events.Intn(2) == 0 {
					s.Partial(strings.SplitAfter(text+" ", " ")[0])
				}
				s.mu.Lock()
				if slices.Contains(questions, text) {
					asked++
				}
				s.mu.Unlock()
				s.Session.mu.Lock()
				was := s.Session.opening
				s.Session.mu.Unlock()
				s.Final(text)
				hearing = false
				s.Session.mu.Lock()
				if was && s.followup != nil {
					waited++
				}
				s.Session.mu.Unlock()
				if len(text) > longest || strings.HasPrefix(text, "Stop") {
					forget()
				}
			}
			pause := func(most int) { time.Sleep(time.Duration(events.Intn(most)) * time.Millisecond) }
			for range 25 {
				switch events.Intn(8) {
				case 0:
					s.Onset()
					if hearing {
						forget()
					}
					hearing = true
				case 1:
					s.Stop()
					hearing = false
					forget()
				case 2, 3:
					say(others[events.Intn(len(others))])
				case 4:
					say(questions[events.Intn(len(questions))])
				default:
					say("Search for lamps")
					time.Sleep(20 * time.Millisecond)
					say("Open the second result")
					for range 1 + events.Intn(3) {
						pause(5)
						say(questions[events.Intn(len(questions))])
					}
				}
				pause(5)
			}
			time.Sleep(50 * time.Millisecond)
			if calls, _ := s.receive(); strings.Contains(calls, "two at once") {
				t.Errorf("seed %d: %s", seed, calls)
			}
			for _, h := range s.histories {
				for _, e := range h {
					if strings.Contains(e.Question+e.Answer, "travel") || strings.Contains(e.Answer, "$49") {
						t.Errorf("seed %d: page text in the history: %+v", seed, e)
					}
				}
			}
		})
	}
	if reads < 50 || waited < 50 || failed < 25 {
		t.Error("too little happened to prove anything:", reads, waited, failed)
	} else {
		t.Log(reads, waited, failed)
	}
}
