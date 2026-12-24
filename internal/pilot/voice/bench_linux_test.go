package voice

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestVoiceDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		n    int
	}{
		{"", "", 0}, {"", "two words", 2}, {"one two", "", 2}, {"Stop!", "stop", 0}, {"a b c", "b c d", 2}, {"meet Tuesday", "meet on Tuesday", 1}, {"Jev", "Jeff", 1}, {"un été", "un été.", 0},
	} {
		if n := edits(words(c.a), words(c.b)); n != c.n {
			t.Errorf("%s => %s: %d", c.a, c.b, n)
		}
	}
}

func TestVoiceBenchGuards(t *testing.T) {
	a := tone(time.Second)
	s := Suite{speech: 3, noise: 1, words: 5, clips: []clip{
		{a, words("Stop"), true}, {a, words("try again"), false}, {a, words("try again"), false}, {a, nil, false},
	}}
	for _, c := range []struct {
		got                   []string
		edits, misses, starts int
		ok                    bool
	}{
		{[]string{"STOP!", "try again", "try harder", "(cough)"}, 3, 0, 0, true},
		{[]string{"stop", "try again", "try again", "hello"}, 0, 0, 3, false},
		{[]string{"shop", "try again", "try again", ""}, 3, 3, 0, false},
		{[]string{"", "try again", "try again", ""}, 3, 3, 0, false},
		{[]string{"Stop", "try again", "", ""}, 6, 0, 0, false},
	} {
		i := 0
		r, err := s.Measure(t.Context(), fake(func(context.Context, Audio) (string, error) { x := c.got[i%4]; i++; return x, nil }))
		if err != nil || i != 12 || r.Edits != c.edits || r.Misses != c.misses || r.FalseStarts != c.starts || s.Board("en").Eligible(r) != c.ok || r.P95 < r.Median {
			t.Errorf("%+v: %+v %v", c, r, err)
		}
	}
	fail := errors.New("failed")
	if _, err := s.Measure(t.Context(), fake(func(context.Context, Audio) (string, error) { return "", fail })); err != fail {
		t.Fatal(err)
	}
}

func TestVoiceRanking(t *testing.T) {
	b := Board{Words: 30, Scores: []Score{
		{Model: "fast", Edits: 1, P95: 1}, {Model: "slow", P95: 300}, {Model: "best", P95: 100}, {Model: "unsafe", P95: 1, FalseStarts: 1},
	}}
	b.Rank()
	for i, name := range []string{"best", "slow", "fast", "unsafe"} {
		if b.Scores[i].Model != name {
			t.Fatal(b.Scores)
		}
	}
}
