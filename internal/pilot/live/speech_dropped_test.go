package live

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	gate "github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// started returns everything that was begun since the last time.
func (f *talk) started() string {
	calls, asked := f.receive()
	questions, _ := f.heard()
	return strings.Trim(fmt.Sprintf("%s; %s; %s", calls, asked, questions), "; ")
}

// dropped has the words of sounds, the final ones last. Those have a word for Stop, but
// not the one that some interim words ended in, or not as often as it was heard.
var dropped = [][]string{
	// another word
	{"search for quiet keyboards stop", "Search for quiet keyboards"},
	{"search for quiet keyboards", joins, "never mind", "Search for quiet keyboards"},
	{"how do I pause a download cancel", "How do I pause a download?"},
	{"how do I pause", "how do I pause a download abort", "How do I pause a download?"}, // one of two goes on
	{"search for quiet keyboards stop", "search for quiet keyboards", "search for quiet keyboards with wires", "Search for quiet keyboards with wires"},
	{"search for quiet keyboards stop", joins, "with wires", "Search for quiet keyboards with wires"},
	{"search for quiet keyboards stop", joins, joins, "with wires", "Search for quiet keyboards with wires"},
	{"what do dogs hear be quiet", "What do quiet dogs hear?"},
	{"dinner is ready cancel", joins, "how do I pause", "Dinner is ready how do I pause a download?"},
	// the same word, before or after the one that was dropped
	{"how do I stop my dog stop", "How do I stop my dog?"},
	{"how do I stop my dog stop it please", "How do I stop my dog?"},
	{"search for quiet keyboards quiet", "Search for quiet keyboards"},
	{"why do people stop or pause or stop at red lights stop", "Why do people stop or pause or stop at red lights?"},
	{"how do I stop my dog", joins, "Bob stop", "How do I stop my dog Bob?"},
	{"how do I stop my dog", joins, "Bob", joins, "Smith stop", "How do I stop my dog Bob Smith?"},
	{"how do I stop my dog", joins, "or stop Bob", joins, "Smith stop", "How do I stop my dog or stop Bob Smith?"},
	{"why do people stop stop", "Why do people stop at red lights?"},
	{"dinner is ready stop", "dinner is ready stop how do I stop my dog", "Dinner is ready how do I stop my dog?"},
	{"dinner is ready stop", joins, "how do I stop my dog", "Dinner is ready how do I stop my dog?"},
	{"dinner is ready stop", joins, "now do I", "how do I stop my dog", "Dinner is ready how do I stop my dog?"},
	{"dinner is ready stop", joins, "how do I", "How do I stop my dog?"}, // nothing is left of the first sound
	{"dinner is ready stop", joins, "How do I stop my dog?"},
	// more than one word
	{"what does never mind mean forget it", "What does never mind mean?"},
	{"what does never mind mean nevermind", "What does never mind mean?"},
	{"what does forget it mean forget it", "What does forget it mean?"},
	{"what does forget it mean forget about that", "What does forget it mean?"},
	{"what does scratch that mean", joins, "scratch that", "What does scratch that mean?"},
	{"what does scratch that mean pause it", "What does scratch that mean?"},
	// punctuation and what the recognizer may add
	{"How do I pause a download (CANCEL)", "How do I pause a download?"},
	{"how do I pause a download, can\u200bcel um", "How do I pause a download?"},
	{"how do I pause a download ｃａｎｃｅｌ", "How do I pause a download?"},
	{"what does never, mind mean “never-mind”", "What does never mind mean?"},
}

// Another word for Stop in the final words, or another use of the same one, doesn't make
// up for one that they lack. Said again on their own, the same words are a request.
func TestDroppedStop(t *testing.T) {
	for _, words := range dropped {
		final := words[len(words)-1]
		for _, over := range []bool{false, true} {
			about := fmt.Sprintf("%q, over %v", words, over)
			alone(t, about, func(t *testing.T) {
				if !mayStop(final) || closes(final) || slices.ContainsFunc(words, clearStop) {
					t.Fatal("proves nothing here")
				}
				unlike(t, final) // or it is refused as an echo
				s := resting(t, over)
				s.Onset()
				s.window(t, true)
				s.interim(words[:len(words)-1]...)
				s.startsNothing(t, about, final, final)
				s.listen(final)
				if s.started() == "" {
					t.Error("not a request on its own")
				}
			})
		}
	}
}

// The listener always sends the final words as interim ones too. Even without that, the
// ones of a joined sound count along with those before it.
func TestDroppedStopOfTheNewestWords(t *testing.T) {
	alone(t, "joined", func(t *testing.T) {
		s := resting(t, true)
		s.Onset()
		s.interim("how do I stop my dog", joins)
		s.startsNothing(t, "joined", "Bob stop", "How do I stop my dog Bob?")
	})
}

// If the final words have everything that was heard, and go on after it, there was no
// Stop. They start whatever they do without a readback.
func TestStopWordsThatGoOn(t *testing.T) {
	for _, words := range [][]string{
		{"where can I stop", joins, "for", "for coffee", "Where can I stop for coffee?"},
		{"search for quiet", "Search for quiet keyboards"},
		{"search for quiet", joins, "keyboards", "Search for quiet keyboards"},
		{"how can I be quiet", "How can I be quiet at night?"},
		{"how do I cancel", "how do I cancel or pause", "How do I cancel or pause a download?"},
		{"how do I stop", "how do I stop a dog that won't stop", "How do I stop a dog that won't stop barking?"},
		{"how do I stop", joins, "a dog that won't stop", "How do I stop a dog that won't stop barking?"},
		{"how do I stop a dog", joins, "that won't stop", "How do I stop a dog that won't stop barking?"},
		{"what does never mind", "What does nevermind mean?"},
		{"what does nevermind", "What does “never mind” mean?"},
		{"what does forget it", joins, "mean", "What does FORGET IT mean?"},
		{"what does scratch that", "What does scratch-that mean?"},
		{"how do I ｓｔｏｐ", "How do I st\u200bop (a dog)?"},
		{"where can I shop", "where can I stop", "where can I", "Where can I stop for coffee?"},
	} {
		final := words[len(words)-1]
		for _, over := range []bool{false, true} {
			alone(t, fmt.Sprintf("%q, over %v", words, over), func(t *testing.T) {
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
				s.interim(words...)
				s.Final(final)
				s.later()
				if got := s.started(); got != want {
					t.Errorf("started %q, want %q", got, want)
				}
			})
		}
	}
}

