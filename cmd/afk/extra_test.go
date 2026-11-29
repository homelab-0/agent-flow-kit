package main

import (
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// afk pools says beside a spent plan's extra usage that it is used only as
// a last resort; a plan with room says nothing of the kind.
func TestPoolsTextSaysExtraUsageIsALastResort(t *testing.T) {
	used, head := 100.0, 0.0
	p := &router.Probe{Pools: map[string]router.Pool{"openai-plus": {
		PoolID: "openai-plus", Provider: "openai", CostClass: "subscription", State: "exhausted",
		UsedPct: &used, HeadroomPct: &head, QuotaSource: "codex_rate_limits",
		Extra: &harness.Extra{Enabled: true, Balance: "56656.97"},
	}}}
	out := poolsText(p, time.Now(), time.UTC, true)
	if !strings.Contains(out, "extra usage: credits 56656.97 · used only as a last resort, with route.allow_metered on") {
		t.Errorf("spent:\n%s", out)
	}
	pl := p.Pools["openai-plus"]
	u, h := 40.0, 60.0
	pl.State, pl.UsedPct, pl.HeadroomPct = "available", &u, &h
	p.Pools["openai-plus"] = pl
	if out := poolsText(p, time.Now(), time.UTC, true); strings.Contains(out, "last resort") {
		t.Errorf("with room:\n%s", out)
	}
}
