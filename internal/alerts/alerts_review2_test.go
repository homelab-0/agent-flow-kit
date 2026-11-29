package alerts

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func lookAt(t *testing.T, path, ch string, now time.Time, rs ...Reading) string {
	t.Helper()
	fresh, err := Fresh(path, ch, Evaluate(rs, defaults, now, time.UTC), now)
	if err != nil {
		t.Fatal(err)
	}
	return ids(fresh)
}

// One stale reading: a 5-hour figure with no reset reported. The CLI is not
// asked again (discovery.auto off keeps a report until the next scan). The
// 5-hour window the figure was read in is over after five hours, whatever
// its reset was, yet the same figure is raised again every five hours.
func TestAStaleFigureWithoutAResetIsRaisedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	r := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(85), FiveHourPct: f(85), Observed: t0}
	var fired []string
	for i := 0; i <= 26*60; i += 1 {
		now := t0.Add(time.Duration(i) * time.Minute)
		res := Evaluate([]Reading{r}, defaults, now, time.UTC)
		fresh, err := Fresh(path, ChannelDesktop, res, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range fresh {
			fired = append(fired, now.Sub(t0).String()+" "+a.Text)
		}
	}
	for _, s := range fired {
		t.Log(s)
	}
	if len(fired) != 1 {
		t.Errorf("one reading of one 5-hour window raised %d alerts in 26 hours, want 1", len(fired))
	}
}

// A figure for the 5-hour window read more than five hours ago is of a
// window that is over, even when the CLI gave no reset.
func TestAFigureOlderThanItsWindowRaisesNothing(t *testing.T) {
	now := t0.Add(11 * time.Hour)
	r := Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(50), Resets: t0.Add(100 * time.Hour), FiveHourPct: f(90), Observed: t0}
	res := Evaluate([]Reading{r}, defaults, now, time.UTC)
	for _, a := range res.Active {
		t.Logf("%s %q", a.ID, a.Text)
	}
	if len(res.Active) != 0 {
		t.Errorf("a 5-hour figure read 11 hours ago raised %q", ids(res.Active))
	}
}

// A limit the CLI doesn't name (a third window) is the fullest at 85%,
// with no reset given: its alert is raised and recorded. The next day
// that limit has reset and the 5-hour window is the pool's main figure,
// so the unnamed limit isn't reported at all and nothing says its window
// turned over. Two days on it is at 85% again, in a new window, now with
// a reset time: the record of the old window still covers it (a record
// with no reset covers any reset of a window AFK has no length for), so
// the new window's alert is not raised, for up to eight days.
func TestAnUnnamedLimitIsRaisedAgainInItsNextWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if got := lookAt(t, path, ChannelCheck, t0, Reading{Pool: "p", Name: "claude", UsedPct: f(85), FiveHourPct: f(20)}); got != "p/limit/used:80" {
		t.Fatalf("first %q", got)
	}
	d2 := t0.Add(24 * time.Hour)
	if got := lookAt(t, path, ChannelCheck, d2, Reading{Pool: "p", Name: "claude", Window: "5h", UsedPct: f(30), FiveHourPct: f(30), Resets: d2.Add(3 * time.Hour)}); got != "" {
		t.Fatalf("day 2 %q", got)
	}
	d3 := t0.Add(72 * time.Hour)
	if got := lookAt(t, path, ChannelCheck, d3, Reading{Pool: "p", Name: "claude", UsedPct: f(85), FiveHourPct: f(20), Resets: d3.Add(20 * time.Hour)}); got != "p/limit/used:80" {
		t.Errorf("day 4: the new window's alert was %q, want p/limit/used:80", got)
	}
}

// Mark with an alert taken before the window turned over must not replace
// the record of the new window.
func TestALateMarkKeepsTheNewerWindowsRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	oldReset := t0.Add(time.Hour)
	// A TUI asks at t0 and doesn't draw (panel open).
	resOld := Evaluate([]Reading{{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(85), Resets: oldReset}}, defaults, t0, time.UTC)
	pend, _ := Pending(path, ChannelTUI, resOld, t0)
	if len(pend) != 1 {
		t.Fatal("pending")
	}
	// Three hours on, a second TUI shows the new window's 95% alert.
	t1 := t0.Add(3 * time.Hour)
	newReset := t1.Add(4 * time.Hour)
	resNew := Evaluate([]Reading{{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(96), Resets: newReset}}, defaults, t1, time.UTC)
	p2, _ := Pending(path, ChannelTUI, resNew, t1)
	if err := Mark(path, ChannelTUI, p2, t1); err != nil || len(p2) != 1 {
		t.Fatal("second tui")
	}
	// The first TUI leaves the panel: its composer draws the old line and
	// marks it.
	if err := Mark(path, ChannelTUI, pend, t0); err != nil {
		t.Fatal(err)
	}
	// A third start, a minute later: same window, same figure.
	t2 := t1.Add(time.Minute)
	p3, _ := Pending(path, ChannelTUI, Evaluate([]Reading{{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(96), Resets: newReset}}, defaults, t2, time.UTC), t2)
	if len(p3) != 0 {
		t.Errorf("the alert already shown for this window is new again: %s", ids(p3))
	}
}

// The docs say "↻" shows only in the last quarter of a window. For a
// window the CLI didn't name it shows for all of alerts.unused_within.
func TestNoResetMarkForAWindowOfUnknownLength(t *testing.T) {
	r := Reading{Pool: "openai-plus", Name: "codex", UsedPct: f(10), Resets: t0.Add(4*time.Hour + 50*time.Minute)}
	got := Line([]Reading{r}, defaults, t0)
	t.Logf("ten minutes into a 5-hour window Codex gave no length for: %q", got)
	if strings.Contains(got, "↻") {
		t.Errorf("the reset mark shows ten minutes into the window: %q", got)
	}
}
