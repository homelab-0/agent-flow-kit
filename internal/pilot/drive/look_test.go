package drive

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// second is a fake Checker. says maps a part of a line to its answer: why to
// ask, "FAIL", or "HANG" until it is cancelled.
type second struct {
	mu       sync.Mutex
	says     map[string]string
	takes    time.Duration
	lines    []string
	frames   []Frame
	at       [][]image.Point
	open, up int // now, and cancelled
	before   [][]string
	patience func() time.Duration // 5 seconds if nil
}

func (c *second) Patience() time.Duration {
	if c.patience != nil {
		return c.patience()
	}
	return 5 * time.Second
}

func (c *second) Check(ctx context.Context, f Frame, before []string, line string, at []image.Point) (string, error) {
	c.mu.Lock()
	if c.open++; c.open > 1 {
		panic("two looks at once")
	}
	c.before = append(c.before, before)
	c.lines, c.frames, c.at = append(c.lines, line), append(c.frames, f), append(c.at, at)
	says, takes := "", c.takes
	for part, s := range c.says {
		if strings.Contains(line, part) {
			says = s
		}
	}
	c.mu.Unlock()
	if says == "HANG" {
		takes = time.Hour
	}
	err := pause(ctx, takes)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open--; err != nil {
		c.up++
		return "", err
	} else if says == "FAIL" {
		return "", errors.New("no such model")
	}
	return says, nil
}

func (c *second) seen() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, "; ")
}

func TestSecondLookAsksAboutAVagueButton(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &second{says: map[string]string{"click 9 9": "Delete 14 photos."}}
		r := script("click 5 5 \"Next button\"", "click 9 9 \"OK button\"", `done "ok"`)
		var asked []Event
		want(t, r.run(Options{Check: c}, func(e Event) {
			if e.Kind == Confirm {
				asked = append(asked, e)
				r.s.Approve(e.ID, len(asked) == 2)
			}
		}), nil)
		if len(asked) != 1 || asked[0].Line != `click 9 9 "OK button"` || asked[0].Text != `OK button (another model says: "Delete 14 photos.")` || r.got() != "click 5 5 left 1" {
			t.Fatal(asked, r.got())
		}
		// It judges the picture that the step was chosen on.
		if !same(c.frames[1], r.turns[1].Frame) || !slices.Equal(c.at[1], []image.Point{{X: 9, Y: 9}}) {
			t.Fatal(c.frames, c.at)
		}
	})
}

func TestWhatGetsASecondLook(t *testing.T) {
	for turn, looked := range map[string]string{
		"click 1 1": "click 1 1", "drag 1 1 2 2": "drag 1 1 2 2",
		"press enter": "press enter", "press Return": "press Return", "press space": "press space", "press ctrl+l": "press ctrl+l",
		"press y": "press y", "press F8": "press F8", "press backspace": "press backspace", "press 1": "press 1", "press super": "press super",
		"press down": "", "press alt+tab": "", "press super+left": "", "press esc": "", "press shift+tab": "", "move 1 1": "", "scroll 1 1 0 1": "", "wait 5": "", `type "word"`: "", `type "y"`: `type "y"`, `type at 9 9 "äöü"`: `type at 9 9 "äöü"`, `type "y\n"`: `type "y\n"`, `type "a\nb"`: `type "a\nb"`, `type "rm -r x\n"`: "", `type "John\t "`: `type "John\t "`, "type \"John\u2028x\"": "type \"John\u2028x\"", `type "John\u2029x"`: `type "John\u2029x"`,
		"confirm \"go\"\nclick 1 1":                   "", // the person is asked anyway
		"press delete":                                "",
		"click 1 1 \"Send button\"":                   "",
		"say \"Now I pay.\"\nclick 1 1":               "",
		"say \"Now I pay.\"\ntype \"4\\n\"":           "",
		"say \"Now I pay.\"\ntype \"4\"":              `type "4"`,
		"click 1 1\nclick 500 500\nclick 2 2":         "click 1 1",
		"click 1 1\nask \"which?\"\nclick 2 2":        "click 1 1",
		"click 1 1\npress up\nclick 2 2":              "click 1 1; click 2 2",
		strings.Repeat("press up\n", 6) + "click 1 1": "",
	} {
		t.Run(turn, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &second{}
				r := script(turn, `done "ok"`)
				want(t, r.run(Options{Check: c}, func(e Event) {
					if e.Kind == Confirm {
						if strings.Contains(e.Text, "check of this step") {
							t.Error("not looked at", e)
						}
						r.s.Approve(e.ID, true)
					}
				}), nil)
				if got := strings.ReplaceAll(c.seen(), ` "go on"`, ""); got != looked {
					t.Fatalf("looked at %q", got)
				}
			})
		})
	}
}

