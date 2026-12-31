package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// subagentFilter keeps a route to the models the named CLI's sub-agents
// take, when its manifest names a fixed set. nil keeps every model.
func subagentFilter(cli string) func(model, canonical string) bool {
	if cli == "" {
		return nil
	}
	man, ok := harness.ManifestFor(cli)
	if !ok || len(man.Subagents.Accepts) == 0 {
		return nil
	}
	sub := man.Subagents
	return func(model, canonical string) bool {
		_, ok := sub.Name(model, canonical)
		return ok
	}
}

// adviceFlags are the route flags advice decides with: the CLI's own
// models (nothing pinned, nothing avoided), kept to what its sub-agents
// take, never through a gateway or a local engine. Advice runs nothing,
// so no permission mode applies; read-only keeps a yolo default from
// refusing a folder that isn't trusted.
func adviceFlags(f engine.RouteFlags) engine.RouteFlags {
	f.Model, f.Avoid, f.Tools, f.Perm, f.PermIsDefault = "", "", "", "read-only", false
	f.SubagentsOf = f.Harness
	avoid := []string{gatewayPool, router.LocalPool}
	if f.Pools != nil {
		f.Pools = &engine.PoolLimits{Avoid: append(avoid, f.Pools.Avoid...), Only: f.Pools.Only}
	} else {
		f.Pools = &engine.PoolLimits{Avoid: avoid}
	}
	return f
}

// Advise answers which of one CLI's own models a sub-agent should run
// on for a task: the route AFK would take on that CLI alone, on its own
// sign-in, kept to the models its sub-agents can be put on. Nothing
// runs. A gateway or a local engine is never the answer: a sub-agent
// runs inside the CLI's session, which can't be pointed at one.
//
// Alternatives are the picks for the other preferences (cheap, best),
// when they name another sub-agent model, so the asker sees what saving
// or spending more would choose.
func (c *Core) Advise(ctx context.Context, f engine.RouteFlags, prompt string) (*engine.Advice, error) {
	cli := f.Harness
	if cli == "" {
		return nil, &UsageError{"afk advise needs the CLI the sub-agent runs in (--cli claude)"}
	}
	man, ok := harness.ManifestFor(cli)
	if !ok {
		return nil, &UsageError{fmt.Sprintf("AFK doesn't know a CLI called %q", cli)}
	}
	if !slices.Contains(Routable, cli) {
		return nil, &UsageError{fmt.Sprintf("AFK doesn't route to %s yet, so it has no scores for its models to advise from (it advises for %s)", cli, strings.Join(Routable, ", "))}
	}
	if s, err := c.LoadSettings(f.Repo); err == nil && s.Disabled[cli] {
		return nil, &UsageError{fmt.Sprintf("%s is turned off for AFK's routing ([harness.%s] enabled = false), so AFK doesn't advise for it", cli, cli)}
	}
	d, err := c.decide(ctx, adviceFlags(f), prompt)
	if err != nil {
		return nil, err
	}
	r, err := toEngineRoute(d.choice)
	if err != nil {
		return nil, err
	}
	sub := man.Subagents
	name, _ := sub.Name(r.Model, r.CanonicalModel)
	a := &engine.Advice{
		Schema: engine.SchemaAdvice, CLI: cli, Task: d.task, TaskGuessed: d.guessed, Prefer: d.prefer,
		Model: r.Model, SubagentModel: name, Effort: r.Effort, Route: r,
		Ways: sub.Ways, Note: sub.Note, Checked: sub.Checked,
	}
	if a.Ways == nil {
		a.Ways = []string{}
	}
	if !sub.Known() {
		a.Note = "AFK doesn't know how " + cli + " puts a sub-agent on a model of its own; its manifest has no [subagents]"
	}
	seen := map[string]bool{name: true}
	for _, p := range router.Prefers {
		if p == d.prefer {
			continue
		}
		alt, ok, err := d.st.routeIn(d.task, p, router.Input{OnlyHarnesses: d.list, ExcludePools: d.exclude, OnlyPools: d.only, KeepModel: subagentFilter(cli), Pictures: f.Pictures})
		if err != nil || !ok {
			continue
		}
		er, err := toEngineRoute(alt)
		if err != nil {
			continue
		}
		n, _ := sub.Name(er.Model, er.CanonicalModel)
		if seen[n] {
			continue
		}
		seen[n] = true
		a.Alternatives = append(a.Alternatives, engine.AdviceAlt{
			Prefer: p, Model: er.Model, SubagentModel: n, Effort: er.Effort,
			Score: er.EffectiveScore, Reason: er.Reason,
		})
	}
	return a, nil
}
