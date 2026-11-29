package alerts

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"
)

// Randomized worlds (see world below): afk pools check (Fresh) and
// several AFKs on the TUI channel (Pending, then Mark a while later),
// over one or two windows of one length, with readings that sometimes
// leave the reset out and resets that land a few minutes off. Asserted:
// a window's threshold is told at most once, and one that holds is told
// or was told.
//
// Only the rows marked strict fail the test. The others are logged. They
// trip on what can't be known from what the CLI says: a figure with no
// reset names no window, so with two windows the first record decides; a
// record that followed a reset reported a few minutes early ends before
// the window does, so a figure read in the window's last minutes, with
// the reset left out or reported later again, is told as new; two windows
// that reset within sameWindow of each other are one window as far as
// the reports go; and a line with no reset that is drawn hours after its
// figure was read, when its window has ended and nothing was on record
// while the figure was low, is written down as if it were of the window
// running now.
//
// A row is strict only when it held over 20,000 worlds, not the 100 that
// run here: AFK_WORLD_SEEDS=20000 runs them all. The rows with resets
// three minutes off pass most worlds and trip about once in a few
// thousand, on the early reset above, so none of them is strict.
func TestRandomWorlds(t *testing.T) {
	for _, c := range []struct {
		name   string
		groups int
		omit   float64
		drift  time.Duration
		tui    bool
		late   bool
		strict bool
		apart  time.Duration // how far apart two windows begin (2 hours when 0)
	}{
		{"check/1win/resets", 1, 0, 3 * time.Minute, false, false, false, 0},
		{"check/1win/omit30", 1, 0.3, 3 * time.Minute, false, false, false, 0},
		{"check/1win/omitall", 1, 1, 0, false, false, true, 0},
		{"check/2win/resets", 2, 0, 3 * time.Minute, false, false, false, 0},
		{"check/2win/omit30", 2, 0.3, 3 * time.Minute, false, false, false, 0},
		{"tui/1win/resets", 1, 0, 3 * time.Minute, true, false, false, 0},
		{"tui/1win/omit30", 1, 0.3, 3 * time.Minute, true, false, false, 0},
		{"tui/1win/omitall", 1, 1, 0, true, false, false, 0},
		{"tui/1win/resets/late", 1, 0, 3 * time.Minute, true, true, false, 0},
		{"tui/1win/omit30/late", 1, 0.3, 3 * time.Minute, true, true, false, 0},
		{"tui/1win/omitall/late", 1, 1, 0, true, true, false, 0},
		{"tui/2win/resets", 2, 0, 3 * time.Minute, true, false, false, 0},
		{"tui/2win/omit30", 2, 0.3, 3 * time.Minute, true, false, false, 0},
		{"tui/2win/resets/late", 2, 0, 3 * time.Minute, true, true, false, 0},
		{"check/1win/omit30/nodrift", 1, 0.3, 0, false, false, true, 0},
		{"tui/1win/omit30/nodrift", 1, 0.3, 0, true, false, true, 0},
		{"tui/1win/omit30/late/nodrift", 1, 0.3, 0, true, true, false, 0},
		{"tui/1win/resets/late/nodrift", 1, 0, 0, true, true, true, 0},
		{"check/2win/resets/nodrift", 2, 0, 0, false, false, true, 0},
		{"tui/2win/resets/late/nodrift", 2, 0, 0, true, true, true, 0},
		// Two windows that reset a quarter of an hour or so apart. More
		// than sameWindow apart as reported, each keeps its own alerts.
		// Within it (14 minutes, or 16 with a minute's drift either way)
		// the two can't be told from one window whose reset is reported
		// a little differently each time, and are told as one.
		{"check/2win/near16/nodrift", 2, 0, 0, false, false, true, 16 * time.Minute},
		{"check/2win/near14/nodrift", 2, 0, 0, false, false, false, 14 * time.Minute},
		{"tui/2win/near16/late/nodrift", 2, 0, 0, true, true, true, 16 * time.Minute},
		{"check/2win/near16/drift1", 2, 0, time.Minute, false, false, false, 16 * time.Minute},
		{"check/2win/near20/drift1", 2, 0, time.Minute, false, false, true, 20 * time.Minute},
		{"tui/2win/near16/drift1", 2, 0, time.Minute, true, false, false, 16 * time.Minute},
		{"check/2win/near16/drift3", 2, 0, 3 * time.Minute, false, false, false, 16 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			// AFK_WORLD_SEEDS runs more worlds than CI does.
			seeds := int64(100)
			if n, err := strconv.ParseInt(os.Getenv("AFK_WORLD_SEEDS"), 10, 64); err == nil && n > 0 {
				seeds = n
			}
			twice, lost, runs := 0, 0, 0
			first := map[string]string{}
			for seed := int64(1); seed <= seeds; seed++ {
				w := newWorld(seed, c.groups, c.omit, c.drift, c.apart)
				var vs []wViolation
				if c.tui {
					vs = wRunTUI(w, 400, c.late)
				} else {
					vs = wRunCheck(w, 400)
				}
				tw, lo, f := wCount(vs)
				if tw+lo > 0 {
					runs++
				}
				twice, lost = twice+tw, lost+lo
				for k, v := range f {
					if first[k] == "" {
						first[k] = v
					}
				}
			}
			switch {
			case twice+lost > 0 && c.strict:
				t.Errorf("%d of %d runs: %d told twice, %d lost\nfirst twice: %s\nfirst lost: %s", runs, seeds, twice, lost, first["twice"], first["lost"])
			case twice+lost > 0:
				t.Logf("(not strict) %d of %d runs: %d told twice, %d lost", runs, seeds, twice, lost)
			}
		})
	}
}

