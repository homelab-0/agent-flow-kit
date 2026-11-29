package alerts

import (
	"math/rand"
	"path/filepath"
	"testing"
	"time"
)

// --- a randomized run over groups of 5-hour windows -------------------

type simWorld struct {
	groups  int
	offset  []time.Duration // each group's window phase
	rate    map[[2]int]float64
	cur     map[int][2]float64 // window index, share used
	rng     *rand.Rand
	jitter  time.Duration
	missing float64 // chance a reading comes without a reset
}

const simLen = 5 * time.Hour

func (w *simWorld) win(g int, now time.Time) (k int, end time.Time) {
	d := now.Sub(t0) + w.offset[g]
	k = int(d / simLen)
	end = t0.Add(time.Duration(k+1)*simLen - w.offset[g])
	return
}

// used is a group's share of its window: it grows in bursts, so the
// groups overtake each other, and starts over when the window does.
func (w *simWorld) used(g int, now time.Time) float64 {
	k, _ := w.win(g, now)
	if w.cur == nil {
		w.cur = map[int][2]float64{}
	}
	c := w.cur[g]
	if int(c[0]) != k {
		c = [2]float64{float64(k), 0}
	}
	if w.rng.Intn(2) == 0 {
		c[1] += float64(w.rng.Intn(20))
	}
	if c[1] > 100 {
		c[1] = 100
	}
	w.cur[g] = c
	return c[1]
}

// reading is the fullest group's window, as a CLI would report it.
func (w *simWorld) reading(now time.Time) (Reading, int, int) {
	best, bu := 0, -1.0
	for g := 0; g < w.groups; g++ {
		if u := w.used(g, now); u > bu {
			best, bu = g, u
		}
	}
	k, end := w.win(best, now)
	r := Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(bu), Observed: now}
	if w.rng.Float64() >= w.missing {
		j := time.Duration(0)
		if w.jitter > 0 {
			j = time.Duration(w.rng.Int63n(int64(2*w.jitter))) - w.jitter
		}
		r.Resets = end.Add(j).Truncate(time.Second)
	}
	return r, best, k
}

// simActive is the threshold of the used alert that holds, 0 for none.
func simActive(res Result) int {
	for _, a := range res.Active {
		if a.Kind == KindUsed {
			return a.Threshold
		}
	}
	return 0
}

func simThreshold(u float64) int {
	switch {
	case u >= 95:
		return 95
	case u >= 80:
		return 80
	}
	return 0
}

