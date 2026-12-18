package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
)

// AreaRating is a subset of a checkout sample. Points are the net
// contribution after both caps. Only independent AFK checks are shown.
type AreaRating struct {
	Name   string  `json:"name"`
	Tasks  int     `json:"tasks"`
	Solved int     `json:"solved"`
	Partly int     `json:"partly"`
	Passed int     `json:"checks_passed"`
	Failed int     `json:"checks_failed"`
	Points float64 `json:"points"`
}

func (a AreaRating) Text() string {
	name := a.Name
	switch name {
	case "go":
		name = "Go"
	case "python":
		name = "Python"
	case "rust":
		name = "Rust"
	}
	s := fmt.Sprintf("%s · %d/%d solved", name, a.Solved, a.Tasks)
	if a.Partly > 0 {
		s += fmt.Sprintf(", %d partly", a.Partly)
	}
	s += fmt.Sprintf(" (%+.2f)", a.Points)
	if n := a.Passed + a.Failed; n > 0 {
		s += fmt.Sprintf(" · %d/%d AFK checks passed", a.Passed, n)
	}
	return s
}

// ProjectRating is a route's own sample and its net effect after the
// overall cap. ProjectPick can also be present on a route without a
// sample when another candidate lost points.
type ProjectRating struct {
	Area   *AreaRating `json:"area,omitempty"`
	Solved int         `json:"solved"`
	Partly int         `json:"partly"`
	Tasks  int         `json:"tasks"`
	Points float64     `json:"points"`
}

func (p ProjectRating) Text() string {
	s := fmt.Sprintf("%d/%d solved here, %d partly (%+.2f)", p.Solved, p.Tasks, p.Partly, p.Points)
	if p.Area != nil {
		s += " · includes " + p.Area.Text()
	}
	return s
}

// Route is one routing decision: the router's JSON object, kept whole so it
// goes back to the engine unchanged, plus the fields the front end reads.
// Pointer fields are nil when the engine did not say: the screen shows them
// as unknown, never as zero.
type Route struct {
	Raw map[string]any `json:"-"`

	Harness          string   `json:"harness"`
	Model            string   `json:"model"`
	CanonicalModel   string   `json:"canonical_model"`
	Effort           string   `json:"effort"`
	BaseEffort       string   `json:"base_effort"`
	EffortEscalated  bool     `json:"effort_escalated"`
	EffortReason     string   `json:"effort_reason"`
	SupportedEfforts []string `json:"supported_efforts"`

	EntitlementPool string   `json:"entitlement_pool"`
	PoolState       string   `json:"pool_state"`
	PoolHeadroomPct *float64 `json:"pool_headroom_pct"`
	PoolUsedPct     *float64 `json:"pool_used_pct"`
	PoolQuotaSource string   `json:"pool_quota_source"`
	// PoolUsageNote says why the pool has no usage figure, when its CLI
	// reports none ("Grok shows plan usage only inside grok (/usage)").
	PoolUsageNote string `json:"pool_usage_note"`
	// ExtraUsage: the plan is spent and the run draws on its extra usage
	// (credits, overage), billed beyond the plan.
	ExtraUsage bool `json:"extra_usage,omitempty"`

	BenchmarkName     string   `json:"benchmark_name"`
	BenchmarkScore    *float64 `json:"benchmark_score"`
	BenchmarkBasis    string   `json:"benchmark_basis"`
	BenchmarkSyncedAt string   `json:"benchmark_synced_at"`
	EffectiveScore    *float64 `json:"effective_score"`

	CostClass string `json:"cost_class"`
	// MeteredByYou: you typed this pay-per-token gateway model yourself,
	// so a conversation on it may carry on there with route.allow_metered
	// off. It stays with the conversation whatever the model costs later.
	MeteredByYou bool   `json:"metered_by_you,omitempty"`
	LaunchClass  string `json:"launch_class"`
	RouterSource string `json:"router_source"`
	AuthAlerts   []any  `json:"auth_alerts"`
	Reason       string `json:"reason"`
	TaskClass    string `json:"task_class"`
	Stage        string `json:"stage"`
	Risk         string `json:"risk"`
	// GatewayURL is the gateway a gateway route goes through. Older
	// routes (run records, an older afk's output) name it
	// litellm_base_url, which is read too.
	GatewayURL      string `json:"gateway_url"`
	GatewayName     string `json:"gateway_name"`
	GatewayKind     string `json:"gateway_kind"`
	GatewayIdentity string `json:"gateway_identity,omitempty"`
	Engine          string `json:"engine"`
	EngineHost      string `json:"engine_host"`
	// A local model's engine address, this machine's GPU, and whether the
	// engine has a model loaded ("idle", "loaded"; "" unknown).
	EngineURL   string `json:"engine_url"`
	EngineGPU   string `json:"engine_gpu"`
	EngineState string `json:"engine_state"`
	// ModelState is the local model's own state: warm (in memory now),
	// cold (loaded first), "" unknown. LoadSeconds is how long AFK timed
	// it to load here (nil: never timed), from LoadTimed timings.
	ModelState  string   `json:"model_state"`
	LoadSeconds *float64 `json:"load_seconds"`
	LoadTimed   int      `json:"load_timed"`
	// LocalPassedOver says why local models were passed over for this
	// route (the GPU busy with other programs, a model too big for the
	// memory they leave); LocalBusy, on a local route, that the GPU was
	// busy and it runs there anyway, nothing else being left.
	LocalPassedOver string   `json:"local_passed_over,omitempty"`
	LocalBusy       string   `json:"local_busy,omitempty"`
	Pinned          bool     `json:"pinned"`
	WindowTokens    *float64 `json:"window_tokens"`
	// Pacing is the route's pool projection; PacingAdjustment is what it
	// moved the score, nil when route.pacing is off or it moved nothing.
	Pacing           *Pacing        `json:"pacing"`
	PacingAdjustment *float64       `json:"pacing_adjustment"`
	TaskArea         string         `json:"task_area,omitempty"`
	ProjectRating    *ProjectRating `json:"project_rating,omitempty"`
	ProjectPick      string         `json:"project_pick,omitempty"`
	// ScoreParts are the points added to the benchmark score to make the
	// effective score, each with what it's for.
	ScoreParts []ScorePart `json:"score_parts,omitempty"`
	// BenchmarkParts are the leaderboards a blended benchmark score was
	// averaged from, each with its own score and weight.
	BenchmarkParts []BenchPart `json:"benchmark_parts,omitempty"`
}

