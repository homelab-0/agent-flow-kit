package main

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// bgCore is the core a background job is routed and run with: in its
// worktree, as trusted as the checkout it was made from.
func bgCore(newCore func() *core.Core, j bg.Job) *core.Core {
	c := newCore().In(j.Dir)
	c.NoTerminal = true
	c.TrustDir = j.Repo
	return c
}

func bgFlags(j bg.Job) engine.RouteFlags {
	return engine.RouteFlags{Repo: j.Dir, Perm: j.Mode, Task: j.Task, Harness: j.Harness, Model: j.Model, Effort: j.Effort}
}

// admitBG checks a queued job against limits.plan before it starts. The
// plans with no room are taken out of its route; when that leaves none,
// it waits and says why. A run queued for a reset goes only to a plan
// whose window is about to reset with quota unused.
func admitBG(newCore func() *core.Core) bg.Admitter {
	return func(ctx context.Context, j bg.Job, jobs []bg.Job, starts []bg.Start) (bg.Job, string) {
		c := bgCore(newCore, j)
		st, err := c.LoadSettings(j.Dir)
		if err != nil {
			// The run reports it.
			return j, ""
		}
		lim := bg.Limits(st.PlanLimits)
		pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		pools, err := c.Pools(pctx)
		cancel()
		if err != nil {
			return j, "AFK can't read the plans' usage now (" + err.Error() + "); it tries again shortly"
		}
		now := time.Now()
		plans := planReadings(pools, nil)
		noRoom := bg.NoRoom(lim, plans, jobs, starts, now)
		keep := &engine.PoolLimits{Avoid: sortedPools(noRoom)}
		if j.When == "reset" {
			keep.Only = bg.Resetting(plans, noRoom, func(w string) time.Duration { return alerts.UnusedSpan(st.Alerts, w) }, now)
			if len(keep.Only) == 0 {
				why := "waiting for a plan's window to come within " + config.FormatSpan(st.Alerts.UnusedWithin) + " of its reset with quota unused (alerts.unused_within)"
				if r := bg.Reasons(noRoom); r != "" {
					why += "; " + r
				}
				return j, why
			}
		}
		f := bgFlags(j)
		f.Pools = keep
		_, pool, err := c.PickRoute(ctx, f, j.Prompt)
		var none *core.NoRouteError
		switch {
		case errors.As(err, &none) && (len(noRoom) > 0 || len(keep.Only) > 0):
			// The limits are why nothing is left.
			if r := bg.Reasons(noRoom); r != "" {
				return j, "no plan has room: " + r
			}
			return j, "waiting: " + err.Error()
		case err != nil:
			// Nothing the limits hold back: the run reports it.
			return j, ""
		}
		j.Pool, j.AvoidPools, j.OnlyPools = pool, keep.Avoid, keep.Only
		return j, ""
	}
}

func sortedPools(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
