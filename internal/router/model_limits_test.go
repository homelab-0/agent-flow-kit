package router

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// A weekly Fable limit at 100% beside an 83% plan-wide week (Josh's Max
// plan on 2026-12-03): the pool's figure is the plan's 83%, the Fable
// limit is kept apart, and only Fable is held back from routing.
func TestAModelLimitCapsOnlyItsModel(t *testing.T) {
	now := time.Date(2026, 12, 3, 6, 23, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 4, 21, 0, 0, 0, time.UTC).Unix()
	st := HarnessState{Installed: true, UsageSource: harness.SourceVendor, AskedAt: now.Unix(), Windows: []harness.Window{
		{Minutes: 10080, UsedPct: 82.4, ResetsAt: reset},
		{Minutes: 10080, UsedPct: 100, ResetsAt: reset, Model: "Fable"},
	}}
	q, ok := vendorQuota(st, now.Unix())
	if !ok || q.UsedPct != 82 || q.Window != "weekly" || len(q.Limits) != 1 || q.Limits[0] != "weekly" {
		t.Fatalf("quota = %+v", q)
	}
	if len(q.ModelLimits) != 1 || q.ModelLimits[0].Model != "Fable" || q.ModelLimits[0].Window != "weekly" || *q.ModelLimits[0].UsedPct != 100 {
		t.Fatalf("model limits = %+v", q.ModelLimits)
	}
	// Once its window has reset, the figure no longer holds.
	if m := modelLimit(harness.Window{Minutes: 10080, UsedPct: 100, ResetsAt: reset, Model: "Fable"}, reset+1); m.UsedPct != nil {
		t.Errorf("a reset limit kept %v", *m.UsedPct)
	}

	used, left := 82.0, 18.0
	pool := func(fable float64) *Probe {
		return &Probe{
			Harnesses: map[string]HarnessState{"claude": {Installed: true}},
			Pools: map[string]Pool{"anthropic-max": {PoolID: "anthropic-max", State: "available", CostClass: "subscription",
				UsedPct: &used, HeadroomPct: &left, QuotaSource: SourceVendor,
				ModelLimits: []ModelLimit{{Model: "Fable", Window: "weekly", UsedPct: &fable}}}},
		}
	}
	in := Input{Stage: "architecture", Risk: "critical", OnlyHarnesses: []string{"claude"}}
	free := (&Router{Catalog: DefaultCatalog(), Probe: pool(10)}).Select(in)
	if free.CandidateID != "claude-fable-native" {
		t.Fatalf("with room left the route is %q, want Fable", free.CandidateID)
	}
	full := (&Router{Catalog: DefaultCatalog(), Probe: pool(100)}).Select(in)
	if full.CandidateID == "claude-fable-native" || full.CandidateID == "" || full.Harness != "claude" {
		t.Fatalf("with Fable's weekly limit spent the route is %q on %q; want another Claude model", full.CandidateID, full.Harness)
	}
}

// A run's rate-limit event that names a model's own limit keeps it apart:
// Opus at 90% doesn't become the plan's figure, and a refusal for
// Fable's week marks Fable full, not the plan.
func TestARunsModelLimitIsNotThePlans(t *testing.T) {
	now := time.Unix(1795000000, 0)
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day_fable","resetsAt":%d,"unifiedWindows":{"five_hour":{"utilization":0.30,"resetsAt":%d},"seven_day":{"utilization":0.50,"resetsAt":%d},"seven_day_opus":{"utilization":0.90,"resetsAt":%d}}}}`,
		now.Unix()+3600*30, now.Unix()+3600, now.Unix()+3600*30, now.Unix()+3600*30)
	u, ok := ParseClaudeUsage([]byte(ev), now)
	if !ok || u.UsedPct != 50 || u.Window != "weekly" || u.NoFigure {
		t.Fatalf("reading %+v", u)
	}
	got := map[string]float64{}
	for _, w := range u.ModelWindows {
		got[w.Model] = w.UsedPct
	}
	if len(got) != 2 || got["Opus"] != 90 || got["Fable"] != 100 {
		t.Fatalf("model windows %+v", u.ModelWindows)
	}
}

