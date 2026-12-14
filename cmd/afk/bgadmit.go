package main

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// bgCore is the core a background job is routed and run with: in its
// worktree, as trusted as the checkout it was made from.
func bgCore(newCore func() *core.Core, j bg.Job) *core.Core {
	c := newCore().In(j.Dir)
	c.NoTerminal = true
	c.TrustDir = j.Repo
	// A recovery only gets auto with explicit consent, even on CLIs
	// where a normal background run steps up from edits to auto.
	c.OwnWorktree = j.Recovery == nil
	return c
}

func bgFlags(j bg.Job) engine.RouteFlags {
	recovering := j.Recovery != nil
	return engine.RouteFlags{Repo: j.Dir, Perm: j.Mode, PermIsDefault: recovering || bgModeIsDefault(j), Task: j.Task, Harness: j.Harness, Model: j.Model, Effort: j.Effort, OwnSignIn: recovering, NotYourPin: recovering}
}

// admitBG checks a queued job against limits.plan before it starts. The
// plans with no room are taken out of its route; when that leaves none,
// it waits and says why. A run queued for a reset goes only to a plan
// whose window is about to reset with quota unused. Once admitted, a run
// stays on the plan it was admitted to: a retry may go to another model
// there, or to a route that counts against no plan (a gateway, a local
// model), never to another plan, which it wasn't counted against.
func admitBG(newCore func() *core.Core) bg.Admitter {
	// The plans' usage, read once for the jobs admitted close together.
	var cached *engine.Pools
	var cachedAt time.Time
	return func(ctx context.Context, j bg.Job, jobs []bg.Job, starts []bg.Start) (bg.Job, string) {
		c := bgCore(newCore, j)
		st, err := c.LoadSettings(j.Dir)
		if err != nil {
			return j, "AFK can't read its settings (" + err.Error() + "); it tries again shortly"
		}
		lim := bg.Limits(st.PlanLimits)
		now := time.Now()
		if cached == nil || now.Sub(cachedAt) > 15*time.Second {
			pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			pools, err := c.Pools(pctx)
			cancel()
			if err != nil {
				return j, "AFK can't read the plans' usage now (" + err.Error() + "); it tries again shortly"
			}
			cached, cachedAt = pools, time.Now()
		}
		plans := planReadings(cached, nil)
		noRoom := bg.NoRoom(lim, plans, jobs, starts, now)
		if st.SharedPlanLimits && (lim.Concurrent > 0 || lim.PerHour > 0) {
			shared, err := bg.SharedBlocked(statedir.Dir(c.Home, c.Getenv), lim, now)
			if err != nil {
				return j, "cannot read shared plan limits: " + err.Error()
			}
			for pool, why := range shared {
				noRoom[pool] = why
			}
		}
		keep := &engine.PoolLimits{Avoid: sortedPools(noRoom)}
		if j.When == "reset" {
			keep.Only = bg.Resetting(plans, noRoom, func(w string) time.Duration { return alerts.UnusedSpan(st.Alerts, w) }, now)
			if len(keep.Only) == 0 {
				why := "no plan's window is within " + config.FormatSpan(st.Alerts.UnusedWithin) + " of its reset with quota unused (alerts.unused_within)"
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
		if errors.As(err, &none) && (len(keep.Avoid) > 0 || len(keep.Only) > 0) {
			// Only the limits are a reason to wait: a run with no route
			// even without them would never start, and says why itself.
			if _, _, free := c.PickRoute(ctx, bgFlags(j), j.Prompt); free == nil {
				if r := bg.Reasons(noRoom); r != "" && j.When != "reset" {
					return j, "no plan has room: " + r
				}
				return j, "no route on the plans about to reset: " + err.Error()
			}
		}
		// A run that starts keeps to the limits whatever happens next.
		j.Pool = pool
		j.AvoidPools, j.OnlyPools = stayOn(pool, plans, keep.Avoid), keep.Only
		return j, ""
	}
}

// stayOn are the pools a run admitted to pool keeps off: the plans with
// no room, and every other plan, so a retry never moves it to a plan it
// wasn't counted against.
func stayOn(pool string, plans []alerts.Reading, avoid []string) []string {
	out := append([]string(nil), avoid...)
	for _, p := range plans {
		if p.Pool != pool && !slices.Contains(out, p.Pool) {
			out = append(out, p.Pool)
		}
	}
	sort.Strings(out)
	return out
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

// bgModeIsDefault says the job's mode is afk bg's default, not one given
// with --mode. A job queued by an older afk has no mode_given; afk bg's
// default was always edits, so any other mode there was given.
func bgModeIsDefault(j bg.Job) bool { return !j.ModeGiven && j.Mode == "edits" }
