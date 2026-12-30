package router

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
)

// Input is one routing question.
type Input struct {
	Stage         string
	Risk          string
	Round         int
	Surfaces      []string
	DiffLines     int
	BuilderFamily string // the family that built the work, for cross-family review

	// OnlyHarnesses limits the choice to these CLIs; empty allows all.
	OnlyHarnesses []string
	// OnlyPool limits the choice to routes served by this pool; empty
	// allows all.
	OnlyPool string
	// ExcludePools leaves out the routes these pools serve.
	ExcludePools []string
	// OnlyPools, when set, limits the choice to routes these pools serve.
	OnlyPools []string
	// OnlyEngineURL limits the choice to the local engine at this address.
	OnlyEngineURL string
	// DirectLocalTrial checks a specific HTTP engine without launching a CLI.
	DirectLocalTrial bool
	// KeepModel, when set, keeps only the models it says yes to (afk
	// advise: the ones a harness's sub-agents can be put on).
	KeepModel func(model, canonical string) bool
	// Pinned says the model was named (--model, /model, a served call):
	// a gateway model the catalog doesn't know may run only then.
	Pinned bool
	// Pictures limits the choice to CLIs and models known to take pictures.
	Pictures bool
	// Light is a quick task (a typo, a version bump, one tool call): it
	// runs at low effort and leans to a plan's lighter models, keeping
	// the strongest ones for bigger work.
	Light bool

	// Rules are the route rules that apply to this question. They narrow
	// the choice and are never set aside.
	Rules []Rule

	GatewayURL         string
	AllowMetered       bool
	PreferFree         bool
	AllowFreeReviewers bool
	SecurityModels     []string // entitled specialist security models

	Now      time.Time
	CarrySec int64 // a measured score older than this is stale (default 14 days)
}

// DiscoveredModel is a model a CLI reported itself (opencode models, agy
// models, ...), not in the catalog.
type DiscoveredModel struct {
	ID              string   `json:"id"`
	Harness         string   `json:"harness"`
	LaunchClass     string   `json:"launch_class"`
	EntitlementPool string   `json:"entitlement_pool"`
	CostClass       string   `json:"cost_class"`
	IsFree          bool     `json:"is_free"`
	Model           string   `json:"model"`
	CanonicalModel  string   `json:"canonical_model"`
	ModelFamily     string   `json:"model_family"`
	WindowTokens    *float64 `json:"window_tokens"`
	SupportedEffort []string `json:"supported_efforts"`
	Capabilities    struct {
		Reasoning bool `json:"reasoning"`
		Toolcall  bool `json:"toolcall"`
	} `json:"capabilities"`
	Benchmarks map[string]Benchmark `json:"benchmarks"`
}

// BasisUnrated is the benchmark basis of a model its CLI reported that
// the catalog has no score for. It ranks at UnratedScore, which is a
// place in the order, not a measurement, and is never shown as a score.
const BasisUnrated = "unrated"

// UnratedScore is where an unrated model ranks.
const UnratedScore = 75.0

// MarshalJSON writes an unrated route's scores as null: the default it
// ranks at is a place in the order, and a reader of the JSON must not
// take it for a measurement.
func (r Route) MarshalJSON() ([]byte, error) {
	type plain Route
	if r.BenchmarkBasis != BasisUnrated {
		return json.Marshal(plain(r))
	}
	return json.Marshal(struct {
		plain
		BenchmarkScore *float64 `json:"benchmark_score"`
		EffectiveScore *float64 `json:"effective_score"`
	}{plain: plain(r)})
}

// Route is the router's decision.
type Route struct {
	Stage            string   `json:"stage"`
	Round            int      `json:"round"`
	TaskClass        string   `json:"task_class"`
	Risk             string   `json:"risk"`
	CandidateID      string   `json:"candidate_id,omitempty"`
	Pinned           bool     `json:"pinned,omitempty"`
	Harness          string   `json:"harness"`
	LaunchClass      string   `json:"launch_class"`
	Model            string   `json:"model"`
	CanonicalModel   string   `json:"canonical_model"`
	ModelFamily      string   `json:"model_family"`
	SpecialistDomain *string  `json:"specialist_domain,omitempty"`
	CostClass        string   `json:"cost_class"`
	IsFree           bool     `json:"is_free"`
	Effort           string   `json:"effort"`
	BaseEffort       string   `json:"base_effort"`
	EffortEscalated  bool     `json:"effort_escalated"`
	EffortReason     string   `json:"effort_reason"`
	SupportedEfforts []string `json:"supported_efforts"`
	WindowTokens     *float64 `json:"window_tokens"`
	EntitlementPool  string   `json:"entitlement_pool"`
	PoolState        string   `json:"pool_state,omitempty"`
	PoolUsedPct      *float64 `json:"pool_used_pct,omitempty"`
	PoolHeadroomPct  *float64 `json:"pool_headroom_pct"`
	// PoolQuotaSource is where the pool figures came from: a reading the
	// CLI reported (codex_rate_limits, claude_rate_limit_event), a failure
	// signal (runtime_signal:<kind>), the gateway probe, unauthenticated,
	// or unknown. Only a reading carries figures.
	PoolQuotaSource string `json:"pool_quota_source,omitempty"`
	PoolUsageNote   string `json:"pool_usage_note,omitempty"`
	// ExtraUsage: the plan is spent and the route draws on its extra
	// usage (credits, overage), billed beyond the plan. Such a route is
	// pay-per-token and a last resort.
	ExtraUsage        bool    `json:"extra_usage,omitempty"`
	BenchmarkName     string  `json:"benchmark_name"`
	BenchmarkScore    float64 `json:"benchmark_score"`
	BenchmarkBasis    string  `json:"benchmark_basis"`
	BenchmarkLive     bool    `json:"benchmark_live"`
	BenchmarkSyncedAt *string `json:"benchmark_synced_at"`
	EffectiveScore    float64 `json:"effective_score"`
	CrossFamilyReview *bool   `json:"cross_family_review,omitempty"`
	RouterSource      string  `json:"router_source"`
	GatewayURL        *string `json:"gateway_url"`
	// LegacyGatewayURL is GatewayURL under its older name, written until
	// the release after next for readers that still look for it.
	LegacyGatewayURL *string `json:"litellm_base_url"`
	// The gateway a gateway route goes through, as config names it, and
	// the engine and host behind it (labels from config).
	GatewayName     string `json:"gateway_name,omitempty"`
	GatewayKind     string `json:"gateway_kind,omitempty"`
	GatewayIdentity string `json:"gateway_identity,omitempty"`
	Engine          string `json:"engine,omitempty"`
	EngineHost      string `json:"engine_host,omitempty"`
	// MeteredByYou: you typed this pay-per-token gateway model yourself,
	// so a conversation it starts may carry on there with
	// route.allow_metered off.
	MeteredByYou bool `json:"metered_by_you,omitempty"`
	// A local model's engine address, this machine's GPU and whether a
	// model is loaded.
	EngineURL   *string `json:"engine_url,omitempty"`
	EngineGPU   string  `json:"engine_gpu,omitempty"`
	EngineState string  `json:"engine_state,omitempty"`
	// ModelState is a local model's own state: warm (in memory now) or
	// cold (the engine loads it first); "" when the engine didn't say.
	ModelState string `json:"model_state,omitempty"`
	// LoadSeconds is how long the model took to load here, the median of
	// AFK's latest timings, and LoadTimed how many there were; nil when
	// AFK never timed a load of it.
	LoadSeconds *float64 `json:"load_seconds,omitempty"`
	LoadTimed   int      `json:"load_timed,omitempty"`
	// LocalPassedOver says why local models were passed over for this
	// route (the GPU busy with other programs, a model too big for the
	// memory they leave); LocalBusy, on a local route, that the GPU was
	// busy and it ran there anyway, nothing else being left.
	LocalPassedOver string `json:"local_passed_over,omitempty"`
	LocalBusy       string `json:"local_busy,omitempty"`
	AuthAlerts      []any  `json:"auth_alerts"`
	Reason          string `json:"reason"`

	// What your runs say about this CLI and model on this kind of task,
	// when a signal has enough of them to count: the runs that gave a
	// signal, and the points the signals moved the score all together.
	OutcomeRuns       *int     `json:"outcome_runs,omitempty"`
	OutcomeAdjustment *float64 `json:"outcome_adjustment,omitempty"`

	TaskArea      string                `json:"task_area,omitempty"`
	ProjectRating *engine.ProjectRating `json:"project_rating,omitempty"`
	ProjectPick   string                `json:"project_pick,omitempty"`
	// Where the route's plan window is heading, and the points pacing
	// moved the score (0 with route.pacing off).
	Pacing           *Pacing  `json:"pacing,omitempty"`
	PacingAdjustment *float64 `json:"pacing_adjustment,omitempty"`
	// ScoreParts are the points added to the benchmark score to make the
	// effective score, each with what it's for, in the order applied.
	ScoreParts     []ScorePart `json:"score_parts,omitempty"`
	BenchmarkParts []BenchPart `json:"benchmark_parts,omitempty"`

	// Rules are the route rules that applied, each with how many usable
	// routes it removed.
	Rules []RuleEffect `json:"rules,omitempty"`

	// light is a light model on a quick task: it competes on its
	// effective score even unrated, since on a quick task the light model
	// is the point, not its benchmark.
	light bool
	// seq is the route's place among the candidates, which breaks a tie
	// (the sort keeps their order).
	seq int

	// Set on the fallback route only.
	NoEligibleCandidate  bool              `json:"no_eligible_candidate,omitempty"`
	CandidatesConsidered *int              `json:"candidates_considered,omitempty"`
	InstalledHarnesses   *[]string         `json:"installed_harnesses,omitempty"`
	PoolStates           map[string]string `json:"pool_states,omitempty"`
}

