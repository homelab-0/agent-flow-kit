package router

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Review finding (item 4, minor): PaceText tells "was heading to run out"
// from "on pace" by Adjustment < 0, after pace() has rounded the
// adjustment to a tenth. A projected run-out less than about 0.6% of the
// window before the reset rounds to -0, so once that time has passed the
// line reads "on pace" for a window that was projected to run out.
func TestAProjectedRunOutIsNotCalledOnPace(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reset := obs.Add(9*time.Hour + 23*time.Minute + 30*time.Second)
	rs := reset.Format(time.RFC3339)
	used := 95.0
	p := Pool{PoolID: "openai-plus", QuotaSource: "codex_app_server", UsedPct: &used, ResetsAt: &rs, Window: "weekly", observed: obs}
	fresh := pace(p, obs.Add(time.Minute))
	if fresh == nil || fresh.RunsOutAt == nil {
		t.Fatalf("fresh: %+v", fresh)
	}
	now := reset.Add(-30 * time.Minute) // the projected time has passed
	old := pace(p, now)
	if old == nil {
		t.Fatal("no pacing")
	}
	got := PaceText(old, now, time.UTC)
	t.Logf("fresh: %s (adjustment %v)", PaceText(fresh, obs.Add(time.Minute), time.UTC), fresh.Adjustment)
	t.Logf("old:   %s (adjustment %v, runs_out_at %v)", got, old.Adjustment, old.RunsOutAt)
	if strings.Contains(got, "on pace") {
		t.Errorf("a window projected to run out before its reset reads %q once the time has passed", got)
	}
	// A lean too small to show is 0 in the JSON, never "-0".
	for _, pc := range []*Pacing{fresh, old} {
		b, err := json.Marshal(pc)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"adjustment":-0`) {
			t.Errorf("pacing JSON carries a negative zero: %s", b)
		}
		if !pc.RunsOut || !strings.Contains(string(b), `"runs_out":true`) {
			t.Errorf("a projected run-out isn't marked in the JSON: %s", b)
		}
	}
}

// A window on pace, and one heading to be left unused, are not marked as
// running out.
func TestOnlyAProjectedRunOutIsMarked(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reset := obs.Add(2 * time.Hour).Format(time.RFC3339)
	for _, used := range []float64{20, 60} {
		p := Pool{PoolID: "openai-plus", QuotaSource: "codex_rate_limits", UsedPct: &used, ResetsAt: &reset, Window: "5h", observed: obs}
		pc := pace(p, obs.Add(time.Minute))
		if pc == nil || pc.RunsOut || pc.RunsOutAt != nil {
			t.Errorf("%.0f%% used at 60%% of the window: %+v", used, pc)
		}
	}
}

// The kept reading's fullest window resets. The other window's figure
// stands in for it and is marked so, and the window that reset has no
// figure any more.
func TestAKeptReadingMarksAFigureThatStandsIn(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "plan-usage.json")
	five, week := 92.0, 51.0
	u := PlanUsage{UsedPct: 92, Window: "5h", FiveHourPct: &five, SevenDayPct: &week, Observed: obs.Unix(), Source: "claude_rate_limit_event",
		ResetsAt: obs.Add(time.Hour).Unix(), FiveHourResetsAt: obs.Add(time.Hour).Unix(), SevenDayResetsAt: obs.Add(100 * time.Hour).Unix()}
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok := readPlanUsage(path, "anthropic-max", obs.Add(30*time.Minute))
	if !ok || q.StandIn || q.Window != "5h" || q.FiveHourPct == nil {
		t.Fatalf("before the reset: %+v", q)
	}
	q, ok = readPlanUsage(path, "anthropic-max", obs.Add(61*time.Minute))
	if !ok || !q.StandIn || q.Window != "weekly" || q.UsedPct != 51 {
		t.Fatalf("after the reset: %+v", q)
	}
	if q.FiveHourPct != nil || q.FiveHourResetsEpoch != nil {
		t.Errorf("the window that reset still has a figure: %v", *q.FiveHourPct)
	}
}

// A plan split into groups has a weekly window per group. The pool's
// weekly figure and its reset are one group's: the fullest as reported,
// also when two groups round to the same whole figure.
func TestTheWeeklyFigureAndItsResetAreOneGroups(t *testing.T) {
	for _, flip := range []bool{false, true} {
		ws := []harness.Window{
			{Minutes: 10080, UsedPct: 84.6, ResetsAt: 5000, Scope: "one"},
			{Minutes: 10080, UsedPct: 85.4, ResetsAt: 9000, Scope: "two"},
			{Minutes: 300, UsedPct: 41.4, ResetsAt: 700, Scope: "one"},
			{Minutes: 300, UsedPct: 40.6, ResetsAt: 900, Scope: "two"},
		}
		if flip {
			ws[0], ws[1], ws[2], ws[3] = ws[1], ws[0], ws[3], ws[2]
		}
		q, ok := accountQuota(HarnessState{Windows: ws}, "agy_usage_command", 100)
		if !ok || q.SevenDayPct == nil || q.SevenDayResetsEpoch == nil || q.FiveHourPct == nil || q.FiveHourResetsEpoch == nil {
			t.Fatalf("flip %v: %+v", flip, q)
		}
		if *q.SevenDayPct != 85 || *q.SevenDayResetsEpoch != 9000 {
			t.Errorf("flip %v: weekly %v%% resets %v, want group two's 85%% at 9000", flip, *q.SevenDayPct, *q.SevenDayResetsEpoch)
		}
		if *q.FiveHourPct != 41 || *q.FiveHourResetsEpoch != 700 {
			t.Errorf("flip %v: 5-hour %v%% resets %v, want group one's 41%% at 700", flip, *q.FiveHourPct, *q.FiveHourResetsEpoch)
		}
		if q.UsedPct != 85 || q.Window != "weekly" || q.ResetsAtEpoch == nil || *q.ResetsAtEpoch != 9000 {
			t.Errorf("flip %v: main figure %+v", flip, q)
		}
	}
}
