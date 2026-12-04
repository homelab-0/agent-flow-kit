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
	} {
		if got := RunPlan(c.rt); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