// ServedBy returns, for each installed CLI that can run the model (named
// as that CLI names it, or by its canonical name), that CLI's name for it:
// from the catalog and from the models the CLIs reported, as routing sees
// them.
func (r *Router) ServedBy(model string, installed []string, allowMetered bool) map[string]string {
	out := r.servedBy(withReported(r.candidates(allowMetered), r.Probe), model, installed, allowMetered)
	if len(out) == 0 {
		// Only a model no CLI runs on its own sign-in is looked for among
		// the local engines' and the gateway's, served by the CLI that
		// runs those routes.
		probe := r.Probe
		if probe == nil {
			probe = &Probe{}
		}
		out = r.servedBy(append(r.localCandidates(probe), r.gatewayCandidates(probe)...), model, installed, allowMetered)
	}
	return out
}

func (r *Router) servedBy(cands []Candidate, model string, installed []string, allowMetered bool) map[string]string {
	out := map[string]string{}
	for _, c := range cands {
		if !r.launchable(c) {
			continue
		}
		if r.Probe != nil && !r.Probe.signedIn(c.Harness, c.EntitlementPool) {
			continue
		}
		// A model asked for by name alone is still AFK's pick of a CLI,
		// and AFK doesn't pick one that bills an API key while
		// pay-per-token routes are off, or one whose key is set aside.
		if keyedNative(c, r.Probe) {
			if _, aside := r.KeySetAside(c.Harness); aside || !allowMetered {
				continue
			}
		} else if r.Probe != nil && !allowMetered && planHome[c.EntitlementPool] == c.Harness && OnExtra(r.Probe.Pools[c.EntitlementPool]) {
			// Nor one whose plan is spent, where the run would draw on
			// its extra usage.
			continue
		}
		// A catalog entry can have its own canonical ID while the
		// gateway also advertises this model as gateway/<model>.
		gatewayAlias := c.RequiresGateway && "gateway/"+c.Model == model &&
			r.Probe != nil && contains(r.Probe.gateway().Models, c.Model)
		if (c.Model == model || c.CanonicalModel == model || gatewayAlias) && contains(installed, c.Harness) {
			if _, seen := out[c.Harness]; !seen {
				out[c.Harness] = c.Model
			}
		}
	}
	return out
}

// KeyedServing returns, sorted, the installed CLIs on an API key whose own
// models include this one: the CLIs ServedBy leaves out for the key alone,
// because pay-per-token routes are off or a failed run set the key aside.
func (r *Router) KeyedServing(model string, installed []string) []string {
	var out []string
	for _, c := range withReported(r.candidates(true), r.Probe) {
		if !keyedNative(c, r.Probe) || !r.launchable(c) || !contains(installed, c.Harness) || contains(out, c.Harness) {
			continue
		}
		if c.Model == model || c.CanonicalModel == model {
			out = append(out, c.Harness)
		}
	}
	sort.Strings(out)
	return out
}

// PoolFor is the pool a CLI draws on to run a model natively, from the
// catalog ("" when the catalog doesn't list it). A pinned route carries no
// pool of its own; this is the pool its failures are recorded against.
func (r *Router) PoolFor(harness, model string) string {
	// Whatever model a CLI on an API key runs on its own sign-in, the
	// key pays for it.
	if planPool[harness] != "" && planHome[planPool[harness]] == harness && onAPIKey(r.Probe, harness) {
		return MeteredPool
	}
	if harness == "opencode" && r.Probe != nil && r.Probe.OpenCodePrices != nil {
		if r.Probe.OpenCodeCost(model) == RuleFree {
			return "opencode-free"
		}
		return ""
	}
	var cands []Candidate
	if r.Catalog != nil {
		cands = r.Catalog.Candidates
	}
	for _, c := range cands {
		if c.Harness == harness && (c.Model == model || c.CanonicalModel == model) && !strings.HasSuffix(c.LaunchClass, "-gateway") {
			return c.EntitlementPool
		}
	}
	// A model only a CLI reported (opencode models, agy models).
	for _, d := range r.Discovered {
		if d.Harness == harness && (d.Model == model || d.CanonicalModel == model) && !strings.HasSuffix(d.LaunchClass, "-gateway") {
			return d.EntitlementPool
		}
	}
	return ""
}

