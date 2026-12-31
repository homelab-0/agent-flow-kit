package drive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// list draws rows of a name and a delete button each. The buttons look alike.
func list(names ...int) (rows []image.Rectangle) {
	for i, n := range names {
		y := 20 + 40*i
		rows = append(rows, image.Rect(20, y, 30+7*n, y+8), image.Rect(340, y-4, 370, y+12))
	}
	return rows
}

// digits is a full list whose rows differ in a few pixels.
func digits(moved int) (rows []image.Rectangle) {
	for i := range 9 {
		x := 100 + 3*((i+moved)%2)
		rows = append(rows, image.Rect(x, 16+32*i, x+2, 22+32*i))
	}
	return rows
}

// The screen changes while the model thinks, or while the person decides.
func TestYesAfterTheScreenChanged(t *testing.T) {
	type patches = []image.Rectangle
	caret := image.Rect(150, 90, 152, 110) // at the height of the target
	clock := image.Rect(380, 0, 400, 5)
	label := image.Rect(80, 90, 120, 105)
	dialog := image.Rect(150, 100, 300, 200)
	question := patches{image.Rect(200, 20, 390, 40), image.Rect(200, 95, 330, 105), image.Rect(200, 200, 390, 280)} // also at the height of the target
	extra := image.Rect(314, 95, 330, 105)
	three := patches{image.Rect(20, 95, 24, 105)} // one digit of a name
	four := patches{image.Rect(21, 95, 25, 105)}
	for name, tc := range map[string]struct {
		line           string
		first, thought patches // what the model saw, and what was there when it had chosen
		later          patches // drawn over that, after the question
		now            patches // in place of thought, after the question
		soon           bool    // right after it
		stays          bool    // the question can't be taken away
		asked, ran     bool
	}{
		"nothing changed":               {line: "click 100 100", asked: true, ran: true},
		"clock":                         {line: "click 100 100", later: patches{clock}, asked: true, ran: true},
		"clock while thinking":          {line: "click 100 100", thought: patches{clock}, asked: true, ran: true},
		"target changed":                {line: "click 100 100", later: patches{label}, asked: true},
		"drag, far end changed":         {line: "drag 300 250 100 100", later: patches{label}, asked: true},
		"dialog far away":               {line: "click 20 20", later: patches{dialog}, asked: true},
		"keys, clock":                   {line: "press enter at 100 100", later: patches{clock}, asked: true, ran: true},
		"keys, dialog appeared":         {line: "press enter at 100 100", later: patches{dialog}, asked: true},
		"keys, dialog while thought":    {line: "press enter at 100 100", thought: patches{dialog}},
		"list as it was":                {line: "click 355 64", first: list(9, 5, 12), thought: list(9, 5, 12), asked: true, ran: true},
		"row added":                     {line: "click 355 64", first: list(9, 5, 12), thought: list(9, 5, 12), now: list(20, 9, 5, 12), asked: true},
		"row added while thinking":      {line: "click 355 64", first: list(9, 5, 12), thought: list(20, 9, 5, 12)},
		"full list, names alike":        {line: "press enter at 100 100", first: digits(0), thought: digits(0), now: digits(1), asked: true},
		"four names, target below":      {line: "click 100 250", first: digits(0)[:4], thought: digits(0)[:4], now: digits(1)[:4], asked: true},
		"same while thinking":           {line: "press enter at 100 100", first: digits(0), thought: digits(1)},
		"one digit":                     {line: "click 100 100", first: three, thought: three, now: four, asked: true},
		"one digit while thinking":      {line: "click 100 100", first: three, thought: four},
		"one digit elsewhere":           {line: "click 100 200", first: three, thought: three, now: four, asked: true, ran: true},
		"the question stays":            {line: "click 100 200", stays: true, asked: true},
		"keys, one digit":               {line: "press delete at 100 100", first: three, thought: three, now: four, soon: true, asked: true},
		"keys, one digit elsewhere":     {line: "press delete at 100 200", first: three, thought: three, now: four, asked: true, ran: true},
		"longer name":                   {line: "click 100 100", later: patches{extra}, asked: true},
		"one-line name in tall rows":    {line: "press enter at 100 100", first: digits(0), thought: digits(0), now: digits(1), soon: true, asked: true},
		"digit as the question appears": {line: "click 100 100", first: three, thought: three, now: four, soon: true, asked: true},
	} {
		for _, blinks := range []bool{false, true} {
			t.Run(fmt.Sprint(name, blinks), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := &rig{size: image.Pt(400, 300)}
					now, start, asked, open := tc.first, time.Now(), false, false
					drawn := map[string][]byte{}
					r.picture = func() []byte {
						all := slices.Clone(now)
						if blinks && time.Since(start)/(530*time.Millisecond)%2 == 0 {
							all = append(all, caret)
						}
						if open {
							all = append(all, question...)
						}
						key := fmt.Sprint(all)
						if drawn[key] == nil {
							drawn[key] = screen(all...)
						}
						return drawn[key]
					}
					r.next = func(_ context.Context, _ Turn, emit func(string)) error {
						if len(r.turns) > 1 {
							emit(`done "ok"`)
							return nil
						}
						now = tc.thought
						emit(`confirm "go"`)
						emit(tc.line)
						return nil
					}
					want(t, r.run(Options{}, func(e Event) {
						if e.Kind != Confirm {
							open = open && (tc.stays || e.Kind != Looking)
							return
						}
						asked, open = true, true
						go func() {
							if tc.soon {
								time.Sleep(20 * time.Millisecond)
							} else {
								time.Sleep(4 * time.Second)
							}
							r.mu.Lock()
							if tc.now != nil {
								now = tc.now
							}
							now = append(slices.Clone(now), tc.later...)
							r.mu.Unlock()
							r.s.Approve(e.ID, true)
						}()
					}), nil)
					if asked != tc.asked || (len(r.calls) == 1) != tc.ran || tc.ran == strings.Contains(r.results(), "held back") || (tc.asked && !tc.ran) != strings.Contains(r.results(), "do it with a key") {
						t.Fatal(asked, r.got(), r.results())
					}
				})
			})
		}
	}
}

