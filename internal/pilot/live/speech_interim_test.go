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

// joins stands for a joined onset among the interim words of a sound.
const joins = "+"

const boring = "well this is boring stop" // ends in what may be a Stop, but not a clear one

// interim passes on what comes before the final words of a sound. The voice listener
// also sends those as interim words first, right before the same final ones. So every
// sequence here ends with them, and the test then calls Final with the same text.
func (f *talk) interim(words ...string) {
	for _, text := range words {
		if text == joins {
			f.JoinedOnset()
		} else {
			f.Partial(text)
		}
	}
}

// window fails unless the sound being heard can, or can't, be from a readback.
func (f *talk) window(t *testing.T, want bool) {
	t.Helper()
	f.Session.mu.Lock()
	defer f.Session.mu.Unlock()
	if got := len(f.reference) > 0; got != want {
		t.Fatalf("may be an echo: %v, want %v", got, want)
	}
}

// A Stop at the end of any interim words counts until the sound is over, even if later
// ones lack it. A joined sound is the same one.
func TestEarlierInterimStop(t *testing.T) {
	long := strings.Repeat("keys are loud ", 70)
	for _, words := range [][]string{
		{boring, "well this is boring"},
		{boring, "well this is", "well this is boring", "well this is boring today"},
		{"well", boring, "well this is boring"},
		{"I have heard enough be quiet", "What is the capital of France?"},
		{"dinner is ready never mind", "Where is dinner ready?"},
		{"search for wool socks pause", "Search for wool socks"},
		{"focus on wireless ones pause", "Focus on wireless ones"},
		{"dinner is ready cancel", "Open the second result"},
		{"dinner is ready stop", "Open Google"},
		{"dinner is ready stop", "Search for"},
		{"otters sleep in the water stop", "otters sleep in the water"}, // an echo, but maybe not only
		{boring, joins, "Bob is here", "well this is boring Bob is here"},
		{boring, joins, joins, "Bob is here", "well this is boring Bob is here"},
		{"dinner is ready pause", "dinner is ready", joins, "open the second result", "Open the second result"},
		{"well", joins, "this is boring stop", "well this is boring"},
		{long + "stop", "Why are keyboards loud?"},
		{"dinner is ready stop", long + long, "Why are keyboards loud?"},
	} {
		final := words[len(words)-1]
		for _, over := range []bool{false, true} {
			about := fmt.Sprintf("%.200q, over %v", words, over)
			alone(t, about, func(t *testing.T) {
				for _, text := range words {
					if clearStop(text) {
						t.Fatalf("%q is a clear Stop", text)
					}
				}
				if mayStop(final) {
					t.Fatalf("%q still has the Stop", final)
				}
				s := resting(t, over)
				s.Onset()
				s.window(t, true)
				s.interim(words[:len(words)-1]...)
				s.startsNothing(t, about, final, final)
				s.listen("Open the second result")
				s.expect(t, "open 1", "")
			})
		}
	}
}

// If the final words go on after the Stop, it was none. An echo without one still lets
// the readback go on.
func TestInterimStopThatGoesOn(t *testing.T) {
	for _, tc := range []struct {
		words                  []string
		calls, asked, question string
	}{
		{words: []string{"where can I stop", "where can I stop for", "Where can I stop for coffee?"}, question: "Where can I stop for coffee?"},
		{words: []string{"where can I stop", joins, "for coffee", "Where can I stop for coffee?"}, question: "Where can I stop for coffee?"},
		{words: []string{"how do I pause", "How do I pause a download?"}, question: "How do I pause a download?"},
		{[]string{"search for quiet", "Search for quiet keyboards"}, "search quiet keyboards", "quiet keyboards", ""},
		{[]string{"search for pause", joins, "buttons", "Search for pause buttons"}, "search pause buttons", "pause buttons", ""},
	} {
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprint(tc.words, over), func(t *testing.T) {
				s := resting(t, over)
				s.Onset()
				s.window(t, true)
				s.interim(tc.words...)
				s.Final(tc.words[len(tc.words)-1])
				s.later()
				s.expect(t, tc.calls, tc.asked)
				if questions, _ := s.heard(); questions != tc.question {
					t.Errorf("answered %q", questions)
				}
			})
		}
	}
	alone(t, "echo", func(t *testing.T) {
		s := resting(t, false)
		before := s.settled()
		s.Onset()
		s.interim("otters sleep", joins, "in the water", "otters sleep in the water")
		s.Final("otters sleep in the water")
		if v := s.settled(); v != before {
			t.Errorf("%+v, want %+v", v, before)
		}
		s.later()
		if v := s.settled(); v.State != "Listening" || v.Detail != otters {
			t.Errorf("not read to the end: %+v", v)
		}
	})
}