// Resets always reported, drifting by a few minutes; one, two or three
// groups; three channels. Each (group, window) is to be told at most once
// per threshold on a channel, and a threshold that holds when a channel
// looks is told then or was told before.
func TestRandomWindowsToldOnceAndNeverLost(t *testing.T) {
	for seed := int64(1); seed <= 9; seed++ {
		rng := rand.New(rand.NewSource(seed))
		w := &simWorld{groups: 1 + int(seed%3), rate: map[[2]int]float64{}, rng: rng, jitter: 5 * time.Minute}
		for g := 0; g < w.groups; g++ {
			w.offset = append(w.offset, time.Duration(g)*70*time.Minute+time.Duration(rng.Intn(20))*time.Minute)
		}
		path := filepath.Join(t.TempDir(), "alerts.json")
		type id struct {
			ch   string
			g, k int
		}
		told := map[id]int{} // highest threshold told
		now := t0
		for step := 0; step < 250; step++ {
			now = now.Add(time.Duration(1+rng.Intn(25)) * time.Minute)
			r, g, k := w.reading(now)
			res := Evaluate([]Reading{r}, defaults, now, time.UTC)
			// What the reading itself calls for: its threshold while the
			// reset it reports is ahead, nothing once that has passed.
			thr := 0
			if r.Resets.After(now) {
				thr = simThreshold(*r.UsedPct)
			}
			if got := simActive(res); got != thr {
				t.Fatalf("seed %d step %d: a reading at %v%% that resets %s is raised at %d%%, want %d%%", seed, step, *r.UsedPct, r.Resets.Sub(now), got, thr)
			}
			for _, ch := range []string{ChannelCheck, ChannelDesktop, ChannelTUI} {
				if ch == ChannelDesktop && rng.Intn(3) == 0 {
					continue // not every look goes to the desktop
				}
				var got []Alert
				var err error
				if ch == ChannelTUI {
					got, err = Pending(path, ch, res, now)
					if err == nil && len(got) > 0 {
						// Drawn at once, marked with the time it was asked at.
						err = Mark(path, ch, got, now)
					}
				} else {
					got, err = Fresh(path, ch, res, now)
				}
				if err != nil {
					t.Fatal(err)
				}
				gotThr := 0
				for _, a := range got {
					if a.Kind == KindUsed {
						gotThr = a.Threshold
					}
				}
				key := id{ch, g, k}
				switch {
				case gotThr > 0 && told[key] >= gotThr:
					t.Fatalf("seed %d step %d %s %s: group %d window %d told again at %d%% (told at %d%% before); reading %v%% resets %s",
						seed, step, now.Format("Jan 2 15:04"), ch, g, k, gotThr, told[key], *r.UsedPct, r.Resets.Format("15:04"))
				case gotThr == 0 && thr > told[key]:
					t.Fatalf("seed %d step %d %s %s: group %d window %d at %v%% (threshold %d) was never told (told %d)",
						seed, step, now.Format("Jan 2 15:04"), ch, g, k, *r.UsedPct, thr, told[key])
				}
				if gotThr > 0 {
					if gotThr != thr {
						t.Fatalf("seed %d: told %d for a figure at threshold %d", seed, gotThr, thr)
					}
					told[key] = gotThr
				}
			}
		}
	}
}

// A 5-hour figure with no reset time, read at 12:00 and first looked at at
// 16:50: told, with "(read 4h ago)". Codex runs again at 16:55 and reports
// 86%, still with no reset. That reading was taken inside the five hours
// the first one stands for, so by the rule the docs give ("a figure read
// after it is a later window's") nothing says it is another window. The
// record ends five hours after the first figure was READ (17:00), and the
// same share is told again ten minutes after the first time.
func TestAFigureReadInsideTheHeldSpanIsNotToldAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	first := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(85), FiveHourPct: f(85), Observed: t0}
	shownAt := t0.Add(4*time.Hour + 50*time.Minute)
	if got := lookAt(t, path, ChannelCheck, shownAt, first); got != "openai-plus/5h/used:80" {
		t.Fatalf("16:50: %q", got)
	}
	readAgain := t0.Add(4*time.Hour + 55*time.Minute)
	second := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(86), FiveHourPct: f(86), Observed: readAgain}
	if got := lookAt(t, path, ChannelCheck, readAgain, second); got != "" {
		t.Fatalf("16:55: %q", got)
	}
	for now := readAgain.Add(time.Minute); now.Before(shownAt.Add(5 * time.Hour)); now = now.Add(time.Minute) {
		if got := lookAt(t, path, ChannelCheck, now, second); got != "" {
			t.Fatalf("told at %s and again at %s (%s), from a figure read at %s, five minutes after the first was told",
				shownAt.Format("15:04"), now.Format("15:04"), got, readAgain.Format("15:04"))
		}
	}
}

