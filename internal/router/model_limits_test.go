package router

import (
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