func wR(pct float64, now, resets time.Time) Reading {
	return Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(pct), Resets: resets, Observed: now}
}

// wAsk is the TUI asking what is new (Pending); wDrawn is it drawing a
// line a while later (Mark).
func wAsk(t *testing.T, path string, now time.Time, r Reading) []Alert {
	t.Helper()
	got, err := Pending(path, ChannelTUI, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wDrawn(t *testing.T, path string, as []Alert, now time.Time) {
	t.Helper()
	if err := Mark(path, ChannelTUI, as, now); err != nil {
		t.Fatal(err)
	}
}

// Two windows of one length, 25 minutes apart, each told (95% and 80%).
// A reading then leaves the reset out and is told at 95% (the first
// record decides, as TestAFigureWithNoResetIsHeldToTheFirstRecord wants).
// Writing that down folds the other window's record into this one and
// keeps only this one's reset, so the window told at 95% at 12:00 is told
// at 95% again at 12:03.
func TestAFigureWithNoResetLeavesTheOtherWindowsRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	w1, w2 := t0.Add(85*time.Minute), t0.Add(60*time.Minute)
	if got := lookAt(t, path, ChannelCheck, t0, wR(96, t0, w1)); got != "p/5h/used:95" {
		t.Fatalf("12:00, the window that resets 13:25: %q", got)
	}
	now := t0.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(85, now, w2)); got != "p/5h/used:80" {
		t.Fatalf("12:01, the window that resets 13:00: %q", got)
	}
	now = t0.Add(2 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(96, now, time.Time{})); got != "p/5h/used:95" {
		t.Fatalf("12:02, no reset: %q", got)
	}
	now = t0.Add(3 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, wR(96, now, w1)); got != "" {
		t.Errorf("12:03: the window that resets 13:25 was told at 95%% at 12:00 and is told again: %q", got)
	}
}

