package router

import (
	"testing"
	"time"
)

// A 5-hour window, 80% used two hours in: at that rate it runs dry 30
// minutes after the reading. While that time is ahead, routing leans
// away from the plan by the full four points. Once it has passed (the
// reading is 40 minutes old) the projection is dropped whole, and the
// plan gets no lean at all, just when it has most likely run out.
func TestPaceKeepsLeaningAwayOnceTheRunOutTimePasses(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reset := obs.Add(3 * time.Hour).Format(time.RFC3339)
	used := 80.0
	p := Pool{PoolID: "openai-plus", QuotaSource: "codex_rate_limits", UsedPct: &used, ResetsAt: &reset, Window: "5h", observed: obs}
	fresh := pace(p, obs.Add(20*time.Minute))
	old := pace(p, obs.Add(40*time.Minute))
	if fresh == nil || fresh.RunsOutAt == nil {
		t.Fatalf("fresh: %+v", fresh)
	}
	t.Logf("reading 20 minutes old: runs out %s, adjustment %.1f", *fresh.RunsOutAt, fresh.Adjustment)
	if old == nil {
		t.Fatalf("reading 40 minutes old: no pacing at all (adjustment 0), was %.1f ten minutes before the projected run-out", fresh.Adjustment)
	}
	if old.Adjustment != fresh.Adjustment || old.Adjustment >= 0 {
		t.Errorf("reading 40 minutes old leans %.1f, and leaned %.1f while the run-out was ahead", old.Adjustment, fresh.Adjustment)
	}
	if !old.RunsOut || old.RunsOutAt != nil {
		t.Errorf("reading 40 minutes old: runs_out %v with a time %v, want it marked as running out and no time named", old.RunsOut, old.RunsOutAt)
	}
	if !fresh.RunsOut {
		t.Errorf("a projected run-out with its time ahead isn't marked as running out")
	}
}
