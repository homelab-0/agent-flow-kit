package alerts

import (
	"path/filepath"
	"testing"
	"time"
)

func resetless(pct float64, read time.Time) Reading {
	return Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(pct), FiveHourPct: f(pct), Observed: read}
}

// A window is told at 80% with its reset, 13:00. At 12:30 it is at 96%
// and the reading leaves the reset out. The record keeps the reset it
// knows, so a figure read at 13:30, in the next window, is told.
func TestAKnownResetOutlastsAFigureThatLeavesItOut(t *testing.T) {
	for _, ch := range []string{ChannelCheck, ChannelTUI} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		look := func(now time.Time, r Reading) string {
			t.Helper()
			if ch != ChannelTUI {
				return lookAt(t, path, ch, now, r)
			}
			pend, err := Pending(path, ch, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
			if err != nil {
				t.Fatal(err)
			}
			if err := Mark(path, ch, pend, now); err != nil {
				t.Fatal(err)
			}
			return ids(pend)
		}
		first := resetless(85, t0)
		first.Resets = t0.Add(time.Hour)
		if got := look(t0, first); got != "openai-plus/5h/used:80" {
			t.Fatalf("%s 12:00: %q", ch, got)
		}
		at := t0.Add(30 * time.Minute)
		if got := look(at, resetless(96, at)); got != "openai-plus/5h/used:95" {
			t.Fatalf("%s 12:30: %q", ch, got)
		}
		at = t0.Add(45 * time.Minute)
		if got := look(at, resetless(97, at)); got != "" {
			t.Errorf("%s 12:45, the same window: told again: %q", ch, got)
		}
		at = t0.Add(90 * time.Minute)
		if got := look(at, resetless(96, at)); got != "openai-plus/5h/used:95" {
			t.Errorf("%s 13:30, the window after the 13:00 reset: %q, want it told", ch, got)
		}
	}
}

// One AFK asks at 12:00 for a 5-hour figure with no reset and draws its
// line at 18:01 (the laptop slept). Another AFK told the next window's
// alert at 18:00. The late line writes nothing: its window is over, and
// the 18:00 record stays, so that alert isn't told a second time.
func TestALineDrawnAfterItsResetlessWindowWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	early, err := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(85, t0)}, defaults, t0, time.UTC), t0)
	if err != nil || ids(early) != "openai-plus/5h/used:80" {
		t.Fatalf("12:00: %q %v", ids(early), err)
	}
	later := t0.Add(6 * time.Hour)
	next := resetless(86, later)
	pend, err := Pending(path, ChannelTUI, Evaluate([]Reading{next}, defaults, later, time.UTC), later)
	if err != nil || ids(pend) != "openai-plus/5h/used:80" {
		t.Fatalf("18:00: %q %v", ids(pend), err)
	}
	if err := Mark(path, ChannelTUI, pend, later); err != nil {
		t.Fatal(err)
	}
	if err := Mark(path, ChannelTUI, early, later.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	now := later.Add(2 * time.Minute)
	again, err := Pending(path, ChannelTUI, Evaluate([]Reading{next}, defaults, now, time.UTC), now)
	if err != nil || len(again) != 0 {
		t.Errorf("18:02: the 18:00 alert is told again after a line from 12:00 was drawn late: %q %v", ids(again), err)
	}
	// A line drawn while its figure's window still runs is written.
	path = filepath.Join(t.TempDir(), "alerts.json")
	if err := Mark(path, ChannelTUI, early, t0.Add(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(4*time.Hour + time.Minute)
	if got, _ := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(85, t0)}, defaults, now, time.UTC), now); len(got) != 0 {
		t.Errorf("16:01: a line drawn at 16:00 for a figure read at 12:00 was not written: %q", ids(got))
	}
}

// Two windows of one length, resetting 25 minutes apart: one was told at
// 95%, the other at 80%. A reading then gives a reset between the two,
// within a quarter of an hour of both, and both records follow it. The
// 95% alert was shown, whichever record comes first.
func TestAResetThatBringsTwoRecordsTogetherRepeatsNothing(t *testing.T) {
	for _, ch := range []string{ChannelCheck, ChannelDesktop} {
		path := filepath.Join(t.TempDir(), "alerts.json")
		r := func(pct float64, now, resets time.Time) Reading {
			return Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(pct), Resets: resets, Observed: now}
		}
		if got := lookAt(t, path, ch, t0, r(96, t0, t0.Add(85*time.Minute))); got != "p/5h/used:95" {
			t.Fatalf("%s: the window that resets 13:25: %q", ch, got)
		}
		now := t0.Add(time.Minute)
		if got := lookAt(t, path, ch, now, r(85, now, t0.Add(60*time.Minute))); got != "p/5h/used:80" {
			t.Fatalf("%s: the window that resets 13:00: %q", ch, got)
		}
		now = t0.Add(2 * time.Minute)
		if got := lookAt(t, path, ch, now, r(96, now, t0.Add(73*time.Minute))); got != "" {
			t.Errorf("%s: a reset reported as 13:13 told the 95%% alert again: %q", ch, got)
		}
	}
}

