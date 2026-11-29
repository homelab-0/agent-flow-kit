// Package alerts works out when to tell someone about a plan's limits:
// a window has crossed a share they set, it is heading to run out before
// it resets, it is about to reset with a lot unused, or the plan has just
// failed a run with a rate-limit or quota error.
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
	KindSpent  = "spent"  // a run failed with a rate-limit or quota error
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
	// the CLI reported them, and FiveHourResets and WeeklyResets when
	// each of those resets (zero when it didn't say).
	FiveHourPct, WeeklyPct       *float64
	FiveHourResets, WeeklyResets time.Time
	// Observed is when the CLI reported the figures; zero when unknown.
	Observed time.Time
	// StandIn says the main figure is not the reading's fullest any
	// more: that window has reset since, and this is the other named
	// window's figure from the same reading.
	StandIn bool
	// Pacing is the router's projection for the window, if it made one.
	Pacing *engine.Pacing
	// SignedOut says the plan's CLI is installed but not signed in.
	// SetAside says a failed run, not a usage figure, is why the plan
	// isn't used now. Spent says that run failed with a rate-limit or
	// quota error (the error doesn't say which: an HTTP 429 is either),
	// and SetAsideUntil is when the plan is used again (zero: when
	// someone clears it).
	SignedOut, SetAside, Spent bool
	SetAsideUntil              time.Time
	// OnAPIKey says the plan's CLI runs on an API key, billed per token,
	// so there is no plan figure to show for its runs.
	OnAPIKey bool
}

// FromPool is a pool's reading under the given name.
func FromPool(name string, p engine.Pool) Reading {
	at := func(s string) time.Time {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{}
		}
		return t
	}
	r := Reading{Pool: p.PoolID, Name: name, UsedPct: p.UsedPct, FiveHourPct: p.FiveHourUsedPct, WeeklyPct: p.WeeklyUsedPct, Pacing: p.Pacing}
	r.FiveHourResets, r.WeeklyResets, r.Observed = at(p.FiveHourResetsAt), at(p.WeeklyResetsAt), at(p.ObservedAt)
	r.StandIn = p.StandIn
	r.SignedOut = p.QuotaSource == "unauthenticated"
	r.OnAPIKey = p.QuotaSource == "api_key"
	r.SetAside = strings.HasPrefix(p.QuotaSource, "runtime_signal:")
	r.Spent = p.QuotaSource == "runtime_signal:quota"
	r.SetAsideUntil = at(p.SetAsideUntil)
	if p.UsedPct != nil {
		// Only a window the reading named. Which window a figure is for
		// is never worked out from the figures.
		r.Window = p.Window()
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
	// Threshold is the share a used alert is for.
	Threshold int    `json:"threshold,omitempty"`
	Text      string `json:"text"`
	// Resets is when the window the alert is about resets (RFC 3339),
	// when that is known.
	Resets string `json:"resets_at,omitempty"`
	// read is when the CLI reported the figure the alert is about.
	read time.Time
}

// Result is what holds now.
type Result struct {
	// Active are the alerts whose condition holds, whether or not they
	// were raised before.
	Active []Alert
	// seen is the figure reported for each "<pool>/<window>".
	seen map[string]float64
}

// key is what an alert is recorded under: its pool, window and kind. A
// used alert has one record per window, which holds the highest
// threshold shown.
func (a Alert) key() string {
	return a.Pool + "/" + windowKey(a.Window) + "/" + a.Kind
}

// age is how old a reading is, for the end of a line: " (read 3h ago)",
// or "" for a fresh one.
func age(r Reading, now time.Time) string {
	if r.Observed.IsZero() {
		return ""
	}
	if a := engine.ReadAgo(r.Observed.UTC().Format(time.RFC3339), now); a != "" {
		return " (read " + a + ")"
	}
	return ""
}