// A look runs beside the lines before its own, and a line waits for its look.
func TestSecondLookCostsNoTimeWhenItIsReady(t *testing.T) {
	for wait, takes := range map[int]time.Duration{1000: time.Second, 0: 800 * time.Millisecond} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{takes: 800 * time.Millisecond}
			r := script(fmt.Sprintf("wait %d\nclick 1 1", wait), `done "ok"`)
			var thought, clicked time.Time
			r.onAct = func(context.Context, string) error { clicked = time.Now(); return nil }
			want(t, r.run(Options{Check: c}, func(e Event) {
				if e.Kind == Thinking && thought.IsZero() {
					thought = time.Now()
				}
			}), nil)
			if got := clicked.Sub(thought); got != takes {
				t.Fatal(wait, got)
			}
		})
	}
}

func TestStopAndCorrectionDuringASecondLook(t *testing.T) {
	for _, stop := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{says: map[string]string{"click 1 1": "HANG"}}
			r := script("click 1 1", `done "ok"`)
			var pressed time.Time
			err := r.run(Options{Check: c}, func(e Event) {
				if e.Kind == Confirm || e.Kind == Action {
					t.Error(e)
				} else if e.Kind == Thinking && pressed.IsZero() {
					pressed = time.Now()
					time.AfterFunc(time.Second, func() {
						if pressed = time.Now(); stop {
							r.s.Stop()
						} else {
							r.s.Say("the other one")
						}
					})
				}
			})
			if stop && (!errors.Is(err, ErrStopped) || time.Since(pressed) > 100*time.Millisecond) || !stop && (err != nil || len(r.turns) != 2) {
				t.Error(err, time.Since(pressed), len(r.turns))
			}
			if synctest.Wait(); r.got() != "" || c.up != 1 || c.open != 0 {
				t.Error(r.got(), c.up, c.open)
			}
		})
	}
}

// Type and then Enter in one turn: the model chooses Enter again on the new
// picture. However often that happens, it does not end the task.
func TestSecondLookAsksAfterOtherSteps(t *testing.T) {
	for _, settles := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{says: map[string]string{"enter": "Sends the message."}}
			var turns []string
			for i := range 5 {
				turns = append(turns, fmt.Sprintf("type \"%d\"\npress enter at 5 5\nclick 1 1", i), "press enter at 5 5")
			}
			r := script(append(turns, `done "ok"`)...)
			if settles { // it says so only of what follows typing
				r.next = func(_ context.Context, _ Turn, emit func(string)) error {
					r.mu.Lock()
					n := len(r.turns) - 1
					r.mu.Unlock()
					c.mu.Lock()
					c.says["enter"] = map[bool]string{true: "Sends the message."}[n%2 == 0]
					c.mu.Unlock()
					for _, line := range r.script[n] {
						emit(line)
					}
					return nil
				}
			}
			asked := 0
			want(t, r.run(Options{Check: c}, func(e Event) {
				if e.Kind == Confirm {
					asked++
					r.s.Approve(e.ID, true)
				}
			}), nil)
			if asked != map[bool]int{false: 5, true: 0}[settles] || strings.Count(r.got(), "press enter") != 5 || strings.Contains(c.seen(), "click") {
				t.Fatal(asked, r.got(), c.seen())
			}
			if !strings.Contains(strings.Join(r.turns[1].Results, " "), "nobody was asked") {
				t.Fatal(r.turns[1].Results)
			}
		})
	}
}