// The sizes hold on every picture a monitor gives. unit is how many of its
// pixels are one of a program's own.
func TestHowMuchMayChange(t *testing.T) {
	for _, screen := range []struct {
		w, h int
		unit float64
	}{{1280, 800, 1}, {1600, 900, .625}, {1600, 900, 1600. / 1920}, {1600, 1000, 1.25}} {
		box := func(x, y, w, h float64) image.Rectangle { // middle and size, in the program's own pixels
			at := func(v float64) int { return int(v * screen.unit) }
			return image.Rect(at(x-w/2), at(y-h/2), at(x+w/2), at(y+h/2))
		}
		digit := func(x, y float64) image.Rectangle { return box(x, y, 7, 11) }
		seconds := func(x, y float64) image.Rectangle { return box(x, y, 18, 13) } // of a clock in letters of 16
		bar := func(y float64) []image.Rectangle {                                 // a title, two numbers and a clock
			return []image.Rectangle{box(150, y, 200, 16), seconds(400, y), seconds(500, y), seconds(600, y)}
		}
		bottom := float64(screen.h)/screen.unit - 24
		for name, tc := range map[string]struct {
			changed []image.Rectangle
			why     string
			at      float64 // the height of the target, 100 if 0
		}{
			"bar at the top":                {changed: bar(24)},
			"bar at the bottom":             {changed: bar(bottom)},
			"bottom bar, target above it":   {changed: bar(bottom), at: bottom - 51},
			"target in the top bar":         {bar(24), "near", 24},
			"target in the bottom bar":      {bar(bottom), "near", bottom},
			"target beside the bar":         {bar(24), "near", 48},
			"name under the bar":            {[]image.Rectangle{box(60, 115, 88, 14)}, "moved", 500},
			"name at the left edge":         {[]image.Rectangle{box(45, 500, 88, 14)}, "moved", 0},
			"nothing":                       {},
			"digit at the height":           {[]image.Rectangle{digit(900, 100)}, "near", 0},
			"digit 30 below":                {[]image.Rectangle{digit(40, 130)}, "near", 0},
			"digit 80 below":                {[]image.Rectangle{digit(40, 180)}, "near", 0},
			"digit 150 below":               {[]image.Rectangle{digit(40, 250)}, "near", 0},
			"one clock":                     {[]image.Rectangle{seconds(900, 500)}, "", 0},
			"two clocks":                    {[]image.Rectangle{seconds(300, 500), seconds(600, 500)}, "", 0},
			"two clocks, one above another": {[]image.Rectangle{seconds(900, 430), seconds(900, 630)}, "", 0},
			"three clocks":                  {[]image.Rectangle{seconds(300, 500), seconds(600, 500), seconds(900, 500)}, "moved", 0},
			"caret":                         {[]image.Rectangle{box(300, 500, 2, 18)}, "", 0},
			"name far away":                 {[]image.Rectangle{box(60, 500, 88, 14)}, "moved", 0},
			"two letters of one name":       {[]image.Rectangle{digit(40, 500), digit(110, 500)}, "moved", 0},
			"tall and thin":                 {[]image.Rectangle{box(600, 550, 6, 80)}, "moved", 0},
			"clock near and name far":       {[]image.Rectangle{seconds(900, 100), box(60, 500, 88, 14)}, "moved", 0},
		} {
			a := image.NewRGBA(image.Rect(0, 0, screen.w, screen.h))
			b := image.NewRGBA(a.Rect)
			for _, r := range tc.changed {
				draw.Draw(b, r, image.White, image.Point{}, draw.Src)
			}
			if why := moved(a, b, []image.Point{image.Pt(60, int(cmp.Or(tc.at, 100)*screen.unit))}); (why == "") != (tc.why == "") || !strings.Contains(why, tc.why) {
				t.Errorf("%dx%d, %v: %s: %q", screen.w, screen.h, screen.unit, name, why)
			}
		}
	}
	if why := moved(image.NewRGBA(image.Rect(0, 0, 9, 9)), image.NewRGBA(image.Rect(0, 0, 9, 8)), nil); why == "" {
		t.Error("a picture of another size")
	}
}