// The vendor said Fable's week is spent; a newer run then wrote its own
// reading, which names no Fable limit. The run's reading is the plan's
// figure now, and Fable's limit still holds.
func TestAVendorModelLimitOutlivesANewerRun(t *testing.T) {
	home := t.TempDir()
	now := time.Unix(1795000000, 0)
	reset := now.Unix() + 3600*30
	usage := filepath.Join(home, "plan-usage.json")
	if err := RecordPlanUsage(usage, "anthropic-max", PlanUsage{UsedPct: 60, Window: "weekly", ResetsAt: reset, SevenDayPct: f64(60), SevenDayResetsAt: reset, Observed: now.Unix() - 60, Source: "claude_rate_limit_event"}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_PLAN_USAGE_FILE": usage, "AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "sig.json"), "AFK_LOCAL_ENGINES": "off"}
	acct := func(_ context.Context, h string) (harness.Account, bool) {
		if h != "claude" {
			return harness.Account{}, false
		}
		return harness.Account{UsageSource: harness.SourceVendor, At: now.Unix() - 600,
			Windows:      []harness.Window{{Minutes: 10080, UsedPct: 55, ResetsAt: reset}},
			ModelWindows: []harness.Window{{Minutes: 10080, UsedPct: 100, ResetsAt: reset, Model: "Fable"}}}, true
	}
	p := ProbePools(t.Context(), DefaultCatalog(), ProbeEnv{Home: home, Now: now, Getenv: func(k string) string { return env[k] },
		Installed: func(h string) bool { return h == "claude" }, Account: acct})
	pool := p.Pools["anthropic-max"]
	if pool.QuotaSource != "claude_rate_limit_event" || pool.UsedPct == nil || *pool.UsedPct != 60 {
		t.Fatalf("pool figure %+v", pool)
	}
	// Which limits the plan has is the usage service's list (a weekly one
	// and no 5-hour one), which the run's reading doesn't carry.
	if !slices.Equal(pool.LimitWindows, []string{"weekly"}) {
		t.Errorf("limit windows %v, want the vendor's [weekly]", pool.LimitWindows)
	}
	if used, ok := pool.ModelLimitFor("fable"); !ok || used != 100 || pool.FableWeeklyUsedPct == nil || *pool.FableWeeklyUsedPct != 100 {
		t.Fatalf("model limits %+v", pool.ModelLimits)
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	if got := r.Select(Input{Stage: "architecture", Risk: "critical", OnlyHarnesses: []string{"claude"}}); got.CandidateID == "claude-fable-native" {
		t.Fatal("routed to Fable with its weekly limit spent")
	}
}

// Runs keep the plan's figure and the model limits apart in
// plan-usage.json: a refusal that names only Fable leaves the kept figure,
// and a later run that doesn't name Fable doesn't forget it.
func TestRunReadingsKeepModelLimits(t *testing.T) {
	home := t.TempDir()
	now := time.Unix(1795000000, 0)
	path := filepath.Join(home, "plan-usage.json")
	reset := now.Unix() + 30*3600
	if err := RecordPlanUsage(path, "anthropic-max", PlanUsage{UsedPct: 60, Window: "weekly", ResetsAt: reset, Observed: now.Unix() - 120, Source: "claude_rate_limit_event"}); err != nil {
		t.Fatal(err)
	}
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day_fable","resetsAt":%d,"unifiedWindows":{}}}`, reset)
	u, ok := ParseClaudeUsage([]byte(ev), now.Add(-60*time.Second))
	if !ok || !u.NoFigure {
		t.Fatalf("reading %+v %v", u, ok)
	}
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok := readPlanUsage(path, "anthropic-max", now)
	if !ok || q.UsedPct != 60 || len(q.ModelLimits) != 1 || *q.ModelLimits[0].UsedPct != 100 {
		t.Fatalf("after the Fable refusal: %+v ok %v", q, ok)
	}
	// A Sonnet run that names no Fable limit: the plan's figure moves,
	// Fable's limit stays.
	ev = fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"seven_day":{"utilization":0.62,"resetsAt":%d}}}}`, reset)
	u, _ = ParseClaudeUsage([]byte(ev), now)
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	q, ok = readPlanUsage(path, "anthropic-max", now)
	if !ok || q.UsedPct != 62 || len(q.ModelLimits) != 1 || q.ModelLimits[0].Model != "Fable" {
		t.Fatalf("after a later run: %+v ok %v", q, ok)
	}
	// The pool reading the file keeps off Fable.
	env := map[string]string{"AFK_PLAN_USAGE_FILE": path, "AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "sig.json"), "AFK_LOCAL_ENGINES": "off"}
	p := ProbePools(t.Context(), DefaultCatalog(), ProbeEnv{Home: home, Now: now, Getenv: func(k string) string { return env[k] }, Installed: func(h string) bool { return h == "claude" }})
	pool := p.Pools["anthropic-max"]
	if len(pool.ModelLimits) != 1 || !pool.ModelLimits[0].RoutedAround {
		t.Fatalf("pool limits %+v", pool.ModelLimits)
	}
}

// Another app's share of the plan (oauth_apps) is not the plan: a refusal
// for it doesn't mark the plan spent.
func TestAnotherAppsShareIsNotThePlan(t *testing.T) {
	now := time.Unix(1795000000, 0)
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day_oauth_apps","resetsAt":%d,"unifiedWindows":{"seven_day":{"utilization":0.40,"resetsAt":%d},"seven_day_oauth_apps":{"utilization":1.0,"resetsAt":%d}}}}`,
		now.Unix()+3600, now.Unix()+3600, now.Unix()+3600)
	u, ok := ParseClaudeUsage([]byte(ev), now)
	if !ok || u.UsedPct != 40 || len(u.ModelWindows) != 0 {
		t.Fatalf("reading %+v", u)
	}
}

