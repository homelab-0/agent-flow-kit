package core

import (
	"sort"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/usagehist"
)

// UsageHistoryPath is where the usage readings are kept.
func (c *Core) UsageHistoryPath() string {
	return usagehist.Path(config.PathsFor(c.Home, c.getenv).State)
}

// Readings are the measured windows of a probe's pools: each window the
// plan's CLI reported a figure and a reset for, with when it reported it.
func Readings(p *router.Probe) []usagehist.Reading {
	if p == nil {
		return nil
	}
	ids := make([]string, 0, len(p.Pools))
	for id := range p.Pools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []usagehist.Reading
	for _, id := range ids {
		pl := p.Pools[id]
		// Antigravity's figures are its fullest model group's, and which
		// group that is can change between readings: they aren't one
		// window's history.
		if id == "antigravity-pool" {
			continue
		}
		// The plan's own windows need the pool's reading time; a model
		// limit can carry its own.
		add := func(window string, used *float64, resets *string) {
			if pl.ObservedAt != nil && used != nil && resets != nil {
				out = append(out, usagehist.Reading{Pool: id, Plan: pl.Plan, Window: window, UsedPct: *used, ResetsAt: *resets, ObservedAt: *pl.ObservedAt})
			}
		}
		add("5h", pl.FiveHourUsedPct, pl.FiveHourResetsAt)
		add("weekly", pl.WeeklyUsedPct, pl.WeeklyResetsAt)
		// A reading that names one window only (a run's rate-limit event)
		// has its figure and reset on the pool itself.
		if pl.FiveHourResetsAt == nil && pl.WeeklyResetsAt == nil && !pl.StandIn {
			switch pl.Window {
			case "5h", "weekly":
				add(pl.Window, pl.UsedPct, pl.ResetsAt)
			}
		}
		// A limit on some models alone is its own line: kept beside the
		// plan's windows, never as one of them.
		for _, ml := range pl.ModelLimits {
			if ml.Model == "" || ml.Window == "" || ml.UsedPct == nil || ml.ResetsAt == nil {
				continue
			}
			at := ""
			if pl.ObservedAt != nil {
				at = *pl.ObservedAt
			}
			if o := ml.Observed(); o > 0 {
				at = time.Unix(o, 0).UTC().Format(time.RFC3339)
			}
			if at == "" {
				continue // no time it was read: not history
			}
			out = append(out, usagehist.Reading{Pool: id, Plan: pl.Plan, Window: ml.Window, Limit: ml.Model, UsedPct: *ml.UsedPct, ResetsAt: *ml.ResetsAt, ObservedAt: at})
		}
		// A limit over the whole plan that the vendor names itself (a
		// seat's monthly credit cap) is its own line too, by its name. It
		// is stamped with when the CLI reported it, never the pool's
		// newer figure's time, and a window that has reset since is no
		// reading of the new period.
		st := p.Harnesses[router.PlanCLI(id)]
		if st.AskedAt == 0 {
			continue
		}
		for _, w := range st.Windows {
			if w.Label == "" || w.Model != "" || w.ResetsAt == 0 || w.ResetsAt <= time.Now().Unix() {
				continue
			}
			window := w.Period
			if window == "" {
				window = router.WindowKind(w.Minutes)
			}
			if window == "" {
				window = "other"
			}
			out = append(out, usagehist.Reading{Pool: id, Plan: pl.Plan, Window: window, Limit: w.Label, WholePlan: true, UsedPct: w.UsedPct,
				ResetsAt: time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339), ObservedAt: time.Unix(st.AskedAt, 0).UTC().Format(time.RFC3339)})
		}
	}
	return out
}

// keepUsage adds a probe's readings to the usage history. It never fails
// the probe: a history that can't be written only leaves a report with
// less to say.
func (c *Core) keepUsage(p *router.Probe) {
	if c.Home == "" && c.getenv("XDG_STATE_HOME") == "" {
		return
	}
	_ = usagehist.Add(c.UsageHistoryPath(), Readings(p))
}