// UnmarshalJSON keeps the whole object and reads the typed fields from it.
func (r *Route) UnmarshalJSON(b []byte) error {
	type plain Route
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*r = Route(p)
	if r.GatewayURL == "" {
		if s, ok := raw["litellm_base_url"].(string); ok {
			r.GatewayURL = s
		}
	}
	r.Raw = raw
	return nil
}

// MarshalJSON writes the whole object, with any changes made through With.
func (r Route) MarshalJSON() ([]byte, error) {
	if r.Raw == nil {
		type plain Route
		return json.Marshal(plain(r))
	}
	return json.Marshal(r.Raw)
}

// WithEffort returns a copy of the route with another effort.
func (r Route) WithEffort(effort string) Route {
	r.Effort = effort
	if r.Raw == nil {
		// A route built in code has only its typed fields; MarshalJSON
		// writes those.
		return r
	}
	raw := make(map[string]any, len(r.Raw)+1)
	for k, v := range r.Raw {
		raw[k] = v
	}
	if effort == "" {
		raw["effort"] = nil
	} else {
		raw["effort"] = effort
	}
	r.Raw = raw
	return r
}

// WithTask returns a copy of the route for another task: its stage, risk
// and benchmark class. A route carried on from an earlier turn was picked
// for that turn's task. When the class is another one, the scores it was
// picked on are that class's and are dropped, and reason says why the
// route is the one now.
func (r Route) WithTask(stage, risk, class, reason string) Route {
	// Even the same class can switch areas on a follow-up. The held
	// agent did not win a new competition for this request.
	other := r.TaskClass != class || r.TaskArea != ""
	r.Stage, r.Risk, r.TaskClass = stage, risk, class
	if other {
		r.Reason = reason
		r.BenchmarkScore, r.EffectiveScore, r.PacingAdjustment = nil, nil, nil
		r.ScoreParts, r.BenchmarkParts = nil, nil
		r.ProjectRating, r.ProjectPick, r.TaskArea = nil, "", ""
	}
	if r.Raw == nil {
		return r
	}
	raw := make(map[string]any, len(r.Raw)+3)
	for k, v := range r.Raw {
		raw[k] = v
	}
	raw["stage"], raw["risk"], raw["task_class"] = stage, risk, class
	if other {
		raw["reason"] = reason
		raw["benchmark_score"], raw["effective_score"], raw["pacing_adjustment"] = nil, nil, nil
		delete(raw, "task_area")
		delete(raw, "project_pick")
		delete(raw, "project_rating")
		delete(raw, "outcome_runs")
		delete(raw, "outcome_adjustment")
		delete(raw, "score_parts")
		delete(raw, "benchmark_parts")
	}
	r.Raw = raw
	return r
}