// Codex's limits on some models alone show whichever reading gives the
// plan's figure.
func TestCodexModelLimitsOutliveANewerRun(t *testing.T) {
	now := time.Unix(1795000000, 0).Unix()
	st := HarnessState{Installed: true, AskedAt: now - 600, ModelWindows: []harness.Window{{Minutes: 10080, UsedPct: 70, ResetsAt: now + 3600, Model: "GPT-Spark"}}}
	q, ok := accountQuota(st, "codex_app_server", now)
	if ok || len(q.ModelLimits) != 1 {
		t.Fatalf("quota %+v ok %v", q, ok)
	}
	run := quota{OK: true, UsedPct: 10, FetchedEpochRaw: now}
	run.ModelLimits = mergeModelLimits(run.ModelLimits, q.ModelLimits)
	if len(run.ModelLimits) != 1 || run.ModelLimits[0].Model != "GPT-Spark" {
		t.Fatalf("merged %+v", run.ModelLimits)
	}
}

// A model limit a run gave no reset time for lasts as long as any run
// reading does (UsageMaxAge), not for good.
func TestAModelLimitWithoutAResetExpires(t *testing.T) {
	home := t.TempDir()
	now := time.Unix(1795000000, 0)
	path := filepath.Join(home, "plan-usage.json")
	ev := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"seven_day":{"utilization":0.2},"seven_day_opus":{"utilization":0.95}}}}`
	u, _ := ParseClaudeUsage([]byte(ev), now)
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	if q, _ := readPlanUsage(path, "anthropic-max", now.Add(time.Hour)); len(q.ModelLimits) != 1 {
		t.Fatalf("an hour on: %+v", q.ModelLimits)
	}
	if q, _ := readPlanUsage(path, "anthropic-max", now.Add(UsageMaxAge+time.Minute)); len(q.ModelLimits) != 0 {
		t.Fatalf("past UsageMaxAge the limit still holds: %+v", q.ModelLimits)
	}
}

// Of the vendor's and a run's reading of the same limit, the later one
// holds, whichever gave the plan's figure: a Fable refusal after the
// vendor said 50% keeps Fable off.
func TestTheLaterReadingOfALimitHolds(t *testing.T) {
	home := t.TempDir()
	now := time.Unix(1795000000, 0)
	reset := now.Unix() + 30*3600
	path := filepath.Join(home, "plan-usage.json")
	// The plan's figure from a run two hours ago.
	if err := RecordPlanUsage(path, "anthropic-max", PlanUsage{UsedPct: 40, Window: "weekly", ResetsAt: reset, Observed: now.Unix() - 7200, Source: "claude_rate_limit_event"}); err != nil {
		t.Fatal(err)
	}
	// A Fable refusal a minute ago (no figure for the plan).
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"seven_day_fable","resetsAt":%d,"unifiedWindows":{}}}`, reset)
	u, _ := ParseClaudeUsage([]byte(ev), now.Add(-time.Minute))
	if err := RecordPlanUsage(path, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_PLAN_USAGE_FILE": path, "AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "sig.json"), "AFK_LOCAL_ENGINES": "off"}
	// The vendor, asked an hour ago: Fable at 50%.
	acct := func(_ context.Context, h string) (harness.Account, bool) {
		if h != "claude" {
			return harness.Account{}, false
		}
		return harness.Account{UsageSource: harness.SourceVendor, At: now.Unix() - 3600,
			Windows:      []harness.Window{{Minutes: 10080, UsedPct: 45, ResetsAt: reset}},
			ModelWindows: []harness.Window{{Minutes: 10080, UsedPct: 50, ResetsAt: reset, Model: "Fable"}}}, true
	}
	p := ProbePools(t.Context(), DefaultCatalog(), ProbeEnv{Home: home, Now: now, Getenv: func(k string) string { return env[k] },
		Installed: func(h string) bool { return h == "claude" }, Account: acct})
	pool := p.Pools["anthropic-max"]
	if used, ok := pool.ModelLimitFor("Fable"); !ok || used != 100 {
		t.Fatalf("Fable %v %v, want the later refusal's 100; limits %+v", used, ok, pool.ModelLimits)
	}
	if pool.UsedPct == nil || *pool.UsedPct != 45 {
		t.Errorf("plan figure %v, want the vendor's newer 45", pool.UsedPct)
	}
}

