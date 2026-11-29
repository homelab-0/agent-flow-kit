package router

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func TestExtraUsable(t *testing.T) {
	for _, tc := range []struct {
		x    *harness.Extra
		want bool
	}{
		{nil, false},
		{&harness.Extra{}, false},
		{&harness.Extra{Enabled: true}, true},
		{&harness.Extra{Enabled: true, Unlimited: true}, true},
		{&harness.Extra{Enabled: true, Balance: "56656.97"}, true},
		{&harness.Extra{Enabled: true, Balance: "0"}, false},
		{&harness.Extra{Enabled: true, Balance: "0.00"}, false},
		{&harness.Extra{Enabled: true, Balance: "12,500"}, true},
		{&harness.Extra{Enabled: true, Balance: "lots"}, true},
		{&harness.Extra{Enabled: true, Limit: "50", Spent: "12.5"}, true},
		{&harness.Extra{Enabled: true, Limit: "50", Spent: "50"}, false},
		{&harness.Extra{Enabled: true, Limit: "50"}, true},
		{&harness.Extra{Enabled: false, Balance: "100"}, false},
	} {
		if got := ExtraUsable(tc.x); got != tc.want {
			t.Errorf("%+v: %v, want %v", tc.x, got, tc.want)
		}
	}
}

// spentPlan is the probe with Codex's plan spent by a reading of its own
// usage, and the given extra usage.
func spentPlan(t *testing.T, x *harness.Extra, installed ...string) *Probe {
	t.Helper()
	p := keyedProbe(t, nil, "chatgpt", installed...)
	pl := p.Pools["openai-plus"]
	used := 100.0
	head := 0.0
	pl.State, pl.UsedPct, pl.HeadroomPct, pl.QuotaSource, pl.Extra = "exhausted", &used, &head, "codex_rate_limits", x
	p.Pools["openai-plus"] = pl
	return p
}

// A spent plan with extra usage left is a last resort: a pay-per-token
// route, picked only with route.allow_metered on and only when no other
// route is left. It says it draws on the extra usage.
func TestASpentPlanWithExtraUsageIsALastResort(t *testing.T) {
	credits := &harness.Extra{Enabled: true, Balance: "56656.97"}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}}
	r := &Router{Catalog: DefaultCatalog(), Probe: spentPlan(t, credits, "codex")}
	if got := r.Select(in); !got.IsFallback() {
		t.Fatalf("pay-per-token routes off, and the spent plan was picked: %+v", got)
	}
	in.AllowMetered = true
	got := r.Select(in)
	if got.IsFallback() || got.Harness != "codex" || !got.ExtraUsage || got.CostClass != MeteredPool || got.EntitlementPool != "openai-plus" || got.IsFree {
		t.Fatalf("with them on: %+v", got)
	}
	if !strings.Contains(got.PoolUsageNote, "codex's plan is spent") || !strings.Contains(got.PoolUsageNote, "credits 56656.97") {
		t.Errorf("the note: %q", got.PoolUsageNote)
	}
	// Any other route comes first, even one that scores lower.
	r = &Router{Catalog: DefaultCatalog(), Probe: spentPlan(t, credits, "codex", "claude")}
	if got := r.Select(in); got.IsFallback() || got.ExtraUsage || got.Harness != "claude" {
		t.Errorf("with claude on its plan too: %+v", got)
	}
	// Extra usage that is off, or used up, is no route.
	for _, x := range []*harness.Extra{nil, {Enabled: false, Balance: "10"}, {Enabled: true, Balance: "0"}, {Enabled: true, Limit: "20", Spent: "20"}} {
		r = &Router{Catalog: DefaultCatalog(), Probe: spentPlan(t, x, "codex")}
		if got := r.Select(in); !got.IsFallback() {
			t.Errorf("extra usage %+v: %+v", x, got)
		}
	}
	// A plan a failed run set aside isn't drawn on: the run that failed
	// had the extra usage too.
	p := spentPlan(t, credits, "codex")
	pl := p.Pools["openai-plus"]
	pl.QuotaSource, pl.SetAside = "runtime_signal:quota", true
	p.Pools["openai-plus"] = pl
	if got := (&Router{Catalog: DefaultCatalog(), Probe: p}).Select(in); !got.IsFallback() {
		t.Errorf("set aside by a failed run: %+v", got)
	}
	// A rule against pay-per-token keeps it out.
	r = &Router{Catalog: DefaultCatalog(), Probe: spentPlan(t, credits, "codex")}
	in.Rules = []Rule{{Name: "no per-token", Never: []string{RuleMetered}}}
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("a rule against pay-per-token: %+v", got)
	}
}

func TestExtraText(t *testing.T) {
	for x, want := range map[*harness.Extra]string{
		{Enabled: true, Balance: "56656.97"}:                         "credits 56656.97",
		{Enabled: true, Unlimited: true}:                             "unlimited",
		{Enabled: true, Limit: "50", Spent: "12.5", Currency: "USD"}: "12.5 of 50 USD used",
		{Enabled: true}: "on",
		{}:              "",
	} {
		if got := ExtraText(x); got != want {
			t.Errorf("%+v: %q, want %q", x, got, want)
		}
	}
	if n := ExtraNote("codex", &harness.Extra{Enabled: true}); n != "codex's plan is spent, so this run draws on its extra usage, billed beyond the plan" {
		t.Error(n)
	}
}

// Only a plain decimal is read as a number. Anything else is left to the
// CLI (its own answer decides), and shows as the CLI printed it.
func TestExtraAmountsAreReadStrictly(t *testing.T) {
	for _, s := range []string{"$0.00", "0,00", "1.234,56", "Inf", "NaN", " 5 USD", "1e3"} {
		if _, ok := amount(s); ok {
			t.Errorf("%q read as a number", s)
		}
	}
	for _, s := range []string{"0", "-3", "0.00", "$0.00", "0,00"} {
		if ExtraUsable(&harness.Extra{Enabled: true, Balance: s}) {
			t.Errorf("%q usable", s)
		}
	}
	if !ExtraUsable(&harness.Extra{Enabled: true, Balance: "12.50"}) {
		t.Error("12.50 not usable")
	}
	if got := ExtraText(&harness.Extra{Enabled: true, Balance: "56656.970"}); !strings.Contains(got, "56656.970") {
		t.Error(got)
	}
}