// What was heard of Stop is only about its own sound, however often the next one has the
// same words. A joined onset after the final words starts a new sound too.
func TestDroppedStopOfAnotherSound(t *testing.T) {
	const question = "How do I stop my dog?"
	for name, end := range map[string]func(s *talk){
		"refused":       func(s *talk) { s.interim(question); s.Final(question) },
		"noise":         func(s *talk) { s.Final("") },
		"lost":          func(s *talk) { s.Onset() },
		"joined, noise": func(s *talk) { s.JoinedOnset(); s.Final("") },
		"button":        func(s *talk) { s.Stop(); s.Final(question) },
	} {
		for _, joined := range []bool{false, true} {
			alone(t, fmt.Sprintf("%s, joined %v", name, joined), func(t *testing.T) {
				s := resting(t, true)
				s.Onset()
				s.interim("how do I stop my dog stop")
				end(s)
				if got := s.started(); got != "" {
					t.Fatalf("started %q", got)
				}
				s.onset(joined)
				s.window(t, true)
				s.interim("how do I stop", question)
				s.Final(question)
				if got := s.started(); got != question {
					t.Errorf("started %q", got)
				}
			})
		}
	}
}

// Work that is under way when somebody says Stop doesn't go on, nor does anything start
// in its place, because the final words have another word for Stop. Without a Stop, a
// question about the page still waits for it.
func TestDroppedStopEndsPendingWork(t *testing.T) {
	const about = "What does it say about quiet mode?"
	for _, tc := range []struct {
		words []string
		opens bool
	}{
		{words: []string{"what does it say about quiet mode stop", about}},
		{words: []string{"what does it say about quiet mode", joins, "forget it", about}},
		{words: []string{"what does it say be quiet", about}},
		{words: []string{"what does it say about quiet mode quiet", about}},
		{words: []string{"what does it say about quiet", about}, opens: true},
		{words: []string{"what does it say about quiet", joins, "mode", about}, opens: true},
	} {
		final := tc.words[len(tc.words)-1]
		for pending, request := range map[string]string{"click": "Open the second result", "chat": "Where do cats sleep?", "approval": "Search for wool socks"} {
			if tc.opens && pending != "click" {
				continue // any words end those
			}
			alone(t, fmt.Sprintf("%s, %q", pending, tc.words), func(t *testing.T) {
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
				// The results have just been read aloud.
				s.listen(request)
				if turn == nil {
					t.Fatal("not under way")
				}
				s.started()
				s.Onset()
				s.window(t, true)
				s.interim(tc.words...)
				close(ready)
				synctest.Wait()
				if done != 0 {
					t.Fatal("went on before the final words")
				}
				if tc.opens {
					if s.Final(final); s.settled().State != "Listening" || done != 1 {
						t.Errorf("done %d times", done)
					}
					return
				}
				s.startsNothing(t, pending, final, final)
				if done != 0 || turn.Err() == nil {
					t.Errorf("done %d times, %v", done, turn.Err())
				}
			})
		}
	}
}

// Whatever a person says, however it is split into sounds, and wherever interim words
// happen to end: if the final ones lack a single Stop that some of those ended in, nothing
// starts.
func TestRandomDroppedStops(t *testing.T) {
	stops := []string{"stop", "cancel", "abort", "pause", "quiet", "be quiet", "never mind", "forget it", "forget about that", "scratch that"}
	others := []string{"search", "for", "keyboards", "where", "do", "cats", "open", "my", "second", "result", "what", "it", "says", "about", "Bob"}
	refused := 0
	for seed := range int64(400) {
		random := rand.New(rand.NewSource(seed))
		var said []string
		for range 3 + random.Intn(8) {
			from := others
			if random.Intn(3) == 0 {
				from = stops
			}
			said = append(said, from[random.Intn(len(from))])
		}
		lost := random.Intn(len(said)) // where the Stop is
		said[lost] = stops[random.Intn(len(stops))]
		final := strings.Join(slices.Delete(slices.Clone(said), lost, lost+1), " ")
		var words []string
		for start, i := 0, 0; i < len(said); i++ {
			if i == lost || i == len(said)-1 || random.Intn(2) == 0 {
				words = append(words, strings.Join(said[start:i+1], " "))
				if i < len(said)-1 && random.Intn(4) == 0 {
					words, start = append(words, joins), i+1
				}
			}
		}
		if slices.ContainsFunc(append(words, final), clearStop) || parse(final, "").op == stop {
			continue // ends everything as it is
		}
		about := fmt.Sprintf("seed %d, %q then %q", seed, words, final)
		alone(t, fmt.Sprint(seed), func(t *testing.T) {
			s := resting(t, seed%2 == 0)
			s.Onset()
			s.interim(words...)
			s.startsNothing(t, about, final, final)
		})
		refused++
	}
	if refused < 100 {
		t.Error("too little happened to prove anything:", refused)
	}
}