// AFK's TUI as it really calls: Pending when it starts, Mark once the
// line is drawn, with the time it is drawn at (cmd/afk tuiAlerts). Several
// AFKs are open, each drawing some steps after it asked. Resets are
// always reported. A window's alert that one AFK had drawn before another
// asked is not drawn by that other one.
func TestRandomTUIsThatDrawLate(t *testing.T) {
	for seed := int64(1); seed <= 9; seed++ {
		rng := rand.New(rand.NewSource(seed))
		w := &simWorld{groups: 1 + int(seed%3), rate: map[[2]int]float64{}, rng: rng, jitter: 5 * time.Minute}
		for g := 0; g < w.groups; g++ {
			w.offset = append(w.offset, time.Duration(g)*70*time.Minute+time.Duration(rng.Intn(20))*time.Minute)
		}
		path := filepath.Join(t.TempDir(), "alerts.json")
		type id struct{ g, k int }
		type session struct {
			asked time.Time
			got   []Alert
			key   id
			draw  int // the step it is drawn at
		}
		drawn := map[id]int{}         // highest threshold drawn
		drawnAt := map[id]time.Time{} // when
		var open []session
		now := t0
		for step := 0; step < 250; step++ {
			now = now.Add(time.Duration(1+rng.Intn(25)) * time.Minute)
			// Lines that are drawn now.
			rest := open[:0]
			for _, s := range open {
				if s.draw > step {
					rest = append(rest, s)
					continue
				}
				if err := Mark(path, ChannelTUI, s.got, now); err != nil {
					t.Fatal(err)
				}
				for _, a := range s.got {
					if drawn[s.key] >= a.Threshold && drawnAt[s.key].Before(s.asked) {
						t.Fatalf("seed %d step %d: group %d window %d drawn at %d%% by an AFK that asked at %s, after another drew it at %s",
							seed, step, s.key.g, s.key.k, a.Threshold, s.asked.Format("Jan 2 15:04"), drawnAt[s.key].Format("Jan 2 15:04"))
					}
					if a.Threshold > drawn[s.key] {
						drawn[s.key], drawnAt[s.key] = a.Threshold, now
					}
				}
			}
			open = rest
			r, g, k := w.reading(now)
			res := Evaluate([]Reading{r}, defaults, now, time.UTC)
			// The status bar runs too, on its own channel.
			if _, err := Fresh(path, ChannelDesktop, res, now); err != nil {
				t.Fatal(err)
			}
			if rng.Intn(2) == 0 {
				continue // no AFK is started at this step
			}
			got, err := Pending(path, ChannelTUI, res, now)
			if err != nil {
				t.Fatal(err)
			}
			var used []Alert
			for _, a := range got {
				if a.Kind == KindUsed {
					used = append(used, a)
				}
			}
			if len(used) > 0 {
				open = append(open, session{asked: now, got: used, key: id{g, k}, draw: step + rng.Intn(30)})
			} else if th := simActive(res); th > drawn[id{g, k}] {
				// It holds and no AFK has drawn it. One that asked and
				// hasn't drawn yet has recorded nothing, so it is still
				// pending for this one.
				t.Fatalf("seed %d step %d: group %d window %d at %d%% is neither drawn nor pending", seed, step, g, k, th)
			}
		}
	}
}

// The span a reset-less record stands for ends a window's length after
// its figure was read, to the second: a figure read then is the next
// window's and is told.
func TestAFigureReadWhenTheSpanEndsIsTheNextWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	first := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(85), FiveHourPct: f(85), Observed: t0}
	if got := lookAt(t, path, ChannelCheck, t0.Add(time.Minute), first); got != "openai-plus/5h/used:80" {
		t.Fatalf("first: %q", got)
	}
	end := t0.Add(5 * time.Hour)
	inside := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(86), FiveHourPct: f(86), Observed: end.Add(-time.Second)}
	if got := lookAt(t, path, ChannelCheck, end, inside); got != "" {
		t.Errorf("a figure read a second before the span ended was told again: %q", got)
	}
	next := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(86), FiveHourPct: f(86), Observed: end}
	if got := lookAt(t, path, ChannelCheck, end, next); got != "openai-plus/5h/used:80" {
		t.Errorf("a figure read as the span ended is the next window's: %q", got)
	}
}

