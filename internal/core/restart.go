package core

import (
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// restartDecision is a new session with history from an endpoint. A
// normal model pin may resolve on several providers. Re-select inside
// the original pool and endpoint only, using the new task's rules and
// fresh availability and pricing. Never retry this note elsewhere.
func (d *decision) restartDecision(old engine.Route) (*decision, error) {
	deny := func(why string) (*decision, error) {
		return nil, &NoRouteError{"no handoff sent. " + why + ". Restore the original route or use /new to start without the note"}
	}
	if !old.CanRestartEndpoint() || d.pinH != old.Harness || d.pinM != old.Model {
		return deny("the model or agent changed")
	}
	limit := router.Input{
		OnlyHarnesses: []string{old.Harness}, OnlyPool: router.LocalPool,
		OnlyPools: d.only, ExcludePools: d.exclude, Pinned: true,
		KeepModel: func(m, _ string) bool { return m == old.Model },
	}
	if old.IsGateway() {
		limit.OnlyPool = gatewayPool
		if d.st.settings.GatewayURL != old.GatewayURL {
			return deny("the active gateway changed")
		}
		g, ok := d.st.r.ListedGatewayModel(old.Model)
		if !ok || !g.CanCarryHistory(old.GatewayKind) || g.CostClass() != old.CostClass || old.GatewayIdentity == "" || old.GatewayIdentity != g.Identity() {
			return deny("AFK could not confirm the original gateway model and cost")
		}
	} else {
		limit.OnlyEngineURL = old.EngineURL
	}
	choice, ok, err := d.st.routeIn(d.task, d.prefer, limit)
	if err != nil {
		return nil, err
	}
	if !ok {
		return deny("the original endpoint is unavailable or blocked by routing policy")
	}
	// The endpoint constraint itself is not a user pick. Preserve the
	// original decision for subsequent feedback.
	choice.Pinned = old.Pinned
	now, err := toEngineRoute(choice)
	if err != nil {
		return nil, err
	}
	if !now.SameLaunch(old) || now.Model != old.Model || now.LaunchClass != old.LaunchClass ||
		now.CostClass != old.CostClass || now.Engine != old.Engine || now.GatewayName != old.GatewayName || now.GatewayKind != old.GatewayKind {
		return deny("the endpoint, model or cost changed")
	}
	if d.effort != "" {
		now = now.WithEffort(d.effort)
	}
	d.choice = now
	return d, nil
}
