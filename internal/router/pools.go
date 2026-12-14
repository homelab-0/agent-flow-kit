package router

import (
	"encoding/json"
	"math"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
)

// PoolsSchema is the version of the pool probe document.
const PoolsSchema = "afk-router-pools/5"

// Pool is how much is left in one subscription pool.
type Pool struct {
	PoolID   string `json:"pool_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	// Plan is the plan name the CLI itself reported with its usage
	// reading (Codex does); empty when it reported none. Never guessed.
	Plan      string `json:"plan,omitempty"`
	CostClass string `json:"cost_class,omitempty"`
	State     string `json:"state"`
	// UsedPct and HeadroomPct are set only from a reading the plan's own
	// CLI reported; null means AFK doesn't know (see QuotaSource).
	UsedPct            *float64 `json:"used_pct"`
	HeadroomPct        *float64 `json:"headroom_pct"`
	QuotaSource        string   `json:"quota_source,omitempty"`
	WeeklyUsedPct      *float64 `json:"weekly_used_pct,omitempty"`
	FiveHourUsedPct    *float64 `json:"five_hour_used_pct,omitempty"`
	FableWeeklyUsedPct *float64 `json:"fable_weekly_used_pct,omitempty"`
	// ModelLimits are the limits the plan puts on some of its models
	// alone (Claude's weekly Fable limit), as the CLI or vendor reported
	// them; absent when it reported none.
	ModelLimits []ModelLimit `json:"model_limits,omitempty"`
	ResetsAt    *string      `json:"resets_at,omitempty"`
	// When the 5-hour and the weekly window reset, when the CLI said:
	// ResetsAt is only the reset of the window the main figure is for.
	FiveHourResetsAt *string `json:"five_hour_resets_at,omitempty"`
	WeeklyResetsAt   *string `json:"weekly_resets_at,omitempty"`
	// Window is the window the figure and reset are for ("5h", "weekly"),
	// when the reading names it.
	Window string `json:"window,omitempty"`
	// StandIn says the reading's fullest window has reset since the
	// reading was taken, and the figure and reset here are the other
	// named window's from the same reading. A limit the CLI didn't name
	// may be fuller than this figure.
	StandIn bool `json:"stand_in,omitempty"`
	// LimitWindows are the kinds of limit the plan's CLI listed in its
	// account report: "5h", "weekly", "other". A kind that is missing is
	// a limit the plan doesn't have, as far as the CLI says. Absent when
	// the figure isn't from a full report (a run's rate-limit event names
	// one window only), and then nothing is known about the others.
	LimitWindows []string `json:"limit_windows,omitempty"`
	// Extra is usage the plan allows beyond its windows (credits,
	// overage), as the plan's own CLI reported it; nil when it said
	// nothing.
	Extra *harness.Extra `json:"extra,omitempty"`
	// UsageNote says why there is no usage figure, in the CLI's terms,
	// when there is none.
	UsageNote string `json:"usage_note,omitempty"`
	// Pacing is where the window is heading at the rate so far, when the
	// figures are measured.
	Pacing *Pacing `json:"pacing,omitempty"`
	// ObservedAt is when the CLI reported the figure, when it is a
	// reported one: a reading can be hours old, and is shown as such.
	ObservedAt *string `json:"observed_at,omitempty"`
	// observed is when the measured reading was taken.
	observed time.Time
	// SetAside says a failed run, not a usage reading, is why this pool
	// isn't used; SetAsideUntil is when that ends by itself (absent: it
	// holds until cleared with afk pools clear).
	SetAside       bool    `json:"set_aside,omitempty"`
	SetAsideUntil  *string `json:"set_aside_until,omitempty"`
	DegradedKind   *string `json:"degraded_kind,omitempty"`
	DegradedReason *string `json:"degraded_reason,omitempty"`
}

// HarnessState is whether a CLI is installed, as the probe saw it.
type HarnessState struct {
	Installed bool `json:"installed"`
	// Online is for the gateway only.
	Online bool `json:"online,omitempty"`
	// Models are the models the gateway serves or the CLI reported for
	// this account. For a CLI, ModelsKnown says whether it reported a
	// list at all; without one, AFK knows nothing about its models.
	Models       []string `json:"models,omitempty"`
	ModelsKnown  bool     `json:"models_known,omitempty"`
	DefaultModel string   `json:"default_model,omitempty"`
	// Plan, Windows, Extra and UsageNote are the CLI's own account
	// report (see harness.Account).
	Plan    string           `json:"plan,omitempty"`
	Windows []harness.Window `json:"usage_windows,omitempty"`
	// ModelWindows are the limits on some models alone the CLI (or
	// vendor) reported; never part of Windows.
	ModelWindows []harness.Window `json:"model_windows,omitempty"`
	Extra        *harness.Extra   `json:"extra,omitempty"`
	UsageNote    string           `json:"usage_note,omitempty"`
	// UsageSource is harness.SourceVendor when the figures came from
	// the vendor's usage service (an opt-in), "" from the CLI.
	UsageSource string `json:"usage_source,omitempty"`
	// AskedAt is when the CLI reported it (unix seconds).
	AskedAt int64 `json:"asked_at,omitempty"`
	// ModelInfo is what the gateway reported about its models, by name
	// (the gateway only).
	ModelInfo map[string]ModelInfo `json:"model_info,omitempty"`
}

// account copies a CLI's account report into its state.
func (st *HarnessState) account(a harness.Account) {
	st.Models, st.ModelsKnown, st.DefaultModel = a.Models, a.ModelsKnown, a.DefaultModel
	st.Plan, st.Windows, st.Extra, st.UsageNote, st.AskedAt = a.Plan, a.Windows, a.Extra, a.UsageNote, a.At
	st.UsageSource = a.UsageSource
	st.ModelWindows = a.ModelWindows
}

// accountQuota turns the usage windows a CLI reported into a reading:
// the fullest unexpired window is the figure, and its reset and name go
// with it.
func accountQuota(st HarnessState, source string, now int64) (quota, bool) {
	q := quota{Source: source, FetchedEpochRaw: st.AskedAt}
	fullest, fullestFive, fullestWeek := -1.0, -1.0, -1.0
	for _, w := range st.Windows {
		if w.Model != "" {
			// A limit on some models alone caps those models, not the
			// plan: it is kept beside the figure, never as it.
			q.ModelLimits = append(q.ModelLimits, modelLimit(w, now))
			continue
		}
		// The same rule as for the figures a Codex run reports: a
		// length a few minutes off is still that window. No length at
		// all is a limit of another kind.
		named := codexWindow(float64(w.Minutes))
		kind := named
		if kind == "" {
			kind = "other"
		}
		if !contains(q.Limits, kind) {
			q.Limits = append(q.Limits, kind)
		}
		if w.ResetsAt != 0 && w.ResetsAt <= now {
			continue
		}
		used := math.Max(0, math.Min(100, math.Round(w.UsedPct)))
		// Only a window of that length is the 5-hour or the weekly
		// figure; another length still counts for the pool's main figure.
		// A plan split into groups (Antigravity) has one of each per group:
		// the fullest is the figure.
		// The fullest is picked on the figure as reported, as the main
		// figure is below: picked on the rounded one, two groups a point
		// apart could give the pool one group's figure and another's
		// reset.
		if kind == "5h" && (q.FiveHourPct == nil || w.UsedPct > fullestFive) {
			q.FiveHourPct, q.FiveHourResetsEpoch, fullestFive = f64(used), epochOf(w.ResetsAt), w.UsedPct
		}
		if kind == "weekly" && (q.SevenDayPct == nil || w.UsedPct > fullestWeek) {
			q.SevenDayPct, q.SevenDayResetsEpoch, fullestWeek = f64(used), epochOf(w.ResetsAt), w.UsedPct
		}
		if w.UsedPct <= fullest {
			continue
		}
		fullest = w.UsedPct
		q.OK, q.UsedPct, q.ResetsAtEpoch = true, used, nil
		if w.ResetsAt != 0 {
			q.ResetsAtEpoch = f64(float64(w.ResetsAt))
		}
		q.Window = named
	}
	for _, w := range st.ModelWindows {
		if w.Observed == 0 {
			w.Observed = st.AskedAt
		}
		q.ModelLimits = append(q.ModelLimits, modelLimit(w, now))
	}
	if q.OK && st.Plan != "" {
		p := st.Plan
		q.PlanType = &p
	}
	return q, q.OK
}

// ModelLimit is a limit a plan puts on some of its models alone.
type ModelLimit struct {
	// Model names the models, as the vendor does ("Fable").
	Model string `json:"model"`
	// Window is "5h", "weekly", "other" for another length, or "" when
	// the CLI gave no length.
	Window string `json:"window,omitempty"`
	// UsedPct is how much of it is used; nil once the window has reset
	// since the reading (the figure no longer holds).
	UsedPct  *float64 `json:"used_pct"`
	ResetsAt *string  `json:"resets_at,omitempty"`
	// RoutedAround says routing keeps off a model of the plan's CLI
	// scoped to this limit until it resets (it is 90% or more used).
	RoutedAround bool `json:"routed_around,omitempty"`
	// observed is when the limit was read: between two readings of the
	// same limit, the newer one holds.
	observed int64
}

// Observed is when the limit was read (unix seconds), or 0 when unknown.
func (m ModelLimit) Observed() int64 { return m.observed }

// scopedLimitFull is the share of a model's own limit at which routing
// keeps off it.
const scopedLimitFull = 90

// ModelLimitOf turns a CLI's per-model window into a ModelLimit, as of
// now (unix seconds).
func ModelLimitOf(w harness.Window, now int64) ModelLimit { return modelLimit(w, now) }

// WindowKind names a window by its length: "5h", "weekly", "other" for
// another length, or "" for none.
func WindowKind(minutes int) string { return codexWindow(float64(minutes)) }

// modelLimit turns a CLI's per-model window into a ModelLimit.
func modelLimit(w harness.Window, now int64) ModelLimit {
	m := ModelLimit{Model: w.Model, Window: codexWindow(float64(w.Minutes)), observed: w.Observed}
	if w.ResetsAt != 0 {
		r := time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339)
		m.ResetsAt = &r
	}
	if w.ResetsAt == 0 || w.ResetsAt > now {
		m.UsedPct = f64(math.Max(0, math.Min(100, math.Round(w.UsedPct))))
	}
	return m
}

// ModelLimitFor is the fullest limit the pool reports on the models
// named model (any window), and whether there is one with a figure.
func (p Pool) ModelLimitFor(model string) (float64, bool) {
	best, ok := 0.0, false
	for _, m := range p.ModelLimits {
		if m.UsedPct != nil && harness.ModelKey(m.Model) == harness.ModelKey(model) && (!ok || *m.UsedPct > best) {
			best, ok = *m.UsedPct, true
		}
	}
	return best, ok
}

// epochOf is a reset time as a quota carries it: nil for unknown.
func epochOf(unix int64) *float64 {
	if unix == 0 {
		return nil
	}
	return f64(float64(unix))
}

// withPlanCaps makes the fullest unexpired cap a CLI named over its whole
// plan (Window.Label) the pool's figure when it is fuller than q's, so a
// newer reading of another window never lifts it.
func withPlanCaps(q quota, st HarnessState, source string, now int64) quota {
	if st.UsageSource == harness.SourceVendor {
		source = SourceVendor
	}
	for _, w := range st.Windows {
		if w.Label == "" || w.Model != "" || (w.ResetsAt != 0 && w.ResetsAt <= now) {
			continue
		}
		// A cap with no reset (a workspace stop, Claude's usage credits)
		// has nothing else to end it: it holds only until a newer reading.
		if w.ResetsAt == 0 && q.FetchedEpochRaw > st.AskedAt {
			continue
		}
		// Without a figure at all the account's own reading is the
		// figure already (accountQuota); only a newer reading of another
		// window is lifted here.
		used := math.Max(0, math.Min(100, math.Round(w.UsedPct)))
		if !q.OK || used <= q.UsedPct {
			continue
		}
		// The figure is now the account report's: its source and time,
		// and no stand-in.
		q.OK, q.UsedPct, q.ResetsAtEpoch, q.Window = true, used, nil, codexWindow(float64(w.Minutes))
		q.Source, q.FetchedEpochRaw, q.StandIn = source, st.AskedAt, false
		if w.ResetsAt != 0 {
			q.ResetsAtEpoch = f64(float64(w.ResetsAt))
		}
		if q.Limits != nil && !contains(q.Limits, "other") {
			q.Limits = append(q.Limits, "other")
		}
	}
	return q
}

// vendorQuota is accountQuota for figures that came from the vendor's
// usage service; a CLI's own figures are not taken here.
func vendorQuota(st HarnessState, now int64) (quota, bool) {
	if st.UsageSource != harness.SourceVendor {
		return quota{}, false
	}
	return accountQuota(st, SourceVendor, now)
}

// Probe is the state of every pool and CLI at routing time.
type Probe struct {
	// OpenCodePrices is attached by the live router. A serialized pool
	// report is not evidence for prices on another machine.
	OpenCodePrices    *modelprice.Snapshot    `json:"-"`
	Schema            string                  `json:"schema"`
	Harnesses         map[string]HarnessState `json:"harnesses"`
	AuthAlerts        []any                   `json:"auth_alerts"`
	UnavailableModels map[string]any          `json:"unavailable_models"`
	Pools             map[string]Pool         `json:"pools"`
	ProbeFailed       bool                    `json:"probe_failed,omitempty"`
	// Bindings lists, per pool, the CLIs signed in to it. Nil means
	// unknown, and then no candidate is held back for want of a login.
	Bindings map[string][]string `json:"bindings,omitempty"`
	// APIKey says, for each CLI whose runs are billed to an API key and
	// not to the plan it has, how AFK knows: "ANTHROPIC_API_KEY is set",
	// "signed in with an API key". Such a CLI is bound to api-metered.
	APIKey map[string]string `json:"api_key,omitempty"`
	// KeySetAside is, for a CLI on an API key, what a failed run on the
	// key left: the key is set aside as a plan is, under its own name
	// (KeyedPool), so that one CLI's key doesn't stand for another's.
	KeySetAside map[string]Pool `json:"key_set_aside,omitempty"`
	// Local are the inference engines found on this machine, and LocalGPU
	// its GPU ("" when it can't tell).
	Local    []LocalEngine `json:"local,omitempty"`
	LocalGPU string        `json:"local_gpu,omitempty"`
	// LocalNoAPI are engines found on this machine without the Anthropic
	// Messages API: Claude Code can't run on them, so they get no routes
	// and are only shown, with a gateway in front as the way to use them.
	LocalNoAPI []LocalEngine `json:"local_no_api,omitempty"`
	// LocalEmbed are engines found on this machine with embedding models
	// and no chat models: afk serve passes embeddings calls on to them.
	LocalEmbed []LocalEngine `json:"local_embed,omitempty"`
	// LocalBusy is what the GPUs were doing besides the local models
	// when the probe ran (nil: not read).
	LocalBusy *GPUBusy  `json:"local_busy,omitempty"`
	at        time.Time // when the probe ran
}

// gateway is the probe's entry for the model gateway.
func (p *Probe) gateway() HarnessState { return p.Harnesses[GatewayKey] }

func f64(v float64) *float64 { return &v }

// defaultPool is used for a pool the probe does not know.
func defaultPool(costClass string) Pool {
	if costClass == "" {
		costClass = "subscription"
	}
	return Pool{State: "available", CostClass: costClass, QuotaSource: SourceUnknown}
}

// now is when the probe ran (the clock, for a probe built by hand).
func (p *Probe) now() time.Time {
	if p.at.IsZero() {
		return time.Now()
	}
	return p.at
}

// GatewayKey is the model gateway's entry among a probe's harnesses.
// Older output named it legacyGatewayKey, which the pools JSON still
// carries as a copy until the release after next.
const (
	GatewayKey       = "gateway"
	legacyGatewayKey = "litellm_gateway"
)

// MarshalJSON writes the probe with the gateway's entry under its older
// name as well, for readers that still look for it.
func (p Probe) MarshalJSON() ([]byte, error) {
	type plain Probe
	if g, ok := p.Harnesses[GatewayKey]; ok {
		h := make(map[string]HarnessState, len(p.Harnesses)+1)
		for k, v := range p.Harnesses {
			h[k] = v
		}
		h[legacyGatewayKey] = g
		p.Harnesses = h
	}
	return json.Marshal(plain(p))
}
