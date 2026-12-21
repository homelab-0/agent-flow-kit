package tui

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestCompletedChoiceReasons(t *testing.T) {
	score := 81.0
	r := engine.Route{Harness: "codex", Model: "sol", CostClass: "subscription", TaskClass: "coding_review", BenchmarkScore: &score, BenchmarkBasis: "estimate", ScoreParts: []engine.ScorePart{{Label: "plan headroom", Points: 3}, {Label: "plan pacing", Points: -4}}, Reason: "private", GatewayURL: "https://private", ProjectPick: "Project\x1b[2J\n\u202echoice"}
	c := TurnChoice{Route: r}
	got := c.Explanation()
	for _, s := range []string{"codex / sol", "coding review", "81.0 (estimate)", "-4.00 for plan pacing", "Project[2J choice"} {
		if !strings.Contains(got, s) {
			t.Fatal(got)
		}
	}
	if strings.ContainsAny(got, "\n\x1b") || strings.Contains(got, "private") || strings.Contains(got, "measured") {
		t.Fatal(got)
	}
	for want, c := range map[string]TurnChoice{
		"earlier attempt":  {Route: r, Fallback: true, Continued: true},
		"stayed":           {Route: r, Continued: true},
		"handoff":          {Route: r, Handoff: true, ModelSet: true},
		"model was pinned": {Route: r, ModelSet: true},
	} {
		if s := c.Explanation(); !strings.Contains(s, want) || strings.Contains(s, "81.0") || strings.Contains(s, "Project") {
			t.Fatal(s)
		}
	}
	c.Route.BenchmarkBasis = engine.BasisUnrated
	if s := c.Explanation(); !strings.Contains(s, "No benchmark") || strings.Contains(s, "81.0") {
		t.Fatal(s)
	}
}

func TestChoiceCosts(t *testing.T) {
	overage := TurnChoice{Route: engine.Route{CostClass: "api-metered", ExtraUsage: true}}
	if !strings.Contains(overage.CostAlert(), "beyond the plan") || !strings.Contains(overage.Explanation(), "extra usage") {
		t.Fatal(overage.Explanation())
	}
	for _, r := range []engine.Route{{ExtraUsage: true}, {CostClass: "api-metered"}, {PoolQuotaSource: "api_key", CostClass: "subscription"}} {
		c := TurnChoice{Route: r}
		if c.CostAlert() == "" || strings.Contains(c.Explanation(), " · plan") {
			t.Fatal(c.Explanation())
		}
	}
	for _, cost := range []string{"free", "gateway-subscription"} {
		r := engine.Route{MeteredByYou: true, CostClass: cost, LaunchClass: "claude-gateway"}
		if turnCost(r) != costText(cost) || (TurnChoice{Route: r}).CostAlert() != "" {
			t.Fatalf("stale gateway billing for %s", cost)
		}
	}
	for _, r := range []engine.Route{{CostClass: "free"}, {CostClass: "subscription"}, {CostClass: "unknown"}, {LaunchClass: "claude-local"}} {
		if (TurnChoice{Route: r}).CostAlert() != "" {
			t.Fatal(r)
		}
	}
}