// One AFK asks at 12:00 for a 5-hour figure with no reset (96%) and
// draws its line at 15:40 (the Usage tab was open over the composer).
// The window turned over at 13:00; another AFK saw it low at 13:10 and
// told the new window's 95% at 15:30. The late line is of a figure read
// before the record's, yet it moves the record's span back to 12:00, so
// the record ends at 17:00 and the same window is told a second time.
func TestALateLineLeavesTheNextWindowsSpan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
	early := wAsk(t, path, at(12, 0), wR(96, at(12, 0), time.Time{}))
	if ids(early) != "p/5h/used:95" {
		t.Fatalf("12:00: %q", ids(early))
	}
	if got := wAsk(t, path, at(13, 10), wR(5, at(13, 10), time.Time{})); len(got) != 0 {
		t.Fatalf("13:10: %q", ids(got))
	}
	next := wAsk(t, path, at(15, 30), wR(96, at(15, 30), time.Time{}))
	if ids(next) != "p/5h/used:95" {
		t.Fatalf("15:30: %q", ids(next))
	}
	wDrawn(t, path, next, at(15, 30))
	wDrawn(t, path, early, at(15, 40))
	if got := wAsk(t, path, at(17, 5), wR(100, at(17, 5), time.Time{})); len(got) != 0 {
		t.Errorf("17:05: the window told at 95%% at 15:30 is told again: %q", ids(got))
	}
}

// The same late line, when the new window had only been told at 80%: it
// lifts the record to 95%, and the new window's own 95% is never told.
// With and without a reset on the new window's readings.
func TestALateLineLeavesTheNextWindowsAlert(t *testing.T) {
	at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
	for _, c := range []struct {
		name   string
		resets time.Time
	}{{"no reset reported", time.Time{}}, {"reset 18:00 reported", at(18, 0)}} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		early := wAsk(t, path, at(12, 0), wR(96, at(12, 0), time.Time{}))
		if ids(early) != "p/5h/used:95" {
			t.Fatalf("%s 12:00: %q", c.name, ids(early))
		}
		if got := wAsk(t, path, at(13, 10), wR(5, at(13, 10), c.resets)); len(got) != 0 {
			t.Fatalf("%s 13:10: %q", c.name, ids(got))
		}
		next := wAsk(t, path, at(15, 30), wR(85, at(15, 30), c.resets))
		if ids(next) != "p/5h/used:80" {
			t.Fatalf("%s 15:30: %q", c.name, ids(next))
		}
		wDrawn(t, path, next, at(15, 30))
		wDrawn(t, path, early, at(15, 40))
		if got := wAsk(t, path, at(16, 0), wR(96, at(16, 0), c.resets)); ids(got) != "p/5h/used:95" {
			t.Errorf("%s 16:00: the window that began at 13:00 is at 96%% and was only told at 80%%: got %q, want it told", c.name, ids(got))
		}
	}
}

// Two windows of one length that reset 16 minutes apart. The one that
// resets 13:00 was told at 80%, the other (13:16) at 95%. The first then
// reaches 96%, and its reset is reported a minute off (13:01), which is
// within a quarter of an hour of both records. Whichever was told first,
// the 13:00 window's 95% is new.
func TestAWindowNextToAnotherKeepsItsAlert(t *testing.T) {
	a, b := t0.Add(60*time.Minute), t0.Add(76*time.Minute)
	for _, order := range []string{"80% first", "95% first"} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		first, second := wR(85, t0, a), wR(96, t0.Add(time.Minute), b)
		if order == "95% first" {
			first, second = wR(96, t0, b), wR(85, t0.Add(time.Minute), a)
		}
		if got := lookAt(t, path, ChannelCheck, t0, first); got == "" {
			t.Fatalf("%s: 12:00 told nothing", order)
		}
		if got := lookAt(t, path, ChannelCheck, t0.Add(time.Minute), second); got == "" {
			t.Fatalf("%s: 12:01 told nothing", order)
		}
		now := t0.Add(2 * time.Minute)
		if got := lookAt(t, path, ChannelCheck, now, wR(96, now, a.Add(time.Minute))); got != "p/5h/used:95" {
			t.Errorf("%s: the window that resets 13:00 reached 96%% and was only told at 80%%: got %q", order, got)
		}
	}
}

// A small world for the review's randomized checks: one pool with one or
// two groups of models, each with its own 5-hour window. A reading gives
// the fullest group's figure, with that group's reset (sometimes left
// out, and landing a few minutes off each time).

