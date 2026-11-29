package router

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func measured(used float64, window string, resetIn time.Duration, now time.Time) Pool {
	r := now.Add(resetIn).UTC().Format(time.RFC3339)
	return Pool{State: "available", QuotaSource: "codex_rate_limits", UsedPct: &used, ResetsAt: &r, Window: window}
}

func TestPace(t *testing.T) {
	now := time.Unix(1795000000, 0)
	week := 7 * 24 * time.Hour

	// 9 h left of the week with 40% used: most of the week goes unused.
	pc := pace(measured(40, "weekly", 9*time.Hour, now), now)
	if pc == nil || pc.UnusedAtResetPct == nil || *pc.UnusedAtResetPct != 58 || pc.RunsOutAt != nil {
		t.Fatalf("unused: %+v", pc)
	}
	if pc.Adjustment <= 3 || pc.Adjustment > PaceMaxAdjustment {
		t.Errorf("near the reset with 58%% unused the lean is strong: %v", pc.Adjustment)
	}
	if got := PaceText(pc, now, time.UTC); got != "weekly window resets in 9h with ~58% unused at this rate" {
		t.Errorf("text %q", got)
	}

	// Two days in with 60% used: it runs dry before the week is out.
	pc = pace(measured(60, "weekly", week-48*time.Hour, now), now)
	if pc == nil || pc.RunsOutAt == nil || pc.UnusedAtResetPct != nil || pc.Adjustment >= 0 || pc.Adjustment < -PaceMaxAdjustment {
		t.Fatalf("runs out: %+v", pc)
	}
	dry, _ := time.Parse(time.RFC3339, *pc.RunsOutAt)
	if want := now.Add(32 * time.Hour); dry.Sub(want).Abs() > time.Minute {
		t.Errorf("runs out %v, want %v (40%% left at 30%%/day)", dry, want)
	}
	if got := PaceText(pc, now, time.UTC); !strings.Contains(got, "runs out") || !strings.Contains(got, "before it resets in 5d") {
		t.Errorf("text %q", got)
	}

	// Too early in the window: shown, not projected.
	pc = pace(measured(5, "5h", 4*time.Hour+50*time.Minute, now), now)
	if pc == nil || pc.Adjustment != 0 || pc.UnusedAtResetPct != nil || !strings.Contains(PaceText(pc, now, time.UTC), "too early") {
		t.Errorf("early: %+v", pc)
	}

	// An estimate, or a spent pool, has no pace to lean on.
	est := measured(40, "weekly", 9*time.Hour, now)
	est.QuotaSource = SourceUnknown
	if pace(est, now) != nil {
		t.Error("an estimate was projected")
	}
	if pc := pace(measured(100, "5h", time.Hour, now), now); pc == nil || pc.Adjustment != 0 {
		t.Errorf("spent: %+v", pc)
	}
	// A reset further off than the window is long is not this window.
	if pace(measured(40, "5h", 6*time.Hour, now), now) != nil {
		t.Error("a reset beyond the window was projected")
	}
}

func TestPacingMovesTheScoreOnlyWhenOn(t *testing.T) {
	now := time.Unix(1795000000, 0)
	pool := measured(40, "weekly", 9*time.Hour, now)
	pool.Pacing = pace(pool, now)
	probe := &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}}, Pools: map[string]Pool{"anthropic-max": pool}, at: now}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	in := Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{"claude"}}
	off := r.Select(in)
	if off.IsFallback() || off.PacingAdjustment != nil || off.Pacing == nil {
		t.Fatalf("pacing off: %+v", off)
	}
	r.Pacing = true
	on := r.Select(in)
	if on.PacingAdjustment == nil || *on.PacingAdjustment != pool.Pacing.Adjustment {
		t.Fatalf("pacing on: %+v", on.PacingAdjustment)
	}
	if d := on.EffectiveScore - off.EffectiveScore; d < *on.PacingAdjustment-0.01 || d > *on.PacingAdjustment+0.01 {
		t.Errorf("score moved %v, want %v", d, *on.PacingAdjustment)
	}
	if !strings.Contains(on.Reason, "pacing: weekly window resets in 9h with ~58% unused") {
		t.Errorf("reason %q", on.Reason)
	}
}

