// Package alerts works out when to tell someone about a plan's limits:
// a window has crossed a share they set, it is heading to run out before
// it resets, or it is about to reset with a lot unused.
//
// Every figure here is one the plan's own CLI reported. A plan without a
// reported figure raises nothing, and nothing is estimated to fill the
// gap.
package alerts

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// The kinds of alert.
const (
	KindUsed   = "used"   // a window crossed a threshold
	KindPace   = "pace"   // a window runs out before its reset at this rate
	KindUnused = "unused" // a window resets soon with a lot unused
)

// The levels, from least to most pressing.
const (
	LevelInfo     = "info"
	LevelWarning  = "warning"
	LevelCritical = "critical"
)

// Reading is one plan as the pool probe has it.
type Reading struct {
	// Pool is the pool's id; Name is what to call it (the CLI's name).
	Pool, Name string
	// Window is the window the figure is for ("5h", "weekly"), or "" when
	// the CLI didn't say.
	Window string
	// UsedPct is the reported share of that window used; nil when no CLI
	// reported one.
	UsedPct *float64
	// Resets is when that window resets; zero when unknown.
	Resets time.Time
	// FiveHourPct and WeeklyPct are the two windows' own figures, when
	// the CLI reported them.
	FiveHourPct, WeeklyPct *float64
	// Pacing is the router's projection for the window, if it made one.
	Pacing *engine.Pacing
	// SignedOut says the plan's CLI is installed but not signed in.
	// SetAside says a failed run, not a usage figure, is why the plan
	// isn't used now.
	SignedOut, SetAside bool
}

// FromPool is a pool's reading under the given name.
func FromPool(name string, p engine.Pool) Reading {
	r := Reading{Pool: p.PoolID, Name: name, UsedPct: p.UsedPct, FiveHourPct: p.FiveHourUsedPct, WeeklyPct: p.WeeklyUsedPct, Pacing: p.Pacing}
	r.SignedOut = p.QuotaSource == "unauthenticated"
	r.SetAside = strings.HasPrefix(p.QuotaSource, "runtime_signal:")
	if p.UsedPct != nil {
		r.Window = p.Window()
		if p.UsageWindow != "" && p.UsageWindow != "5h" && p.UsageWindow != "weekly" {
			r.Window = "" // a window of another length: not one AFK names
		}
	}
	if t, ok := p.Resets(); ok {
		r.Resets = t
	}
	return r
}

// Alert is one thing to tell the person.
type Alert struct {
	// ID names the alert within its window: "<pool>/<window>/<kind>",
	// with the threshold after a used alert.
	ID     string `json:"id"`
	Pool   string `json:"pool"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Window string `json:"window,omitempty"`
	Level  string `json:"level"`
	Text   string `json:"text"`
	// Resets is when the window the alert is about resets (RFC 3339),
	// when that is known.
	Resets string `json:"resets_at,omitempty"`
}

// Result is what holds now.
type Result struct {
	// Active are the alerts whose condition holds, whether or not they
	// were raised before.
	Active []Alert
	// seen are the "<pool>/<window>" pairs a figure was reported for.
	seen map[string]bool
}

// windowLabel names a window in a sentence.
func windowLabel(w string) string {
	switch w {
	case "5h":
		return "the 5-hour window"
	case "weekly":
		return "the weekly window"
	}
	return "the plan's limit"
}

// windowKey is a window's part of an alert id.
func windowKey(w string) string {
	if w == "" {
		return "limit"
	}
	return w
}

// Evaluate works out which alerts hold for the readings. Nothing is
// raised for a reading without a reported figure.
func Evaluate(rs []Reading, s config.AlertSettings, now time.Time, loc *time.Location) Result {
	res := Result{seen: map[string]bool{}}
	at := append([]int(nil), s.At...)
	sort.Ints(at)
	for _, r := range rs {
		if r.UsedPct == nil {
			continue
		}
		resets := ""
		if !r.Resets.IsZero() && r.Resets.After(now) {
			resets = r.Resets.UTC().Format(time.RFC3339)
		}
		type fig struct {
			window string
			used   float64
			resets string
		}
		figs := []fig{{r.Window, *r.UsedPct, resets}}
		// The other window's own figure counts too: a weekly window at
		// 85% matters even while the 5-hour one is fuller.
		if r.Window != "5h" && r.FiveHourPct != nil {
			figs = append(figs, fig{"5h", *r.FiveHourPct, ""})
		}
		if r.Window != "weekly" && r.WeeklyPct != nil {
			figs = append(figs, fig{"weekly", *r.WeeklyPct, ""})
		}
		for _, f := range figs {
			res.seen[r.Pool+"/"+windowKey(f.window)] = true
			crossed := 0
			for _, t := range at {
				if f.used >= float64(t) {
					crossed = t
				}
			}
			if crossed == 0 {
				continue
			}
			level := LevelWarning
			if crossed == at[len(at)-1] {
				level = LevelCritical
			}
			text := fmt.Sprintf("%s: %.0f%% of %s used", r.Name, f.used, windowLabel(f.window))
			if f.resets != "" {
				text += ", resets in " + engine.Span(r.Resets.Sub(now))
			}
			res.Active = append(res.Active, Alert{
				ID:   fmt.Sprintf("%s/%s/%s:%d", r.Pool, windowKey(f.window), KindUsed, crossed),
				Pool: r.Pool, Name: r.Name, Kind: KindUsed, Window: f.window, Level: level, Text: text, Resets: f.resets,
			})
		}
		pc := r.Pacing
		if pc == nil || resets == "" {
			continue
		}
		switch {
		case s.Pace && pc.RunsOutAt != nil:
			if t := engine.PaceText(pc, now, loc); t != "" {
				res.Active = append(res.Active, Alert{
					ID:   r.Pool + "/" + windowKey(pc.Window) + "/" + KindPace,
					Pool: r.Pool, Name: r.Name, Kind: KindPace, Window: pc.Window, Level: LevelWarning, Text: r.Name + ": " + t, Resets: resets,
				})
			}
		case s.Unused > 0 && pc.UnusedAtResetPct != nil && *pc.UnusedAtResetPct >= float64(s.Unused) && r.Resets.Sub(now) <= s.UnusedWithin:
			if t := engine.PaceText(pc, now, loc); t != "" {
				res.Active = append(res.Active, Alert{
					ID:   r.Pool + "/" + windowKey(pc.Window) + "/" + KindUnused,
					Pool: r.Pool, Name: r.Name, Kind: KindUnused, Window: pc.Window, Level: LevelInfo, Text: r.Name + ": " + t, Resets: resets,
				})
			}
		}
	}
	return res
}

// Worst is the most pressing level among the alerts for one pool ("" for
// none, or for a pool with only an unused alert).
func (r Result) Worst(pool string) string {
	worst := ""
	for _, a := range r.Active {
		if a.Pool != pool {
			continue
		}
		switch {
		case a.Level == LevelCritical:
			return LevelCritical
		case a.Level == LevelWarning:
			worst = LevelWarning
		}
	}
	return worst
}
