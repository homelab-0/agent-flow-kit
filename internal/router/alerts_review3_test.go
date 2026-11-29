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

// The fullest limit is one Claude doesn't name, and it has reset. The
// 5-hour and weekly figures of the same reading still stand: the fuller
// takes its place, marked as standing in.
func TestAnUnnamedLimitThatResetLeavesTheNamedFigures(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "plan-usage.json")
	five, week := 30.0, 51.0
	u := PlanUsage{UsedPct: 90, Window: "", FiveHourPct: &five, SevenDayPct: &week, Observed: obs.Unix(), Source: "claude_rate_limit_event",
		ResetsAt: obs.Add(time.Hour).Unix(), FiveHourResetsAt: obs.Add(3 * time.Hour).Unix(), SevenDayResetsAt: obs.Add(100 * time.Hour).Unix()}
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok := readPlanUsage(path, "anthropic-max", obs.Add(2*time.Hour))
	if !ok {
		t.Fatal("the reading is gone, with a 5-hour and a weekly figure still in their windows")
	}
	if !q.StandIn || q.Window != "weekly" || q.UsedPct != 51 || q.FiveHourPct == nil || *q.FiveHourPct != 30 {
		t.Errorf("after the unnamed limit reset: %+v", q)
	}
	// With the 5-hour window over too, the weekly figure is what is left.
	q, ok = readPlanUsage(path, "anthropic-max", obs.Add(4*time.Hour))
	if !ok || !q.StandIn || q.Window != "weekly" || q.FiveHourPct != nil {
		t.Errorf("after the 5-hour window reset as well: %v %+v", ok, q)
	}
	// A reading with nothing else in it is gone with its window.
	if err := RecordPlanUsage(path, "anthropic-max", PlanUsage{UsedPct: 90, Observed: obs.Unix(), Source: "claude_rate_limit_event", ResetsAt: obs.Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	if q, ok := readPlanUsage(path, "anthropic-max", obs.Add(2*time.Hour)); ok {
		t.Errorf("a reading whose only window reset still gives %+v", q)
	}
}

// An account report names a window by its length with the same leeway as
// the figures a run reports: 299 minutes is the 5-hour window in both.
func TestAnAccountReportNamesWindowsAsARunDoes(t *testing.T) {
	for mins, want := range map[int]string{0: "", 60: "other", 295: "5h", 299: "5h", 300: "5h", 305: "5h", 306: "other", 10079: "weekly", 10080: "weekly", 43200: "other"} {
		q, ok := accountQuota(HarnessState{Windows: []harness.Window{{Minutes: mins, UsedPct: 40, ResetsAt: 900}}}, "codex_app_server", 100)
		if !ok || q.Window != want || q.Window != codexWindow(float64(mins)) {
			t.Errorf("%d minutes: window %q, want %q (a run's figure: %q)", mins, q.Window, want, codexWindow(float64(mins)))
		}
		if (q.FiveHourPct != nil) != (want == "5h") || (q.SevenDayPct != nil) != (want == "weekly") {
			t.Errorf("%d minutes: 5-hour figure %v, weekly figure %v", mins, q.FiveHourPct != nil, q.SevenDayPct != nil)
		}
		kind := want
		if kind == "" {
			kind = "other"
		}
		if len(q.Limits) != 1 || q.Limits[0] != kind {
			t.Errorf("%d minutes: limits %v, want [%s]", mins, q.Limits, kind)
		}
	}
}

// When the fullest limit has reset, the fuller of the two named figures
// stands in, whichever it is.
func TestTheFullerNamedFigureStandsIn(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		five, week float64
		window     string
		used       float64
	}{{30, 70, "weekly", 70}, {70, 30, "5h", 70}} {
		path := filepath.Join(t.TempDir(), "plan-usage.json")
		five, week := c.five, c.week
		u := PlanUsage{UsedPct: 90, Window: "", FiveHourPct: &five, SevenDayPct: &week, Observed: obs.Unix(), Source: "claude_rate_limit_event",
			ResetsAt: obs.Add(time.Hour).Unix(), FiveHourResetsAt: obs.Add(3 * time.Hour).Unix(), SevenDayResetsAt: obs.Add(100 * time.Hour).Unix()}
		if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
			t.Fatal(err)
		}
		q, ok := readPlanUsage(path, "anthropic-max", obs.Add(2*time.Hour))
		if !ok || !q.StandIn || q.Window != c.window || q.UsedPct != c.used {
			t.Errorf("5-hour %v%%, weekly %v%%: %v %+v, want the %s figure", c.five, c.week, ok, q, c.window)
		}
	}
}

// The fullest window is the 5-hour one and it has reset, by the main
// figure's reset alone: the reading gave the 5-hour figure no reset of
// its own. That figure is gone with the window.
func TestTheWindowThatResetKeepsNoFigureOfItsOwn(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "plan-usage.json")
	five, week := 92.0, 40.0
	u := PlanUsage{UsedPct: 92, Window: "5h", FiveHourPct: &five, SevenDayPct: &week, Observed: obs.Unix(), Source: "claude_rate_limit_event",
		ResetsAt: obs.Add(time.Hour).Unix(), SevenDayResetsAt: obs.Add(100 * time.Hour).Unix()}
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok := readPlanUsage(path, "anthropic-max", obs.Add(2*time.Hour))
	if !ok || !q.StandIn || q.Window != "weekly" || q.UsedPct != 40 {
		t.Fatalf("after the reset: %v %+v", ok, q)
	}
	if q.FiveHourPct != nil {
		t.Errorf("the 5-hour window reset and still shows %v%%", *q.FiveHourPct)
	}
	// And the same for a weekly window that was the fullest.
	u = PlanUsage{UsedPct: 92, Window: "weekly", FiveHourPct: &week, SevenDayPct: &five, Observed: obs.Unix(), Source: "claude_rate_limit_event",
		ResetsAt: obs.Add(time.Hour).Unix(), FiveHourResetsAt: obs.Add(3 * time.Hour).Unix()}
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok = readPlanUsage(path, "anthropic-max", obs.Add(2*time.Hour))
	if !ok || !q.StandIn || q.Window != "5h" || q.UsedPct != 40 || q.SevenDayPct != nil {
		t.Errorf("a weekly window that reset: %v %+v", ok, q)
	}
}