// WithPay returns the route with what pays for it (pool, cost class,
// quota source, usage note, extra usage) written to Raw too, for a route
// whose typed fields were changed after it was read: MarshalJSON writes
// Raw, which would otherwise still say what paid for it before.
func (r Route) WithPay() Route {
	if r.Raw == nil {
		return r
	}
	raw := make(map[string]any, len(r.Raw)+5)
	for k, v := range r.Raw {
		raw[k] = v
	}
	raw["entitlement_pool"], raw["cost_class"] = r.EntitlementPool, r.CostClass
	raw["pool_quota_source"], raw["pool_usage_note"] = r.PoolQuotaSource, r.PoolUsageNote
	raw["pool_state"], raw["pool_headroom_pct"], raw["pool_used_pct"] = r.PoolState, r.PoolHeadroomPct, r.PoolUsedPct
	if _, ok := raw["is_free"]; ok {
		raw["is_free"] = r.CostClass == "free" || r.CostClass == "local"
	}
	if r.ExtraUsage {
		raw["extra_usage"] = true
	} else {
		delete(raw, "extra_usage")
	}
	r.Raw = raw
	return r
}

// Redacted is the route as it may be stored: the gateway address keeps its
// host and path but loses any user info and query.
func (r Route) Redacted() Route {
	if r.GatewayURL == "" {
		return r
	}
	clean := redactURL(r.GatewayURL)
	if r.Raw == nil {
		r.GatewayURL = clean
		return r
	}
	raw := make(map[string]any, len(r.Raw))
	for k, v := range r.Raw {
		raw[k] = v
	}
	raw["gateway_url"] = clean
	if _, ok := raw["litellm_base_url"]; ok {
		raw["litellm_base_url"] = clean
	}
	r.Raw, r.GatewayURL = raw, clean
	return r
}

