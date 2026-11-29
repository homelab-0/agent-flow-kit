package alerts

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// Line is every plan on one line, for a status bar:
//
//	claude 38% left ! · codex 71% left ↻4h · grok ? · agy 55% left
//
// A plan projected to run out before its reset is marked "!", one that
// resets within alerts.unused_within (and in the last quarter of its
// window; never for a window the CLI didn't name) shows "↻" and the time
// left, a figure read a while ago shows
// its age, and a plan with no reported figure shows "?". Nothing here is
// estimated: a figure is a CLI's own report or it isn't shown.
func Line(rs []Reading, s config.AlertSettings, now time.Time) string {
	if len(rs) == 0 {
		return "no plans"
	}
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		parts = append(parts, r.Name+" "+status(r, s, now))
	}
	return strings.Join(parts, " · ")
}

func status(r Reading, s config.AlertSettings, now time.Time) string {
	switch {
	case r.UsedPct == nil && r.SignedOut:
		return "signed out"
	case r.UsedPct == nil && r.SetAside:
		return "set aside"
	case r.UsedPct == nil && r.OnAPIKey:
		return "API key"
	case r.UsedPct == nil:
		return "?"
	}
	out := fmt.Sprintf("%.0f%% left", left(r))
	if pc := r.Pacing; pc != nil && pc.RunsOutAt != nil {
		if dry, err := time.Parse(time.RFC3339, *pc.RunsOutAt); err == nil && dry.After(now) {
			out += " !"
		}
	}
	// Only for a window AFK knows the length of: "about to reset" is the
	// last quarter of it, and for a window the CLI didn't name that can't
	// be told from one that has just begun.
	if d := r.Resets.Sub(now); engine.WindowLength(r.Window) > 0 && !r.Resets.IsZero() && d > 0 && d <= UnusedSpan(s, r.Window) {
		out += " ↻" + engine.Span(d)
	}
	// An old figure says so: it is what the CLI last reported, not what
	// the plan has now.
	if !r.Observed.IsZero() {
		if a := engine.ReadAgo(r.Observed.UTC().Format(time.RFC3339), now); a != "" {
			out += " (" + a + ")"
		}
	}
	return out
}

// left is the share of the window left, for a reading that has a figure.
func left(r Reading) float64 {
	return math.Max(0, math.Min(100, 100-*r.UsedPct))
}

// Waybar is what a Waybar custom module reads (return-type json).
type Waybar struct {
	Text    string `json:"text"`
	Tooltip string `json:"tooltip"`
	// Class is ok, warning, critical or unknown: the most pressing state
	// among the plans, by the alert settings in effect.
	Class string `json:"class"`
	// Percentage is the share left on the plan with the least left; it
	// is absent when no plan has a reported figure.
	Percentage *int `json:"percentage,omitempty"`
}

// ForWaybar is the status line as Waybar's JSON. tooltip is the full
// pools report.
func ForWaybar(rs []Reading, res Result, s config.AlertSettings, tooltip string, now time.Time) Waybar {
	w := Waybar{Text: markup(Line(rs, s, now)), Tooltip: markup(strings.TrimRight(tooltip, "\n")), Class: "unknown"}
	rank := map[string]int{"unknown": 0, "ok": 1, LevelWarning: 2, LevelCritical: 3}
	for _, r := range rs {
		if r.UsedPct == nil {
			// A plan set aside after a rate-limit or quota error has no figure
			// while it is set aside, and is as pressing as one at 100%.
			if r.Spent && rank[LevelCritical] > rank[w.Class] {
				w.Class = LevelCritical
			}
			continue
		}
		l := int(math.Round(left(r)))
		if w.Percentage == nil || l < *w.Percentage {
			w.Percentage = &l
		}
		class := "ok"
		switch worst := res.Worst(r.Pool); {
		case l == 0 || worst == LevelCritical:
			class = LevelCritical
		case worst == LevelWarning:
			class = LevelWarning
		}
		if rank[class] > rank[w.Class] {
			w.Class = class
		}
	}
	return w
}

// markup escapes text for Pango, which Waybar reads its text and tooltip
// as.
func markup(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
