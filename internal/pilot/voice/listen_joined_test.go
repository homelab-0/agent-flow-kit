package voice

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// Joined must say exactly whether the audio of the sound before is used again,
// and with it that of all the sounds that one was joined with.
func TestListenJoined(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name   string
		first  time.Duration   // length of the first sound
		gaps   []time.Duration // between the sounds
		joined []bool
		whole  int // sounds in the last transcription
	}{
		{"one", word, nil, nil, 1},
		{"same utterance", word, []time.Duration{600 * ms}, nil, 2},
		{"joined", word, []time.Duration{800 * ms}, []bool{true}, 2},
		{"joined late", word, []time.Duration{1800 * ms}, []bool{true}, 2},
		{"apart", word, []time.Duration{2200 * ms}, []bool{false}, 1},
		{"joined twice", word, []time.Duration{800 * ms, 1800 * ms}, []bool{true, true}, 3},
		{"joined, then apart", word, []time.Duration{800 * ms, 2200 * ms}, []bool{true, false}, 1},
		{"apart, then joined", word, []time.Duration{2200 * ms, 800 * ms}, []bool{false, true}, 2},
		{"apart twice", word, []time.Duration{2200 * ms, 2200 * ms}, []bool{false, false}, 1},
		{"no room to join", MaxDuration - 1500*ms, []time.Duration{1000 * ms}, []bool{false}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Nothing is recognized until all the sounds are over.
			release := make(chan struct{})
			var last Audio
			s := open(t, fake(func(ctx context.Context, a Audio) (string, error) {
				select {
				case <-release:
				case <-ctx.Done():
					return "", ctx.Err()
				}
				last = a
				return "words", nil
			}))
			// Syllables, as in TestListenEndlessSound. The last ends in 100 ms of hiss.
			var first []byte
			for d := time.Duration(0); d < tc.first; d += 300 * ms {
				first = append(first, slices.Concat(buzz(200*ms), hiss(100*ms))...)
			}
			s.say(hiss(listenPause), first)
			s.want(Event{Onset: true})
			joined := tc.joined
			for _, gap := range tc.gaps {
				s.say(hiss(gap), buzz(word))
				if gap >= endPause {
					s.want(Event{Onset: true, Joined: joined[0]})
					joined = joined[1:]
				}
			}
			s.say(hiss(listenPause))
			close(release)
			for e := range s.events {
				if e.Final != "" {
					break
				}
				if e.Partial == "" {
					t.Fatalf("%+v", e)
				}
			}
			// What a sound is made of, not when it came, shows what was used.
			sounds, quiet := 0, frameCount(endPause)
			for pcm := last.pcm; len(pcm) >= frameBytes; pcm = pcm[frameBytes:] {
				if quiet++; audible(pcm[:frameBytes]) {
					if quiet > frameCount(300*ms) {
						sounds++
					}
					quiet = 0
				}
			}
			if sounds != tc.whole {
				t.Errorf("%d sounds in the final transcription, want %d", sounds, tc.whole)
			}
			// What is resolved is never joined again.
			s.say(buzz(word), hiss(listenPause))
			s.want(Event{Onset: true})
			s.want(Event{Partial: "words"})
			s.want(Event{Final: "words"})
			s.in.Close()
			s.end(nil)
		})
	}
}

// audible tells buzz from hiss, whose samples are at most 10.
func audible(pcm []byte) bool {
	return slices.ContainsFunc(pcm, func(b byte) bool { return b > 16 && b < 240 })
}

// A hurried word may have no detectable pitch.
func TestListenUnpitchedWord(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	s := open(t, fake(func(context.Context, Audio) (string, error) { return "stop", nil }))
	s.say(hiss(listenPause), samples(160*time.Millisecond, func(int) float64 { return 2000*rng.Float64() - 1000 }), hiss(listenPause))
	s.want(Event{Onset: true})
	s.want(Event{Partial: "stop"})
	s.want(Event{Final: "stop"})
}