func redactURL(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	// User info is a credential, and so may a query be (?api_key=...).
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

// BasisUnrated is the benchmark basis of a model its CLI reported that
// the catalog has no score for.
const BasisUnrated = "unrated"

// dropUnratedScore removes the scores of an unrated route: the router
// ranks it at a default, which is a place in the order and not a
// measurement, so no number is shown for it.
func (r *Route) dropUnratedScore() {
	if r.BenchmarkBasis != BasisUnrated {
		return
	}
	r.BenchmarkScore, r.EffectiveScore = nil, nil
	// Raw is what MarshalJSON writes; a score left there would come out
	// in --explain --json.
	if r.Raw != nil {
		raw := make(map[string]any, len(r.Raw))
		for k, v := range r.Raw {
			raw[k] = v
		}
		raw["benchmark_score"], raw["effective_score"] = nil, nil
		r.Raw = raw
	}
}

// PoolBasis says how the pool figures were found, for people: "measured"
// (the CLI's own rate-limit record), "measured at the last afk -p run"
// (Claude's, read from a one-shot run's output), "set by a failed run",
// "not signed in", or "" when nothing reported the pool's usage.
func (r Route) PoolBasis() string {
	switch {
	case r.PoolQuotaSource == "codex_rate_limits", r.PoolQuotaSource == "codex_app_server", r.PoolQuotaSource == "agy_usage_command", r.PoolQuotaSource == "claude_usage_command":
		return "measured"
	case r.PoolQuotaSource == "vendor_usage":
		return "measured by the vendor"
	case r.PoolQuotaSource == "claude_rate_limit_event":
		return "measured at the last afk -p run"
	case r.PoolQuotaSource == "unauthenticated":
		return "not signed in"
	case r.PoolQuotaSource == "api_key":
		return "billed to an API key"
	case strings.HasPrefix(r.PoolQuotaSource, "runtime_signal:"):
		return "set by a failed run"
	}
	return ""
}

func (r Route) IsGateway() bool { return strings.HasSuffix(r.LaunchClass, "-gateway") }

// IsLocal reports a route to a model running on this machine.
func (r Route) IsLocal() bool { return r.LaunchClass == "claude-local" }

// CanRestartEndpoint identifies local and non-metered gateway routes
// eligible for a fresh session. The router checks again before launch.
func (r Route) CanRestartEndpoint() bool {
	if r.Harness != "claude" || r.Model == "" || r.ExtraUsage || r.MeteredByYou {
		return false
	}
	return (r.IsLocal() && r.EngineURL != "" && r.CostClass == "local") ||
		(r.IsGateway() && r.GatewayURL != "" && r.GatewayIdentity != "" && (r.CostClass == "free" || r.CostClass == "gateway-subscription"))
}

// SameLaunch reports whether two routes run the same CLI the same way: on
// its own sign-in, through the same gateway, or against the same local
// engine. A CLI keeps its sessions where it was started (a gateway or
// local launch has a folder of its own), so a conversation can only be
// carried on by a route that launches as its own does.
func (r Route) SameLaunch(o Route) bool {
	switch {
	case r.Harness != o.Harness, r.IsGateway() != o.IsGateway(), r.IsLocal() != o.IsLocal():
		return false
	case r.IsGateway():
		return r.GatewayURL == o.GatewayURL
	case r.IsLocal():
		return r.EngineURL == o.EngineURL
	}
	return true
}

// HowLaunched says how a route runs its CLI, in a few words.
func (r Route) HowLaunched() string {
	switch {
	case r.IsLocal():
		return "on a local model"
	case r.IsGateway():
		return "through a gateway"
	}
	return "on its own sign-in"
}

// SameAs reports whether two routes start the same thing.
func (r Route) SameAs(o Route) bool {
	return r.Harness == o.Harness && r.Model == o.Model && r.LaunchClass == o.LaunchClass
}

// Explain is the afk-route-explain/2 payload.
type Explain struct {
	Schema      string  `json:"schema"`
	Task        string  `json:"task"`
	TaskGuessed bool    `json:"task_guessed"`
	Prefer      string  `json:"prefer"`
	Choice      Route   `json:"choice"`
	ByHarness   []Route `json:"by_harness"`
	// Mode is the permission mode asked for and where it came from;
	// ModeByHarness is what each CLI runs it as (stricter when it can't
	// do it, with a note).
	Mode          string              `json:"mode,omitempty"`
	ModeSource    string              `json:"mode_source,omitempty"`
	ModeByHarness map[string]ModeInfo `json:"mode_by_harness,omitempty"`
	// Rules are the route rules in config and in the project, each with
	// whether it applied to this task and what it removed.
	Rules []RuleInfo `json:"rules,omitempty"`
	// Instructions is whether the project's instructions reach each
	// installed CLI.
	Instructions *InstructionsInfo `json:"instructions,omitempty"`
	// MCPNote says what the MCP servers the prompt names did to the
	// route: which CLIs have them, or that none does.
	MCPNote string `json:"mcp_note,omitempty"`
}

// Advice is afk advise's answer: which of one CLI's own models a
// sub-agent should run on for a task, and the name the CLI takes for it.
type Advice struct {
	Schema      string `json:"schema"`
	CLI         string `json:"cli"`
	Task        string `json:"task"`
	TaskGuessed bool   `json:"task_guessed"`
	Prefer      string `json:"prefer"`
	// Model is the model as AFK routes it; SubagentModel is the name the
	// CLI's sub-agents take for it ("opus" for Claude Code's Agent tool).
	Model         string `json:"model"`
	SubagentModel string `json:"subagent_model"`
	Effort        string `json:"effort"`
	// Route is the whole route, with its score, pool and headroom.
	Route Route `json:"route"`
	// Ways are how the CLI is told a sub-agent's model (tool,
	// agent-file, config); empty when AFK doesn't know. Note says where
	// the name goes, Checked what that was checked against.
	Ways    []string `json:"ways"`
	Note    string   `json:"note,omitempty"`
	Checked string   `json:"checked,omitempty"`
	// Alternatives are the picks for the other preferences, when they
	// differ.
	Alternatives []AdviceAlt `json:"alternatives,omitempty"`
}

// AdviceAlt is the pick for another preference (cheap or best).
type AdviceAlt struct {
	Prefer        string   `json:"prefer"`
	Model         string   `json:"model"`
	SubagentModel string   `json:"subagent_model"`
	Effort        string   `json:"effort"`
	Score         *float64 `json:"score"`
	Reason        string   `json:"reason"`
}

// InstructionsInfo is the project's instruction files and each installed
// CLI's state for them.
type InstructionsInfo struct {
	// Source is "AGENTS.md" when the project has one.
	Source string `json:"source,omitempty"`
	// Warn is instructions.warn: whether a CLI that would start without
	// the project's instructions is warned about.
	Warn      bool             `json:"warn"`
	Harnesses []InstructionRow `json:"harnesses"`
}

// InstructionRow is one CLI's state: ok, none, missing, shadowed, stale
// or unknown.
type InstructionRow struct {
	Harness string   `json:"harness"`
	State   string   `json:"state"`
	Reads   []string `json:"reads"`
	Note    string   `json:"note"`
	Fix     string   `json:"fix,omitempty"`
	File    string   `json:"file,omitempty"`
	// Adopt says how making File the source would be asked for, when
	// that would run: "adopt", or "replace" when it takes --replace.
	Adopt string `json:"adopt,omitempty"`
	// Warning is set for a CLI that would start without instructions
	// the project has.
	Warning string `json:"warning,omitempty"`
}

// InstructionsWarning is what to say about starting a CLI here: "" when
// it has the project's instructions, the project has none, AFK doesn't
// know what the CLI reads, or the warning is switched off.
func (e *Explain) InstructionsWarning(harness string) string {
	if e == nil || e.Instructions == nil || !e.Instructions.Warn {
		return ""
	}
	for _, r := range e.Instructions.Harnesses {
		if r.Harness == harness {
			return r.Warning
		}
	}
	return ""
}

// RuleInfo is one route rule and what it did to this routing question.
type RuleInfo struct {
	Name string `json:"name"`
	// Source is "config" (your config.toml), "project" (the project's
	// .afk/config.json) or "pack" (a pack, afk pack).
	Source string `json:"source"`
	// Pack names the pack a rule of Source "pack" came from.
	Pack  string   `json:"pack,omitempty"`
	Task  []string `json:"task,omitempty"`
	Repo  string   `json:"repo,omitempty"`
	Use   []string `json:"use,omitempty"`
	Never []string `json:"never,omitempty"`
	// Applies says the rule's conditions held for this task here.
	Applies bool `json:"applies"`
	// Removed is how many routes that were otherwise usable it took out,
	// and Unsure how many of those went because AFK couldn't tell which
	// sign-in they run on.
	Removed int `json:"removed"`
	Unsure  int `json:"unsure,omitempty"`
	// Note says when the rule applies only because AFK couldn't finish
	// checking its repo pattern against this folder.
	Note string `json:"note,omitempty"`
}

// Effect says what the rule does, in a few words: "use claude",
// "never free, local".
func (r RuleInfo) Effect() string {
	var parts []string
	if len(r.Use) > 0 {
		parts = append(parts, "use "+strings.Join(r.Use, ", "))
	}
	if len(r.Never) > 0 {
		parts = append(parts, "never "+strings.Join(r.Never, ", "))
	}
	if len(parts) == 0 {
		return "does nothing yet"
	}
	return strings.Join(parts, "; ")
}

// Applied are the rules that applied to this routing question.
func (e *Explain) Applied() []RuleInfo {
	var out []RuleInfo
	for _, r := range e.Rules {
		if r.Applies {
			out = append(out, r)
		}
	}
	return out
}

// ModeInfo is the permission mode a CLI runs in.
type ModeInfo struct {
	Mode string `json:"mode"`
	Note string `json:"note,omitempty"`
}

// ParseExplain reads and checks an explain payload.
func ParseExplain(b []byte) (*Explain, error) {
	if err := checkSchema(b, SchemaExplain); err != nil {
		return nil, err
	}
	var e Explain
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("cannot read the routing decision: %w", err)
	}
	if e.Choice.Harness == "" {
		return nil, fmt.Errorf("the routing decision names no harness")
	}
	e.Choice.dropUnratedScore()
	for i := range e.ByHarness {
		e.ByHarness[i].dropUnratedScore()
	}
	return &e, nil
}