// Codex's limits on some models alone reach the pool when a newer run's
// session file gives the plan's figure.
func TestCodexModelLimitsReachThePoolPastANewerRun(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	put(t, home, ".codex/sessions/rollout-2026-12-03T01.jsonl", rollout(now.Unix(), 20, now.UTC().Format(time.RFC3339)), 0)
	acct := func(_ context.Context, h string) (harness.Account, bool) {
		if h != "codex" {
			return harness.Account{}, false
		}
		return harness.Account{Plan: "pro", At: now.Unix() - 3600,
			Windows:      []harness.Window{{Minutes: 300, UsedPct: 10, ResetsAt: now.Unix() + 3000}},
			ModelWindows: []harness.Window{{Minutes: 10080, UsedPct: 60, ResetsAt: now.Unix() + 86400, Model: "GPT-Spark"}}}, true
	}
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "sig.json"), "AFK_LOCAL_ENGINES": "off"}
	p := ProbePools(t.Context(), DefaultCatalog(), ProbeEnv{Home: home, Now: now, Getenv: func(k string) string { return env[k] },
		Installed: func(h string) bool { return h == "codex" }, Account: acct})
	pool := p.Pools["openai-plus"]
	if pool.QuotaSource == "codex_app_server" {
		t.Fatalf("the run's newer reading should give the figure; source %q", pool.QuotaSource)
	}
	if used, ok := pool.ModelLimitFor("GPT-Spark"); !ok || used != 60 {
		t.Fatalf("model limits %+v (source %s)", pool.ModelLimits, pool.QuotaSource)
	}
}

// Which limits Codex's plan has comes only from its report: a newer
// run's session file keeps the report's list, so a plan with no 5-hour
// limit doesn't grow one after a run.
func TestCodexLimitListOutlivesANewerRun(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	line := fmt.Sprintf(`{"timestamp":%q,"payload":{"rate_limits":{"primary":{"used_percent":20,"window_minutes":10080,"resets_at":%d}}}}`, now.UTC().Format(time.RFC3339), now.Unix()+86400)
	put(t, home, ".codex/sessions/rollout-2026-12-03T01.jsonl", line, 0)
	acct := func(_ context.Context, h string) (harness.Account, bool) {
		if h != "codex" {
			return harness.Account{}, false
		}
		return harness.Account{Plan: "plus", At: now.Unix() - 3600,
			Windows: []harness.Window{{Minutes: 10080, UsedPct: 10, ResetsAt: now.Unix() + 86400}}}, true
	}
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": filepath.Join(home, "sig.json"), "AFK_LOCAL_ENGINES": "off"}
	p := ProbePools(t.Context(), DefaultCatalog(), ProbeEnv{Home: home, Now: now, Getenv: func(k string) string { return env[k] },
		Installed: func(h string) bool { return h == "codex" }, Account: acct})
	pool := p.Pools["openai-plus"]
	if pool.QuotaSource == "codex_app_server" {
		t.Fatalf("the run's newer reading should give the figure; source %q", pool.QuotaSource)
	}
	if !slices.Equal(pool.LimitWindows, []string{"weekly"}) {
		t.Errorf("limit windows %v, want the report's [weekly]", pool.LimitWindows)
	}
}
