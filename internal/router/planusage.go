package router

import (
	"bytes"
	"encoding/json"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Plan usage that a CLI reports in its own output, kept between runs.
//
// Claude Code's stream-json output (claude -p --output-format stream-json
// --verbose) carries a rate_limit_event with the plan's utilization per
// window and when each resets. AFK reads it from the output of the runs it
// starts, so no login is read and nothing extra is sent. Interactive
// sessions don't print it, so a reading is as of AFK's last one-shot run.

// UsageMaxAge is how long a reading stands in for the estimate, if its
// window hasn't reset by then.
const UsageMaxAge = 12 * time.Hour

// PlanUsage is one reading.
type PlanUsage struct {
	UsedPct     float64  `json:"used_pct"`
	FiveHourPct *float64 `json:"five_hour_pct,omitempty"`
	SevenDayPct *float64 `json:"seven_day_pct,omitempty"`
	// Window is the window UsedPct and ResetsAt are for: "5h", "weekly",
	// or "" when Claude didn't name it.
	Window string `json:"window,omitempty"`
	// ResetsAt is when the fullest window resets (unix seconds), 0 unknown.
	ResetsAt int64 `json:"resets_at_epoch,omitempty"`
	// FiveHourResetsAt and SevenDayResetsAt are when those two windows
	// reset, so each figure is dropped at its own reset and not kept for
	// as long as the fullest window lasts.
	FiveHourResetsAt int64  `json:"five_hour_resets_at_epoch,omitempty"`
	SevenDayResetsAt int64  `json:"seven_day_resets_at_epoch,omitempty"`
	Observed         int64  `json:"observed_epoch"`
	Source           string `json:"source"`
	// ModelWindows are the limits on some models alone the event named
	// ("seven_day_fable"); they never make up UsedPct.
	// RecordPlanUsage keeps them apart from the reading, under
	// model_limits, so a reader of the reading never takes one for it.
	ModelWindows []harness.Window `json:"-"`
	// NoFigure says the event named only such limits: there is no
	// figure for the plan itself, and the kept reading is left as it is.
	NoFigure bool `json:"-"`
}

// UsagePath is where readings are kept.
func (e ProbeEnv) UsagePath() string {
	if p := e.getenv("AFK_PLAN_USAGE_FILE"); p != "" {
		return p
	}
	return filepath.Join(statedir.Dir(e.Home, e.getenv), "plan-usage.json")
}

type claudeWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    *float64 `json:"resetsAt"`
	Status      string   `json:"status"`
}

type claudeRateEvent struct {
	Type string `json:"type"`
	Info *struct {
		Status         string                  `json:"status"`
		RateLimitType  string                  `json:"rateLimitType"`
		ResetsAt       *float64                `json:"resetsAt"`
		UnifiedWindows map[string]claudeWindow `json:"unifiedWindows"`
	} `json:"rate_limit_info"`
}