// OwnPlan is the plan a CLI's own sign-in draws on ("" for a CLI with
// none), whatever model it runs: what a pinned model the catalog doesn't
// know counts against.
func OwnPlan(harness string) string {
	if p := planPool[harness]; planHome[p] == harness {
		return p
	}
	return ""
}

// RunPlan is the subscription plan a run on this route drew on, or ""
// for one that wasn't on a plan: billed per token, on a plan's extra
// usage, through a gateway or on a local model.
//
// A routed run says its plan itself. A run on a model you named
// (--model, a harness key's call, an editor's model over ACP) runs the
// CLI on its own sign-in, and its route carries no pool or price unless
// that sign-in is an API key or the plan's extra usage, so it drew on
// the CLI's own plan. A catalog whose pools give no cost class can leave
// such a route naming that plan with no price, which is the same thing.
func RunPlan(rt engine.Route) string {
	switch {
	case rt.ExtraUsage:
		return ""
	case rt.CostClass == "subscription":
		return rt.EntitlementPool
	case rt.Pinned && rt.CostClass == "" && !rt.IsGateway() && !rt.IsLocal():
		if own := OwnPlan(rt.Harness); rt.EntitlementPool == "" || rt.EntitlementPool == own {
			return own
		}
	}
	return ""
}

// MeteredPool is the pool, and the cost class, of a route billed per
// token: an API model, or a CLI's own models when the CLI runs on an API
// key.
const MeteredPool = "api-metered"

// EstimateName is the benchmark name of a score that is AFK's own catalog
// estimate, not read off a leaderboard.
const EstimateName = "AFK's estimate"

// keyedNative reports whether the candidate is one of a CLI's own plan
// models, run on that CLI's own sign-in, while the CLI is on an API key.
func keyedNative(c Candidate, probe *Probe) bool {
	return native(c) && planHome[c.EntitlementPool] == c.Harness && onAPIKey(probe, c.Harness)
}

// KeyedPool is the name a CLI's API key goes by where failed runs are
// recorded (afk pools clear takes it). Each CLI's key has its own, since
// one key failing says nothing about another's.
func KeyedPool(harness string) string { return "api-key-" + harness }

// KeySetAside is what a failed run left on a CLI's API key, while it
// still holds: routing leaves the CLI's own models out until then.
func (r *Router) KeySetAside(harness string) (Pool, bool) {
	if r.Probe == nil {
		return Pool{}, false
	}
	p, ok := r.Probe.KeySetAside[harness]
	return p, ok && (p.State == "exhausted" || p.State == "auth_required")
}

// Keyed reports whether the candidate is one of a CLI's own models that
// an API key pays for now.
func (r *Router) Keyed(c Candidate) bool { return keyedNative(c, r.Probe) }

// OnAPIKey says how AFK knows the CLI's runs are billed to an API key and
// not to its plan ("ANTHROPIC_API_KEY is set"), "" when they are not, or
// AFK can't tell.
func (r *Router) OnAPIKey(harness string) string {
	if !onAPIKey(r.Probe, harness) {
		return ""
	}
	if why := r.Probe.APIKey[harness]; why != "" {
		return why
	}
	return "it is signed in with an API key"
}

// APIKeyNote is the sentence shown in place of a plan's usage for a CLI
// that runs on an API key.
func APIKeyNote(harness, why string) string {
	if why == "" {
		return harness + " runs on an API key, billed per token"
	}
	return harness + " runs on an API key, billed per token (" + why + ")"
}

// launchable reports whether AFK can launch the candidate at all. Which
// CLI you use with which login is your choice; the only limits are
// technical and credential safety: a gateway route runs on claude only
// (the one CLI AFK can point at a gateway with the gateway's own key),
// and a plan login is never sent to a gateway.
func (r *Router) launchable(c Candidate) bool {
	cclass := c.CostClass
	if cclass == "" && r.Catalog != nil {
		cclass = r.Catalog.Pools[c.EntitlementPool].CostClass
	}
	if cclass == "" {
		cclass = "subscription"
	}
	viaGateway := strings.HasSuffix(c.LaunchClass, "-gateway")
	return !viaGateway || (cclass != "subscription" && c.Harness == "claude")
}

// planHome is the CLI whose own login each plan pool is.
var planHome = map[string]string{
	"anthropic-max": "claude", "openai-plus": "codex", "xai-grok": "grok", "antigravity-pool": "agy",
}

