package live

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// unheard has the words of sounds, the final ones last, like dropped. But some sound
// before a joined onset was over before any of its words were recognized. A word for Stop
// in the final ones can come from there.
var unheard = [][]string{
	// it does, and the one that was heard is gone
	{joins, "with wires quiet", "Search for quiet keyboards with wires"},
	{joins, "Bob stop", "How do I stop my dog Bob?"},
	{joins, "Bob stop", "Bob stop", "How do I stop my dog Bob?"},
	{joins, "Bob", "Bob stop", "Bob", "How do I stop my dog Bob?"},
	{joins, "Bob stop it please", "How do I stop my dog Bob?"},
	{joins, "mean scratch that", "What does scratch that mean?"},
	{joins, "never mind", "What does never mind mean?"},
	{joins, "or Bob or stop", "or Bob or stop Smith", "How do I stop my dog or Bob Smith?"},
	{joins, "Bob stop", "Bob stop or pause", "How do I stop or pause my dog Bob?"},
	{joins, "I stop", "Where can I stop for coffee?"},
	// blank words are none
	{"", joins, "Bob stop", "How do I stop my dog Bob?"},
	{" \n", "?!", joins, "Bob stop", "How do I stop my dog Bob?"},
	{strings.Repeat("keys are loud ", 100), joins, "Bob stop", "How do I stop my dog Bob?"},
	// what nobody heard starts with the same words
	{joins, "Bob stop", "Bob stop signs are red Bob"},
	{joins, "why do people stop", "Why do people stop at red lights or why do people"},
	{joins, "scratch that scratch that", "scratch that scratch that scratch that", "scratch that scratch that scratch that dog", "Why scratch that cat scratch that scratch that dog"},
	{joins, "never mind", "never mind", "What does never mind mean?"},
	// more sounds, before or after
	{joins, joins, "Bob stop", "How do I stop my dog Bob?"},
	{joins, "Bob stop", joins, "Smith", "How do I stop my dog Bob Smith?"},
	{joins, "my dog", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"how about this", joins, joins, "Bob stop", "How about this how do I stop my dog Bob?"},
	{"dinner is ready stop", joins, joins, "Bob", "Dinner is ready how do I stop my dog Bob?"},
	{"dinner is ready stop", joins, "how do", joins, joins, "Bob", "Dinner is ready how do I stop my dog Bob?"},
	{joins, "how do I stop my dog", joins, "Bob stop", "How do I stop my dog Bob?"},
	// These may be questions that go on. Nobody can tell, so they have to be repeated.
	{joins, "for quiet", "Search for quiet keyboards"},
	{joins, "for quiet", joins, "keyboards", "Search for quiet keyboards"},
	{joins, "for quiet", "for quiet keyboards", joins, "with wires", "Search for quiet keyboards with wires"},
	{joins, "where can I stop", "where can I", "Where can I stop for coffee?"},
	{joins, "for quiet", "for quiet keyboards", strings.Repeat("keys are loud ", 100), "Search for quiet keyboards"},
	{"where can I stop", joins, joins, "for coffee", "Where can I stop for coffee?"},
}

// partly is the same for a sound that was over when only some of its words were recognized.
var partly = [][]string{
	{"search for", joins, "with wires quiet", "Search for quiet keyboards with wires"},
	{"how", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"how do", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"how do I", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"now do", joins, "Bob stop", "Bob stop", "How do I stop my dog Bob?"},
	{"how do", joins, "Bob (STOP) it, please!", "How do I stop my dog Bob?"},
	{"what does", joins, "never mind", "What does never mind mean?"},
	{"how do", joins, "Bob stop", joins, "Smith", "How do I stop my dog Bob Smith?"},
	{"how do", joins, "my dog", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"how do I", joins, "how do I stop", "How do I stop my dog?"}, // started again
	{"why do", joins, "my dogs won't stop", "Why do people say my dogs won't stop barking?"},
	// The first sound can have ended in the Stop, and gone on.
	{"dinner is ready stop", joins, "Bob", "Dinner is ready how do I stop my dog Bob?"},
	{"dinner is ready stop", "dinner is ready how do I stop", joins, "my dog", "Dinner is ready how do I stop my dog?"},
	{"dinner is ready stop", joins, "a film pause", "dinner is ready how do I stop a film pause", joins, "button", "Dinner is ready how do I stop a film pause button?"},
	{"dinner", joins, "is ready stop", "dinner is ready stop", joins, "Bob", "Dinner is ready how do I stop my dog Bob?"},
	// These may be questions that go on, too.
	{joins, "why", joins, "my dogs won't stop", "Why my dogs won't stop barking?"},
	{"where can", joins, "I stop", "Where can I stop for coffee?"},
	{"search", joins, "for quiet", "Search for quiet keyboards"},
	{"how do I stop", joins, "a dog that won't stop", joins, "barking", "How do I stop a dog that won't stop barking?"},
}