type wGroup struct {
	offset time.Duration // the group's windows begin at start+offset+k*l
	rates  []float64     // percent an hour, per window
}

type wWorld struct {
	rng    *rand.Rand
	start  time.Time
	l      time.Duration
	groups []wGroup
	omit   float64       // how often a reading leaves the reset out
	drift  time.Duration // how far a reported reset lands from the true one
}

type wWin struct{ group, k int }

func (w *wWorld) at(g int, now time.Time) (k int, used float64, resets time.Time) {
	gr := w.groups[g]
	since := now.Sub(w.start.Add(gr.offset))
	k = int(since / w.l)
	begin := w.start.Add(gr.offset).Add(time.Duration(k) * w.l)
	used = gr.rates[k%len(gr.rates)] * now.Sub(begin).Hours()
	if used > 100 {
		used = 100
	}
	return k, used, begin.Add(w.l)
}

// reading is what the CLI says at now, and which window it is really of.
func (w *wWorld) reading(now time.Time) (Reading, wWin) {
	best, bestUsed := 0, -1.0
	for g := range w.groups {
		if _, u, _ := w.at(g, now); u > bestUsed {
			best, bestUsed = g, u
		}
	}
	k, used, resets := w.at(best, now)
	r := Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(used), Observed: now}
	if w.rng.Float64() >= w.omit {
		d := time.Duration(0)
		if w.drift > 0 {
			d = time.Duration(w.rng.Int63n(int64(2*w.drift))) - w.drift
		}
		r.Resets = resets.Add(d).Truncate(time.Second)
	}
	return r, wWin{best, k}
}

// wMem is alerts.json in memory, with Fresh, Pending and Mark as the
// file versions do them.
type wMem struct{ st state }

func newMem() *wMem {
	return &wMem{state{Schema: Schema, Fired: map[string]map[string]fired{}}}
}
func (m *wMem) fresh(ch string, res Result, now time.Time) []Alert {
	prune(&m.st, res, now)
	out := pending(&m.st, ch, res, now)
	record(&m.st, ch, out, now)
	return out
}
func (m *wMem) pend(ch string, res Result, now time.Time) []Alert {
	prune(&m.st, res, now)
	return pending(&m.st, ch, res, now)
}
func (m *wMem) mark(ch string, shown []Alert, now time.Time) {
	if len(shown) > 0 {
		record(&m.st, ch, shown, now)
	}
}

type wViolation struct {
	kind string // "twice" or "lost"
	text string
}

// wRunCheck drives afk pools check (Fresh) over the world.
func wRunCheck(w *wWorld, looks int) []wViolation {
	var out []wViolation
	mem := newMem()
	told := map[wWin]int{} // highest threshold told per window
	now := w.start.Add(time.Minute)
	var log []string
	for i := 0; i < looks; i++ {
		now = now.Add(time.Duration(1+w.rng.Intn(40)) * time.Minute)
		r, win := w.reading(now)
		res := Evaluate([]Reading{r}, defaults, now, time.UTC)
		got := mem.fresh(ChannelCheck, res, now)
		log = append(log, fmt.Sprintf("%s win=%v used=%.0f resets=%s -> %s", now.Format("02 15:04"), win, *r.UsedPct, wClock(r.Resets), ids(got)))
		for _, a := range got {
			if a.Kind != KindUsed {
				continue
			}
			if told[win] >= a.Threshold {
				out = append(out, wViolation{"twice", fmt.Sprintf("window %v told at %d again (was told at %d)\n%s", win, a.Threshold, told[win], wTail(log))})
			}
			told[win] = max(told[win], a.Threshold)
		}
		for _, a := range res.Active {
			if a.Kind == KindUsed && told[win] < a.Threshold {
				out = append(out, wViolation{"lost", fmt.Sprintf("window %v holds %d and it was never told (told %d)\n%s", win, a.Threshold, told[win], wTail(log))})
				told[win] = a.Threshold // say it once
			}
		}
	}
	return out
}