func TestWhereSomethingChanged(t *testing.T) {
	spinner, clock := image.Rect(1200, 700, 1232, 732), image.Rect(40, 500, 58, 513)
	for where, changed := range map[string][]image.Rectangle{
		"changed, at the bottom right":                 {spinner, clock, image.Rect(0, 5, 900, 20)}, // a clock and a bar may change
		"changed, on the left":                         {image.Rect(20, 300, 300, 310), image.Rect(20, 340, 300, 350), image.Rect(20, 400, 300, 410)},
		"changed, at the bottom right and on the left": {spinner, image.Rect(20, 380, 90, 400)},
		"changed, in several places":                   {clock, clock.Add(image.Pt(500, 0)), clock.Add(image.Pt(1000, 0))},
		"meant for, at the top right":                  {image.Rect(1100, 100, 1118, 113), clock},
	} {
		a, b := image.NewRGBA(image.Rect(0, 0, 1280, 800)), image.NewRGBA(image.Rect(0, 0, 1280, 800))
		for _, r := range changed {
			draw.Draw(b, r, image.White, image.Point{}, draw.Src)
		}
		if why := moved(a, b, []image.Point{{60, 100}}); !strings.HasSuffix(why, where) {
			t.Errorf("%q, not %q", why, where)
		}
	}
}

