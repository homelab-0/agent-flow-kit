package alerts

import (
	"path/filepath"
	"testing"
	"time"
)

// Review finding (item 5, laterReset in record).
//
// A record is held for a window that resets in four hours. The same alert
// key now comes with a reset one hour away (another Antigravity group's
// 5-hour window became the fullest; or the CLI corrected its reset time by
// more than 15 minutes). pending() says the record does not cover it, so it
// is shown; record() then refuses to write it because the record it has is
// of a "later window". Nothing is written, so the alert is new again on
// every call: once a minute from a status bar.
func TestAnEarlierResetIsRaisedOnceNotEveryMinute(t *testing.T) {
	for _, ch := range []string{ChannelCheck, ChannelDesktop} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		later := t0.Add(4 * time.Hour)
		sooner := t0.Add(1 * time.Hour)
		a := Reading{Pool: "antigravity-pool", Name: "agy", Window: "5h", UsedPct: f(85), Resets: later, Observed: t0}
		if got := lookAt(t, path, ch, t0, a); got != "antigravity-pool/5h/used:80" {
			t.Fatalf("first %q", got)
		}
		raised := 0
		for i := 1; i <= 30; i++ {
			now := t0.Add(time.Duration(i) * time.Minute)
			b := Reading{Pool: "antigravity-pool", Name: "agy", Window: "5h", UsedPct: f(86), Resets: sooner, Observed: now}
			if got := lookAt(t, path, ch, now, b); got != "" {
				raised++
			}
		}
		if raised > 1 {
			t.Errorf("%s: the same alert for the same window was raised %d times in 30 minutes, want at most once", ch, raised)
		}
	}
}

// The same through Pending and Mark, as the TUI does it: Mark writes
// nothing, so every pool probe shows the line again.
func TestAMarkForAnEarlierResetIsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	later := t0.Add(4 * time.Hour)
	sooner := t0.Add(1 * time.Hour)
	if got := lookAt(t, path, ChannelTUI, t0, Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(85), Resets: later, Observed: t0}); got == "" {
		t.Fatal("first")
	}
	raised := 0
	for i := 1; i <= 5; i++ {
		now := t0.Add(time.Duration(i) * time.Minute)
		res := Evaluate([]Reading{{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(86), Resets: sooner, Observed: now}}, defaults, now, time.UTC)
		pend, err := Pending(path, ChannelTUI, res, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(pend) > 0 {
			raised++
			if err := Mark(path, ChannelTUI, pend, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if raised > 1 {
		t.Errorf("drawn and marked %d times in 5 minutes, want at most once", raised)
	}
}

// Review finding (item 1, over() against prune()). A 5-hour figure with
// no reset was read at 12:00 and is first looked at at 16:00 (the TUI is
// opened, or the timer starts): the alert is raised with "(read 4h ago)".
// Evaluate takes that window to be over at 17:00, a whole window after the
// reading. The record is kept for a window's length from when it was
// *shown* (16:00), so until 21:00. A new reading at 18:00, which by
// Evaluate's own rule is of a later window, is at 88%: its alert is held
// back by the old window's record for three hours.
func TestARecordEndsWhenItsFigureIsTakenToBeOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	old := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(85), FiveHourPct: f(85), Observed: t0}
	if got := lookAt(t, path, ChannelCheck, t0.Add(4*time.Hour), old); got != "openai-plus/5h/used:80" {
		t.Fatalf("16:00: %q", got)
	}
	// 17:30: the old figure is of a window that is over; nothing is active.
	if res := Evaluate([]Reading{old}, defaults, t0.Add(5*time.Hour+30*time.Minute), time.UTC); len(res.Active) != 0 {
		t.Fatalf("17:30: %s", ids(res.Active))
	}
	if got := lookAt(t, path, ChannelCheck, t0.Add(5*time.Hour+30*time.Minute), old); got != "" {
		t.Fatalf("17:30: %q", got)
	}
	// 18:00: Codex ran again and reports 88% of its 5-hour window.
	at := t0.Add(6 * time.Hour)
	fresh := Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(88), FiveHourPct: f(88), Observed: at}
	if got := lookAt(t, path, ChannelCheck, at, fresh); got != "openai-plus/5h/used:80" {
		t.Errorf("18:00: a figure read six hours after the last one, in a later 5-hour window, raised %q, want openai-plus/5h/used:80", got)
	}
}

// A plan with a window per group of models: two 5-hour windows take
// turns as the fullest. Each is told once, however often they swap, and
// the one that runs on is not new when the other has reset.
func TestTwoWindowsUnderOneNameAreEachToldOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	later, sooner := t0.Add(4*time.Hour), t0.Add(1*time.Hour)
	group := func(now time.Time, used float64, resets time.Time) Reading {
		return Reading{Pool: "antigravity-pool", Name: "agy", Window: "5h", UsedPct: f(used), Resets: resets, Observed: now}
	}
	var raised []string
	for i := 0; i < 20; i++ {
		now := t0.Add(time.Duration(i) * time.Minute)
		r := group(now, 85, later)
		if i%2 == 1 {
			r = group(now, 86, sooner)
		}
		if got := lookAt(t, path, ChannelCheck, now, r); got != "" {
			raised = append(raised, now.Format("15:04 ")+got)
		}
	}
	if len(raised) != 2 {
		t.Fatalf("two windows that swapped twenty times were told %d times, want once each: %q", len(raised), raised)
	}
	// The sooner window has reset. The later one was told already.
	now := sooner.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, group(now, 87, later)); got != "" {
		t.Errorf("after the other window reset, the one that runs on was told again: %q", got)
	}
	// A higher share of it is new.
	now = now.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, group(now, 96, later)); got != "antigravity-pool/5h/used:95" {
		t.Errorf("95%% of the window that runs on: %q", got)
	}
	// And so is the window after it.
	now = later.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, group(now, 85, later.Add(5*time.Hour))); got != "antigravity-pool/5h/used:80" {
		t.Errorf("the next window: %q", got)
	}
}