// ParseClaudeUsage reads the last rate_limit_event in Claude's stream-json
// output. Only the plan's own windows count (five_hour and seven_day, plus
// any other window that isn't an overage one). A rejected status is a
// spent plan. ok is false when the output has no usable event.
func ParseClaudeUsage(stdout []byte, now time.Time) (PlanUsage, bool) {
	// stream-json is one JSON document per line.
	var last *claudeRateEvent
	for _, line := range bytes.Split(stdout, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"rate_limit_event"`)) {
			continue
		}
		var ev claudeRateEvent
		if json.Unmarshal(line, &ev) == nil && ev.Type == "rate_limit_event" && ev.Info != nil {
			last = &ev
		}
	}
	if last == nil {
		return PlanUsage{}, false
	}
	u := PlanUsage{Observed: now.Unix(), Source: "claude_rate_limit_event"}
	found := false
	used := 0.0
	for name, w := range last.Info.UnifiedWindows {
		if w.Utilization == nil || strings.Contains(name, "overage") {
			continue
		}
		if w.ResetsAt != nil && int64(*w.ResetsAt) <= now.Unix() {
			continue
		}
		pct := math.Max(0, math.Min(100, *w.Utilization*100))
		if w.Status == "rejected" {
			pct = 100
		}
		// A limit on some models alone (Fable's week) caps those models,
		// not the plan: it is kept apart. A share of the plan used by
		// other apps (seven_day_oauth_apps) isn't the plan's figure
		// either, and is left out as the vendor lookup leaves it out.
		if model, _, known := harness.ClaudeLimitKey(name); known && model == "" {
			continue
		}
		if model, minutes, ok := harness.ClaudeLimitModel(name); ok {
			mw := harness.Window{Minutes: minutes, UsedPct: math.Round(pct), Model: model, Observed: now.Unix()}
			if w.ResetsAt != nil {
				mw.ResetsAt = int64(*w.ResetsAt)
			}
			u.ModelWindows = append(u.ModelWindows, mw)
			continue
		}
		r := math.Round(pct)
		resets := int64(0)
		if w.ResetsAt != nil {
			resets = int64(*w.ResetsAt)
		}
		switch name {
		case "five_hour":
			u.FiveHourPct, u.FiveHourResetsAt = &r, resets
		case "seven_day":
			u.SevenDayPct, u.SevenDayResetsAt = &r, resets
		}
		if !found || pct > used {
			used = pct
			u.Window = windowName(name)
			u.ResetsAt = 0
			if w.ResetsAt != nil {
				u.ResetsAt = int64(*w.ResetsAt)
			}
		}
		found = true
	}
	if model, minutes, isModel := harness.ClaudeLimitModel(last.Info.RateLimitType); isModel && last.Info.Status == "rejected" && !rejectionOver(last, now) {
		// Refused for one model's own limit: that limit is full, the
		// plan's figure stands.
		mw := harness.Window{Minutes: minutes, UsedPct: 100, Model: model, Observed: now.Unix()}
		if last.Info.ResetsAt != nil {
			mw.ResetsAt = int64(*last.Info.ResetsAt)
		}
		kept := u.ModelWindows[:0]
		for _, x := range u.ModelWindows {
			if harness.ModelKey(x.Model) != harness.ModelKey(model) || x.Minutes != minutes {
				kept = append(kept, x)
			}
		}
		u.ModelWindows = append(kept, mw)
	} else if _, _, share := harness.ClaudeLimitKey(last.Info.RateLimitType); share {
		// Refused for another app's share of the plan: nothing to say
		// about the plan's own figure.
	} else if last.Info.Status == "rejected" && !rejectionOver(last, now) {
		// The plan refused the call: the limit it names is full, and the
		// pool is usable again when that limit resets, whatever the other
		// windows say. A refusal whose limit has reset since says nothing
		// now, and the other windows stand.
		used, found = 100, true
		full := 100.0
		u.Window = windowName(last.Info.RateLimitType)
		u.ResetsAt = 0
		if last.Info.ResetsAt != nil {
			u.ResetsAt = int64(*last.Info.ResetsAt)
		} else if w, ok := last.Info.UnifiedWindows[last.Info.RateLimitType]; ok && w.ResetsAt != nil {
			u.ResetsAt = int64(*w.ResetsAt)
		}
		switch last.Info.RateLimitType {
		case "five_hour":
			u.FiveHourPct, u.FiveHourResetsAt = &full, u.ResetsAt
		case "seven_day":
			u.SevenDayPct, u.SevenDayResetsAt = &full, u.ResetsAt
		}
	}
	if !found {
		if len(u.ModelWindows) == 0 {
			return PlanUsage{}, false
		}
		u.NoFigure = true
		return u, true
	}
	u.UsedPct = math.Round(used)
	return u, true
}

// rejectionOver reports a refusal whose limit has reset by now.
func rejectionOver(ev *claudeRateEvent, now time.Time) bool {
	if ev.Info.ResetsAt != nil {
		return int64(*ev.Info.ResetsAt) <= now.Unix()
	}
	if w, ok := ev.Info.UnifiedWindows[ev.Info.RateLimitType]; ok && w.ResetsAt != nil {
		return int64(*w.ResetsAt) <= now.Unix()
	}
	return false
}

// windowName is the short name of a Claude window, "" for one AFK doesn't
// show by name.
func windowName(claude string) string {
	switch claude {
	case "five_hour":
		return "5h"
	case "seven_day":
		return "weekly"
	}
	return ""
}

// RecordPlanUsage keeps a reading for a pool, under the same kind of lock
// as the signals file. The limits on some models alone go under
// model_limits, merged with those kept before: one the reading doesn't
// name stays until its window resets. A reading with no figure of the
// plan's own (NoFigure) leaves the kept figure as it is.
func RecordPlanUsage(path, pool string, u PlanUsage) error {
	if pool == "" {
		return nil
	}
	now := u.Observed
	return updateSignals(path, func(doc map[string]any) {
		if !u.NoFigure {
			pools, _ := doc["pools"].(map[string]any)
			if pools == nil {
				pools = map[string]any{}
			}
			b, _ := json.Marshal(u)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			pools[pool] = m
			doc["pools"] = pools
		}
		limits, _ := doc["model_limits"].(map[string]any)
		if limits == nil {
			limits = map[string]any{}
		}
		var kept []harness.Window
		if raw, err := json.Marshal(limits[pool]); err == nil {
			_ = json.Unmarshal(raw, &kept)
		}
		merged := append([]harness.Window(nil), u.ModelWindows...)
		for _, k := range kept {
			if !modelWindowStands(k, now) {
				continue
			}
			named := false
			for _, n := range u.ModelWindows {
				named = named || (harness.ModelKey(n.Model) == harness.ModelKey(k.Model) && n.Minutes == k.Minutes)
			}
			if !named {
				merged = append(merged, k)
			}
		}
		if len(merged) == 0 {
			delete(limits, pool)
		} else {
			var v any
			raw, _ := json.Marshal(merged)
			_ = json.Unmarshal(raw, &v)
			limits[pool] = v
		}
		if len(limits) == 0 {
			delete(doc, "model_limits")
		} else {
			doc["model_limits"] = limits
		}
	})
}

// readPlanUsage returns a pool's reading while it still stands: younger
// than UsageMaxAge and its window not yet reset.
func readPlanUsage(path, pool string, now time.Time) (quota, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return quota{}, false
	}
	var doc struct {
		Pools       map[string]PlanUsage        `json:"pools"`
		ModelLimits map[string][]harness.Window `json:"model_limits"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return quota{}, false
	}
	var limits []ModelLimit
	for _, w := range doc.ModelLimits[pool] {
		if !modelWindowStands(w, now.Unix()) {
			continue
		}
		if m := modelLimit(w, now.Unix()); m.UsedPct != nil {
			limits = append(limits, m)
		}
	}
	u, ok := doc.Pools[pool]
	if !ok || u.Observed == 0 || now.Unix()-u.Observed > int64(UsageMaxAge/time.Second) || now.Unix() < u.Observed-300 {
		return quota{ModelLimits: limits}, false
	}
	// A window that has reset since the reading no longer has the figure
	// the reading gave for it, whatever the other window is doing.
	if u.FiveHourResetsAt != 0 && u.FiveHourResetsAt <= now.Unix() {
		u.FiveHourPct, u.FiveHourResetsAt = nil, 0
	}
	if u.SevenDayResetsAt != 0 && u.SevenDayResetsAt <= now.Unix() {
		u.SevenDayPct, u.SevenDayResetsAt = nil, 0
	}
	standIn := false
	if u.ResetsAt != 0 && u.ResetsAt <= now.Unix() {
		// The fullest window is over. A named window's own figure still
		// stands when its reset is known and ahead: the fuller of those
		// takes the main figure's place, and is marked as standing in.
		// That holds whichever window was the fullest, a limit the CLI
		// didn't name included.
		was := u.Window
		found := false
		if was != "5h" && u.FiveHourPct != nil && u.FiveHourResetsAt != 0 {
			u.UsedPct, u.Window, u.ResetsAt, found = *u.FiveHourPct, "5h", u.FiveHourResetsAt, true
		}
		if was != "weekly" && u.SevenDayPct != nil && u.SevenDayResetsAt != 0 && (!found || *u.SevenDayPct > u.UsedPct) {
			u.UsedPct, u.Window, u.ResetsAt, found = *u.SevenDayPct, "weekly", u.SevenDayResetsAt, true
		}
		if !found {
			return quota{Source: u.Source, FetchedEpochRaw: u.Observed, ModelLimits: limits}, false
		}
		// The window that reset has no figure any more.
		switch was {
		case "5h":
			u.FiveHourPct, u.FiveHourResetsAt = nil, 0
		case "weekly":
			u.SevenDayPct, u.SevenDayResetsAt = nil, 0
		}
		standIn = true
	}
	q := quota{OK: true, Source: u.Source, UsedPct: u.UsedPct, FiveHourPct: u.FiveHourPct, SevenDayPct: u.SevenDayPct, Window: u.Window, FetchedEpochRaw: u.Observed}
	q.FiveHourResetsEpoch, q.SevenDayResetsEpoch = epochOf(u.FiveHourResetsAt), epochOf(u.SevenDayResetsAt)
	q.StandIn = standIn
	q.ModelLimits = limits
	if q.Source == "" {
		q.Source = "plan_usage"
	}
	if u.ResetsAt != 0 {
		r := float64(u.ResetsAt)
		q.ResetsAtEpoch = &r
	}
	return q, true
}

// modelWindowStands reports whether a kept model limit still says
// something at now: its window hasn't reset, and one with no reset time
// is no older than UsageMaxAge.
func modelWindowStands(w harness.Window, now int64) bool {
	if w.ResetsAt != 0 {
		return w.ResetsAt > now
	}
	return w.Observed != 0 && now-w.Observed <= int64(UsageMaxAge/time.Second)
}