// A turn that acted first gets no question. The same step, chosen again on the
// new picture, does. A model that never learns it ends the task.
func TestActingFirstAsksNothing(t *testing.T) {
	for _, act := range []string{"press a", "wait 5", "move 1 1"} {
		synctest.Test(t, func(t *testing.T) {
			r := script(act+"\nconfirm \"go\"\nclick 9 9", "say \"now\"\nconfirm \"go\"\nclick 9 9", `done "ok"`)
			if got := asks(t, r, true); len(got) != 1 || len(r.turns) != 3 || !strings.HasSuffix(r.got(), "click 9 9 left 1") {
				t.Fatal(got, r.got(), r.results())
			}
			if !strings.Contains(strings.Join(r.turns[1].Results, " "), "nobody was asked") {
				t.Fatal(r.turns[1].Results)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		r := script("press a\npress enter at 9 9 \"send it\"")
		said := ""
		want(t, r.run(Options{}, func(e Event) {
			if e.Kind == Confirm {
				t.Error("asked")
			} else if e.Kind == Say {
				said = e.Text
			}
		}), ErrStuck)
		if len(r.turns) != heldStop || strings.Contains(r.got(), "enter") || !strings.Contains(said, "after other steps") {
			t.Fatal(len(r.turns), r.got(), said)
		}
	})
}

func TestHeldBackYesesEndTheTask(t *testing.T) {
	var pictures [][]byte // after each move
	for i := range 8 {
		pictures = append(pictures, screen(image.Rect(0, 100, 100, 110+10*i)))
	}
	for name, tc := range map[string]struct {
		answers string // y or n for each question, s for a correction
		quiet   int    // the question during which nothing moves
		asked   int
		ends    bool
	}{
		"three in a row":       {"yyyyy", 0, 3, true},
		"one ran in between":   {"yyyyyy", 3, 6, true},
		"a no in between":      {"yynyyy", 0, 6, true},
		"a correction between": {"yysyyy", 0, 6, true},
		"two only":             {"yyn", 0, 3, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &rig{}
				asked, moves := 0, 0
				var said []string
				r.next = func(_ context.Context, _ Turn, emit func(string)) error {
					if asked == len(tc.answers) {
						emit(`done "ok"`)
						return nil
					}
					emit(`confirm "send"`)
					emit("press enter at 9 9")
					return nil
				}
				r.size = image.Pt(400, 300)
				r.picture = func() []byte { return pictures[moves] }
				err := r.run(Options{}, func(e Event) {
					switch e.Kind {
					case Say:
						said = append(said, e.Text)
					case Confirm:
						asked++
						n, how := asked, tc.answers[asked-1]
						go func() {
							time.Sleep(4 * time.Second)
							if n != tc.quiet {
								r.mu.Lock()
								moves++
								r.mu.Unlock()
							}
							if how == 's' {
								r.s.Say("instead")
							} else {
								r.s.Approve(e.ID, how == 'y')
							}
						}()
					}
				})
				if asked != tc.asked || errors.Is(err, ErrStuck) != tc.ends || (err == nil) == tc.ends {
					t.Fatal(asked, err, r.results())
				}
				told := slices.ContainsFunc(said, func(s string) bool {
					return strings.Contains(s, "something on the screen moved")
				})
				if told != tc.ends || tc.ends && !strings.Contains(err.Error(), "something on the screen moved") {
					t.Fatal(said, err)
				}
				if n := len(r.calls); (n == 1) != (tc.quiet > 0) {
					t.Fatal(r.got())
				}
			})
		})
	}
}