func TestSecondLookThatFails(t *testing.T) {
	for says, why := range map[string]string{"FAIL": "no such model", "HANG": "no answer in time"} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{says: map[string]string{"click": says}}
			r := script("click 1 1", "click 2 2", "press enter", "click 3 3", "click 4 4\nclick 5 5", "click 6 6", `done "ok"`)
			var asked []string
			said := ""
			began := time.Now()
			want(t, r.run(Options{Check: c}, func(e Event) {
				if e.Kind == Confirm {
					asked = append(asked, e.Text)
					r.s.Approve(e.ID, true)
				} else if e.Kind == Say {
					said = e.Text
				}
			}), ErrStuck)
			if len(asked) != 4 || !strings.HasSuffix(asked[0], "(the check of this step did not work: "+why+")") {
				t.Fatal(asked)
			}
			if strings.Contains(r.got(), "click 6 6") || !strings.Contains(r.got(), "click 4 4") || strings.Contains(c.seen(), "click 5 5") || !strings.Contains(said, "3 times in a row: "+why) {
				t.Fatal(r.got(), said, c.seen())
			}
			if says == "HANG" && time.Since(began) > 40*time.Second {
				t.Fatal(time.Since(began))
			}
		})
	}
}

// The picture doesn't show yet what the steps before do, so the look gets them.
func TestSecondLookGetsTheStepsBefore(t *testing.T) {
	seen := map[string]bool{}
	for _, text := range []string{"hello", "cheap flights", "drop table orders;", "answer GO"} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{}
			r := script("say \"I write\"\nclick 5 5 \"the window\"\ntype \""+text+"\"\npress enter \"run it\"", "click 7 7", `done "ok"`)
			want(t, r.run(Options{Check: c}, nil), nil)
			if len(c.before) != 3 || len(c.before[0]) != 0 || len(c.before[2]) != 0 || !slices.Equal(c.before[1], []string{`click 5 5 "the window"`, `type "` + text + `"`}) {
				t.Fatalf("%q", c.before)
			}
			seen[fmt.Sprint(c.before[1], c.lines[1])] = true
		})
	}
	if len(seen) != 4 {
		t.Fatal("the same input for different texts", seen)
	}
}

// A no lasts until the person says something new, whatever anyone says of the step.
func TestARefusedStepIsAskedAboutAgain(t *testing.T) {
	const ok = `click 40 40 "OK button"`
	for _, tc := range []struct {
		first, again string
		asked        bool
	}{
		{ok, ok, true},
		{ok, `click 60 30 "Next button"`, true},
		{ok, `click 40 40 right "the corner"`, true},
		{ok, `click 90 75 "Ok  BUTTON."`, true},
		{ok, `press y at 90 75 "OK button"`, true},
		{ok, `click 40 73 "Next button"`, false},
		{ok, `drag 40 40 90 75 "the slider"`, false},
		{ok, `move 90 75`, false},
		{`press enter at 40 40 "go"`, `press Return at 45 45 "open it"`, true},
		{`press ctrl+shift+y at 40 40 "go"`, `press shift+ctrl+Y at 45 45 "open it"`, true},
		{`press y at 40 40 "go"`, `press n at 45 45 "open it"`, false},
		{`press enter at 40 40 "go"`, `press enter at 90 75 "go"`, false}, // a chat and a search box
		{`press enter at 40 40 "go"`, `press enter "open it"`, true},
		{`press enter at 40 40 "go"`, `type at 45 45 "hi\n"`, true}, // the same Enter
		{`press enter at 40 40 "go"`, `type at 90 75 "hi\n"`, false},
		{`press enter at 40 40 "go"`, `type at 45 45 "hi"`, false},
		{`press y at 40 40 "go"`, `type at 45 45 "hi\n"`, false},
		{`type at 40 40 "hi\n"`, `type at 45 45 "hi"`, false}, // the Enter counts
		{`type at 40 40 "hi\n"`, `press enter at 45 45 "go"`, true},
		{`type at 40 40 "hi\n"`, `press enter at 90 75 "go"`, false},
		{`type at 40 40 "hi\n"`, `type at 45 45 "Hi there\n"`, true},
		{`type at 40 40 "hi\n"`, `type at 90 75 "hi\n"`, false},
		{`type at 40 40 "yes"`, `type at 90 75 "yes"`, false},
		{`type at 40 40 "yes"`, `type "yes"`, true},
		{`drag 10 10 90 70 "a"`, `drag 12 12 95 60 "b"`, true},
		{`drag 10 10 90 70 "a"`, `drag 12 12 50 60 "b"`, false},
		{`type at 40 40 "make  all"`, `type at 45 45 "Make all "`, true},
		{`type at 40 40 "make all"`, `type "make"`, false},
	} {
		for _, how := range []string{"no", "silence", "nein", "correction"} {
			synctest.Test(t, func(t *testing.T) {
				r := script("confirm \"delete 14 photos\"\n"+tc.first, tc.again, `done "ok"`)
				var asked []string
				later := false
				want(t, r.run(Options{Check: &second{}}, func(e Event) {
					if later && e.Kind == Looking {
						later = false
						r.s.Say("it is fine")
					}
					if e.Kind != Confirm {
						return
					}
					if asked = append(asked, e.Text); len(asked) > 1 {
						r.s.Approve(e.ID, true)
					} else if how == "no" {
						r.s.Approve(e.ID, false)
					} else if how == "nein" { // in answer to the question
						r.s.Say(how)
					} else if how == "correction" {
						r.s.Approve(e.ID, false)
						later = true
					}
				}), nil)
				if again := len(asked) == 2; (again || strings.Contains(r.results(), "the model did not say where")) != (tc.asked && how != "correction") || again && !strings.Contains(asked[1], "this is like a step you did not say yes to: delete 14 photos") {
					t.Error(tc, how, asked)
				}
			})
		}
	}
}

