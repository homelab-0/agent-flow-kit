package drive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// asks runs r, answering every confirmation with yes, and returns what was asked.
func asks(t *testing.T, r *rig, yes bool) (asked []Event) {
	t.Helper()
	want(t, r.run(Options{}, func(e Event) {
		if e.Kind == Confirm {
			asked = append(asked, e)
			r.s.Approve(e.ID, yes)
		}
	}), nil)
	return asked
}

func TestConfirmShowsAndRunsOneLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("confirm \"scroll down a little\"\n\n```\nclick 9 9\npress b", `done "ok"`)
		got := asks(t, r, true)
		if len(got) != 1 || got[0].Text != "scroll down a little" || got[0].Line != `click 9 9 "go on"` || r.got() != "click 9 9 left 1" {
			t.Fatal(got, r.got())
		}
	})
}

func TestConfirmWithoutAnActionAsksNothing(t *testing.T) {
	for name, turn := range map[string]string{
		"no line": "", "say": `say "hm"`, "wait": "wait 1", "done": `done "sent"`, "ask": `ask "sure?"`,
		"confirm": `confirm "again"`, "bad line": "click 500 500", "hidden": "type \"a\u202eb\"",
		"past the limit": "",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := "confirm \"send\"\n" + turn + "\npress enter at 9 9"
				if turn == "" {
					first = `confirm "send"`
				}
				if name == "past the limit" {
					first = strings.Repeat("press a\n", maxActing) + "confirm \"send\"\npress enter at 9 9"
				}
				r := script(first, `done "ok"`)
				if got := asks(t, r, true); len(got) != 0 || strings.Contains(r.got(), "enter") || strings.Contains(r.got(), "type") {
					t.Fatal(got, r.got())
				}
				if len(r.turns[1].Results) == 0 {
					t.Fatal("the model was told nothing")
				}
			})
		})
	}
}

func TestNewlineNeedsAYes(t *testing.T) {
	for _, tc := range []struct {
		turn  string
		yes   bool
		asked int
		calls string
	}{
		{`type "one\ntwo\n"`, true, 0, ""},
		{"confirm \"send\"\ntype at 9 9 \"hi\\n\"", true, 1, "type hi\n"},
		{"confirm \"send\"\ntype at 9 9 \"hi\\n\"", false, 1, ""},
		{"confirm \"send\"\ntype \"hi\\n\"", true, 0, ""}, // no place
		{"press delete \"the selected file\"", true, 0, ""},
	} {
		synctest.Test(t, func(t *testing.T) {
			r := script(tc.turn+"\npress b", `done "ok"`)
			if got := asks(t, r, tc.yes); len(got) != tc.asked || r.got() != tc.calls {
				t.Fatal(got, r.got())
			}
			if tc.asked == 0 && !strings.Contains(r.results(), "use press enter") && !strings.Contains(r.results(), placeRule) {
				t.Fatal(r.results())
			}
		})
	}
}

// The next turn must see a late reaction, and an immediate one costs one step.
func TestWaitsForTheScreenToReact(t *testing.T) {
	for _, after := range []time.Duration{0, 400 * time.Millisecond, 1200 * time.Millisecond, time.Hour} {
		synctest.Test(t, func(t *testing.T) {
			r := script("press a", `done "ok"`)
			var start time.Time
			var took time.Duration
			r.onAct = func(context.Context, string) error {
				start = time.Now()
				if after > 0 {
					r.version--
					if after < time.Hour {
						time.AfterFunc(after, func() { r.mu.Lock(); r.version++; r.mu.Unlock() })
					}
				}
				return nil
			}
			r.onLook = func(context.Context) {
				if len(r.turns) == 1 && !start.IsZero() {
					took = time.Since(start)
				}
			}
			want(t, r.run(Options{}, nil), nil)
			changed := !same(r.turns[0].Frame, r.turns[1].Frame)
			if changed != (after < time.Hour) || took > min(after, settleLimit)+2*settleStep {
				t.Fatal(after, changed, took)
			}
			if changed == strings.Contains(r.results(), "did not change") {
				t.Fatal(after, r.results())
			}
		})
	}
}

func TestRepeatsAndWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("click 1 1\nwait 10")
		r.picture = func() []byte { return fmt.Append(nil, len(r.turns)%2) } // a caret
		want(t, r.run(Options{}, nil), ErrStuck)
		if len(r.turns) != repeatStop || !strings.Contains(strings.Join(r.turns[repeatWarn].Results, " "), "in a row") {
			t.Fatal(len(r.turns), r.results())
		}
	})
	synctest.Test(t, func(t *testing.T) {
		// Waiting out a slow load on a still screen is not stuck.
		turns := slices.Repeat([]string{"wait 5000"}, 8)
		r := script(append(turns, `done "loaded"`)...)
		want(t, r.run(Options{}, nil), nil)
		r = script("wait 5000")
		want(t, r.run(Options{MaxTime: time.Minute}, nil), ErrTime)
	})
}

func TestDoneNeedsALook(t *testing.T) {
	for _, act := range []string{"press a", "wait 5"} {
		synctest.Test(t, func(t *testing.T) {
			r := script(act+"\ndone \"early\"", `done "seen"`)
			claim := ""
			want(t, r.run(Options{}, func(e Event) {
				if e.Kind == Done {
					claim = e.Text
				}
			}), nil)
			if claim != "seen" || !strings.Contains(r.results(), "done refused") {
				t.Fatal(claim, r.results())
			}
		})
	}
}

func TestOneFailureIsRetried(t *testing.T) {
	brief := errors.New("brief")
	for name, tc := range map[string]struct {
		model, look []int // which calls fail
		line, calls string
		fails       bool
	}{
		"model once":         {model: []int{1}},
		"model twice":        {model: []int{1, 2}, fails: true},
		"model twice apart":  {model: []int{1, 3}},
		"model after action": {model: []int{1}, line: "press a", calls: "press a"},
		"look once":          {look: []int{2}},
		"look twice":         {look: []int{2, 3}, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &flaky{rig: &rig{}, look: tc.look}
				r.next = func(_ context.Context, _ Turn, emit func(string)) error {
					n := len(r.turns)
					if slices.Contains(tc.model, n) {
						if tc.line != "" {
							emit(tc.line)
						}
						return brief
					}
					if n < 4 {
						emit(`say "on it"`)
						if n == 3 {
							emit(`done "ok"`)
						}
						return nil
					}
					emit(`done "ok"`)
					return nil
				}
				r.s = New(r, r, r, Options{}, nil)
				err := r.s.Run(context.Background(), "goal")
				if (err != nil) != tc.fails || r.got() != tc.calls {
					t.Fatal(err, r.got(), len(r.turns))
				}
			})
		})
	}
}

// flaky fails the looks it is told to.
type flaky struct {
	*rig
	look  []int
	looks int
}

func (f *flaky) Look(ctx context.Context) (Frame, error) {
	f.mu.Lock()
	f.looks++
	fails := slices.Contains(f.look, f.looks)
	f.mu.Unlock()
	if fails {
		return Frame{}, errors.New("brief")
	}
	return f.rig.Look(ctx)
}

// A line that did not fit ends the turn: none written after it may run.
func TestFloodEndsTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		defer time.Sleep(time.Minute) // the cancelled model finishes
		r := &rig{}
		r.next = func(_ context.Context, _ Turn, emit func(string)) error {
			if len(r.turns) > 1 {
				emit(`done "ok"`)
				return nil
			}
			emit("wait 1000")
			time.Sleep(time.Millisecond) // the first wait is running
			emit("wait 1000")
			for range maxLines - 1 {
				emit("")
			}
			emit(`confirm "send"`)        // does not fit
			time.Sleep(time.Second + 1e8) // one place free, the rest still waiting
			emit("press enter")
			return nil
		}
		want(t, r.run(Options{}, nil), nil)
		if r.got() != "" || !strings.Contains(r.results(), "too many lines") {
			t.Fatal(r.got(), r.results())
		}
	})
}

func TestChangedAfterACorrectedFirstLook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script(`done "nothing to do"`)
		looks, changed := 0, true
		r.onLook = func(context.Context) {
			if looks++; looks == 1 {
				r.s.Say("instead")
			}
		}
		want(t, r.run(Options{}, func(e Event) {
			if e.Kind == Done {
				changed = e.Changed
			}
		}), nil)
		if changed {
			t.Fatal("an untouched screen was reported as changed")
		}
	})
}