type wDraw struct {
	at    time.Time
	asked time.Time
	win   wWin
	as    []Alert
}

// wRunTUI drives several AFKs on the TUI channel: each asks (Pending)
// and draws (Mark) a while later, or never.
func wRunTUI(w *wWorld, looks int, late bool) []wViolation {
	var out []wViolation
	mem := newMem()
	type mark struct {
		at time.Time
		th int
	}
	drawn := map[wWin][]mark{}
	var queue []wDraw
	now := w.start.Add(time.Minute)
	var log []string
	flush := func(until time.Time) {
		sort.SliceStable(queue, func(i, j int) bool { return queue[i].at.Before(queue[j].at) })
		for len(queue) > 0 && !queue[0].at.After(until) {
			d := queue[0]
			queue = queue[1:]
			mem.mark(ChannelTUI, d.as, d.at)
			log = append(log, fmt.Sprintf("%s DRAW of %s win=%v %s", d.at.Format("02 15:04"), d.asked.Format("02 15:04"), d.win, ids(d.as)))
			for _, a := range d.as {
				if a.Kind != KindUsed {
					continue
				}
				for _, m := range drawn[d.win] {
					if m.at.Before(d.asked) && m.th >= a.Threshold {
						out = append(out, wViolation{"twice", fmt.Sprintf("window %v drawn at %d again: it was drawn at %d before this one was asked for\n%s", d.win, a.Threshold, m.th, wTail(log))})
						break
					}
				}
				drawn[d.win] = append(drawn[d.win], mark{d.at, a.Threshold})
			}
		}
	}
	for i := 0; i < looks; i++ {
		now = now.Add(time.Duration(1+w.rng.Intn(40)) * time.Minute)
		flush(now)
		r, win := w.reading(now)
		res := Evaluate([]Reading{r}, defaults, now, time.UTC)
		got := mem.pend(ChannelTUI, res, now)
		log = append(log, fmt.Sprintf("%s ASK win=%v used=%.0f resets=%s -> %s", now.Format("02 15:04"), win, *r.UsedPct, wClock(r.Resets), ids(got)))
		for _, a := range res.Active {
			if a.Kind != KindUsed {
				continue
			}
			pend := false
			for _, g := range got {
				pend = pend || g.ID == a.ID
			}
			if pend {
				continue
			}
			ok := false
			for _, m := range drawn[win] {
				ok = ok || m.th >= a.Threshold
			}
			// One asked for and not drawn yet is not lost either, as
			// long as it is still to be drawn.
			for _, q := range queue {
				for _, qa := range q.as {
					ok = ok || (q.win == win && qa.Threshold >= a.Threshold)
				}
			}
			if !ok {
				out = append(out, wViolation{"lost", fmt.Sprintf("window %v holds %d, it is not new and it was never drawn\n%s", win, a.Threshold, wTail(log))})
				drawn[win] = append(drawn[win], mark{now, a.Threshold})
			}
		}
		if len(got) == 0 {
			continue
		}
		delay := time.Duration(0)
		switch p := w.rng.Float64(); {
		case p < 0.70:
		case p < 0.90:
			delay = time.Duration(1+w.rng.Intn(90)) * time.Minute
		case late && p < 0.96:
			delay = time.Duration(100+w.rng.Intn(320)) * time.Minute
		default:
			continue // closed before it was drawn
		}
		queue = append(queue, wDraw{at: now.Add(delay), asked: now, win: win, as: got})
		flush(now)
	}
	return out
}

func wClock(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("15:04")
}

func wTail(log []string) string {
	n := max(len(log)-14, 0)
	s := ""
	for _, l := range log[n:] {
		s += "    " + l + "\n"
	}
	return s
}