// PlanPools are the plan pools that are a CLI's own login, sorted.
func PlanPools() []string {
	out := make([]string, 0, len(planHome))
	for p := range planHome {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// PlanCLIs are the CLIs whose own login is a plan pool, sorted.
func PlanCLIs() []string {
	out := make([]string, 0, len(planHome))
	for _, h := range planHome {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// PlanCLI is the CLI whose own login a plan pool is ("" for a pool that
// is not a plan).
func PlanCLI(pool string) string { return planHome[pool] }

// signedIn reports whether a CLI can draw on a plan pool: its own plan
// always (the pool's state covers sign-in), another vendor's plan only
// when the CLI is signed in to it. Unknown bindings hold nothing back.
func (p *Probe) signedIn(harness, pool string) bool {
	home, isPlan := planHome[pool]
	if !isPlan || home == harness || p.Bindings == nil {
		return true
	}
	return contains(p.Bindings[pool], harness)
}

// headroomWeight is how many score points one percent of reported plan
// headroom is worth: a full plan leads an almost spent one by about three
// points, enough to move work off a plan that is running out.
const headroomWeight = 0.0325

// IsFallback reports whether nothing passed the eligibility rules.
func (r Route) IsFallback() bool { return r.RouterSource == "fallback-default" }

// Router routes with one catalog and one view of the pools.
type Router struct {
	Catalog    *Catalog
	Probe      *Probe
	Discovered []DiscoveredModel
	// Outcomes are what your past runs say (ratings and the other signals). Nil leaves scores to the
	// benchmarks.
	Outcomes map[OutcomeKey]OutcomeStats
	// Pacing leans routes toward a measured window that is about to reset
	// unused, and away from one that will run out first (route.pacing).
	Pacing bool
	// Gateway is your settings for the gateway in use: what its models
	// are and what they cost (see GatewayModels).
	Gateway GatewaySettings
	// LoadTimes are how long local models took to load here, as AFK
	// timed them (nil: none timed).
	LoadTimes map[loadtime.Key]loadtime.Estimate
}

// probeOrder is the order the pool probe lists the CLIs in.
var probeOrder = []string{"claude", "codex", "opencode", "grok", "agy", "pi", "devin"}

var (
	reFrontier = regexp.MustCompile(`astra|fable|mythos|daybreak|opus|gemini-4-carbon|gpt-6|(^|/)grok-4\.7$`)
	reDynKeep  = regexp.MustCompile(`gpt-6-astra$|gpt-6\.1-sol$|gpt-5\.3-codex-spark$|claude-fable|claude-mythos|daybreak-blue|claude-opus-5-5(-high)?$|claude-sonnet-5-5(-high)?$|gemini-4-argon-high$|gemini-3\.8-flash-high$|^grok-4\.6$`)
	reStdTier  = regexp.MustCompile(`sonnet|sol|flash|luna`)
	// reLightTier are the small, fast models a plan carries for easy
	// work, by the names their vendors give them.
	reLightTier   = regexp.MustCompile(`(^|[-/_.: ])(luna|haiku|mini|nano|lite|spark|flash-lite)([-_.: ]|$)`)
	reAgyCarbon   = regexp.MustCompile(`^gemini-4-carbon`)
	defaultEffort = []string{"low", "medium", "high"}
)

// lightModel says a model is one of a plan's small, fast ones.
func lightModel(c Candidate) bool {
	return c.Tier == "light" || reLightTier.MatchString(strings.ToLower(c.Model))
}

// strongModel says a model is one of a plan's strongest, which a quick
// task leaves for bigger work.
func strongModel(c Candidate) bool {
	if lightModel(c) || c.Tier == "standard" || c.Tier == "gateway" || c.LaunchClass == LocalLaunch {
		return false
	}
	m := strings.ToLower(c.Model)
	return reFrontier.MatchString(m) && !reStdTier.MatchString(m)
}

// lightPoints are what a quick task adds for a light model and takes
// away from a strong one.
const lightPoints = 10

func effortRank(e string) int {
	switch e {
	case "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "xhigh":
		return 4
	case "max", "ultra":
		return 5
	}
	return 2
}

func rankToEffort(r int) string {
	switch {
	case r <= 1:
		return "low"
	case r == 2:
		return "medium"
	case r == 3:
		return "high"
	case r == 4:
		return "xhigh"
	}
	return "max"
}

// clampEffort picks the supported level closest to the target, the higher
// one on a tie.
func clampEffort(target int, supported []string) string {
	if supported == nil {
		supported = defaultEffort
	}
	ideal := rankToEffort(target)
	for _, s := range supported {
		if s == ideal {
			return ideal
		}
	}
	best, bestD, bestR := "", math.MaxInt, 0
	for _, s := range supported {
		r := effortRank(s)
		d := r - target
		if d < 0 {
			d = -d
		}
		if d < bestD || (d == bestD && r > bestR) {
			best, bestD, bestR = s, d, r
		}
	}
	if best == "" {
		return "high"
	}
	return best
}

type effortChoice struct {
	effort, base, reason string
	escalated            bool
}

func (in Input) resolveEffort(tc, candDefault string, supported []string) effortChoice {
	if supported != nil && len(supported) == 0 {
		return effortChoice{} // a model with no effort setting (local models)
	}
	st, rk, dl := in.Stage, in.Risk, in.DiffLines
	var base int
	switch {
	case in.Light && rk == "low" && tc == "coding_standard":
		base = 1
	case tc == "frontier_synthesis" || rk == "critical":
		base = 4
	case tc == "security" || tc == "architecture" || tc == "coding_complex" || rk == "high":
		base = 3
	case strings.HasPrefix(st, "review") && rk == "medium":
		base = 3
	case rk == "low" && dl > 0 && dl < 80 && (tc == "research" || tc == "coding_standard" || tc == "coding_review" || tc == "webdev"):
		base = 2
	case rk == "low" && (tc == "research" || tc == "coding_standard"):
		base = 2
	default:
		if candDefault == "" {
			candDefault = "medium"
		}
		base = effortRank(candDefault)
	}
	roundBump := 0
	if in.Round == 2 {
		roundBump = 1
	} else if in.Round >= 3 {
		roundBump = 2
	}
	diffBump := 0
	if strings.HasPrefix(st, "review") && dl >= 250 && roundBump == 0 {
		diffBump = 1
	}
	target := base + roundBump + diffBump
	if target > 5 {
		target = 5
	}
	reason := "benchmark_task_" + tc
	if in.Light && base == 1 {
		reason = "quick_task"
	}
	switch {
	case roundBump > 0:
		reason = "auto_escalated_round_" + strconv.Itoa(in.Round)
	case diffBump > 0:
		reason = "auto_escalated_large_diff_" + strconv.Itoa(dl) + "L"
	case tc == "frontier_synthesis":
		reason = "critical_frontier_synthesis"
	case tc == "security":
		reason = "security_deep_audit"
	}
	return effortChoice{
		effort: clampEffort(target, supported), base: clampEffort(base, supported),
		escalated: roundBump+diffBump > 0, reason: reason,
	}
}

// candidates is the catalog plus the discovered models that qualify.
func (r *Router) candidates(allowMetered bool) []Candidate {
	out := append([]Candidate(nil), r.Catalog.Candidates...)
	for _, d := range r.Discovered {
		if !d.Capabilities.Toolcall {
			continue
		}
		if !(d.CostClass == "free" || d.CostClass == "subscription" || (allowMetered && d.CostClass == "api-metered")) {
			continue
		}
		// The catalog already has these flagships.
		if (d.Harness == "agy" && reAgyCarbon.MatchString(d.Model)) ||
			(d.Harness == "grok" && d.Model == "grok-4.7") ||
			(d.Harness == "codex" && (d.Model == "gpt-6-astra" || d.Model == "gpt-6.1-sol")) {
			continue
		}
		if !d.IsFree && !reDynKeep.MatchString(d.Model) {
			continue
		}
		tier := "strong"
		if reStdTier.MatchString(d.Model) {
			tier = "standard"
		}
		effort := "medium"
		if d.Capabilities.Reasoning {
			effort = "high"
		}
		sup := d.SupportedEffort
		if sup == nil {
			sup = []string{"medium"}
			if d.Capabilities.Reasoning {
				sup = []string{"low", "medium", "high"}
			}
		}
		bm := map[string]Benchmark{}
		for k, v := range d.Benchmarks {
			name := v.Name
			if name == "" {
				name = v.Source
			}
			if name == "" {
				name = "Dynamic Eval"
			}
			// Only the score and its name carry over, as in the bash router.
			bm[k] = Benchmark{Score: v.Score, Name: name, scoreText: v.scoreText}
		}
		free := d.IsFree
		out = append(out, Candidate{
			ID: d.ID, Harness: d.Harness, LaunchClass: d.LaunchClass, EntitlementPool: d.EntitlementPool,
			CostClass: d.CostClass, IsFree: &free, Tier: tier, Model: d.Model, CanonicalModel: d.CanonicalModel,
			ModelFamily: d.ModelFamily, Effort: effort, SupportedEfforts: sup, WindowTokens: d.WindowTokens,
			BridgedOAuth: (d.Harness == "opencode" && d.CostClass == "subscription") ||
				(d.Harness == "agy" && strings.HasPrefix(d.Model, "claude-")),
			Benchmarks: bm,
		})
	}
	return out
}

// Select returns the best route for the input. When nothing qualifies it
// returns the fallback route (IsFallback), which a caller must not launch
// blindly: it may name a CLI outside OnlyHarnesses.
func (r *Router) Select(in Input) Route {
	if in.Round < 1 {
		in.Round = 1
	}
	if in.CarrySec <= 0 {
		in.CarrySec = 1209600
	}
	if in.Now.IsZero() {
		in.Now = time.Now()
	}
	probe := r.Probe
	if probe == nil {
		probe = &Probe{Harnesses: map[string]HarnessState{}, Pools: map[string]Pool{}, ProbeFailed: true}
	}
	alerts := probe.AuthAlerts
	if alerts == nil {
		alerts = []any{}
	}
	tc := TaskClass(in.Stage, in.Risk, in.Surfaces, in.Round, in.DiffLines)
	isReview := tc == "coding_review" || strings.HasPrefix(in.Stage, "review") || in.Stage == "approve"
	reviewish := tc == "coding_review" || strings.HasPrefix(in.Stage, "review")

	sec := map[string]bool{}
	for _, m := range in.SecurityModels {
		sec[strings.ToLower(strings.ReplaceAll(m, " ", ""))] = true
	}
	// A CLI that lists a restricted model has access to it on its own
	// account only; it says nothing about another CLI's account.
	discoveredHas := func(harness, sub string) bool {
		for _, d := range r.Discovered {
			if d.Harness == harness && strings.Contains(strings.ToLower(d.Model), sub) {
				return true
			}
		}
		for _, m := range probe.Harnesses[harness].Models {
			if strings.Contains(strings.ToLower(m), sub) {
				return true
			}
		}
		return false
	}
	mythos := func(h string) bool {
		return sec["all"] || sec["mythos"] || sec["claude-mythos"] || discoveredHas(h, "mythos")
	}
	daybreak := func(h string) bool {
		return sec["all"] || sec["daybreak"] || sec["daybreak-blue"] || sec["gpt-daybreak-blue"] || discoveredHas(h, "daybreak")
	}

	only := map[string]bool{}
	for _, h := range in.OnlyHarnesses {
		only[h] = true
	}
	poolState := func(id string) string { return probe.Pools[id].State }
	subsUnderPressure := poolState("anthropic-max") != "available" &&
		poolState("antigravity-pool") != "available" && poolState("xai-grok") != "available"

	cands := r.scoreReported(withReported(append(append(r.candidates(in.AllowMetered), r.localCandidates(probe)...), r.gatewayCandidates(probe)...), probe))
	tally := newRuleTally(in.Rules)
	// busyLocal are local routes on a GPU other programs keep busy, and
	// blocked local models that can't load now (their reason in
	// LocalPassedOver).
	var routes, lastResort, busyLocal, blocked []Route
	for seq, c := range cands {
		direct := in.DirectLocalTrial && in.OnlyPool == LocalPool && in.OnlyEngineURL != "" && c.LaunchClass == LocalLaunch && c.engineURL == in.OnlyEngineURL
		if !probe.Harnesses[c.Harness].Installed && !direct {
			continue
		}
		// A CLI whose runs are billed to an API key runs its plan's
		// models per token. The plan is not what such a route draws on,
		// so it is a pay-per-token route: picked only when those are
		// allowed, and never shown with the plan's headroom.
		// ownPool is the pool of the sign-in the route runs on, which is
		// still the CLI's own: a route kept off a CLI's sign-in
		// (ExcludePools) is kept off it with a key set too.
		keyed, ownPool := keyedNative(c, probe), c.EntitlementPool
		if keyed {
			c.EntitlementPool, c.CostClass = MeteredPool, MeteredPool
		}
		// A bundled gateway benchmark must not override a live price.
		if c.RequiresGateway && c.CostClass == "" {
			if g, ok := r.ListedGatewayModel(c.Model); ok {
				c.pinOnly = c.pinOnly || g.Cost == CostUnknown
				c.CostClass = g.CostClass()
				// Keep the catalog's existing score bonus. IsFree
				// grants a separate bonus for promotional models.
				if g.Cost != GatewayCostFree {
					c.IsFree = nil
				}
			}
		}
		pool, ok := probe.Pools[c.EntitlementPool]
		if !ok {
			pool = defaultPool(c.CostClass)
		}
		// A failed run on the key set the key aside, not the plan and
		// not another CLI's key. The shared api-metered pool's state is
		// an API model's, which says nothing about this key.
		if keyed {
			pool = defaultPool(MeteredPool)
			if kp, aside := probe.KeySetAside[c.Harness]; aside {
				pool = kp
			}
		}
		cclass := c.CostClass
		if cclass == "" {
			cclass = pool.CostClass
		}
		if cclass == "" {
			cclass = "subscription"
		}
		isFree := c.IsFree != nil && *c.IsFree
		bm, hasBM := c.Benchmarks[tc]
		var baseScore float64
		scoreText := "75.0"
		// The parts of the benchmark the score comes from.
		bparts := bm.Parts
		switch {
		case hasBM && bm.Score != nil:
			baseScore, scoreText = *bm.Score, bm.ScoreText()
		case c.measuredOnly:
			// Scored by the leaderboards alone: a kind of task none of
			// them scored is unrated, not another kind's score.
			baseScore = UnratedScore
		case c.Benchmarks["coding_complex"].Score != nil:
			cc := c.Benchmarks["coding_complex"]
			baseScore, scoreText, bparts = *cc.Score, cc.ScoreText(), cc.Parts
		default:
			baseScore = 75.0
		}
		bname := bm.Name
		if bname == "" {
			bname = "Public Leaderboard Aggregate"
		}

		switch c.RequiresEntitlement {
		case "":
		case "mythos":
			if !mythos(c.Harness) {
				continue
			}
		case "daybreak-blue":
			if !daybreak(c.Harness) {
				continue
			}
		default:
			continue
		}
		if c.ScopedQuota == "fable" && pool.FableWeeklyUsedPct != nil && *pool.FableWeeklyUsedPct >= 90 {
			continue
		}
		// A limit the plan puts on this model alone, as reported.
		if c.ScopedQuota != "" {
			if used, ok := pool.ModelLimitFor(c.ScopedQuota); ok && used >= scopedLimitFull {
				continue
			}
		}
		endpoint := c.engineURL
		if c.RequiresGateway {
			endpoint = in.GatewayURL
		}
		if v := probe.UnavailableModels[ModelSignalKey(c.Model, endpoint)]; v != nil && v != false {
			continue
		}
		// Reviewer floor: no free or local model reviews work that may
		// merge unattended.
		if isReview && !in.AllowFreeReviewers && (isFree || cclass == "free" || cclass == "local" || c.RequiresGateway) {
			continue
		}
		// Frontier models stay off known small edits and low/medium intake.
		if reFrontier.MatchString(c.Model) &&
			((in.Risk == "low" && in.DiffLines > 0 && in.DiffLines < 80 &&
				(tc == "research" || tc == "coding_standard" || tc == "coding_review" || tc == "webdev")) ||
				(in.Stage == "intake" && (in.Risk == "low" || in.Risk == "medium"))) {
			continue
		}
		if cclass == "api-metered" && !in.AllowMetered {
			continue
		}
		// Which CLI runs which model with which login is the user's
		// choice; AFK doesn't police it. The limits left are technical:
		// a gateway route runs on claude only, the one CLI AFK can point
		// at a gateway with the gateway's own key, and a plan login is
		// never sent to a gateway.
		if !r.launchable(c) {
			continue
		}
		// A plan model on another vendor's CLI (OpenCode with xAI, Pi
		// with ChatGPT, ...) is reachable only when that CLI is signed in
		// to the plan. That is about what can run, not about whether it
		// should.
		if !probe.signedIn(c.Harness, c.EntitlementPool) {
			continue
		}
		// A spent plan whose extra usage can still be drawn on is a
		// last resort, kept apart and used only when nothing else is left.
		extra := !keyed && pool.State == "exhausted" && in.AllowMetered && planHome[c.EntitlementPool] == c.Harness && OnExtra(pool)
		if extra {
			c.CostClass, cclass = MeteredPool, MeteredPool
		}
		if !extra && (pool.State == "exhausted" || pool.State == "offline" || pool.State == "auth_required") {
			continue
		}
		if len(only) > 0 && !only[c.Harness] {
			continue
		}
		if in.OnlyPool != "" && c.EntitlementPool != in.OnlyPool {
			continue
		}
		if contains(in.ExcludePools, c.EntitlementPool) || contains(in.ExcludePools, ownPool) {
			continue
		}
		if len(in.OnlyPools) > 0 && !contains(in.OnlyPools, c.EntitlementPool) {
			continue
		}
		if in.OnlyEngineURL != "" && c.engineURL != in.OnlyEngineURL {
			continue
		}
		if in.KeepModel != nil && !in.KeepModel(c.Model, c.CanonicalModel) {
			continue
		}
		if in.Pictures && !r.takesPictures(c) {
			continue
		}
		if c.pinOnly && !in.Pinned {
			continue
		}
		if c.RequiresGateway {
			gw := probe.gateway()
			if !gw.Online || !contains(gw.Models, c.Model) {
				continue
			}
		}
		// The GPU, unless you picked the model: a cold model too big for
		// what other programs leave isn't loaded, and a GPU other
		// programs keep busy is used only when nothing else is left.
		gpuBusy, blockWhy := false, ""
		if c.LaunchClass == LocalLaunch && !in.Pinned {
			if ms, _ := r.modelState(probe, c); ms != "warm" {
				le, _ := probe.localEngineAt(c.engineURL)
				why := probe.LocalBusy.tooBig(le.sizeOf(c.Model))
				if le.State == "sleeping" {
					why = probe.LocalBusy.tooBigToWake(le.WakeNeed)
				}
				if why != "" {
					blockWhy = c.Model + " may not fit now: " + why
				}
			}
			gpuBusy = probe.LocalBusy.Busy()
		}
		// The rules come last, so what a rule is said to have removed is
		// only ever a route that was usable without it.
		if !tally.allows(r.subjectFor(c, probe)) {
			continue
		}

		var adj float64
		var parts []ScorePart
		add := func(label string, pts float64) {
			adj += pts
			parts = append(parts, ScorePart{Label: label, Points: math.Round(pts*100) / 100})
		}
		if pool.State == "warning" && (in.Risk == "low" || in.Risk == "medium") {
			add("plan near its limit, kept for bigger work", -15)
		}
		// Headroom counts only when the plan's CLI reported it. Unknown is
		// neutral (the middle), never "full".
		headroom := 50.0
		hlabel := "plan headroom not reported, counted as half"
		if pool.HeadroomPct != nil {
			headroom = *pool.HeadroomPct
			hlabel = fmt.Sprintf("plan headroom %.0f%%", headroom)
		}
		add(hlabel, headroom*headroomWeight)
		if c.BridgedOAuth {
			add("bridged sign-in", -0.5)
		}
		if in.Light && in.Risk == "low" && tc == "coding_standard" {
			switch {
			case lightModel(c):
				add("light model on a quick task", lightPoints)
			case strongModel(c):
				add("strong model kept for bigger work", -lightPoints)
			}
		}
		var ms string
		var lt *loadtime.Estimate
		if c.LaunchClass == LocalLaunch {
			ms, lt = r.modelState(probe, c)
			if ms == "cold" && in.Light && in.Risk == "low" {
				add(coldLabel(lt), coldPoints(lt))
			}
		}
		if c.FrontierOnly && tc != "frontier_synthesis" && in.Risk != "critical" {
			add("frontier model saved for the hardest work", -6)
		}
		if c.SpecialistDomain == "security" {
			if tc == "security" {
				add("security specialist on a security task", 4)
			} else {
				add("security specialist off its field", -15)
			}
		}
		cross := reviewish && in.BuilderFamily != "" && c.ModelFamily != in.BuilderFamily
		if cross {
			add("reviews another model family's work", 6)
		}
		if (c.RequiresGateway || c.LaunchClass == LocalLaunch) && in.Risk == "low" && (tc == "research" || tc == "coding_standard") {
			add("gateway or local model on low-risk work", 6.5)
		}
		if isFree && in.Risk == "low" && (tc == "research" || tc == "coding_standard") && (in.PreferFree || subsUnderPressure) {
			add("free model on low-risk work", 14)
		}
		var rating *engine.ProjectRating
		var outRuns *int
		var outAdj *float64
		if st, ok := r.Outcomes[OutcomeKeyFor(c.Harness, c.CanonicalModel, c.Model, tc)]; ok && st.Moves() {
			n, a := st.Seen, st.Adjustment()
			outRuns, outAdj = &n, &a
			if sig := st.ProjectSignal(); sig.Counted() {
				baseline := st
				baseline.Area = engine.AreaRating{}
				baseline.ProjectSolved, baseline.ProjectPartly, baseline.ProjectWrong = 0, 0, 0
				rating = &engine.ProjectRating{Solved: st.ProjectSolved, Partly: st.ProjectPartly, Tasks: sig.Of, Points: math.Round((a-baseline.Adjustment())*100) / 100}
				if st.Area.Tasks >= MinProjectTasks {
					area := st.AreaEffect()
					rating.Area = &area
				}
			}
			// Each signal is its own part, so the Why panel lists them;
			// past the cap, one more part takes the excess back.
			sum := 0.0
			for _, sig := range st.Signals() {
				if sig.Counted() && sig.Points != 0 {
					add(sig.Label, sig.Points)
					sum += sig.Points
				}
			}
			if d := math.Round((a-sum)*100) / 100; d != 0 {
				add("your runs: capped", d)
			}
		}
		var paceAdj *float64
		if r.Pacing && pool.Pacing != nil && pool.Pacing.Adjustment != 0 {
			a := pool.Pacing.Adjustment
			paceAdj = &a
			add("plan pacing", a)
		}
		eff := math.Round((baseScore+adj)*100) / 100

		ef := in.resolveEffort(tc, c.Effort, c.SupportedEfforts)

		basis := bm.Basis
		if basis == "" {
			basis = "estimate"
		}
		if c.unrated || (c.measuredOnly && bm.Score == nil) {
			// Reported by the CLI, not in the catalog: there is no score
			// for it, and the default it ranks at is not shown as one.
			basis, bname, scoreText = BasisUnrated, "no benchmark", "none"
		} else if bm.Score == nil {
			basis = "estimate"
		} else if (basis == "measured" || basis == "inferred" || basis == "capped") && in.Now.Unix()-bm.SyncedEpoch > in.CarrySec {
			basis = "stale"
		}
		if basis == "estimate" {
			// The catalog's own figure. Its label may name a leaderboard
			// it was guessed from ("LMArena Agent #3 ..."), which reads as
			// a measured rank: it is shown as what it is.
			bname = EstimateName
		}
		sup := c.SupportedEfforts
		if sup == nil {
			sup = defaultEffort
		}
		source := "afk-benchmarks"
		var gwURL, engURL *string
		if c.LaunchClass == LocalLaunch {
			source = "afk-benchmarks+local"
			u := c.engineURL
			engURL = &u
		}
		if c.RequiresGateway {
			source = "afk-benchmarks+gateway"
			if in.GatewayURL != "" {
				u := in.GatewayURL
				gwURL = &u
			}
		}
		var spec *string
		if c.SpecialistDomain != "" {
			s := c.SpecialistDomain
			spec = &s
		}
		route := Route{
			seq:   seq,
			Stage: in.Stage, Round: in.Round, TaskClass: tc, Risk: in.Risk,
			CandidateID: c.ID, Harness: c.Harness, LaunchClass: c.LaunchClass, Model: c.Model,
			CanonicalModel: c.CanonicalModel, ModelFamily: c.ModelFamily, SpecialistDomain: spec,
			CostClass: cclass, IsFree: isFree || cclass == "free",
			Effort: ef.effort, BaseEffort: ef.base, EffortEscalated: ef.escalated, EffortReason: ef.reason,
			SupportedEfforts: sup, WindowTokens: c.WindowTokens, EntitlementPool: c.EntitlementPool,
			PoolState:   pool.State,
			PoolUsedPct: pool.UsedPct, PoolHeadroomPct: pool.HeadroomPct, PoolQuotaSource: pool.QuotaSource, PoolUsageNote: pool.UsageNote,
			BenchmarkName: bname, BenchmarkScore: baseScore, BenchmarkBasis: basis,
			BenchmarkLive:     basis == "measured" && bm.Live,
			BenchmarkSyncedAt: bm.SyncedAt, EffectiveScore: eff, CrossFamilyReview: &cross,
			RouterSource: source, GatewayURL: gwURL, LegacyGatewayURL: gwURL, AuthAlerts: alerts,
			OutcomeRuns: outRuns, OutcomeAdjustment: outAdj, ProjectRating: rating,
			Pacing: pool.Pacing, PacingAdjustment: paceAdj, ScoreParts: parts, BenchmarkParts: bparts,
		}
		if rating != nil && rating.Area != nil {
			route.TaskArea = rating.Area.Name
		}
		route.light = in.Light && in.Risk == "low" && tc == "coding_standard" && lightModel(c)
		if keyed {
			route.PoolQuotaSource, route.PoolUsageNote = SourceAPIKey, APIKeyNote(c.Harness, probe.APIKey[c.Harness])
		}
		if extra {
			route.ExtraUsage, route.IsFree = true, false
			route.PoolUsageNote = ExtraNote(c.Harness, pool.Extra)
		}
		if engURL != nil {
			le, _ := probe.localEngineAt(*engURL)
			route.EngineURL, route.Engine, route.EngineHost, route.EngineGPU, route.EngineState = engURL, le.Engine, "this PC", probe.LocalGPU, le.State
			route.ModelState = ms
			if lt != nil {
				sec := lt.Seconds
				route.LoadSeconds, route.LoadTimed = &sec, lt.N
			}
		}
		route.Reason = reasonText(route, c, pool, ef, tc, cross, in.BuilderFamily, scoreText)
		if outAdj != nil {
			st := r.Outcomes[OutcomeKeyFor(c.Harness, c.CanonicalModel, c.Model, tc)]
			var said []string
			for _, sig := range st.Signals() {
				if sig.Points != 0 {
					said = append(said, fmt.Sprintf("%s %+.1f", sig.Label, sig.Points))
				}
			}
			route.Reason += fmt.Sprintf(" (your runs: %s; %+.1f)", strings.Join(said, "; "), *outAdj)
		}
		if paceAdj != nil {
			route.Reason += fmt.Sprintf(" (pacing: %s; %+.1f)", PaceText(pool.Pacing, probe.now(), time.Local), *paceAdj)
		}
		if extra {
			lastResort = append(lastResort, route)
			continue
		}
		if blockWhy != "" {
			route.LocalPassedOver = blockWhy
			blocked = append(blocked, route)
			continue
		}
		if gpuBusy {
			route.LocalBusy = probe.LocalBusy.BusyText()
			busyLocal = append(busyLocal, route)
			continue
		}
		routes = append(routes, route)
	}
	fromBusy := false
	// A busy GPU comes before extra usage, which is paid for, and so
	// does a model that may not fit beside other programs: the engine
	// may split it with system memory, slower but running.
	if len(routes) == 0 && len(busyLocal) > 0 {
		routes, fromBusy = busyLocal, true
	}
	if len(routes) == 0 && len(blocked) > 0 {
		routes, fromBusy = blocked, true
		for i := range routes {
			routes[i].LocalBusy, routes[i].LocalPassedOver = routes[i].LocalPassedOver, ""
		}
	}
	if len(routes) == 0 {
		routes = lastResort
	}
	sortWithProjectRatings(routes)
	// Said only of local models that would have ranked above the route
	// picked (or tied with it and come first, which the sort keeps): the
	// ones that wouldn't have don't change the choice.
	var passed []string
	before := func(x, y Route) bool { return ahead(x, y) || !ahead(y, x) && x.seq < y.seq }
	note := func(rs []Route, why func(Route) string) {
		for _, x := range rs {
			if w := why(x); w != "" && (len(routes) == 0 || before(x, routes[0])) && !slices.Contains(passed, w) {
				passed = append(passed, w)
			}
		}
	}
	if !fromBusy {
		note(blocked, func(x Route) string { return x.LocalPassedOver })
		note(busyLocal, func(x Route) string { return x.LocalBusy })
	} else if routes[0].LocalBusy != "" {
		note(blocked, func(x Route) string { return x.LocalPassedOver })
	}
	if len(routes) > 0 {
		routes[0].LocalPassedOver = strings.Join(passed, "; ")
		routes[0].Rules = tally.effects()
		return routes[0]
	}
	fb := r.fallback(in, tc, len(cands), alerts, probe)
	fb.LocalPassedOver = strings.Join(passed, "; ")
	fb.Rules = tally.effects()
	return fb
}

func (r *Router) fallback(in Input, tc string, considered int, alerts []any, probe *Probe) Route {
	// In the order the probe lists them: the routable CLIs first.
	installed := []string{}
	var others []string
	for _, h := range probeOrder {
		if probe.Harnesses[h].Installed {
			installed = append(installed, h)
		}
	}
	for h, s := range probe.Harnesses {
		if h != GatewayKey && h != legacyGatewayKey && s.Installed && !contains(probeOrder, h) {
			others = append(others, h)
		}
	}
	sort.Strings(others)
	installed = append(installed, others...)
	states := map[string]string{}
	for id, p := range probe.Pools {
		states[id] = p.State
	}
	var gw *string
	if in.GatewayURL != "" {
		u := in.GatewayURL
		gw = &u
	}
	return Route{
		Stage: in.Stage, Round: in.Round, TaskClass: tc, Risk: in.Risk,
		Harness: "claude", LaunchClass: "claude-native", Model: "sonnet",
		CanonicalModel: "anthropic/claude-sonnet-5-5", ModelFamily: "anthropic",
		CostClass: "subscription", Effort: "medium", BaseEffort: "medium", EffortReason: "fallback_default",
		SupportedEfforts: defaultEffort, EntitlementPool: "anthropic-max",
		// No pool figure and no score: nothing was measured or picked.
		BenchmarkName: "Fallback Default", BenchmarkBasis: "estimate",
		RouterSource: "fallback-default", NoEligibleCandidate: true, CandidatesConsidered: &considered,
		InstalledHarnesses: &installed, PoolStates: states, GatewayURL: gw, LegacyGatewayURL: gw, AuthAlerts: alerts,
		Reason: "Fallback route (no eligible candidate matched)",
	}
}

func reasonText(rt Route, c Candidate, pool Pool, ef effortChoice, tc string, cross bool, bf, scoreText string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Selected %s/%s [%s, effort=%s", c.Harness, c.Model, c.CanonicalModel, ef.effort)
	if ef.escalated {
		fmt.Fprintf(&sb, " (%s)", ef.reason)
	}
	left := "usage unknown"
	if pool.HeadroomPct != nil {
		left = num(pool.HeadroomPct) + "% left"
	}
	fmt.Fprintf(&sb, ", cost=%s] (pool=%s [%s], benchmark=%s via %s",
		rt.CostClass, c.EntitlementPool, left, scoreText, rt.BenchmarkName)
	if c.SpecialistDomain == "security" && tc == "security" {
		sb.WriteString(", specialist cybersecurity model")
	}
	if cross {
		sb.WriteString(", cross-family blind review vs " + bf)
	}
	if pool.State == "warning" {
		sb.WriteString(", pool conservation penalty applied")
	}
	sb.WriteString(")")
	return sb.String()
}

func num(v *float64) string {
	if v == nil {
		return "null"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Compare only the candidates that survived every policy and resource
// gate. Use original order for ties, and undo only the net change after
// the learning cap. All effective scores have already been rounded to cents.
func sortWithProjectRatings(routes []Route) {
	if len(routes) < 2 {
		return
	}
	moved := false
	for i := range routes {
		if p := routes[i].ProjectRating; p != nil && (p.Points != 0 || p.Area != nil && p.Area.Points != 0) {
			moved = true
			break
		}
	}
	if !moved {
		sortRoutes(routes)
		return
	}
	var prior, withoutArea Route
	for i, r := range routes {
		general := r
		if p := r.ProjectRating; p != nil {
			r.EffectiveScore = math.Round((r.EffectiveScore-p.Points)*100) / 100
			if p.Area != nil {
				general.EffectiveScore = math.Round((general.EffectiveScore-p.Area.Points)*100) / 100
			}
		}
		if i == 0 || ahead(general, withoutArea) {
			withoutArea = general
		}
		if i == 0 || ahead(r, prior) {
			prior = r
		}
	}
	sortRoutes(routes)
	winner := &routes[0]
	switch {
	case winner.seq != withoutArea.seq:
		winner.ProjectPick = "Without area ratings, " + withoutArea.Harness + " / " + withoutArea.Model + " would lead"
		if p := withoutArea.ProjectRating; p != nil && p.Area != nil && p.Area.Points != 0 {
			winner.TaskArea = p.Area.Name
			winner.ProjectPick += " · " + p.Area.Text()
		}
	case winner.seq != prior.seq:
		winner.ProjectPick = "Without checkout weighting, " + prior.Harness + " / " + prior.Model + " would lead"
		if p := prior.ProjectRating; p != nil && p.Points != 0 {
			if p.Area != nil {
				winner.TaskArea = p.Area.Name
			}
			winner.ProjectPick += " · " + p.Text()
		}
	default:
		return
	}
	winner.Reason += ". " + winner.ProjectPick
}

// sortRoutes orders routes best first. A model with no benchmark ranks
// below every rated one: its default places it among the unrated, never
// above a measurement.
func sortRoutes(routes []Route) {
	sort.SliceStable(routes, func(i, j int) bool { return ahead(routes[i], routes[j]) })
}

// ahead reports whether route a ranks before route b.
func ahead(a, b Route) bool {
	ua := a.BenchmarkBasis == BasisUnrated && !a.light
	ub := b.BenchmarkBasis == BasisUnrated && !b.light
	if ua != ub {
		return ub
	}
	return a.EffectiveScore > b.EffectiveScore
}