// Rows is the table the route card shows: the best route per CLI, best
// first, with the router's choice in it even when it was pinned.
func (e *Explain) Rows() (rows []Route, choice int) {
	rows = append(rows, e.ByHarness...)
	for i, r := range rows {
		if r.SameAs(e.Choice) {
			// The choice carries the user's pins (effort); show those.
			rows[i] = e.Choice
			return rows, i
		}
	}
	return append([]Route{e.Choice}, rows...), 0
}

// LaunchPlan is the afk-launch-plan/1 payload.
type LaunchPlan struct {
	Schema  string            `json:"schema"`
	OK      bool              `json:"ok"`
	Error   string            `json:"error"`
	Argv    []string          `json:"argv"`
	EnvSet  map[string]string `json:"env_set"`
	EnvFrom map[string]string `json:"env_from"`
	// EnvRef sets a variable from a secret reference (file:, cmd:, op://,
	// keychain:), read when the CLI starts. Only the reference is here.
	EnvRef   map[string]string `json:"env_ref,omitempty"`
	EnvUnset []string          `json:"env_unset"`
	Cwd      string            `json:"cwd"`
	Answer   json.RawMessage   `json:"answer"`
	// Mode is the permission mode the CLI runs in, and ModeNote says why
	// when it is stricter than the one asked for.
	Mode     string `json:"mode,omitempty"`
	ModeNote string `json:"mode_note,omitempty"`
	// ConfigNote says what a one-shot run outside a trusted repository
	// does about the settings that directory carries.
	ConfigNote string `json:"config_note,omitempty"`
	// InstructionsNote says the CLI would start without the project's
	// instructions, and what fixes that.
	InstructionsNote string `json:"instructions_note,omitempty"`
}