func TestCodexReadingKeepsTheFullerWindowsReset(t *testing.T) {
	now := int64(1795000000)
	doc := `{"type":"token_count","rate_limits":{"primary":{"used_percent":10,"window_minutes":300,"resets_at":` + itoa64(now+3600) + `},"secondary":{"used_percent":70,"window_minutes":10080,"resets_at":` + itoa64(now+86400) + `}}}`
	q, ok := parseCodexRateLimits([]byte(doc), now)
	if !ok || q.UsedPct != 70 || q.Window != "weekly" || q.ResetsAtEpoch == nil || int64(*q.ResetsAtEpoch) != now+86400 {
		t.Fatalf("%+v %v", q, ok)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// A reading reused on later probes is projected from when it was taken:
// its used share doesn't move, so the elapsed share mustn't either.
func TestPaceIsFromTheReading(t *testing.T) {
	taken := time.Unix(1795000000, 0)
	p := measured(30, "5h", 4*time.Hour, taken) // 1 h in, 30% used: runs dry
	p.observed = taken
	first := pace(p, taken)
	later := pace(p, taken.Add(2*time.Hour))
	if first == nil || later == nil || first.RunsOutAt == nil || later.RunsOutAt == nil || later.Adjustment != first.Adjustment {
		t.Fatalf("the same reading projected differently later: %+v then %+v", first, later)
	}
}

// A window length AFK doesn't know is not taken for 5 hours.
func TestPaceSkipsAnUnknownWindow(t *testing.T) {
	now := int64(1795000000)
	doc := `{"type":"token_count","rate_limits":{"primary":{"used_percent":60,"window_minutes":60,"resets_at":` + itoa64(now+1800) + `}}}`
	q, ok := parseCodexRateLimits([]byte(doc), now)
	if !ok || q.Window != "other" {
		t.Fatalf("%+v %v", q, ok)
	}
	used := q.UsedPct
	r := time.Unix(now+1800, 0).UTC().Format(time.RFC3339)
	if pc := pace(Pool{QuotaSource: "codex_rate_limits", UsedPct: &used, ResetsAt: &r, Window: q.Window, FiveHourUsedPct: q.FiveHourPct}, time.Unix(now, 0)); pc != nil {
		t.Errorf("a 60-minute window was projected: %+v", pc)
	}
}

// A reading that didn't name its window is not projected: the window's
// length would be a guess, and so would the figure.
func TestPaceSkipsAWindowTheReadingDidNotName(t *testing.T) {
	now := time.Unix(1795000000, 0)
	p := measured(60, "", 3*time.Hour, now)
	five, week := 60.0, 20.0
	p.FiveHourUsedPct, p.WeeklyUsedPct = &five, &week
	if pc := pace(p, now); pc != nil {
		t.Errorf("an unnamed window was projected: %+v", pc)
	}
}

// A reading old enough that the time it projects has passed names no
// time: whether the plan ran dry since isn't known. Routing goes on
// leaning away from the plan as before, since it has most likely run out.
func TestPaceNamesNoTimeAlreadyPast(t *testing.T) {
	taken := time.Unix(1795000000, 0)
	p := measured(70, "5h", 3*time.Hour, taken) // 2 h in, 70% used: dry in about 51 minutes
	p.observed = taken
	fresh := pace(p, taken.Add(30*time.Minute))
	if fresh == nil || fresh.RunsOutAt == nil || fresh.Adjustment >= 0 {
		t.Fatalf("half an hour on: %+v", fresh)
	}
	old := pace(p, taken.Add(2*time.Hour))
	if old == nil || old.RunsOutAt != nil {
		t.Fatalf("two hours on, the projection names a time already past: %+v", old)
	}
	if old.Adjustment != fresh.Adjustment {
		t.Errorf("the lean changed from %.1f to %.1f once the run-out time passed", fresh.Adjustment, old.Adjustment)
	}
	if got := PaceText(old, taken.Add(2*time.Hour), time.UTC); !strings.Contains(got, "was heading to run out") || strings.Contains(got, "on pace") {
		t.Errorf("the line for it: %q", got)
	}
}

// A Codex figure goes on the 5-hour or the weekly window only when the
// window's length says so. A window with no length given counts for the
// main figure and is put on neither.
func TestCodexFiguresGoOnTheWindowTheirLengthNames(t *testing.T) {
	now := int64(1795000000)
	doc := `{"type":"token_count","rate_limits":{"primary":{"used_percent":70,"resets_at":` + itoa64(now+1800) + `},"secondary":{"used_percent":20,"window_minutes":10079,"resets_at":` + itoa64(now+90000) + `}}}`
	q, ok := parseCodexRateLimits([]byte(doc), now)
	if !ok || q.UsedPct != 70 || q.Window != "" || q.FiveHourPct != nil || q.SevenDayPct == nil || *q.SevenDayPct != 20 || q.SevenDayResetsEpoch == nil {
		t.Errorf("%+v %v", q, ok)
	}
	for mins, want := range map[float64]string{0: "", 60: "other", 299: "5h", 300: "5h", 10080: "weekly", 43200: "other"} {
		if got := codexWindow(mins); got != want {
			t.Errorf("%v minutes: %q, want %q", mins, got, want)
		}
	}
}