func newWorld(seed int64, groups int, omit float64, drift, apart time.Duration) *wWorld {
	if apart == 0 {
		apart = 2 * time.Hour
	}
	rng := rand.New(rand.NewSource(seed))
	w := &wWorld{rng: rng, start: t0, l: 5 * time.Hour, omit: omit, drift: drift}
	for g := 0; g < groups; g++ {
		gr := wGroup{offset: time.Duration(g) * apart}
		for i := 0; i < 12; i++ {
			// 80% never sooner than 100 minutes into a window, so a look
			// (at most 40 minutes apart) always sees the new window low.
			gr.rates = append(gr.rates, 4+rng.Float64()*44)
		}
		w.groups = append(w.groups, gr)
	}
	return w
}

func wCount(vs []wViolation) (twice, lost int, first map[string]string) {
	first = map[string]string{}
	for _, v := range vs {
		if v.kind == "twice" {
			twice++
		} else {
			lost++
		}
		if first[v.kind] == "" {
			first[v.kind] = v.text
		}
	}
	return
}

// The reviewer's random world, the row that was not strict: a line with
// no reset is drawn hours late, when its window has ended and its record
// is gone. What it writes is of a figure read before the window running
// now began, so it does not stand for that window: the next window's own
// 95% is still told.
func TestALateLineWrittenAfterItsWindowIsNotTheNextWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
	// 16:56, the window that resets 17:00: 98%, no reset given.
	early := wAsk(t, path, at(16, 56), wR(98, at(16, 56), time.Time{}))
	if ids(early) != "p/5h/used:95" {
		t.Fatalf("16:56: %q", ids(early))
	}
	// The next window (resets 22:00) reaches 80%.
	if got := wAsk(t, path, at(17, 29), wR(20, at(17, 29), at(22, 0))); len(got) != 0 {
		t.Fatalf("17:29: %q", ids(got))
	}
	next := wAsk(t, path, at(18, 57), wR(80, at(18, 57), at(22, 0)))
	if ids(next) != "p/5h/used:80" {
		t.Fatalf("18:57: %q", ids(next))
	}
	// The old line is drawn first, then the new one.
	wDrawn(t, path, early, at(19, 9))
	wDrawn(t, path, next, at(19, 10))
	if got := wAsk(t, path, at(19, 33), wR(100, at(19, 33), at(22, 0))); ids(got) != "p/5h/used:95" {
		t.Errorf("19:33: the window that resets 22:00 is full and was only told at 80%%: got %q", ids(got))
	}
}

// A line with no reset, drawn after the reset its record knew has passed:
// that reset is over, so the record does not take it (it would end the
// moment it was written, and the same figure would be told again).
func TestALineDrawnAfterTheKnownResetDoesNotTakeIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	at := func(h, m int) time.Time { return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute) }
	first := wAsk(t, path, at(12, 0), wR(85, at(12, 0), at(13, 0)))
	wDrawn(t, path, first, at(12, 0))
	late := wAsk(t, path, at(12, 50), wR(96, at(12, 50), time.Time{}))
	if ids(late) != "p/5h/used:95" {
		t.Fatalf("12:50: %q", ids(late))
	}
	wDrawn(t, path, late, at(13, 5))
	if got := wAsk(t, path, at(13, 6), wR(97, at(13, 6), time.Time{})); len(got) != 0 {
		t.Errorf("13:06: the line drawn a minute ago is told again: %q", ids(got))
	}
}

