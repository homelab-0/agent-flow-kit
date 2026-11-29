package engine

import "testing"

var throughGateway = Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", LitellmBaseURL: "http://gw:4000"}

func TestSameLaunch(t *testing.T) {
	plan := Route{Harness: "claude", Model: "sonnet", LaunchClass: "claude-native"}
	local := Route{Harness: "claude", Model: "qwen", LaunchClass: "claude-local", EngineURL: "http://127.0.0.1:11434"}
	with := func(r Route, f func(*Route)) Route { f(&r); return r }
	for name, tc := range map[string]struct {
		a, b Route
		want bool
	}{
		"a plan route and another model of it":  {plan, with(plan, func(r *Route) { r.Model = "opus"; r.LaunchClass = "" }), true},
		"another CLI":                           {plan, with(plan, func(r *Route) { r.Harness = "codex" }), false},
		"the plan and a gateway":                {plan, throughGateway, false},
		"a gateway and the plan":                {throughGateway, plan, false},
		"the plan and a local model":            {plan, local, false},
		"a gateway and a local model":           {throughGateway, local, false},
		"one gateway, two models":               {throughGateway, with(throughGateway, func(r *Route) { r.Model = "other" }), true},
		"two gateways":                          {throughGateway, with(throughGateway, func(r *Route) { r.LitellmBaseURL = "http://other:4000" }), false},
		"one local engine, two models":          {local, with(local, func(r *Route) { r.Model = "other" }), true},
		"two local engines":                     {local, with(local, func(r *Route) { r.EngineURL = "http://127.0.0.1:8080" }), false},
		"two local engines and one gateway url": {with(local, func(r *Route) { r.LitellmBaseURL = "x" }), with(local, func(r *Route) { r.LitellmBaseURL = "y" }), true},
	} {
		if got := tc.a.SameLaunch(tc.b); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestHowLaunched(t *testing.T) {
	for class, want := range map[string]string{"": "on its own sign-in", "claude-native": "on its own sign-in", "claude-gateway": "through a gateway", "claude-local": "on a local model"} {
		if got := (Route{LaunchClass: class}).HowLaunched(); got != want {
			t.Errorf("%q: %q, want %q", class, got, want)
		}
	}
}