// The higher share shown for a window is remembered while another window
// is the record's own.
func TestAWindowSetAsideKeepsItsThreshold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	later, sooner := t0.Add(4*time.Hour), t0.Add(1*time.Hour)
	at := func(i int, used float64, resets time.Time) string {
		now := t0.Add(time.Duration(i) * time.Minute)
		return lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(used), Resets: resets, Observed: now})
	}
	if got := at(0, 96, later); got != "p/5h/used:95" {
		t.Fatalf("first: %q", got)
	}
	if got := at(1, 97, sooner); got != "p/5h/used:95" {
		t.Fatalf("the other window: %q", got)
	}
	if got := at(2, 96, later); got != "" {
		t.Errorf("back to the first window at the share already shown: %q", got)
	}
}

// A figure that stands in for the fullest window after its reset says
// nothing about a limit the CLI didn't name; a reading of its own does.
func TestAStandInFigureIsNoBoundForAnUnnamedLimit(t *testing.T) {
	for _, standIn := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		if got := lookAt(t, path, ChannelCheck, t0, Reading{Pool: "p", Name: "claude", UsedPct: f(90), WeeklyPct: f(51), WeeklyResets: t0.Add(100 * time.Hour), Observed: t0}); got != "p/limit/used:80" {
			t.Fatalf("first: %q", got)
		}
		now := t0.Add(2 * time.Hour)
		if got := lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "claude", Window: "weekly", UsedPct: f(51), WeeklyPct: f(51), Resets: t0.Add(100 * time.Hour), WeeklyResets: t0.Add(100 * time.Hour), Observed: t0, StandIn: standIn}); got != "" {
			t.Fatalf("stand-in %v, the weekly figure: %q", standIn, got)
		}
		now = t0.Add(3 * time.Hour)
		got := lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "claude", UsedPct: f(90), WeeklyPct: f(51), WeeklyResets: t0.Add(100 * time.Hour), Observed: now})
		switch {
		case standIn && got != "":
			t.Errorf("a figure that stood in ended the unnamed limit's record: raised %q again", got)
		case !standIn && got != "p/limit/used:80":
			t.Errorf("a reading whose fullest window was at 51%% is a limit that turned over; its next 90%% raised %q", got)
		}
	}
}

// An alert asked for before its window ended and marked after is not
// written over the next window's record, and is no record of its own.
func TestAMarkAfterTheWindowEndedWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	reset := t0.Add(time.Hour)
	res := Evaluate([]Reading{{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(85), Resets: reset, Observed: t0}}, defaults, t0, time.UTC)
	pend, err := Pending(path, ChannelTUI, res, t0)
	if err != nil || len(pend) != 1 {
		t.Fatalf("pending %v %v", pend, err)
	}
	late := reset.Add(time.Minute)
	if err := Mark(path, ChannelTUI, pend, late); err != nil {
		t.Fatal(err)
	}
	if st := readState(path); len(st.Fired[ChannelTUI]) != 0 {
		t.Errorf("a mark made after the window ended left a record: %+v", st.Fired)
	}
}

// The limit the CLI doesn't name was at 95% and is now at 20%, the same
// as the weekly window. No alert is made of the 20% (the weekly one would
// say it), and it is still what is known of that limit: its window has
// turned over, so 85% of the next one is told.
func TestAnUnnamedFigureThatMatchesANamedOneStillCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	at := func(h int, used, weekly float64) string {
		now := t0.Add(time.Duration(h) * time.Hour)
		return lookAt(t, path, ChannelCheck, now, Reading{Pool: "p", Name: "claude", UsedPct: f(used), WeeklyPct: f(weekly), WeeklyResets: t0.Add(100 * time.Hour), Observed: now})
	}
	if got := at(0, 95, 20); got != "p/limit/used:95" {
		t.Fatalf("first: %q", got)
	}
	if got := at(1, 20, 20); got != "" {
		t.Fatalf("at 20%%: %q", got)
	}
	if got := at(2, 85, 20); got != "p/limit/used:80" {
		t.Errorf("85%% after the limit was seen at 20%%: raised %q, want p/limit/used:80", got)
	}
}

// One TUI asked for an alert whose window resets at 18:00 and draws it
// late. By then a second TUI has recorded the next window's alert, from
// a figure with no reset time. The late mark leaves that record alone.
func TestALateMarkLeavesANewerRecordWithoutAReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	reset := t0.Add(6 * time.Hour) // 18:00
	first := Evaluate([]Reading{{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(85), Resets: reset, Observed: t0}}, defaults, t0, time.UTC)
	pend, err := Pending(path, ChannelTUI, first, t0)
	if err != nil || len(pend) != 1 {
		t.Fatalf("pending %v %v", pend, err)
	}
	next := t0.Add(7 * time.Hour) // 19:00, the next window, no reset given
	later := Reading{Pool: "p", Name: "codex", Window: "5h", UsedPct: f(88), Observed: next}
	if got := lookAt(t, path, ChannelTUI, next, later); got != "p/5h/used:80" {
		t.Fatalf("the next window: %q", got)
	}
	if err := Mark(path, ChannelTUI, pend, next.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := lookAt(t, path, ChannelTUI, next.Add(2*time.Minute), later); got != "" {
		t.Errorf("the next window's alert came back after a late mark: %q", got)
	}
}