// A possible Stop is only about its own sound, however that ends. The next one can come
// so soon that it may be an echo too.
func TestInterimStopOfAnotherSound(t *testing.T) {
	for name, tc := range map[string]struct {
		end   func(s *talk)
		onset func(s *talk) // of the next sound
	}{
		"refused":         {end: func(s *talk) { s.interim("well"); s.Final("well") }},
		"refused, joined": {end: func(s *talk) { s.interim("well"); s.Final("well") }, onset: (*talk).JoinedOnset},
		"noise":           {end: func(s *talk) { s.Final("") }},
		"hesitation":      {end: func(s *talk) { s.interim("um"); s.Final("um") }},
		"too long":        {end: func(s *talk) { s.Final(strings.Repeat("keys are loud ", 100)) }},
		"lost":            {end: func(*talk) {}},
		"lost, joined":    {end: func(s *talk) { s.Onset() }, onset: (*talk).JoinedOnset},
		"button":          {end: func(s *talk) { s.Stop(); s.Final("well") }},
		"clear":           {end: func(s *talk) { s.interim("well. Stop."); s.Final("well. Stop.") }},
		"clear, joined":   {end: func(s *talk) { s.interim("well. Stop."); s.Final("well") }, onset: (*talk).JoinedOnset},
	} {
		for _, over := range []bool{false, true} {
			for text, want := range map[string][3]string{
				"Why are keyboards loud?": {"", "", "Why are keyboards loud?"},
				"Search for wool socks":   {"search wool socks", "wool socks", ""},
			} {
				alone(t, fmt.Sprint(name, over, text), func(t *testing.T) {
					s := resting(t, over)
					s.Onset()
					s.interim(boring)
					tc.end(s)
					if calls, asked := s.receive(); calls+asked != "" {
						t.Fatalf("called %q, asked %q", calls, asked)
					}
					s.heardOnly(t, "", "")
					if tc.onset != nil {
						tc.onset(s)
					} else {
						s.Onset()
					}
					s.window(t, true)
					s.interim(text)
					s.Final(text)
					s.later()
					s.expect(t, want[0], want[1])
					if questions, _ := s.heard(); questions != want[2] {
						t.Errorf("answered %q, want %q", questions, want[2])
					}
				})
			}
		}
	}
}

// Without a readback just before, interim words that change mean only what the final
// ones do. Nor is there a Stop in the middle of interim words, or in ones that are too
// long to read.
func TestInterimStopThatDoesNotCount(t *testing.T) {
	for _, tc := range []struct {
		interim, text          string
		late                   bool
		calls, asked, question string
	}{
		{boring, "well this is boring", true, "", "", "well this is boring"},
		{"search for wool socks pause", "Search for wool socks", true, "search wool socks", "wool socks", ""},
		{"why did my train stop at noon", "Why did my train shop at noon?", false, "", "", "Why did my train shop at noon?"},
		{strings.Repeat("keys are loud ", 100) + "stop", "Why are keyboards loud?", false, "", "", "Why are keyboards loud?"},
	} {
		alone(t, tc.text, func(t *testing.T) {
			s := resting(t, true)
			if tc.late {
				s.later()
			}
			s.Onset()
			s.window(t, !tc.late)
			s.interim(tc.interim, tc.text)
			s.Final(tc.text)
			s.later()
			s.expect(t, tc.calls, tc.asked)
			if questions, _ := s.heard(); questions != tc.question {
				t.Errorf("answered %q", questions)
			}
		})
	}
}

// While a result is opening, a question about it can be misheard at first as one that
// ends in a Stop. Right after a readback, that takes the open back, and the person has to
// ask again. The alternative is to click after somebody has said Stop. Later, and
// without such a word, the question waits for the page.
func TestInterimStopEndsAPendingOpen(t *testing.T) {
	const misheard, price = "what does it say about pause", "What does it say about the price?"
	for name, tc := range map[string]struct {
		wait  time.Duration
		words []string
		opens bool
	}{
		"soon":           {words: []string{misheard, price}},
		"soon, joined":   {words: []string{misheard, joins, "the price", price}},
		"soon, a remark": {words: []string{boring, price}},
		"soon, no stop":  {words: []string{"what does it say", price}, opens: true},
		"later":          {wait: time.Minute, words: []string{misheard, price}, opens: true},
	} {
		alone(t, name, func(t *testing.T) {
			s := readWith(t, t.Context())
			s.say("Search for lamps")
			ready, clicks := make(chan struct{}), 0
			var turn context.Context
			s.act = func(ctx context.Context, call string) ([]string, error) {
				if call != "open 1" {
					return nil, gate.Submit(ctx)
				}
				turn = ctx
				<-ready
				err := gate.Submit(ctx)
				if err == nil {
					clicks++
				}
				return nil, err
			}
			s.receive()
			s.listen("Open the second result") // the results have just been read aloud
			s.expect(t, "open 1", "")
			s.heard()
			time.Sleep(tc.wait)
			s.Onset()
			s.window(t, tc.wait == 0)
			s.interim(tc.words...)
			close(ready) // the click is due while the sound is still being heard
			synctest.Wait()
			if clicks != 0 || turn.Err() != nil {
				t.Fatalf("before the final words: %d clicks, %v", clicks, turn.Err())
			}
			s.Final(price)
			v := s.settled()
			if tc.opens {
				s.expect(t, "read", "")
				if clicks != 1 || !strings.Contains(v.Detail, "$49") {
					t.Errorf("%d clicks, %+v", clicks, v)
				}
				return
			}
			if want := (Status{State: "Listening", Transcript: price, Detail: echoReply}); v != want || clicks != 0 || turn.Err() == nil {
				t.Errorf("%d clicks, %v, %+v", clicks, turn.Err(), v)
			}
			s.quiet(t, name)
			if v := s.say("Open the second result"); v.Detail != "I opened Radio." || clicks != 1 {
				t.Errorf("asked again: %d clicks, %+v", clicks, v)
			}
			s.say(price)
			s.expect(t, "open 1, read", "")
		})
	}
}