// A look that hangs or fails around the question never lets the step run.
func TestLooksAroundAQuestion(t *testing.T) {
	for name, after := range map[string]string{"before the question": Looking, "after the yes": Confirm} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &flaky{rig: script("confirm \"send\"\npress enter at 9 9", `done "ok"`)}
				blind := func() {
					r.mu.Lock()
					defer r.mu.Unlock()
					for n := range 40 {
						r.look = append(r.look, r.looks+1+n)
					}
				}
				r.s = New(r, r, r, Options{}, func(e Event) {
					if len(r.turns) == 1 && e.Kind == after && r.look == nil && after != Confirm {
						blind()
					}
					if e.Kind == Confirm {
						if after == Confirm {
							time.AfterFunc(4*time.Second, blind)
						}
						time.AfterFunc(5*time.Second, func() { r.s.Approve(e.ID, true) })
					}
				})
				_ = r.s.Run(context.Background(), "goal")
				if r.got() != "" || r.look == nil {
					t.Fatal(r.got(), r.results())
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		r, free, id := script("confirm \"send\"\npress enter at 9 9"), make(chan struct{}), 0
		r.onLook = func(context.Context) {
			if id > 0 {
				<-free
			}
		}
		want(t, r.run(Options{}, func(e Event) {
			if e.Kind == Confirm {
				id = e.ID
				r.s.Approve(id, true)
			}
		}), ErrStuck)
		close(free)
		if r.got() != "" || r.s.Approve(id, true) {
			t.Fatal("ran, or took a late yes", r.got())
		}
	})
}

// front is a rig whose person answers on the same desktop.
type front struct {
	*rig
	busy  func() bool
	floor func() (taken, again bool) // instead of busy
	aim   func() (bool, error)
	log   []string
}

func (f *front) Floor(context.Context) (taken, again bool) {
	if f.floor != nil {
		return f.floor()
	}
	busy := f.busy != nil && f.busy()
	return busy, busy
}
func (f *front) Return(context.Context) { f.log = append(f.log, "return") }
func (f *front) Invite(context.Context) {}
func (f *front) Aim(context.Context, string) (bool, error) {
	f.log = append(f.log, "aim")
	return f.aim()
}

// After a yes all is put back, the screen is compared, and the step is the next
// thing that happens. Keys whose program did not have the focus in the model's
// picture are not asked about: it gets that first, and the model a new picture.
func TestNothingBetweenTheYesAndTheStep(t *testing.T) {
	for name, tc := range map[string]struct {
		line   string
		aims   int   // how often the program of the keys lacks the focus
		aim    error // there is no such program
		types  int   // the person types on from this look after the yes, 0 for never, -1 for at once
		asked  int
		ran    bool
		result string
	}{
		"click":                     {line: "click 9 9", asked: 1, ran: true},
		"keys":                      {line: "press enter at 100 100", asked: 1, ran: true},
		"keys, no focus at first":   {line: "press enter at 100 100", aims: 1, asked: 1, ran: true, result: "it has it now"},
		"keys, nowhere":             {line: "press enter at 100 100", aim: errors.New("no window"), result: "no window"},
		"click, typed at once":      {line: "click 9 9", types: -1, asked: 1, result: "turned to you again"},
		"click, typed at last look": {line: "click 9 9", types: 2, asked: 1, result: "turned to you again"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &rig{size: image.Pt(400, 300)}
				f := &front{rig: r}
				looks, asked, busy, held := -1, 0, false, ""
				r.next = func(_ context.Context, _ Turn, emit func(string)) error {
					if asked > 0 || len(r.turns) > 2 {
						emit(`done "ok"`)
						return nil
					}
					emit(`confirm "go"`)
					emit(tc.line)
					return nil
				}
				r.picture = func() []byte {
					if looks >= 0 {
						looks++
						busy = busy || looks == tc.types
						f.log = append(f.log, "look")
					}
					return screen()
				}
				f.busy = func() bool { r.mu.Lock(); defer r.mu.Unlock(); return busy }
				f.aim = func() (bool, error) { tc.aims--; return tc.aims < 0 && tc.aim == nil, tc.aim }
				r.onAct = func(context.Context, string) error { f.log = append(f.log, "act"); return nil }
				f.s = New(f, f, r, Options{}, func(e Event) {
					switch e.Kind {
					case Confirm:
						asked++
						go func() {
							time.Sleep(3 * time.Second)
							r.mu.Lock()
							looks, f.log, busy = 0, nil, tc.types < 0
							r.mu.Unlock()
							f.s.Approve(e.ID, true)
							time.Sleep(5 * time.Second)
							r.mu.Lock()
							busy = false
							r.mu.Unlock()
						}()
					case Looking, Action:
						f.log = append(f.log, e.Kind)
					case Held:
						held = e.Text
					}
				})
				err := f.s.Run(t.Context(), "goal")
				if time.Sleep(10 * time.Second); err != nil { // the person's side ends too
					t.Fatal(err)
				}
				log := strings.Join(f.log, " ")
				if asked != tc.asked || (len(r.calls) == 1) != tc.ran || !strings.Contains(r.results(), tc.result) || (held != "") != (tc.types != 0) {
					t.Fatal(asked, r.got(), log, r.results(), held)
				}
				if tc.ran && !strings.HasPrefix(log, "return looking look look act action") {
					t.Fatal(log)
				}
			})
		})
	}
}