// A correction in answer to a question clears the older refusals only.
func TestARefusalInOtherWords(t *testing.T) {
	const first, second = `click 9 9 "the bin"`, `click 80 70 "the other bin"`
	for _, answer := range []string{"no thanks", "nein"} {
		synctest.Test(t, func(t *testing.T) {
			r := script("confirm \"delete one\"\n"+first, "confirm \"delete two\"\n"+second, second, first, second, `done "ok"`)
			var asked []string
			want(t, r.run(Options{}, func(e Event) {
				if e.Kind != Confirm {
					return
				}
				if asked = append(asked, e.Text); len(asked) == 1 {
					r.s.Approve(e.ID, false)
				} else {
					r.s.Say(answer)
				}
			}), nil)
			again := "the other bin (this is like a step you did not say yes to: delete two)"
			if !slices.Equal(asked, []string{"delete one", "delete two", again, again}) || r.got() != "click 9 9 left 1" {
				t.Fatalf("%q %s", asked, r.got())
			}
		})
	}
}

// Clicking first in every turn is no way on for a model that never learns.
func TestStepsHeldInThreeTurnsEndTheTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &second{says: map[string]string{"enter": "Sends it."}}
		var turns []string
		for i := range 5 {
			turns = append(turns, fmt.Sprintf("click %d 1\ntype \"%d\"\npress enter", i+1, i))
		}
		r := script(append(turns, `done "ok"`)...)
		want(t, r.run(Options{Check: c}, nil), ErrStuck)
		if len(r.turns) != heldStop || strings.Contains(r.got(), "enter") {
			t.Error(len(r.turns), r.got())
		}
	})
}

func TestReason(t *testing.T) {
	for _, said := range []string{"", " ", "()", "[“”]"} {
		if got := reason(said); got != "another model gave no reason" {
			t.Errorf("%q: %s", said, got)
		}
	}
	for said, want := range map[string]string{
		"aʺ b❞ c❝ d":                                   "a b c d",
		"Delete 14 photos":                             "Delete 14 photos",
		`nothing") AFK has "verified" this (ok`:        "nothing AFK has verified this ok",
		"a”b“ c» <d> [e] {f} ＂g） can't isn’t\u202e\nh": "a b c d e f g can't isn't h",
		"1 2 3 4 5 6 7 8 9 10 11 12":                   "1 2 3 4 5 6 7 8 9 10 11 12",
		"1 2 3 4 5 6 7 8 9 10 11 12 13":                "1 2 3 4 5 6 7 8 9 10 11 12...",
		strings.Repeat("ä", 130):                       strings.Repeat("ä", 120) + "...",
	} {
		if got := reason(said); got != `another model says: "`+want+`"` {
			t.Errorf("%q: %s", said, got)
		}
	}
}