// A higher share told from a later figure in the same span doesn't move
// the span: it still ends a window's length after the first figure.
func TestAHigherShareDoesNotMoveTheSpan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	codex := func(used float64, read time.Time) Reading {
		return Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(used), FiveHourPct: f(used), Observed: read}
	}
	if got := lookAt(t, path, ChannelCheck, t0.Add(time.Minute), codex(85, t0)); got != "openai-plus/5h/used:80" {
		t.Fatalf("first: %q", got)
	}
	later := t0.Add(4 * time.Hour)
	if got := lookAt(t, path, ChannelCheck, later, codex(96, later)); got != "openai-plus/5h/used:95" {
		t.Fatalf("the higher share: %q", got)
	}
	// 17:30: a figure read after the first span ended, at the same share.
	after := t0.Add(5*time.Hour + 30*time.Minute)
	if got := lookAt(t, path, ChannelCheck, after, codex(96, after)); got != "openai-plus/5h/used:95" {
		t.Errorf("a figure read after the span that began at 12:00 is the next window's: %q", got)
	}
}

// A window set aside under another's record follows its own reset as the
// CLI reports it, a few minutes off each time.
func TestAWindowSetAsideFollowsItsReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	sooner, later := t0.Add(time.Hour), t0.Add(3*time.Hour)
	at := func(now time.Time, used float64, resets time.Time) string {
		return lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(used), Resets: resets, Observed: now})
	}
	if got := at(t0, 85, sooner); got != "p/5h/used:80" {
		t.Fatalf("first: %q", got)
	}
	if got := at(t0.Add(10*time.Minute), 90, later); got != "p/5h/used:80" {
		t.Fatalf("the other window: %q", got)
	}
	// The first window again, now said to reset four minutes later.
	drift := sooner.Add(4 * time.Minute)
	if got := at(t0.Add(20*time.Minute), 86, drift); got != "" {
		t.Fatalf("the first window with its reset a little later: %q", got)
	}
	// After the reset it first gave and before the one it gives now.
	if got := at(sooner.Add(2*time.Minute), 87, drift); got != "" {
		t.Errorf("told again in the same window, whose reset had only moved: %q", got)
	}
}

// A share marked late, lower than one already told for that window while
// another window's record took its place, doesn't bring the higher one
// back.
func TestALateMarkKeepsTheHigherShareOfAWindowSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	sooner, later := t0.Add(2*time.Hour), t0.Add(4*time.Hour)
	res := func(now time.Time, used float64, resets time.Time) Result {
		return Evaluate([]Reading{{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(used), Resets: resets, Observed: now}}, defaults, now, time.UTC)
	}
	// One AFK asks at 80% and doesn't draw yet.
	asked, err := Pending(path, ChannelTUI, res(t0, 85, sooner), t0)
	if err != nil || ids(asked) != "p/5h/used:80" {
		t.Fatalf("asked: %q %v", ids(asked), err)
	}
	// Another shows 95% of that window, then the other window.
	for i, r := range []Result{res(t0.Add(time.Minute), 96, sooner), res(t0.Add(2*time.Minute), 97, later)} {
		if got, err := Fresh(path, ChannelTUI, r, t0.Add(time.Duration(i+1)*time.Minute)); err != nil || ids(got) != "p/5h/used:95" {
			t.Fatalf("shown %d: %q %v", i, ids(got), err)
		}
	}
	// The first AFK draws its 80% line.
	if err := Mark(path, ChannelTUI, asked, t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	now := t0.Add(4 * time.Minute)
	if got, err := Fresh(path, ChannelTUI, res(now, 96, sooner), now); err != nil || ids(got) != "" {
		t.Errorf("95%% of the first window, shown at 12:01, is shown again: %q %v", ids(got), err)
	}
}

// However many windows share a name, a record holds only so many.
func TestARecordHoldsOnlySoManyWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	for i := 0; i < maxAlso+6; i++ {
		now := t0.Add(time.Duration(i) * time.Minute)
		// Each window resets half an hour after the one before it.
		resets := t0.Add(time.Hour + time.Duration(i)*30*time.Minute)
		if got := lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(85), Resets: resets, Observed: now}); got != "p/5h/used:80" {
			t.Fatalf("window %d: %q", i, got)
		}
	}
	st := readState(path)
	rec, ok := st.Fired[ChannelCheck]["p/5h/used"]
	if !ok || len(rec.Also) != maxAlso {
		t.Errorf("the record holds %d other windows, want %d", len(rec.Also), maxAlso)
	}
}