// Which record an alert is held against, when more than one could be its
// window's.
func TestTheClosestRecordDecides(t *testing.T) {
	r := func(h, m int) string {
		return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute).UTC().Format(time.RFC3339)
	}
	alert := func(th int, resets string) Alert {
		return Alert{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: th, Resets: resets}
	}
	for name, c := range map[string]struct {
		rec  fired
		a    Alert
		want bool
	}{
		"the closer of two, told lower":  {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 80, Also: []fired{{At: r(12, 0), Resets: r(13, 16), Threshold: 95}}}, alert(95, r(13, 1)), false},
		"the closer of two, told higher": {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 16), Threshold: 80}}}, alert(95, r(13, 1)), true},
		"the closer is the other record": {fired{At: r(12, 0), Resets: r(13, 16), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 0), Threshold: 80}}}, alert(95, r(13, 1)), false},
		"two as close as each other":     {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 80, Also: []fired{{At: r(12, 0), Resets: r(13, 10), Threshold: 95}}}, alert(95, r(13, 5)), true},
		"two on one reset":               {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 80, Also: []fired{{At: r(12, 0), Resets: r(13, 0), Threshold: 95}}}, alert(95, r(13, 0)), true},
		// A record that knows its reset is the better sign than one that
		// doesn't.
		"a record with no reset beside one with": {fired{At: r(12, 0), Read: r(12, 0), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 10), Threshold: 80}}}, alert(95, r(13, 5)), false},
		"a record with no reset alone":           {fired{At: r(12, 0), Read: r(12, 0), Threshold: 95}, alert(95, r(13, 5)), true},
		"none covers":                            {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 95}, alert(80, r(18, 0)), false},
		"no reset on the alert: the first":       {fired{At: r(12, 0), Resets: r(13, 0), Threshold: 80, Also: []fired{{At: r(12, 0), Resets: r(13, 30), Threshold: 95}}}, alert(95, ""), false},
	} {
		if got := c.rec.shown(c.a); got != c.want {
			t.Errorf("%s: shown %v, want %v", name, got, c.want)
		}
	}
}

// Only the record closest to the reset said now follows it. One that has
// ended makes way for a window still running, which stays where it is
// when it is not the closest.
func TestOnlyTheClosestRecordFollowsTheReset(t *testing.T) {
	r := func(h, m int) string {
		return t0.Add(time.Duration(h-12)*time.Hour + time.Duration(m)*time.Minute).UTC().Format(time.RFC3339)
	}
	state := func(f fired) *state {
		return &state{Schema: Schema, Fired: map[string]map[string]fired{ChannelCheck: {"p/5h/used": f}}}
	}
	res := func(resets string) Result {
		return Result{Active: []Alert{{Pool: "p", Window: "5h", Kind: KindUsed, Threshold: 95, Resets: resets}}}
	}
	now := t0.Add(61 * time.Minute) // 13:01
	// The record's own reset, as last said, passed at 13:00; another
	// window runs to 13:20. The reset said now is 13:08, closest to the
	// first: that window is still running, its record follows and stays,
	// and the other is left where it is.
	st := state(fired{At: r(12, 0), Resets: r(13, 0), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 20), Threshold: 80}}})
	prune(st, res(r(13, 8)), now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Resets != r(13, 8) || f.Threshold != 95 || len(f.Also) != 1 || f.Also[0].Resets != r(13, 20) || f.Also[0].Threshold != 80 {
		t.Errorf("after a reset said as 13:08: %+v", f)
	}
	// With no word on it now, a record whose reset has passed gives way
	// to the window that runs on.
	st = state(fired{At: r(12, 0), Resets: r(13, 0), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 20), Threshold: 80}}})
	prune(st, Result{}, now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Resets != r(13, 20) || f.Threshold != 80 || len(f.Also) != 0 {
		t.Errorf("the window that runs to 13:20 was moved or lost: %+v", f)
	}
	// Both running, 16 minutes apart: the reset said now is a minute off
	// the first.
	now = t0.Add(2 * time.Minute)
	st = state(fired{At: r(12, 0), Resets: r(13, 16), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 0), Threshold: 80}}})
	prune(st, res(r(13, 1)), now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Resets != r(13, 16) || len(f.Also) != 1 || f.Also[0].Resets != r(13, 1) {
		t.Errorf("after a reset a minute off the 13:00 window: %+v", f)
	}
	// As close to both: both are that window's, and both follow.
	st = state(fired{At: r(12, 0), Resets: r(13, 10), Threshold: 95, Also: []fired{{At: r(12, 0), Resets: r(13, 0), Threshold: 80}}})
	prune(st, res(r(13, 5)), now)
	if f := st.Fired[ChannelCheck]["p/5h/used"]; f.Resets != r(13, 5) || len(f.Also) != 1 || f.Also[0].Resets != r(13, 5) {
		t.Errorf("after a reset between the two: %+v", f)
	}
}
