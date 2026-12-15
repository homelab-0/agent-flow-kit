package router

import (
	"context"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"

	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// ProbeEnv is everything the pool probe reads. Tests replace it.
type ProbeEnv struct {
	Home   string
	Getenv func(string) string
	Now    time.Time
	// GatewayURL is the model gateway (LiteLLM or compatible); "" for none.
	GatewayURL string
	// GatewayKey reads the gateway's key, for its model list. Nil, or ""
	// with no error, asks without a key. An error leaves the gateway down
	// with the error as its note (it names where the key is, never the
	// key).
	GatewayKey func(ctx context.Context) (string, error)
	// GatewayKind is what the gateway is (litellm, openrouter, ...), ""
	// unknown. A LiteLLM gateway, or one of unknown kind, is asked what
	// its model names are (GET /model/info).
	GatewayKind string
	// RefreshGatewayInfo bypasses cached prices before a session handoff.
	RefreshGatewayInfo bool
	// GatewayKeyRefused is told when the gateway refused the key, so a
	// kept copy is read again next time (nil: nothing to tell).
	GatewayKeyRefused func()
	// LocalURLs are where to look for inference engines on this machine
	// (none: don't look). Only loopback addresses are probed.
	LocalURLs []string
	// Stopped, when set, are the local engines that don't run now but
	// that AFK would start for a route (a server it stopped for being
	// idle, an engine it installed), given the engines that answered.
	// Their models route as cold, the engine as stopped.
	Stopped func(found []LocalEngine) []LocalEngine
	// CanWake says AFK put the vLLM server at u to sleep and wakes it for
	// a run (local.vllm_sleep). A sleeping server it can't wake isn't
	// routed to. Nil: none.
	CanWake func(u string) bool
	// WakeNeed is the GPU memory, in bytes, the vLLM server AFK put to
	// sleep at u takes back on waking (0: not known). Nil: none.
	WakeNeed func(u string) int64
	// GPUBusy reads what this machine's GPUs are doing besides the
	// local models (nil: not read). It is read while the engines are
	// probed, and kept only when one answers.
	GPUBusy func(ctx context.Context) *GPUBusy
	// GPU names this machine's GPU ("" when it can't tell); nil skips it.
	// It is asked only when a local engine answers.
	GPU func(ctx context.Context) string
	// Installed reports whether a CLI is installed and answers. Nil uses
	// the cached --version check (VerifyBinaries).
	Installed func(name string) bool
	// HTTP is used for the gateway's model list (nil: a client with
	// short timeouts).
	HTTP *http.Client
	// Live turns the gateway probe on. Off, pools come from local
	// activity and signals only.
	Live bool
	// CodexLoginMode reports how Codex is signed in, from Codex's own
	// `codex login status`: "chatgpt" (the plan), "apikey" (metered), or
	// "" when it can't tell. AFK never opens Codex's auth.json to find
	// out. Nil means unknown.
	CodexLoginMode func(ctx context.Context) string
	// SignedIn asks a CLI's own status command whether it is signed in.
	// known is false when the CLI has no such command or didn't answer;
	// what is on disk decides then. Nil asks nothing.
	SignedIn func(ctx context.Context, harness string) (signedIn, known bool)
	// Account asks an installed CLI what this account has: its plan, its
	// models and its usage (see harness.Account). Nil asks nothing, and
	// routing then knows only the catalog.
	Account func(ctx context.Context, harness string) (harness.Account, bool)
}

func (e ProbeEnv) getenv(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

func (e ProbeEnv) path(env, def string) string {
	if v := e.getenv(env); v != "" {
		return v
	}
	return filepath.Join(e.Home, def)
}

// grokAuthFile is Grok's saved login: AFK_GROK_AUTH_FILE, else
// auth.json in GROK_HOME, else ~/.grok/auth.json.
func (e ProbeEnv) grokAuthFile() string {
	if p := e.getenv("AFK_GROK_AUTH_FILE"); p != "" {
		return p
	}
	if d := e.getenv("GROK_HOME"); d != "" {
		return filepath.Join(d, "auth.json")
	}
	return filepath.Join(e.Home, ".grok", "auth.json")
}

// SignalsPath is where pool and model failure signals are kept:
// AFK_ROUTER_SIGNALS_FILE, else pool-signals.json beside AFK's config
// (statedir.CacheDir), so a test config with AFK_CONFIG keeps its own.
func (e ProbeEnv) SignalsPath() string {
	if v := e.getenv("AFK_ROUTER_SIGNALS_FILE"); v != "" {
		return v
	}
	return filepath.Join(statedir.CacheDir(e.Home, e.getenv), "pool-signals.json")
}

// probeHarnesses are the CLIs the pool probe looks for. Copilot is not
// one: it has no routing pool, and its opt-in monthly allowance shows only
// on its Usage card.
var probeHarnesses = []string{"claude", "codex", "agy", "grok", "opencode", "pi", "devin"}

// ProbePools works out the state of every subscription pool now: usage
// where the plan's own CLI reported it, no figure at all otherwise, and
// recent failure signals on top.
func ProbePools(ctx context.Context, cat *Catalog, e ProbeEnv) *Probe {
	if e.Now.IsZero() {
		e.Now = time.Now()
	}
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 4 * time.Second}
	}
	harnesses := map[string]HarnessState{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, h := range probeHarnesses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok := false
			if e.Installed != nil {
				ok = e.Installed(h)
			}
			st := HarnessState{Installed: ok}
			if ok && e.Account != nil {
				if a, asked := e.Account(ctx, h); asked {
					st.account(a)
				}
			}
			mu.Lock()
			harnesses[h] = st
			mu.Unlock()
		}()
	}
	var gw HarnessState
	var local, localNoAPI, localEmbed []LocalEngine
	var busy *GPUBusy
	var codexQ quota
	codexMode := ""
	wg.Add(4)
	go func() { defer wg.Done(); gw = probeGateway(ctx, e) }()
	go func() { defer wg.Done(); local, localNoAPI, localEmbed, busy = probeLocal(ctx, e) }()
	go func() { defer wg.Done(); codexQ = probeCodexQuota(e) }()
	go func() {
		defer wg.Done()
		// Codex is asked when it has a login file, and also when it is
		// installed without one: it can keep its login in the system's
		// keyring, and then only Codex can say how it is signed in.
		if e.CodexLoginMode != nil && (nonEmpty(codexAuthPath(e)) || (e.Installed != nil && e.Installed("codex"))) {
			codexMode = e.CodexLoginMode(ctx)
		}
	}()
	// The CLIs with a status command of their own say whether they are
	// signed in. Only a clear "no" is kept.
	signedOut := map[string]bool{}
	if e.SignedIn != nil {
		for _, h := range planHome {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if in, known := e.SignedIn(ctx, h); known && !in {
					mu.Lock()
					signedOut[h] = true
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	harnesses[GatewayKey] = gw
	gpu := ""
	if len(local) > 0 && e.GPU != nil {
		gpu = e.GPU(ctx)
	}

	// What Codex itself just reported beats what it last wrote into a
	// session file.
	// The newer of the two wins: a run since the last report writes a
	// newer figure into its session file.
	// Codex's limits on some models alone come only from its report, and
	// hold whichever reading gives the plan's figure.
	if q, ok := accountQuota(harnesses["codex"], "codex_app_server", e.Now.Unix()); ok && (!codexQ.OK || q.FetchedEpochRaw >= codexQ.FetchedEpochRaw) {
		codexQ = q
	} else {
		codexQ.ModelLimits = mergeModelLimits(codexQ.ModelLimits, q.ModelLimits)
		// Which limits the plan has is only in the report: a session
		// file's newer figure keeps that list, with any window the file
		// itself gave a figure for.
		if codexQ.OK && codexQ.Limits == nil && q.Limits != nil {
			codexQ.Limits = withFigureWindows(q.Limits, codexQ)
		}
	}

	keyed := apiKeys(e, harnesses, codexMode)
	binds := accountBindings(e, harnesses, codexMode, signedOut, keyed)

	sig := readSignals(e.SignalsPath())
	// Claude's plan usage as its last one-shot run through AFK reported it.
	claudeQ, _ := readPlanUsage(e.UsagePath(), "anthropic-max", e.Now)
	// What the vendor's usage service said, for a CLI the person turned
	// that on for. The newer reading wins over a run's.
	// The newer reading wins the plan's figure. The limits on some models
	// alone are merged: each holds until a newer reading names it again.
	vq, vok := vendorQuota(harnesses["claude"], e.Now.Unix())
	if st := harnesses["claude"]; st.UsageSource == "" {
		// Claude Code's own answer to a get_usage request: the same
		// service's figures, read on its login without AFK opening it.
		vq, vok = accountQuota(st, "claude_usage_command", e.Now.Unix())
	}
	if vok || len(vq.ModelLimits) > 0 {
		runQ := claudeQ
		if vok && (!runQ.OK || vq.FetchedEpochRaw >= runQ.FetchedEpochRaw) {
			claudeQ = vq
		} else if vok && claudeQ.OK && claudeQ.Limits == nil && vq.Limits != nil {
			// A run's newer figure names only the window it was about;
			// which limits the plan has is only in the usage service's
			// list, as for Codex above.
			claudeQ.Limits = withFigureWindows(vq.Limits, claudeQ)
		}
		claudeQ.ModelLimits = mergeModelLimits(vq.ModelLimits, runQ.ModelLimits)
	}
	// A cap over the whole plan that the CLI names (a seat's monthly
	// credit limit, a workspace stop) holds until a newer reading of it
	// or its reset: a run's newer 5-hour figure doesn't lift it.
	codexQ = withPlanCaps(codexQ, harnesses["codex"], "codex_app_server", e.Now.Unix())
	claudeQ = withPlanCaps(claudeQ, harnesses["claude"], "claude_usage_command", e.Now.Unix())
	grokQ, _ := vendorQuota(harnesses["grok"], e.Now.Unix())
	// Antigravity's own /usage figures. Its plan is split into groups of
	// models; the pool shows the fullest window of any group.
	agyQ := quota{}
	if harnesses["agy"].UsageSource == "" {
		agyQ, _ = accountQuota(harnesses["agy"], "agy_usage_command", e.Now.Unix())
	}
	// A newer login file clears a sign-in failure signal for its pool.
	openaiMt := mtime(codexAuthPath(e))
	claudeMt := mtime(claudeCredsPath(e))
	grokMt := mtime(e.grokAuthFile())

	pc := poolCalc{cat: cat, sig: sig, now: e.Now.Unix(), gatewayOn: gw.Online, harnesses: harnesses, binds: binds, signedOut: signedOut, keyed: keyed}
	pools := map[string]Pool{
		"anthropic-max":    pc.calc("anthropic-max", false, []string{"claude"}, claudeQ, claudeMt),
		"openai-plus":      pc.calc("openai-plus", false, []string{"codex"}, codexQ, openaiMt),
		"antigravity-pool": pc.calc("antigravity-pool", false, []string{"agy"}, agyQ, 0),
		"xai-grok":         pc.calc("xai-grok", false, []string{"grok", "opencode"}, grokQ, grokMt),
		"opencode-free":    pc.calc("opencode-free", false, []string{"opencode"}, quota{}, 0),
		"litellm-local":    pc.calc("litellm-local", true, []string{"claude", "opencode"}, quota{}, 0),
		LocalPool:          localPool(local),
	}

	for id, p := range pools {
		p.Pacing = pace(p, e.Now)
		// The plan's own CLI names the plan, the usage beyond it, and
		// why it has no figure when it has none.
		if hs, ok := harnesses[planHome[id]]; ok && planHome[id] != "" {
			if p.Plan == "" {
				p.Plan = hs.Plan
			}
			p.Extra = hs.Extra
			if p.UsedPct == nil && p.QuotaSource == SourceUnknown {
				p.UsageNote = hs.UsageNote
			}
			if p.QuotaSource == SourceAPIKey {
				p.UsageNote = APIKeyNote(planHome[id], keyed[planHome[id]])
			}
		}
		pools[id] = p
	}

	// What a failed run left on a CLI's API key. Codex signed in with a
	// key has a login file whose renewal clears a sign-in failure; a key
	// from a variable has none.
	keyAside := map[string]Pool{}
	for h, why := range keyed {
		var mt int64
		if h == "codex" && codexMode == "apikey" {
			mt = openaiMt
		}
		if p, ok := pc.keyedCalc(h, why, mt); ok {
			keyAside[h] = p
		}
	}

	alerts := []any{}
	ids := make([]string, 0, len(pools))
	for id := range pools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		p := pools[id]
		if p.State != "auth_required" {
			continue
		}
		feeding := pc.feeding[id]
		primary := "unknown"
		if len(feeding) > 0 {
			primary = feeding[0]
		}
		reason := "Authentication token expired or signed out"
		if p.DegradedReason != nil {
			reason = *p.DegradedReason
		}
		alerts = append(alerts, map[string]any{
			"pool": id, "pool_id": id, "harnesses": feeding, "reason": reason, "reauth_command": reauth(primary),
		})
	}
	for _, id := range ids {
		h := planHome[id]
		if h == "" || !harnesses[h].Installed || pools[id].QuotaSource != SourceSignedOut {
			continue
		}
		alerts = append(alerts, map[string]any{
			"pool": id, "pool_id": id, "harnesses": []string{h},
			"reason": h + " CLI installed on disk but not signed in", "reauth_command": reauth(h),
		})
	}

	unavailable := map[string]any{}
	for m, v := range sig.Unavailable {
		ttl := v.TTL
		if ttl == 0 {
			ttl = 3600
		}
		if e.Now.Unix()-v.UpdatedEpoch < ttl {
			unavailable[m] = v
		}
	}
	return &Probe{Schema: PoolsSchema, Harnesses: harnesses, AuthAlerts: alerts, UnavailableModels: unavailable, Pools: pools, Bindings: binds, APIKey: keyed, KeySetAside: keyAside, Local: local, LocalNoAPI: localNoAPI, LocalEmbed: localEmbed, LocalGPU: gpu, LocalBusy: busy, at: e.Now}
}

func reauth(h string) string {
	switch h {
	case "codex":
		return "codex login"
	case "claude":
		return "claude auth login"
	case "grok":
		return "grok login"
	case "agy":
		return "agy login"
	}
	return h + " login"
}

// quota is a live usage reading from a provider.
type quota struct {
	OK             bool     `json:"ok"`
	Source         string   `json:"source"`
	UsedPct        float64  `json:"used_pct"`
	FiveHourPct    *float64 `json:"five_hour_pct"`
	SevenDayPct    *float64 `json:"seven_day_pct"`
	FableWeeklyPct *float64 `json:"fable_weekly_pct"`
	// ModelLimits are the limits on some models alone the reading has.
	ModelLimits   []ModelLimit `json:"model_limits,omitempty"`
	ResetsAt      *string      `json:"resets_at"`
	ResetsAtEpoch *float64     `json:"resets_at_epoch,omitempty"`
	Window        string       `json:"window,omitempty"`
	// StandIn: the fullest window reset since the reading, and the
	// figure is the other named window's.
	StandIn bool `json:"-"`
	// When the 5-hour and the weekly figure's own windows reset, when
	// the reading says.
	FiveHourResetsEpoch *float64 `json:"five_hour_resets_at_epoch,omitempty"`
	SevenDayResetsEpoch *float64 `json:"seven_day_resets_at_epoch,omitempty"`
	// Limits are the kinds of window the CLI's account report listed
	// ("5h", "weekly", "other"), expired ones too; nil when the reading
	// isn't a full report.
	Limits          []string `json:"limits,omitempty"`
	PlanType        *string  `json:"plan_type,omitempty"`
	ExtraUsageOn    bool     `json:"extra_usage_enabled,omitempty"`
	FetchedEpochRaw int64    `json:"-"` // when the reading was taken (unix seconds), 0 unknown
}

// --- signals ---------------------------------------------------------------

type poolSignal struct {
	UsedPct        *float64 `json:"used_pct"`
	DegradedReason *string  `json:"degraded_reason"`
	DegradedKind   *string  `json:"degraded_kind"`
	UpdatedAt      *string  `json:"updated_at"`
	UpdatedEpoch   *int64   `json:"updated_epoch"`
	TTL            *int64   `json:"ttl_sec"`
	// until is when the signal stops applying (unix seconds), 0 when it
	// holds until cleared, and since when it was recorded.
	until, since int64
}

type modelSignal struct {
	Reason       string `json:"reason"`
	UpdatedAt    string `json:"updated_at"`
	UpdatedEpoch int64  `json:"updated_epoch"`
	TTL          int64  `json:"ttl_sec"`
}

type signals struct {
	Pools       map[string]poolSignal  `json:"pools"`
	Unavailable map[string]modelSignal `json:"unavailable_models"`
	// fileTime is when the signals file was last written: the time given
	// to a signal whose own timestamp can't be read.
	fileTime int64
}

// readSignals reads the signals file. A missing, truncated or hand-edited
// file means no signals; it never takes routing down.
func readSignals(path string) signals {
	var s signals
	b, err := os.ReadFile(path)
	if err != nil {
		return signals{}
	}
	// A file that doesn't decode is ignored whole: a half-read file must
	// not quarantine a model or a pool.
	if json.Unmarshal(b, &s) != nil {
		return signals{}
	}
	if fi, err := os.Stat(path); err == nil {
		s.fileTime = fi.ModTime().Unix()
	}
	return s
}

var (
	reAuthKind  = regexp.MustCompile(`401|unauthorized|revoked|invalidated oauth|refresh token|not logged in`)
	reQuotaKind = regexp.MustCompile(`429|rate_limit|rate limit|quota|out_of_credits|exhausted`)
)

// activeSignal is a pool's failure signal while it still applies: until
// its TTL runs out, and for a sign-in failure until the login is renewed.
func activeSignal(s signals, pid string, authMtime, now int64) (*poolSignal, string, bool) {
	sg, ok := s.Pools[pid]
	if !ok {
		return nil, "", false
	}
	var up *int64
	if sg.UpdatedEpoch != nil {
		up = sg.UpdatedEpoch
	} else if sg.UpdatedAt != nil {
		if t, err := time.Parse(time.RFC3339, *sg.UpdatedAt); err == nil {
			v := t.Unix()
			up = &v
		} else {
			// An unreadable timestamp is not "1970": the signal is dated
			// when the file was last written, so it still expires, and a
			// sign-in signal still clears when the login is renewed.
			v := s.fileTime
			up = &v
		}
	}
	if up == nil {
		// No time on it: it holds until someone clears it.
		kind := ""
		if sg.DegradedKind != nil {
			kind = *sg.DegradedKind
		}
		return &sg, kind, true
	}
	reason := ""
	if sg.DegradedReason != nil {
		reason = strings.ToLower(*sg.DegradedReason)
	}
	kind := "transient"
	switch {
	case sg.DegradedKind != nil:
		kind = *sg.DegradedKind
	case reAuthKind.MatchString(reason):
		kind = "auth"
	case reQuotaKind.MatchString(reason):
		kind = "quota"
	}
	var ttl int64 = 900
	switch {
	case sg.TTL != nil:
		ttl = *sg.TTL
	case kind == "auth":
		ttl = 86400
	case kind == "quota":
		ttl = 3600
	}
	if kind == "auth" && authMtime > *up {
		return nil, "", false
	}
	if now-*up >= ttl {
		return nil, "", false
	}
	sg.until, sg.since = *up+ttl, *up
	return &sg, kind, true
}

// --- pool arithmetic --------------------------------------------------------

type poolCalc struct {
	cat       *Catalog
	sig       signals
	now       int64
	gatewayOn bool
	harnesses map[string]HarnessState
	binds     map[string][]string
	signedOut map[string]bool // CLIs whose own status command says signed out
	// keyed are the CLIs whose runs are billed to an API key (apiKeys).
	keyed   map[string]string
	feeding map[string][]string
}

// Where a pool's figures come from when no CLI reported them.
const (
	// SourceUnknown: nothing reported this plan's usage, so there is no
	// figure. AFK never estimates one.
	SourceUnknown = "unknown"
	// SourceVendor: the vendor's usage service reported the figure, asked
	// with the CLI's saved login because the person turned that on
	// (harness.<name>.vendor_usage).
	SourceVendor = "vendor_usage"
	// SourceSignedOut: the plan's own CLI is installed but not signed in.
	SourceSignedOut = "unauthenticated"
	// SourceAPIKey: the plan's own CLI runs on an API key, so its runs
	// don't draw on the plan and no plan figure is theirs.
	SourceAPIKey = "api_key"
)

// signInPools are the plan pools whose own CLI AFK can tell is signed out
// from what that CLI keeps on disk, and that CLI.
var signInPools = map[string]string{"xai-grok": "grok", "antigravity-pool": "agy"}

// LoginFileIsSignIn says the CLI keeps its login only in the file AFK
// checks, so no file there is signed out (Grok, Antigravity).
func LoginFileIsSignIn(harness string) bool {
	for _, h := range signInPools {
		if h == harness {
			return true
		}
	}
	return false
}

// calc works out one pool. The used and headroom figures are set only
// from a reading the plan's own CLI reported (live); without one they are
// nil and the source says why. Nothing here is estimated.
func (pc *poolCalc) calc(pid string, local bool, defaultH []string, live quota, authMtime int64) Pool {
	meta, ok := pc.cat.Pools[pid]
	if !ok && pid == "opencode-free" {
		meta = PoolMeta{Provider: "OpenCode", CostClass: "free"}
	}
	sg, kind, active := activeSignal(pc.sig, pid, authMtime, pc.now)
	bound := pc.binds[pid]
	// Not signed in: the plan's own CLI says so, or (for a CLI with no
	// status command) it has no login on disk.
	_, signIn := signInPools[pid]
	// A CLI on an API key is not signed out of anything it needs.
	keyed := pc.keyed[planHome[pid]] != "" && planHome[pid] != ""
	unauth := !active && !keyed && len(bound) == 0 && (signIn || pc.signedOut[planHome[pid]]) && pc.harnesses[planHome[pid]].Installed

	var used *float64
	var src string
	setAside := false
	state := "available"
	switch {
	case active && (kind == "auth" || sg.UsedPct != nil):
		setAside = true
		// A failed run set this pool aside. That is a state, not a usage
		// figure: how much of the plan is used is still whatever was
		// last reported, which a failure doesn't tell.
		k := kind
		if k == "" {
			k = "manual"
		}
		src = "runtime_signal:" + k
		switch {
		case kind == "auth":
			state = "auth_required"
		case sg.UsedPct == nil || *sg.UsedPct >= 90:
			state = "exhausted"
		case *sg.UsedPct >= 75:
			state = "warning"
		}
	case unauth:
		src, state = SourceSignedOut, "offline"
	case live.OK:
		u := live.UsedPct
		used, src = &u, live.Source
		switch {
		case u >= 90:
			state = "exhausted"
		case u >= 75:
			state = "warning"
		}
	case local:
		src = "gateway_probe"
	case keyed:
		src = SourceAPIKey
	default:
		src = SourceUnknown
	}
	switch {
	case local && !pc.gatewayOn:
		state = "offline"
	case pid == "opencode-free" && !pc.harnesses["opencode"].Installed:
		state = "offline"
	}
	if pc.feeding == nil {
		pc.feeding = map[string][]string{}
	}
	if len(bound) > 0 {
		pc.feeding[pid] = bound
	} else {
		pc.feeding[pid] = defaultH
	}
	provider := meta.Provider
	if provider == "" {
		provider = pid
	}
	cc := meta.CostClass
	if cc == "" {
		cc = "subscription"
	}
	p := Pool{PoolID: pid, Provider: provider, CostClass: cc, State: state, QuotaSource: src}
	if used != nil {
		p.UsedPct, p.HeadroomPct = used, f64(100-*used)
	}
	// The reading's windows and reset time describe the pool only while the
	// reading is what the figure comes from: under a failed run's signal they
	// would contradict the state shown beside them.
	if live.OK && src == live.Source {
		p.WeeklyUsedPct, p.FiveHourUsedPct = live.SevenDayPct, live.FiveHourPct
		p.FableWeeklyUsedPct, p.ResetsAt = live.FableWeeklyPct, live.ResetsAt
		p.Window, p.LimitWindows = live.Window, live.Limits
		p.StandIn = live.StandIn
		if live.PlanType != nil {
			p.Plan = strings.TrimSpace(*live.PlanType)
		}
		if live.FetchedEpochRaw > 0 {
			p.observed = time.Unix(live.FetchedEpochRaw, 0)
			at := p.observed.UTC().Format(time.RFC3339)
			p.ObservedAt = &at
		}
	}
	// A limit on some models alone holds whatever the pool's figure comes
	// from, a failed run's signal included: it says only which models to
	// keep off.
	if live.OK || len(live.ModelLimits) > 0 {
		p.ModelLimits = append([]ModelLimit(nil), live.ModelLimits...)
		cli := PlanCLI(pid)
		for i, m := range p.ModelLimits {
			if m.UsedPct == nil || *m.UsedPct < scopedLimitFull || pc.cat == nil {
				continue
			}
			for _, c := range pc.cat.Candidates {
				if c.Harness == cli && c.ScopedQuota != "" && harness.ModelKey(c.ScopedQuota) == harness.ModelKey(m.Model) {
					p.ModelLimits[i].RoutedAround = true
				}
			}
		}
		for _, m := range live.ModelLimits {
			if harness.ModelKey(m.Model) == "fable" && m.Window == "weekly" && m.UsedPct != nil {
				p.FableWeeklyUsedPct = m.UsedPct
			}
		}
	}
	if p.ResetsAt == nil && live.OK && live.ResetsAtEpoch != nil && src == live.Source {
		r := time.Unix(int64(*live.ResetsAtEpoch), 0).UTC().Format(time.RFC3339)
		p.ResetsAt = &r
	}
	if live.OK && src == live.Source {
		stamp := func(epoch *float64) *string {
			if epoch == nil {
				return nil
			}
			r := time.Unix(int64(*epoch), 0).UTC().Format(time.RFC3339)
			return &r
		}
		p.FiveHourResetsAt, p.WeeklyResetsAt = stamp(live.FiveHourResetsEpoch), stamp(live.SevenDayResetsEpoch)
	}
	if active {
		if kind != "" {
			k := kind
			p.DegradedKind = &k
		}
		p.DegradedReason = sg.DegradedReason
	}
	if setAside && state != "available" {
		p.SetAside = true
		if sg.until > 0 {
			u := time.Unix(sg.until, 0).UTC().Format(time.RFC3339)
			p.SetAsideUntil = &u
		}
	}
	return p
}

// keyTTL is how long a sign-in failure keeps a key from a variable set
// aside. A plan's is held until its login file is renewed; a variable
// has no file to watch, so the key is tried again after an hour.
const keyTTL = 3600

// keyedCalc is what a failed run left on a CLI's API key: nothing (false)
// unless a run on the key failed in a way that sets a pool aside and
// that still holds. It carries no usage figure; a key has none.
func (pc *poolCalc) keyedCalc(h, why string, authMtime int64) (Pool, bool) {
	sg, kind, active := activeSignal(pc.sig, KeyedPool(h), authMtime, pc.now)
	if !active || !(kind == "auth" || sg.UsedPct != nil) {
		return Pool{}, false
	}
	if kind == "auth" && authMtime == 0 && sg.until > sg.since+keyTTL {
		if sg.until = sg.since + keyTTL; sg.until <= pc.now {
			return Pool{}, false
		}
	}
	state := "available"
	switch {
	case kind == "auth":
		state = "auth_required"
	case sg.UsedPct == nil || *sg.UsedPct >= 90:
		state = "exhausted"
	case *sg.UsedPct >= 75:
		state = "warning"
	}
	k := kind
	if k == "" {
		k = "manual"
	}
	p := Pool{PoolID: KeyedPool(h), Provider: h, CostClass: MeteredPool, State: state,
		QuotaSource: "runtime_signal:" + k, UsageNote: APIKeyNote(h, why), DegradedReason: sg.DegradedReason}
	if kind != "" {
		p.DegradedKind = &kind
	}
	if state != "available" {
		p.SetAside = true
		if sg.until > 0 {
			u := time.Unix(sg.until, 0).UTC().Format(time.RFC3339)
			p.SetAsideUntil = &u
		}
	}
	return p, true
}

func mtime(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.ModTime().Unix()
}

// --- account bindings -------------------------------------------------------

// accountBindings maps each pool to the CLIs signed in to it. Every check
// here looks only at whether a login file exists and is not empty: AFK
// never opens a credential file. How Codex is signed in (the ChatGPT plan
// or an API key) comes from Codex's own status command.
//
// A third-party CLI (opencode, pi) signed in with a vendor plan would share
// that plan's pool, but which plan is written only inside its credential
// file, so AFK no longer binds them to vendor pools: opencode draws on its
// own free pool, and pi on none.
func accountBindings(e ProbeEnv, h map[string]HarnessState, codexMode string, signedOut map[string]bool, keyed map[string]string) map[string][]string {
	out := map[string][]string{}
	add := func(pool, harness string) {
		if !contains(out[pool], harness) {
			out[pool] = append(out[pool], harness)
		}
	}
	// A CLI whose runs are billed to an API key draws on that, whatever
	// plan it is also signed in to.
	for name := range keyed {
		add("api-metered", name)
	}
	if keyed["claude"] == "" && !signedOut["claude"] && (exists(claudeCredsPath(e)) || isDir(claudeDir(e))) {
		add("anthropic-max", "claude")
	}
	if keyed["codex"] == "" && !signedOut["codex"] && (nonEmpty(codexAuthPath(e)) || codexMode != "") {
		// Three answers: the plan, an API key, or Codex couldn't say (slow,
		// missing or unfamiliar output). The last binds Codex to neither:
		// its sessions are counted against no pool and its plan pool shows
		// no figure, so a metered login is never taken for the plan.
		// Codex still routes; only the pool arithmetic waits for an answer.
		if codexMode == "chatgpt" {
			add("openai-plus", "codex")
		}
	}
	// Antigravity keeps its sign-in under its own folder; installed with
	// nothing there is not signed in.
	if h["agy"].Installed && dirHasEntries(filepath.Join(e.Home, ".gemini", "antigravity-cli")) {
		add("antigravity-pool", "agy")
	}
	// A saved Grok login that Grok itself says it can't use (it ran out)
	// binds nothing: the plan is offline until Grok signs in again.
	if keyed["grok"] == "" && !signedOut["grok"] && nonEmpty(e.grokAuthFile()) {
		add("xai-grok", "grok")
	}
	if h["opencode"].Installed || exists(e.path("AFK_OPENCODE_AUTH_FILE", ".local/share/opencode/auth.json")) {
		add("opencode-free", "opencode")
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// apiKeys says which CLIs' runs are billed to an API key and not to the
// plan the CLI has, and how AFK knows, in words for the person: a
// variable that CLI takes a key from is set (the manifest's
// auth.api_key_env; only whether it is set is looked at), or Codex said
// it is signed in with one. Nothing here is a guess: a CLI AFK can't
// tell this about is not in the list.
func apiKeys(e ProbeEnv, h map[string]HarnessState, codexMode string) map[string]string {
	out := map[string]string{}
	if codexMode == "apikey" {
		out["codex"] = "signed in with an API key"
	}
	for _, name := range planHome {
		if out[name] != "" || !h[name].Installed {
			continue
		}
		// Whether the CLI has a sign-in of its own saved, for a CLI
		// whose saved sign-in wins over a key (Grok, as shipped).
		saved := false
		switch name {
		case "grok":
			saved = nonEmpty(e.grokAuthFile())
		case "claude":
			saved = exists(claudeCredsPath(e))
		case "codex":
			saved = nonEmpty(codexAuthPath(e))
		}
		// Says which command reads the key when only one way of running
		// the CLI does, which is the way AFK runs a task.
		if why := harness.APIKeyReason(name, e.getenv, saved); why != "" {
			out[name] = why
		}
	}
	return out
}

// nonEmpty: a regular file bigger than an empty JSON object ("{}", which a
// CLI that signed out may leave behind). Its contents are never read.
func nonEmpty(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 4
}

func readJSONFile(path string, v any) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

func exists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// dirHasEntries: a directory with anything in it. Nothing is opened.
func dirHasEntries(p string) bool {
	ents, err := os.ReadDir(p)
	return err == nil && len(ents) > 0
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// mergeModelLimits is every limit of a and b, one per model and window:
// of two readings of the same limit, the one read later (the first on a
// tie).
func mergeModelLimits(a, b []ModelLimit) []ModelLimit {
	out := append([]ModelLimit(nil), a...)
	for _, o := range b {
		dup := false
		for i, n := range out {
			if harness.ModelKey(n.Model) == harness.ModelKey(o.Model) && n.Window == o.Window {
				dup = true
				if o.observed > n.observed {
					out[i] = o
				}
			}
		}
		if !dup {
			out = append(out, o)
		}
	}
	return out
}

// withFigureWindows is a report's list of the plan's limits, plus any
// window the newer reading q itself gave a figure for.
func withFigureWindows(limits []string, q quota) []string {
	out := append([]string(nil), limits...)
	if (q.FiveHourPct != nil || q.Window == "5h") && !contains(out, "5h") {
		out = append(out, "5h")
	}
	if (q.SevenDayPct != nil || q.Window == "weekly") && !contains(out, "weekly") {
		out = append(out, "weekly")
	}
	return out
}