// ParseLaunchPlan reads and checks a launch plan.
func ParseLaunchPlan(b []byte) (*LaunchPlan, error) {
	if err := checkSchema(b, SchemaLaunchPlan); err != nil {
		return nil, err
	}
	var p LaunchPlan
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("cannot read the launch plan: %w", err)
	}
	if p.OK && len(p.Argv) == 0 {
		return nil, fmt.Errorf("the launch plan has no command")
	}
	return &p, nil
}

// Pool is one plan pool's usage.
type Pool struct {
	PoolID      string   `json:"pool_id"`
	Provider    string   `json:"provider"`
	CostClass   string   `json:"cost_class"`
	State       string   `json:"state"`
	HeadroomPct *float64 `json:"headroom_pct"`
	UsedPct     *float64 `json:"used_pct"`
	// QuotaSource is where the figures came from; "unknown" and
	// "unauthenticated" carry none.
	QuotaSource string `json:"quota_source"`
	ResetsAt    string `json:"resets_at"`
	// The plan's own windows, when the CLI reports them.
	FiveHourUsedPct *float64 `json:"five_hour_used_pct"`
	WeeklyUsedPct   *float64 `json:"weekly_used_pct"`
	// When each of those windows resets (RFC 3339), when the CLI said.
	FiveHourResetsAt string `json:"five_hour_resets_at"`
	WeeklyResetsAt   string `json:"weekly_resets_at"`
	// UsageWindow is the window the figure and reset are for, as the
	// reading named it ("5h", "weekly"); "" when it didn't.
	UsageWindow string `json:"window"`
	// StandIn says the reading's fullest window has reset since it was
	// taken, and the figure is the other window's from that reading.
	StandIn bool `json:"stand_in"`
	// Pacing is where a measured window is heading, when projected.
	Pacing *Pacing `json:"pacing"`
	// ObservedAt is when the CLI reported the figure (RFC 3339); "" when
	// there is no reported figure.
	ObservedAt string `json:"observed_at"`
	// SetAsideUntil is when a pool a failed run set aside is used again
	// (RFC 3339); "" when it isn't set aside, or holds until cleared.
	SetAsideUntil string `json:"set_aside_until"`
}