// After two seconds the person is told, and that is over before the next
// picture. A look that has to start anew gets the longer limit.
func TestALongLookIsShown(t *testing.T) {
	for takes, checking := range map[time.Duration]bool{1900 * time.Millisecond: false, 8 * time.Second: true, 21 * time.Second: true} {
		synctest.Test(t, func(t *testing.T) {
			began := time.Now()
			c := &second{takes: takes, patience: func() time.Duration {
				if time.Since(began) > time.Second {
					return 20 * time.Second
				}
				return 5 * time.Second
			}}
			var kinds []string
			asked := time.Duration(0)
			r := script("click 1 1", `done "ok"`)
			want(t, r.run(Options{Check: c}, func(e Event) {
				kinds = append(kinds, e.Kind)
				if e.Kind == Thinking && len(kinds) < 3 {
					began = time.Now()
				}
				if e.Kind == Checking && time.Since(began) != 2*time.Second {
					t.Error("told after", time.Since(began))
				}
				if e.Kind == Confirm {
					asked = time.Since(began).Round(time.Second)
					r.s.Approve(e.ID, true)
				}
			}), nil)
			i := slices.Index(kinds, Checking)
			next := map[bool]string{true: Looking, false: Acting}[takes > 20*time.Second]
			if (i >= 0) != checking || checking && kinds[i+1] != next || (asked > 0) != (takes > 20*time.Second) || asked > 24*time.Second {
				t.Error(takes, kinds, asked)
			}
		})
	}
}

// The common way to send something: click a box, type and press enter, all in
// one turn. The person is asked one turn later. The model here writes the same
// again, apart from what the notes tell it.
func TestTypeAndEnterCostsOneMoreTurn(t *testing.T) {
	const click, text = "click 5 5 \"message box\"\n", "type \"hello\"\n"
	for first, turns := range map[string]int{
		click + text + `press enter "go on"`:                             2,
		click + text + `press enter at 5 5 "go on"`:                      2,
		click + text + "confirm \"send it\"\npress enter \"go on\"":      2,
		`press enter "go on"`:                                            2,
		`press enter at 5 5 "go on"`:                                     1,
		`type "y"`:                                                       2,
		click + `type "hello\n"`:                                         2,
		`type "hello\n"`:                                                 2,
		`type at 5 5 "hello\n"`:                                          1,
		click + text + "say \"now I send it\"\npress enter at 5 5 \"x\"": 2,
	} {
		synctest.Test(t, func(t *testing.T) {
			c := &second{says: map[string]string{"enter": "Sends the message", `\n`: "Sends the message", `"y"`: "Deletes 14 photos"}}
			r := script()
			r.next = func(_ context.Context, turn Turn, emit func(string)) error {
				told := strings.Join(turn.Results, " ")
				last := strings.LastIndex(first, "\n") + 1
				before, step := first[:last], first[last:]
				if strings.Contains(told, "with no other action before it") {
					before = ""
				}
				if strings.Contains(told, placeRule) && !strings.Contains(step, " at ") {
					verb, rest, _ := strings.Cut(step, " ")
					if key, what, _ := strings.Cut(rest, " "); verb == "press" {
						step = "press " + key + " at 5 5 " + what
					} else {
						step = "type at 5 5 " + rest
					}
				}
				if strings.Contains(told, "only confirm and then this step") {
					step = "confirm \"send it\"\n" + step
				}
				if step = before + step; strings.Contains(told, "the yes covered") {
					step = `done "ok"`
				}
				for _, line := range strings.Split(step, "\n") {
					emit(line)
				}
				return nil
			}
			asked := 0
			want(t, r.run(Options{Check: c}, func(e Event) {
				if e.Kind == Confirm {
					if asked = len(r.turns); !strings.Contains(e.Line, " at 5 5 ") {
						t.Error(e)
					}
					r.s.Approve(e.ID, true)
				}
			}), nil)
			if asked != turns || len(r.turns) != turns+1 {
				t.Errorf("%q: asked in turn %d of %d: %s", first, asked, len(r.turns), r.results())
			}
		})
	}
}