// An answer may take longer to write than a question stays open.
func TestAnAnswerWrittenForMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &front{rig: script(`ask "which"`, `done "ok"`)}
		var typing atomic.Bool
		f.busy = typing.Load
		f.s = New(f, f, f.rig, Options{}, func(e Event) {
			if e.Kind == Ask {
				typing.Store(true)
				time.AfterFunc(15*time.Minute, func() {
					typing.Store(false)
					if !f.s.Answer(e.ID, "blue") {
						t.Error("the question was closed")
					}
				})
			}
		})
		if err := f.s.Run(t.Context(), "goal"); err != nil {
			t.Fatal(err)
		}
	})
}

// A caret blinks at the height of the target, and a picture takes long. The
// caret must not decide by chance whether the step is asked about and done.
func TestACaretAndSlowPictures(t *testing.T) {
	for slow := time.Duration(0); slow <= 1100*time.Millisecond; slow += 50 * time.Millisecond {
		for phase := time.Duration(0); phase < 1060*time.Millisecond; phase += 265 * time.Millisecond {
			synctest.Test(t, func(t *testing.T) {
				r := script("confirm \"go\"\nclick 100 100", `done "ok"`)
				start := time.Now().Add(-phase)
				on, off := screen(image.Rect(150, 90, 152, 110)), screen()
				r.size = image.Pt(400, 300)
				r.onLook = func(context.Context) { time.Sleep(slow) }
				r.picture = func() []byte {
					if time.Since(start)/(530*time.Millisecond)%2 == 0 {
						return on
					}
					return off
				}
				if got := asks(t, r, true); len(got) != 1 || len(r.calls) != 1 {
					t.Errorf("a picture takes %v, phase %v: asked %d times, did %d", slow, phase, len(got), len(r.calls))
				}
			})
		}
	}
}

// The mouse rested on a row, which lights up, and the person moved it to answer.
// It goes back before the last comparison, but only if the screen does not fit.
func TestTheMouseGoesBack(t *testing.T) {
	for away, want := range map[bool]string{true: "move 100 100,move 100 100,click 100 100 left 1", false: "move 100 100,click 100 100 left 1"} {
		synctest.Test(t, func(t *testing.T) {
			f := &front{rig: script("move 100 100", "confirm \"go\"\nclick 100 100", `done "ok"`)}
			var lit atomic.Bool
			f.size = image.Pt(400, 300)
			f.onAct = func(_ context.Context, call string) error { lit.Store(true); return nil }
			f.picture = func() []byte {
				if lit.Load() {
					return screen(image.Rect(0, 80, 400, 120))
				}
				return screen()
			}
			f.s = New(f, f, f.rig, Options{}, func(e Event) {
				if e.Kind == Confirm {
					time.AfterFunc(3*time.Second, func() { lit.Store(!away); f.s.Approve(e.ID, true) })
				}
			})
			if err := f.s.Run(t.Context(), "goal"); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(f.calls, ","); got != want {
				t.Errorf("away %v: %s", away, got)
			}
		})
	}
}