// StaleReading is how old a reported figure gets before its age is shown
// beside it.
const StaleReading = 15 * time.Minute

// ReadAgo is how long ago the pool's figure was reported, when it is old
// enough to say so: "3h ago", "25m ago". "" for a fresh reading or none.
func (p Pool) ReadAgo(now time.Time) string {
	return ReadAgo(p.ObservedAt, now)
}

// ReadAgo is Pool.ReadAgo for a bare observed_at value.
func ReadAgo(observedAt string, now time.Time) string {
	if observedAt == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, observedAt)
	if err != nil {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < StaleReading:
		return ""
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
}

// Window names the window a pool's figure and reset are for, "5h" or
// "weekly", when the reading named it. It is "" otherwise: a window of
// another length, or a reading that didn't say. The window is never
// worked out from which figure is the fuller one: a plan can have a
// third limit, and the figure would then be put on a window it isn't
// for.
func (p Pool) Window() string {
	return KnownWindow(p.UsageWindow)
}

// KnownWindow is a reading's window name when it is one AFK names and
// knows the length of, and "" otherwise.
func KnownWindow(named string) string {
	if named == "5h" || named == "weekly" {
		return named
	}
	return ""
}

// WindowLength is how long a named window is; 0 for one AFK doesn't
// know.
func WindowLength(window string) time.Duration {
	switch window {
	case "5h":
		return 5 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	}
	return 0
}

// Resets is when the pool's window resets, if the engine knows.
func (p Pool) Resets() (time.Time, bool) {
	if p.ResetsAt == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, p.ResetsAt)
	return t, err == nil
}

// Pools is the afk-router-pools/5 payload (the parts read here).
type Pools struct {
	Schema string          `json:"schema"`
	Pools  map[string]Pool `json:"pools"`
}

// ParsePools reads and checks a pools payload.
func ParsePools(b []byte) (*Pools, error) {
	if err := checkSchema(b, SchemaPools); err != nil {
		return nil, err
	}
	var p Pools
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("cannot read pool usage: %w", err)
	}
	return &p, nil
}

// Headroom is a pool's headroom in percent, if known.
func (p *Pools) Headroom(id string) *float64 {
	if p == nil || id == "" {
		return nil
	}
	if pl, ok := p.Pools[id]; ok {
		return pl.HeadroomPct
	}
	return nil
}

// BenchPart is one leaderboard's share of a blended benchmark score.
type BenchPart struct {
	Listed  int     `json:"listed,omitempty"`
	Source  string  `json:"source"`
	Name    string  `json:"name"`
	Label   string  `json:"label"`
	Score   float64 `json:"score"`
	Weight  float64 `json:"weight"`
	Carried bool    `json:"carried,omitempty"`
}

// ScorePart is one adjustment the router made to a route's score.
type ScorePart struct {
	Label  string  `json:"label"`
	Points float64 `json:"points"`
}

// ModelStateText says a local model's own state in words: warm, or cold
// with how long AFK timed it to load here; "" when the engine didn't say.
func (r Route) ModelStateText() string {
	if r.EngineState == "stopped" {
		// A server AFK stopped for being idle, or an engine it installed:
		// AFK starts it before the run.
		if r.LoadSeconds == nil {
			return "stopped · AFK starts it first"
		}
		return "stopped · AFK starts it first · ready in " + loadtime.Text(*r.LoadSeconds)
	}
	if r.EngineState == "sleeping" {
		if r.LoadSeconds == nil {
			return "asleep · AFK wakes it first"
		}
		return "asleep · AFK wakes it first · awake in " + loadtime.Text(*r.LoadSeconds)
	}
	switch r.ModelState {
	case "warm":
		return "warm (loaded)"
	case "cold":
		if r.LoadSeconds == nil {
			return "cold · load not timed yet"
		}
		return "cold · loads in " + loadtime.Text(*r.LoadSeconds)
	}
	return ""
}