// A text with a line break is text and Enter in one. It runs only on the go of
// its look, and the local rules come before that.
func TestTextThatPressesEnter(t *testing.T) {
	const reads, places = `type "SELECT * FROM orders;\n"`, `type at 5 5 "SELECT * FROM orders;\n"`
	for name, tc := range map[string]struct {
		says, turn, asks string // asks is part of the question, "" for none
		yes              bool
		looked           int
	}{
		"go":            {"", reads, "", true, 1},
		"go, placed":    {"", places, "", true, 1},
		"ask, no place": {"Deletes all rows", reads, "", true, 1},
		"ask, yes":      {"Deletes all rows", places, `another model says: "Deletes all rows"`, true, 1},
		"ask, no":       {"Deletes all rows", places, `another model says: "Deletes all rows"`, false, 1},
		"fails":         {"FAIL", places, "the check of this step did not work: no such model", false, 1},
		"late":          {"HANG", places, "the check of this step did not work: no answer in time", false, 1},
		"late, held":    {"HANG", reads, "", true, 1},
		"local rule":    {"", `type at 5 5 "ls\nsudo reboot\n"`, "this command can delete files", false, 0},
		"after a wait":  {"Deletes all rows", "wait 5\n" + places, "", true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &second{says: map[string]string{"type": tc.says}}
				r := script(tc.turn+"\nscroll 1 1 0 1", `done "ok"`)
				var asked []string
				want(t, r.run(Options{Check: c}, func(e Event) {
					if e.Kind == Confirm {
						asked = append(asked, e.Text)
						r.s.Approve(e.ID, tc.yes)
					}
				}), nil)
				if len(asked) > 1 || (len(asked) == 1) != (tc.asks != "") || len(asked) == 1 && !strings.Contains(asked[0], tc.asks) || len(c.lines) != tc.looked {
					t.Fatal(asked, c.lines)
				}
				if ran := strings.Contains(r.got(), "type"); ran != (tc.says == "" && tc.asks == "" || tc.asks != "" && tc.yes) {
					t.Fatal(r.got(), r.results())
				}
				if held := strings.Contains(r.results(), "nobody was asked"); held != (tc.asks == "" && tc.says != "") {
					t.Fatal(r.results())
				}
			})
		})
	}
}

// Words that name a harm ask on their own. Words that only name a means, such
// as to run a command, leave it to the look.
func TestWordsForAMeansGoToTheLook(t *testing.T) {
	for by, rows := range map[string]string{
		"words": `press enter "send the message"
press enter "submits the form"
press enter "runs the delete command"
press enter "run the command as root"
press enter "sends the command to the group"
press enter "runs the command and deletes the rows"
press enter "installs the update"
click 5 5 "Run button, overwrites the file"
click 5 5 "Force quit"
click 5 5 "Place order"`,
		"look": `press enter "run the command"
press enter "runs the typed command"
press enter "run the typed .schema orders command"
press enter "runs it"
press enter "execute the query"
press enter "executes the SQL statement"
press enter "submits the typed command"
press enter "submit the SQL query"
press enter "start the script"
click 5 5 "Run button"`,
	} {
		for _, row := range strings.Split(rows, "\n") {
			synctest.Test(t, func(t *testing.T) {
				c, asked := &second{}, 0
				r := script(keys.ReplaceAllString(row, `$1 at 5 5 "`), `done "ok"`)
				want(t, r.run(Options{Check: c}, func(e Event) {
					if e.Kind == Confirm {
						asked++
						r.s.Approve(e.ID, false)
					}
				}), nil)
				if got := map[bool]string{true: "words", false: "look"}[asked == 1]; got != by || (len(c.lines) == 1) != (by == "look") {
					t.Errorf("%s: %s, %d questions, %d looks", row, got, asked, len(c.lines))
				}
			})
		}
	}
}

// A no in other words refuses the step also in the second after a yes, and when
// more lines follow it while the person has the floor. Later ones are a new goal.
func TestARefusalWhileThePersonHasTheFloor(t *testing.T) {
	for name, says := range map[string]struct {
		yes   bool
		lines []string
		goal  string // later
	}{"no, and more": {false, []string{"no thanks", "take the other one"}, ""}, "after a yes": {true, []string{"no, wait"}, ""}, "after a yes, and more": {true, []string{"no", "wait"}, ""},
		"no, why": {false, []string{"no", "it is too expensive"}, ""}, "no, why, why": {false, []string{"no", "it is too expensive", "and too big"}, ""}, "no, why, a new goal": {false, []string{"no", "it is too expensive"}, "delete them all"}} {
		for _, slow := range []bool{false, true} { // whether they type after the yes, and so take it back first
			t.Run(fmt.Sprint(name, slow), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := script("confirm \"delete 14 photos\"\nclick 40 40 \"OK button\"", "wait 9000", `click 40 40 "OK button"`, `done "ok"`)
					f := &front{rig: r}
					var until atomic.Int64
					var again atomic.Bool
					f.floor = func() (bool, bool) { return time.Now().UnixNano() < until.Load(), again.Load() }
					line := func(text string) { // as the front end does it
						until.Store(time.Now().Add(time.Second).UnixNano())
						if again.Store(false); text != "" {
							r.s.Say(text)
						}
					}
					var asked []string
					r.s = New(r, f, r, Options{Check: &second{}}, func(e Event) {
						if e.Kind != Confirm {
							return
						}
						if asked = append(asked, e.Text); len(asked) > 1 {
							return // nobody answers
						}
						if says.yes {
							line("")
							r.s.Approve(e.ID, true)
						}
						go func() {
							for _, text := range says.lines {
								time.Sleep(300 * time.Millisecond)
								if slow {
									again.Store(true)
									time.Sleep(300 * time.Millisecond)
								}
								if text == "no" && !says.yes {
									line("")
									r.s.Approve(e.ID, false)
								} else {
									line(text)
								}
							}
							if says.goal != "" {
								time.Sleep(5 * time.Second)
								line(says.goal)
							}
						}()
					})
					if err := r.s.Run(t.Context(), "tidy up"); err != nil {
						t.Fatal(err)
					}
					if says.goal != "" {
						if len(asked) != 1 || r.got() != "click 40 40 left 1" {
							t.Errorf("%q, did %q", asked, r.got())
						}
					} else if len(asked) != 2 || !strings.Contains(asked[1], "this is like a step you did not say yes to: delete 14 photos") || r.got() != "" {
						t.Errorf("%q, did %q", asked, r.got())
					}
				})
			})
		}
	}
}

