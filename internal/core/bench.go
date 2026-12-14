package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// TrialEndpoint accepts only unambiguous local bases. A query or
// fragment would swallow the appended API path or expose credentials.
func TrialEndpoint(endpoint string) bool {
	return router.IsLoopbackURL(endpoint) && !strings.ContainsAny(endpoint, "?#") && (engine.Route{GatewayURL: endpoint}).Redacted().GatewayURL == endpoint
}

// EvaluationRoute restricts selection before scoring. A pin alone would
// also allow a model with this name on a plan or paid gateway.
func (c *Core) EvaluationRoute(ctx context.Context, model, cost, endpoint string) (engine.Route, error) {
	var none engine.Route
	st, err := c.load(ctx, c.Cwd)
	if err != nil {
		return none, err
	}
	h, pool := "opencode", "opencode-free"
	switch cost {
	case "local":
		h, pool = "claude", router.LocalPool
		var found []string
		for _, le := range st.r.Probe.Local {
			if (endpoint == "" || endpoint == le.URL) && slices.Contains(le.Models, model) {
				found = append(found, le.URL)
			}
		}
		if len(found) != 1 || !TrialEndpoint(found[0]) {
			return none, fmt.Errorf("need exactly one matching local engine, check afk bench models --local and use --endpoint to choose")
		}
		endpoint = found[0]
	case "free":
		if endpoint != "" || st.r.Probe.OpenCodeCost(model) != "free" {
			return none, fmt.Errorf("no verified free offer for that exact OpenCode ID, check afk bench models --free")
		}
	default:
		return none, fmt.Errorf("choose a local or verified free model")
	}
	if st.settings.Disabled[h] {
		return none, fmt.Errorf("%s is disabled", h)
	}
	r, ok, err := st.routeIn("coding", "balanced", router.Input{DirectLocalTrial: cost == "local", OnlyHarnesses: []string{h}, OnlyPool: pool, OnlyEngineURL: endpoint, KeepModel: func(id, _ string) bool { return id == model }})
	if err != nil {
		return none, err
	}
	if !ok || r.Model != model || r.Harness != h || r.CostClass != cost || r.EntitlementPool != pool {
		return none, fmt.Errorf("no eligible %s coding route for that model under current rules and limits", cost)
	}
	route, err := toEngineRoute(r)
	if err != nil {
		return none, err
	}
	if route.IsGateway() || route.IsLocal() != (cost == "local") || route.EngineURL != endpoint {
		return none, fmt.Errorf("evaluation destination changed")
	}
	return route, nil
}