// One AFK works out its alerts at 12:00, for a window that resets at
// 13:00, and only asks what is new at 14:01. In between another AFK told
// the next window's alert, from a figure with no reset. The old answer
// neither is told nor gives the new record its reset, which had passed
// before that record's figure was read.
func TestAnOldAnswerLeavesANewerRecordAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	old := resetless(85, t0)
	old.Resets = t0.Add(time.Hour)
	stale := Evaluate([]Reading{old}, defaults, t0, time.UTC)
	if len(stale.Active) == 0 {
		t.Fatal("setup: nothing raised at 12:00")
	}
	at := t0.Add(2 * time.Hour)
	pend, err := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(85, at)}, defaults, at, time.UTC), at)
	if err != nil || ids(pend) != "openai-plus/5h/used:80" {
		t.Fatalf("14:00: %q %v", ids(pend), err)
	}
	if err := Mark(path, ChannelTUI, pend, at); err != nil {
		t.Fatal(err)
	}
	now := at.Add(time.Minute)
	if got, err := Pending(path, ChannelTUI, stale, now); err != nil || len(got) != 0 {
		t.Errorf("14:01: an alert for a window that ended at 13:00 is told: %q %v", ids(got), err)
	}
	now = at.Add(2 * time.Minute)
	if got, err := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(86, now)}, defaults, now, time.UTC), now); err != nil || len(got) != 0 {
		t.Errorf("14:02: the 14:00 alert is told again: %q %v", ids(got), err)
	}
	// A reset that is still ahead is taken on by a record without one.
	now = at.Add(3 * time.Minute)
	with := resetless(86, now)
	with.Resets = at.Add(4 * time.Hour)
	if got, err := Pending(path, ChannelTUI, Evaluate([]Reading{with}, defaults, now, time.UTC), now); err != nil || len(got) != 0 {
		t.Errorf("14:03: the same window with its reset reported is told again: %q %v", ids(got), err)
	}
}

// A figure with no reset names no window. With two windows of one length
// on record, the first decides whether it was told: here that one was
// told at 80% only, so 96% is told, once.
func TestAFigureWithNoResetIsHeldToTheFirstRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	r := func(pct float64, now, resets time.Time) Reading {
		return Reading{Pool: "p", Name: "agy", Window: "5h", UsedPct: f(pct), Resets: resets, Observed: now}
	}
	if got := lookAt(t, path, ChannelCheck, t0, r(96, t0, t0.Add(85*time.Minute))); got != "p/5h/used:95" {
		t.Fatalf("the window that resets 13:25: %q", got)
	}
	now := t0.Add(time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, r(85, now, t0.Add(60*time.Minute))); got != "p/5h/used:80" {
		t.Fatalf("the window that resets 13:00: %q", got)
	}
	now = t0.Add(2 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, r(96, now, time.Time{})); got != "p/5h/used:95" {
		t.Errorf("96%% with no reset, after 80%% for the window on record: %q, want it told", got)
	}
	now = t0.Add(3 * time.Minute)
	if got := lookAt(t, path, ChannelCheck, now, r(97, now, time.Time{})); got != "" {
		t.Errorf("told a second time a minute later: %q", got)
	}
}

// A figure with no reset is read at 12:00 and its line drawn at 16:00.
// An answer worked out at 12:10, which knew the reset (13:00), is only
// looked at at 16:01. That reset is after the figure was read, so it is
// the record's window's: the record ends with it, and a figure read at
// 16:30 is a later window's and is told.
func TestAResetLearnedLateEndsTheRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	asked, err := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(85, t0)}, defaults, t0, time.UTC), t0)
	if err != nil || len(asked) != 1 {
		t.Fatalf("12:00: %q %v", ids(asked), err)
	}
	drawn := t0.Add(4 * time.Hour)
	if err := Mark(path, ChannelTUI, asked, drawn); err != nil {
		t.Fatal(err)
	}
	with := resetless(85, t0.Add(10*time.Minute))
	with.Resets = t0.Add(time.Hour)
	stale := Evaluate([]Reading{with}, defaults, t0.Add(10*time.Minute), time.UTC)
	if got, err := Pending(path, ChannelTUI, stale, drawn.Add(time.Minute)); err != nil || len(got) != 0 {
		t.Fatalf("16:01: %q %v", ids(got), err)
	}
	now := t0.Add(4*time.Hour + 30*time.Minute)
	if got, err := Pending(path, ChannelTUI, Evaluate([]Reading{resetless(85, now)}, defaults, now, time.UTC), now); err != nil || ids(got) != "openai-plus/5h/used:80" {
		t.Errorf("16:30, after the window was learned to have reset at 13:00: %q %v, want it told", ids(got), err)
	}
}