// A Stop that was heard counts if the final words only seem to have it, because it can be
// from a sound that nobody has seen all words of. That is so whether or not the final
// words come as interim ones first. Said again on their own, they are a request.
func TestUnheardStop(t *testing.T) {
	for _, words := range slices.Concat(unheard, partly) {
		final := words[len(words)-1]
		for _, echoed := range []bool{true, false} {
			for _, over := range []bool{false, true} {
				about := fmt.Sprintf("%.200q, echoed %v, over %v", words, echoed, over)
				alone(t, about, func(t *testing.T) {
					if !mayStop(final) || closes(final) || slices.ContainsFunc(words, clearStop) {
						t.Fatal("proves nothing here")
					}
					unlike(t, final) // or it is refused as an echo
					s := resting(t, over)
					s.Onset()
					s.window(t, true)
					before, last := words[:len(words)-1], final
					if !echoed {
						before, last = before[:len(before)-1], before[len(before)-1]
					}
					s.interim(before...)
					s.startsNothing(t, about, last, final)
					s.listen(final)
					if s.started() == "" {
						t.Error("not a request on its own")
					}
				})
			}
		}
	}
}

// The newest sound may have no interim words at all. Then it can have been the one with
// the words that seem to go on.
func TestUnheardNewestWords(t *testing.T) {
	for first, final := range map[string]string{
		"dinner is ready stop": "Dinner is ready how do I stop my dog?",
		"where can I stop":     "Where can I stop for coffee?",
	} {
		alone(t, first, func(t *testing.T) {
			s := resting(t, true)
			s.Onset()
			s.Partial(first)
			s.JoinedOnset()
			s.Final(final)
			if v := s.settled(); v != (Status{State: "Listening", Transcript: final, Detail: echoReply}) || !s.idle() {
				t.Errorf("%+v", v)
			}
			s.quiet(t, final)
		})
	}
}

