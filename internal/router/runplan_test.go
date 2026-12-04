package router

import (
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// RunPlan is the plan a run drew on: the one its route names, the CLI's
// own for a model you named, and none for anything billed another way.
func TestRunPlan(t *testing.T) {
	for _, c := range []struct {
		name string
		rt   engine.Route
		want string
	}{
		{"a routed run on a plan", engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}, "anthropic-max"},
		{"a plan the CLI is only signed in to", engine.Route{Harness: "opencode", CostClass: "subscription", EntitlementPool: "openai-plus"}, "openai-plus"},
		{"extra usage past the plan's windows", engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max", ExtraUsage: true}, ""},
		{"a CLI on an API key", engine.Route{Harness: "claude", CostClass: MeteredPool, EntitlementPool: MeteredPool, Pinned: true}, ""},
		{"a model you named", engine.Route{Harness: "claude", Pinned: true}, "anthropic-max"},
		{"a model you named in Codex", engine.Route{Harness: "codex", Pinned: true}, "openai-plus"},
		{"a model you named on extra usage", engine.Route{Harness: "claude", Pinned: true, ExtraUsage: true}, ""},
		{"a model you named through a gateway", engine.Route{Harness: "claude", Pinned: true, LaunchClass: "claude-gateway"}, ""},
		{"a model you named on this machine", engine.Route{Harness: "claude", Pinned: true, LaunchClass: "claude-local"}, ""},
		{"a model you named on a CLI with no plan of its own", engine.Route{Harness: "opencode", Pinned: true}, ""},
		{"a free route", engine.Route{Harness: "claude", CostClass: "free"}, ""},
		{"a route that isn't a pin and names no plan", engine.Route{Harness: "claude"}, ""},
		{"a pin that names another pool", engine.Route{Harness: "claude", Pinned: true, EntitlementPool: "some-pool"}, ""},
		{"a pin that names the CLI's own plan and no price", engine.Route{Harness: "claude", Pinned: true, EntitlementPool: "anthropic-max"}, "anthropic-max"},
		{"a free model you named", engine.Route{Harness: "claude", Pinned: true, CostClass: "free"}, ""},
		{"a model you named, billed per token, with no pool", engine.Route{Harness: "claude", Pinned: true, CostClass: MeteredPool}, ""},
		{"a pin on a CLI with no plan of its own that names a plan", engine.Route{Harness: "opencode", Pinned: true, EntitlementPool: "openai-plus"}, ""},
	} {
		if got := RunPlan(c.rt); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Every plan is the own plan of the CLI that is its home, so a run on a
// model you named lands on a plan the reports list.
func TestEveryPlanIsItsCLIsOwn(t *testing.T) {
	if len(PlanPools()) == 0 {
		t.Fatal("no plans")
	}
	for _, p := range PlanPools() {
		if got := OwnPlan(PlanCLI(p)); got != p {
			t.Errorf("%s is the plan of %s, whose own plan is %q", p, PlanCLI(p), got)
		}
	}
	for _, h := range PlanCLIs() {
		if PlanCLI(OwnPlan(h)) != h {
			t.Errorf("%s: its own plan %q is the plan of %q", h, OwnPlan(h), PlanCLI(OwnPlan(h)))
		}
	}
}