// UnusedSpan is how close to a window's reset the unused alert may be
// raised: alerts.unused_within, and never more than the last quarter of
// the window, so a 5-hour window isn't called "about to reset" when it
// has just begun.
func UnusedSpan(s config.AlertSettings, window string) time.Duration {
	span := s.UnusedWithin
	if l := engine.WindowLength(window); l > 0 && l/4 < span {
		span = l / 4
	}
	return span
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
// raised for a reading without a reported figure, or for a window that
// has reset since the figure was read.
func Evaluate(rs []Reading, s config.AlertSettings, now time.Time, loc *time.Location) Result {
	res := Result{seen: map[string]float64{}}
	at := append([]int(nil), s.At...)
	sort.Ints(at)
	stamp := func(t time.Time) string {
		if t.IsZero() || !t.After(now) {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	for _, r := range rs {
		// over reports whether a window's figure is of a window that has
		// ended since: its reset has passed, or, with no reset given, the
		// figure was read a whole window's length ago.
		over := func(window string, resets time.Time) bool { return windowOver(r, window, resets, now) }
		// A plan set aside for a limit is the last threshold there is, so it
		// goes with alerts.at: off turns it off too.
		if r.Spent && len(at) > 0 {
			text := r.Name + ": a run failed with a rate-limit or quota error; set aside "
			if until := stamp(r.SetAsideUntil); until != "" {
				text += "for " + engine.Span(r.SetAsideUntil.Sub(now))
			} else {
				text += "until it is cleared"
			}
			res.Active = append(res.Active, Alert{
				ID:   r.Pool + "/" + windowKey("") + "/" + KindSpent,
				Pool: r.Pool, Name: r.Name, Kind: KindSpent, Level: LevelCritical, Text: text, Resets: stamp(r.SetAsideUntil),
			})
		}
		if r.UsedPct == nil {
			continue
		}
		old := age(r, now)
		type fig struct {
			window string
			used   float64
			resets time.Time
		}
		var figs []fig
		// Each window's own figure goes under its own name, with its own
		// reset. A figure whose window has reset says nothing about the
		// window that began since.
		if r.Window != "5h" && r.FiveHourPct != nil && !over("5h", r.FiveHourResets) {
			figs = append(figs, fig{"5h", *r.FiveHourPct, r.FiveHourResets})
		}
		if r.Window != "weekly" && r.WeeklyPct != nil && !over("weekly", r.WeeklyResets) {
			figs = append(figs, fig{"weekly", *r.WeeklyPct, r.WeeklyResets})
		}
		if !over(r.Window, r.Resets) {
			main := fig{r.Window, *r.UsedPct, r.Resets}
			said := false
			if r.Window == "" {
				// The reading didn't name the main figure's window. When
				// a named window's own figure is as high, that alert
				// says it already, and says whose it is.
				for _, f := range figs {
					said = said || f.used >= main.used
				}
			}
			if !said {
				figs = append([]fig{main}, figs...)
			}
		}
		// The main figure is the fullest window's, so a limit the CLI
		// didn't name is no fuller than it: the figure itself when the
		// reading names no window (also when no alert is made of it,
		// because a named window's says the same), and an upper bound
		// when it is a named window's. That is enough to tell that a
		// limit alerted on before has turned over. Not so for a figure
		// that stands in: the fullest window has reset since the
		// reading, the other named window's figure took its place, and a
		// limit the CLI didn't name may well be fuller than that.
		if !r.StandIn && !over(r.Window, r.Resets) {
			res.seen[r.Pool+"/"+windowKey("")] = *r.UsedPct
		}
		for _, f := range figs {
			res.seen[r.Pool+"/"+windowKey(f.window)] = f.used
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
			if stamp(f.resets) != "" {
				text += ", resets in " + engine.Span(f.resets.Sub(now))
			}
			res.Active = append(res.Active, Alert{
				ID:   fmt.Sprintf("%s/%s/%s:%d", r.Pool, windowKey(f.window), KindUsed, crossed),
				Pool: r.Pool, Name: r.Name, Kind: KindUsed, Window: f.window, Level: level, Threshold: crossed, Text: text + old, Resets: stamp(f.resets), read: r.Observed,
			})
		}
		// A projection is for the window the reading named, and only for
		// that one.
		pc := r.Pacing
		resets := stamp(r.Resets)
		if pc == nil || resets == "" || pc.Window == "" || pc.Window != r.Window {
			continue
		}
		switch {
		case s.Pace && pc.RunsOutAt != nil:
			// A time already past is not a projection: the reading is
			// too old to say when the window runs out.
			if dry, err := time.Parse(time.RFC3339, *pc.RunsOutAt); err != nil || !dry.After(now) {
				continue
			}
			if t := engine.PaceText(pc, now, loc); t != "" {
				res.Active = append(res.Active, Alert{
					ID:   r.Pool + "/" + windowKey(pc.Window) + "/" + KindPace,
					Pool: r.Pool, Name: r.Name, Kind: KindPace, Window: pc.Window, Level: LevelWarning, Text: r.Name + ": " + t + old, Resets: resets,
				})
			}
		case s.Unused > 0 && pc.UnusedAtResetPct != nil && *pc.UnusedAtResetPct >= float64(s.Unused) && r.Resets.Sub(now) <= UnusedSpan(s, pc.Window):
			if t := engine.PaceText(pc, now, loc); t != "" {
				res.Active = append(res.Active, Alert{
					ID:   r.Pool + "/" + windowKey(pc.Window) + "/" + KindUnused,
					Pool: r.Pool, Name: r.Name, Kind: KindUnused, Window: pc.Window, Level: LevelInfo, Text: r.Name + ": " + t + old, Resets: resets,
				})
			}
		}
	}
	return res
}

// windowOver reports whether a figure of r is of a window that has ended
// since: its reset has passed, or, with no reset given, the figure was
// read a whole window's length ago.
func windowOver(r Reading, window string, resets, now time.Time) bool {
	if !resets.IsZero() {
		return !resets.After(now)
	}
	l := engine.WindowLength(window)
	return l > 0 && !r.Observed.IsZero() && !r.Observed.Add(l).After(now)
}

// Figure is one window's reported share used.
type Figure struct {
	// Window is "5h", "weekly", or "" when the reading didn't name it.
	Window string
	Used   float64
	// Resets is when the window resets; zero when unknown.
	Resets time.Time
}

// Current are a reading's figures for the windows that haven't reset
// since it was taken: its main figure, and each named window's own. A
// reading without a reported figure has none.
func Current(r Reading, now time.Time) []Figure {
	if r.UsedPct == nil {
		return nil
	}
	var out []Figure
	if !windowOver(r, r.Window, r.Resets, now) {
		out = append(out, Figure{r.Window, *r.UsedPct, r.Resets})
	}
	if r.Window != "5h" && r.FiveHourPct != nil && !windowOver(r, "5h", r.FiveHourResets, now) {
		out = append(out, Figure{"5h", *r.FiveHourPct, r.FiveHourResets})
	}
	if r.Window != "weekly" && r.WeeklyPct != nil && !windowOver(r, "weekly", r.WeeklyResets, now) {
		out = append(out, Figure{"weekly", *r.WeeklyPct, r.WeeklyResets})
	}
	return out
}

// WindowName names a window in a sentence: "the 5-hour window".
func WindowName(w string) string { return windowLabel(w) }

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