// If the words of the newest sound go on after the Stop, and the final ones end like
// that, it was none, whatever came before. Without a Stop at the end, nothing changes.
func TestUnheardWordsThatGoOn(t *testing.T) {
	for _, words := range [][]string{
		{joins, "with wires", "Search for quiet keyboards with wires"},
		{joins, "Bob", "How do I stop my dog Bob?"},
		{joins, joins, "Bob", "How do I stop my dog Bob?"},
		{joins, "my dog", joins, "Bob", "How do I stop my dog Bob?"},
		{joins, "wool socks", "Search for wool socks"},
		{joins, "Search for wool socks"},
		{joins, "for quiet", "for quiet keyboards", "Search for quiet keyboards"},
		{joins, "for quiet", "for quiet", "for quiet keys", "for quiet keyboards", "Search for quiet keyboards"},
		// a short pause, so that all words come between
		{joins, "for quiet", "search for quiet", "for quiet keyboards", "Search for quiet keyboards"},
		{joins, "for quiet", "for quiet keyboards", "search for quiet keyboards", "search for quiet keyboards with wires", "Search for quiet keyboards with wires"},
		{joins, "for quiet", "for quiet keyboards", "search for quiet keyboards", "for quiet keyboards with wires", "Search for quiet keyboards with wires"},
		{joins, "that won't stop", "that won't stop barking", "How do I stop a dog that won't stop barking?"},
		// the sound before was only a noise
		{joins, "where can I stop", "where can I stop for", "Where can I stop for coffee?"},
		{joins, "search for quiet", "Search for quiet keyboards"},
		{"", joins, "search for quiet", "Search for quiet keyboards"},
		{joins, "how do I ｓｔｏｐ", "How do I st\u200bop (a dog)?"},
		{joins, "how do I stop", "how do I stop a dog that won't stop", "How do I stop a dog that won't stop barking?"},
		// the sound before was seen in part, or as a whole
		{"search", joins, "for quiet", "for quiet keyboards", "Search for quiet keyboards"},
		{"how", joins, "I stop", "I stop my dog", "How do I stop my dog?"},
		{"how do I stop", joins, "a dog that won't stop", "How do I stop a dog (that won’t stop) barking?"},
		{"search", joins, "for quiet", "search for quiet", joins, "keyboards", "Search for quiet keyboards"},
		{"how", joins, "do I", "how do I", joins, "make dogs that won't stop", "How do I make dogs that won't stop barking?"},
		{"how do I stop", "how do I stop or pause", joins, "a film", "How do I stop or pause a film?"},
	} {
		final := words[len(words)-1]
		for _, echoed := range []bool{true, false} {
			for _, over := range []bool{false, true} {
				alone(t, fmt.Sprintf("%q, echoed %v, over %v", words, echoed, over), func(t *testing.T) {
					s := resting(t, over)
					s.later()
					s.listen(final)
					want := s.started()
					if want == "" {
						t.Fatal("proves nothing here")
					}
					s = resting(t, over)
					s.Onset()
					s.window(t, true)
					s.interim(words[:len(words)-1]...)
					if echoed {
						s.Partial(final)
					}
					s.Final(final)
					s.later()
					if got := s.started(); got != want {
						t.Errorf("started %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// A click, an answer or an approval that is under way when somebody says Stop is taken
// back, however late the first words are. Without a Stop, a question about the page still
// waits for it.
func TestUnheardStopEndsPendingWork(t *testing.T) {
	const about, wires, dog = "What does it say about quiet mode?", "Search for quiet keyboards with wires", "How do I stop my dog Bob?"
	for _, tc := range []struct {
		words []string
		opens bool
	}{
		{words: []string{joins, "mode quiet", about}},
		{words: []string{joins, "with wires quiet", wires}},
		{words: []string{joins, "Bob stop", dog}},
		{words: []string{"what does", joins, "mode quiet", about}},
		{words: []string{"search for", joins, "with wires quiet", wires}},
		{words: []string{"how do", joins, "Bob stop", dog}},
		{words: []string{joins, "about quiet", "about quiet mode", about}, opens: true},
		{words: []string{"what does it say", joins, "about quiet", "about quiet mode", about}, opens: true},
		{words: []string{joins, "mode", about}, opens: true},
	} {
		final := tc.words[len(tc.words)-1]
		for pending, request := range map[string]string{"click": "Open the second result", "chat": "Where do cats sleep?", "approval": "Search for wool socks"} {
			if tc.opens && pending != "click" {
				continue // any words end those
			}
			for _, echoed := range []bool{true, false} {
				alone(t, fmt.Sprintf("%s, %q, echoed %v", pending, tc.words, echoed), func(t *testing.T) {
					s := readWith(t, t.Context())
					s.say("Search for lamps")
					s.receive()
					s.heard()
					ready, done := make(chan struct{}), 0
					var turn context.Context
					finish := func(ctx context.Context) error {
						turn = ctx
						<-ready
						err := gate.Submit(ctx)
						if err == nil {
							done++
						}
						return err
					}
					s.act = func(ctx context.Context, _ string) ([]string, error) { return nil, finish(ctx) }
					s.chat = func(ctx context.Context, _ string, _, _ func(string)) (string, error) { return "Late.", finish(ctx) }
					s.answer = func(ctx context.Context, _ string) bool { finish(ctx); return true } // however late
					s.listen(request)                                                                // the results have just been read aloud
					if turn == nil {
						t.Fatal("not under way")
					}
					s.started()
					s.Onset()
					s.window(t, true)
					before, last := tc.words[:len(tc.words)-1], final
					if !echoed {
						before, last = before[:len(before)-1], before[len(before)-1]
					}
					s.interim(before...)
					close(ready)
					synctest.Wait()
					if done != 0 {
						t.Fatal("went on before the final words")
					}
					if tc.opens {
						s.Partial(last)
						if s.Final(final); s.settled().State != "Listening" || done != 1 {
							t.Errorf("done %d times", done)
						}
						return
					}
					s.startsNothing(t, pending, last, final)
					if done != 0 || turn.Err() == nil {
						t.Errorf("done %d times, %v", done, turn.Err())
					}
				})
			}
		}
	}
}

// What nobody heard is only about its own sound. A fresh onset forgets it, and so does
// Close. Until then, no words are kept but the ones for Stop.
func TestUnheardWordsAreForgotten(t *testing.T) {
	const question = "How do I stop my dog?"
	for name, end := range map[string]func(s *talk){
		"refused": func(s *talk) { s.Final(question) },
		"noise":   func(s *talk) { s.Final("") },
		"lost":    func(*talk) {},
		"button":  func(s *talk) { s.Stop(); s.Final(question) },
	} {
		alone(t, name, func(t *testing.T) {
			s := resting(t, true)
			s.Onset()
			s.interim(joins, "Bob stop", joins, "Smith stop")
			end(s)
			if got := s.started(); got != "" {
				t.Fatalf("started %q", got)
			}
			s.Onset()
			s.window(t, true)
			s.interim("how do I stop", question)
			s.Final(question)
			if got := s.started(); got != question {
				t.Errorf("started %q", got)
			}
		})
	}
	alone(t, "close", func(t *testing.T) {
		s := resting(t, true)
		s.Onset()
		for i := range 500 {
			s.interim(joins, "for quiet", fmt.Sprint("for quiet keyboards ", i), "how do I be quiet", "Bob stop")
		}
		if kept := fmt.Sprintf("%+v", s.halts); len(kept) > 500 || strings.Contains(kept, "keyboards") || strings.Contains(kept, "Bob") {
			t.Errorf("keeps %.1000s", kept)
		}
		s.Close()
		if !reflect.DeepEqual(s.halts, halts{}) {
			t.Errorf("keeps %+v", s.halts)
		}
	})
}

// A clear Stop counts at once, and long after a readback only the final words do.
func TestUnheardWordsOtherwise(t *testing.T) {
	for _, first := range []string{"", "how do"} {
		alone(t, "clear, "+first, func(t *testing.T) {
			s := resting(t, false)
			s.Onset()
			s.interim(first, joins, "stop")
			if v := s.settled(); v.State != "Interrupted" || !s.idle() {
				t.Errorf("%+v", v)
			}
			s.Final("How do I stop?")
			s.quiet(t, "clear")
		})
	}
	alone(t, "later", func(t *testing.T) {
		s := resting(t, true)
		s.later()
		s.Onset()
		s.window(t, false)
		s.interim("how do", joins, "Bob stop", "How do I stop my dog Bob?")
		s.Final("How do I stop my dog Bob?")
		if got := s.started(); got != "How do I stop my dog Bob?" {
			t.Errorf("started %q", got)
		}
	})
}

// The first words of every request come too late, right after a readback or not. It is
// carried out all the same.
func TestFiveTurnsWithLateWords(t *testing.T) {
	const query, wireless = "the best mechanical keyboards", "the best wireless mechanical keyboards"
	for _, soon := range []bool{false, true} {
		alone(t, fmt.Sprint("soon ", soon), func(t *testing.T) {
			s := readWith(t, t.Context())
			for _, turn := range []struct {
				words                       []string
				calls, asked, state, detail string
			}{
				{[]string{"mechanical", "mechanical keyboards", "Hey ESC, open Google and search for the best mechanical keyboards."}, "search " + query, query, "Listening", "2 results"},
				{[]string{"on wireless", "on wireless ones", "Actually, focus on wireless ones."}, "search " + wireless, wireless, "Listening", "2 results"},
				{[]string{"second", "second result", "Open the second result."}, "open 1", "", "Listening", "Radio"},
				{[]string{"this for me", "Can you summarize this for me?"}, "read", "", "Listening", "keyboard"},
				{[]string{"Stop."}, "", "", "Interrupted", stopReply},
			} {
				if !soon {
					s.later()
				}
				s.Onset()
				s.JoinedOnset()
				s.interim(turn.words...)
				s.Final(turn.words[len(turn.words)-1])
				if v := s.settled(); v.State != turn.state || !strings.Contains(v.Detail, turn.detail) {
					t.Errorf("%q: %+v", turn.words, v)
				}
				s.expect(t, turn.calls, turn.asked)
			}
		})
	}
}

// Whatever was said before, however much of it was recognized in time, and wherever a Stop comes
// after that: if the final words lack it, nothing starts.
func TestRandomUnheardStops(t *testing.T) {
	stops := []string{"stop", "cancel", "abort", "pause", "quiet", "be quiet", "never mind", "forget it", "scratch that"}
	others := []string{"search", "for", "keyboards", "where", "do", "cats", "my", "second", "result", "what", "it", "says", "about", "Bob"}
	refused := 0
	for seed := range int64(1200) {
		random := rand.New(rand.NewSource(seed))
		say := func(n int) (said []string) {
			for range n {
				from := others
				if random.Intn(3) == 0 {
					from = stops
				}
				said = append(said, from[random.Intn(len(from))])
			}
			return said
		}
		unseen, before, after := say(1+random.Intn(7)), say(1+random.Intn(3)), say(random.Intn(3))
		lost := stops[random.Intn(len(stops))]
		unseen = append(unseen, lost, others[random.Intn(len(others))])
		heard := append(slices.Clone(before), lost)
		words := []string{joins, strings.Join(heard, " ")}
		if seed%3 > 0 { // some of the first words came in time
			words = append([]string{strings.Join(unseen[:1+random.Intn(len(unseen))], " ")}, words...)
		}
		for i := range after {
			words = append(words, strings.Join(slices.Concat(heard, after[:i+1]), " "))
		}
		final := strings.Join(slices.Concat(unseen, before, after), " ")
		if slices.ContainsFunc(append(words, final), clearStop) || parse(final, "").op == stop {
			continue // ends everything as it is
		}
		about := fmt.Sprintf("seed %d, %q then %q", seed, words, final)
		alone(t, fmt.Sprint(seed), func(t *testing.T) {
			s := resting(t, seed%2 == 0)
			s.Onset()
			if seed%4 < 2 {
				s.interim(words...)
				s.startsNothing(t, about, final, final)
			} else {
				s.interim(words[:len(words)-1]...)
				s.startsNothing(t, about, words[len(words)-1], final)
			}
		})
		refused++
	}
	if refused < 100 {
		t.Error("too little happened to prove anything:", refused)
	}
}
