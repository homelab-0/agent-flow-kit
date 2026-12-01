package core

import (
	"context"
	"fmt"
	"slices"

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
		return slices.Contains(sub.Accepts, sub.NameFor(model)) || (canonical != "" && slices.Contains(sub.Accepts, sub.NameFor(canonical)))
	}
}

// Advise answers which of one CLI's own models a sub-agent should run
// on for a task: the route AFK would take on that CLI alone, on its own
// sign-in, kept to the models its sub-agents can be put on. Nothing
// runs. A gateway or a local engine is never the answer: a sub-agent
// runs inside the CLI's session, which can't be pointed at one.
//
// Alternatives are the picks for the other preferences (cheap, best),
// when they differ, so the asker sees what saving or spending more
// would choose.
func (c *Core) Advise(ctx context.Context, f engine.RouteFlags, prompt string) (*engine.Advice, error) {
	cli := f.Harness
	if cli == "" {
		return nil, &UsageError{"afk advise needs the CLI the sub-agent runs in (--cli claude)"}
	}
	man, ok := harness.ManifestFor(cli)
	if !ok {
		return nil, &UsageError{fmt.Sprintf("AFK doesn't know a CLI called %q", cli)}
	}
	f.Model, f.Avoid, f.Tools = "", "", ""
	f.SubagentsOf = cli
	avoid := []string{gatewayPool, router.LocalPool}
	if f.Pools != nil {
		avoid = append(avoid, f.Pools.Avoid...)
		f.Pools = &engine.PoolLimits{Avoid: avoid, Only: f.Pools.Only}
	} else {
		f.Pools = &engine.PoolLimits{Avoid: avoid}
	}
	d, err := c.decide(ctx, f, prompt)
	if err != nil {
		return nil, err
	}
	r, err := toEngineRoute(d.choice)
	if err != nil {
		return nil, err
	}
	sub := man.Subagents
	a := &engine.Advice{
		Schema: engine.SchemaAdvice, CLI: cli, Task: d.task, TaskGuessed: d.guessed, Prefer: d.prefer,
		Model: r.Model, SubagentModel: sub.NameFor(r.Model), Effort: r.Effort, Route: r,
		Ways: sub.Ways, Note: sub.Note, Checked: sub.Checked,
	}
	if a.Ways == nil {
		a.Ways = []string{}
	}
	if !sub.Known() {
		a.Note = "AFK doesn't know how " + cli + " puts a sub-agent on a model of its own; its manifest has no [subagents]"
	}
	for _, p := range router.Prefers {
		if p == d.prefer {
			continue
		}
		alt, ok, err := d.st.routeIn(d.task, p, router.Input{OnlyHarnesses: d.list, ExcludePools: d.exclude, OnlyPools: d.only, KeepModel: subagentFilter(cli)})
		if err != nil || !ok || alt.Model == r.Model {
			continue
		}
		er, err := toEngineRoute(alt)
		if err != nil {
			continue
		}
		a.Alternatives = append(a.Alternatives, engine.AdviceAlt{
			Prefer: p, Model: er.Model, SubagentModel: sub.NameFor(er.Model), Effort: er.Effort,
			Score: er.EffectiveScore, Reason: er.Reason,
		})
	}
	return a, nil
}