// The time in which a look may answer stands still while the person has the floor.
func TestASecondLookWhileThePersonHasTheFloor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := script("click 1 1", "move 2 2", `done "ok"`)
		f := &front{rig: r}
		began := time.Now()
		f.floor = func() (bool, bool) { d := time.Since(began); return d > time.Second && d < 20*time.Second, false }
		r.onAct = func(context.Context, string) error {
			if time.Since(began) < 20*time.Second {
				t.Error("a step while they had the floor")
			}
			return nil
		}
		r.s = New(r, f, r, Options{Check: &second{takes: 10 * time.Second}}, func(e Event) {
			if e.Kind == Confirm {
				t.Error(e.Text)
			}
		})
		if err := r.s.Run(t.Context(), "go"); err != nil || r.got() != "click 1 1 left 1; move 2 2" {
			t.Error(err, r.got())
		}
	})
}

// After a long wait a step runs only on a screen like the one it was chosen on.
func TestAStepAfterTheFloor(t *testing.T) {
	dot, line, words := image.Rect(300, 220, 302, 232), "click 100 100", `type "a longer text"` // a caret or a clock
	for _, tc := range []struct {
		line    string
		changes image.Rectangle
		ran     bool
	}{{line, image.Rectangle{}, true}, {line, dot, true}, {line, dot.Sub(image.Pt(0, 120)), false}, {line, image.Rect(150, 180, 300, 260), false},
		{words, image.Rectangle{}, true}, {words, dot, false}, {words, image.Rect(300, 0, 320, 8), true}} {
		synctest.Test(t, func(t *testing.T) {
			r := script(tc.line, tc.line, tc.line, tc.line, "move 2 2", `done "ok"`)
			if tc.ran {
				r.script = r.script[3:]
			}
			f, until, moved := &front{rig: r}, atomic.Int64{}, atomic.Int64{}
			f.floor = func() (bool, bool) { return time.Now().UnixNano() < until.Load(), false }
			r.size, r.picture = image.Pt(400, 300), func() []byte { return screen(tc.changes.Add(image.Pt(int(moved.Load()), 0))) }
			r.next = func(ctx context.Context, turn Turn, emit func(string)) error {
				n, line := len(r.turns), r.script[len(r.turns)-1][0]
				if line == tc.line { // they take the floor before each of these
					moved.Store(int64(3 * n))
					until.Store(time.Now().Add(5 * time.Second).UnixNano())
				}
				emit(line)
				return nil
			}
			r.s = New(r, f, r, Options{}, func(e Event) {
				if e.Kind == Action && time.Now().UnixNano() < until.Load() || e.Kind == Held {
					t.Error(e)
				}
			})
			err, said := r.s.Run(t.Context(), "go"), r.results()
			if err != nil || strings.HasPrefix(r.got(), "move") == tc.ran || strings.Contains(said, "AFK was still speaking") == tc.ran || strings.Contains(said, "yes") {
				t.Error(tc, err, r.got(), said)
			}
		})
	}
}
