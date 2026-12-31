package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/homelab-0/agent-flow-kit/internal/assist"
	"github.com/homelab-0/agent-flow-kit/internal/benchtrial"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/harnessfiles"
	"github.com/homelab-0/agent-flow-kit/internal/instructions"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
	"github.com/homelab-0/agent-flow-kit/internal/skills"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// panelSource feeds the control panel's tabs from the engine, harness
// discovery, the run records and config.toml. Only SkillsDo changes
// anything; the other action keys run afk subcommands.
type panelSource struct {
	c *core.Core
	// discover finds the CLIs (harness.Discover; tests replace it).
	discover func(ctx context.Context) harness.Report
	// repo is the project routing uses (--repo); "" is the current
	// directory.
	repo string
}

func (s panelSource) getenv(k string) string {
	if s.c.Getenv == nil {
		return ""
	}
	return s.c.Getenv(k)
}

func newPanelSource(c *core.Core, repo string) panelSource {
	return panelSource{c: c, repo: repo, discover: func(ctx context.Context) harness.Report {
		return harness.Discover(ctx, c.Harness, harness.Options{})
	}}
}

// planPool is the plan pool each CLI's own login draws on.
var planPool = map[string]string{
	"claude": "anthropic-max", "codex": "openai-plus", "grok": "xai-grok", "agy": "antigravity-pool", "opencode": "opencode-free",
}

// mainPlans are the CLIs whose plans AFK routes on and tracks as pools;
// they come first on the Usage tab. Every other installed CLI follows.
var mainPlans = []string{"claude", "codex", "grok", "agy"}

var planName = map[string]string{
	"anthropic-max": "Claude plan", "openai-plus": "ChatGPT plan", "xai-grok": "Grok plan", "antigravity-pool": "Google plan",
}

// planLabel names a plan pool. AFK doesn't know which tier of a plan
// someone pays for, so it names the vendor's plan in general and adds the
// tier only when the CLI itself reported one.
func planLabel(pid, reported string) string {
	name := planName[pid]
	if reported == "" {
		return name
	}
	if name == "" {
		return reported
	}
	return name + " · " + reported
}

// apiKeyNote says, for a CLI whose runs are billed to an API key, what
// that means for routing and what to do about it.
func apiKeyNote(r *router.Router, name, why string, allowed bool) string {
	s := router.APIKeyNote(name, why)
	switch p, aside := r.KeySetAside(name); {
	case !allowed:
		return s + ". AFK doesn't route to its own models while pay-per-token models are off (Config), and a route you pin there still runs"
	case aside:
		s += ". A failed run set the key aside"
		if p.DegradedReason != nil && *p.DegradedReason != "" {
			s += " (" + cutNote(*p.DegradedReason, 80) + ")"
		}
		return s + ", so AFK doesn't route there for now; afk pools clear " + router.KeyedPool(name) + " takes that back"
	}
	return s + ". AFK routes to it as a pay-per-token route, and its plan's usage is not what its runs draw on"
}

// cutNote is s cut to n characters for a note.
func cutNote(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// joinNotes is the notes that say something, in order.
func joinNotes(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " · ")
}

// signInText is a CLI's sign-in state in words. "signed in" is kept for
// the CLI's own status command saying so; a login file that is merely
// there is "login on disk".
func signInText(h harness.Info) string {
	switch {
	case h.Auth == harness.AuthOK && h.AuthChecked == harness.AuthByStatus && h.AuthVia != "":
		return "signed in via " + h.AuthVia
	case h.Auth == harness.AuthOK && h.AuthChecked == harness.AuthByStatus:
		return "signed in"
	case h.Auth == harness.AuthOK && h.AuthChecked == harness.AuthByEnv:
		// A token in the environment: the CLI will use it, but nothing
		// says it still works.
		return "token in env"
	case h.Auth == harness.AuthOK:
		return "login on disk"
	case h.Auth == harness.AuthSignedOut && h.AuthExpired:
		return "login expired"
	case h.Auth == harness.AuthSignedOut && (h.AuthChecked == harness.AuthByStatus || router.LoginFileIsSignIn(h.Name)):
		return "signed out"
	case h.Auth == harness.AuthSignedOut:
		// No login file where AFK looks; the CLI may keep it elsewhere
		// (a keyring, an API key), so this isn't its word that it is out.
		return "no login on disk"
	}
	return "unknown"
}

// setAsideNote says why a failed run set a plan aside and for how long.
func setAsideNote(p router.Pool, now time.Time) string {
	why := "an error"
	if p.DegradedKind != nil {
		switch *p.DegradedKind {
		case "quota":
			why = "a rate-limit or quota error"
		case "auth":
			why = "a sign-in error"
		}
	}
	s := "set aside after a run failed with " + why
	if p.SetAsideUntil != nil {
		if t, err := time.Parse(time.RFC3339, *p.SetAsideUntil); err == nil && t.After(now) {
			s += ", for another " + shortSpan(t.Sub(now))
		}
	}
	return s + "; this is not a usage reading"
}

// shortSpan is a rough length of time: 40s, 12m, 3h.
func shortSpan(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return fmt.Sprintf("%dh", int(d/time.Hour))
}

// ClearMarks removes every failed-run mark, as afk pools clear does.
func (s panelSource) ClearMarks(context.Context) (string, error) {
	path := router.ProbeEnv{Home: s.c.Home, Getenv: s.getenv}.SignalsPath()
	removed, err := router.ClearSignals(path, nil, false)
	if err != nil {
		return "", err
	}
	if len(removed) == 0 {
		return "No failed-run mark to clear.", nil
	}
	return "Cleared " + strings.Join(removed, ", ") + ".", nil
}

func (s panelSource) Harnesses(ctx context.Context) (*tui.HarnessesView, error) {
	rep := s.discover(ctx)
	r, settings, err := s.c.Router(ctx, s.repo)
	if err != nil {
		return nil, err
	}
	v := &tui.HarnessesView{AutoDiscover: settings.AutoDiscover}
	for _, h := range rep.Harnesses {
		row := tui.HarnessRow{
			Name: h.Name, Display: h.Display, Version: h.Version, Installed: h.Installed,
			Path: h.Binary, Method: h.InstallMethod, Update: strings.Join(h.UpdateCommand, " "), Note: h.AuthNote,
		}
		if a, ok := harness.Lookup(h.Name); ok {
			row.Login, row.LoginNote = strings.Join(a.Manifest.Auth.Login, " "), a.Manifest.LoginNote
			row.Remote = a.Manifest.Auth.Remote.Offered()
		}
		if h.Problem != "" {
			row.Note = h.Problem
		}
		row.SignIn = signInText(h)
		if h.Auth == harness.AuthOK && h.AuthChecked == harness.AuthByFile && row.Note == "" {
			why := " has no status command"
			if a, ok := harness.Lookup(h.Name); ok && len(a.Manifest.Auth.Status) > 1 {
				why = "'s own check didn't confirm it"
			}
			row.Note = "a login is on disk; " + h.Name + why + ", so AFK can't confirm it still works"
		}
		// A CLI whose runs an API key pays for says so, in place of
		// anything about a plan.
		if why := r.OnAPIKey(h.Name); why != "" {
			row.SignIn = "API key"
			row.Note = joinNotes(apiKeyNote(r, h.Name, why, settings.AllowMetered), row.Note)
		}
		if a, ok := harness.Lookup(h.Name); ok && !h.Installed {
			env := s.c.Harness
			if env.OS == "" {
				env = harness.HostEnv()
			}
			row.Install = installHint(hops{env: env, look: lookOn(env)}, a)
		}
		if settings.Disabled[h.Name] {
			row.Routes = "off"
		} else {
			row.Routes, row.Models = harnessRoutes(r, h.Name)
		}
		if p, ok := r.Probe.Pools[planPool[h.Name]]; ok && h.Installed {
			row.Usage = usageText(p)
		}
		v.Rows = append(v.Rows, row)
	}
	// Installed first, in discovery's order.
	sort.SliceStable(v.Rows, func(i, j int) bool { return v.Rows[i].Installed && !v.Rows[j].Installed })
	return v, nil
}

// harnessRoutes says what a CLI can be routed to (its plan, the gateway,
// local engines) and the models it runs.
func harnessRoutes(r *router.Router, h string) (string, []string) {
	var kinds []string
	var models []string
	seen := map[string]bool{}
	gw, local := 0, 0
	for _, c := range r.AllCandidates(false) {
		if c.Harness != h {
			continue
		}
		switch {
		case c.LaunchClass == router.LocalLaunch:
			local++
			continue
		case strings.HasSuffix(c.LaunchClass, "-gateway"):
			if r.Probe.Harnesses[router.GatewayKey].Online {
				gw++
			}
			continue
		}
		if !seen[c.Model] {
			seen[c.Model] = true
			models = append(models, c.Model)
		}
	}
	switch {
	case len(models) == 0:
	case r.OnAPIKey(h) != "":
		// The CLI's own models, billed to an API key.
		kinds = append(kinds, "pay-per-token")
	case r.Probe.Pools[planPool[h]].QuotaSource == router.SourceSignedOut:
		// Its plan is there, but the CLI isn't signed in to it, so
		// nothing is routed to it until it is.
		kinds = append(kinds, "plan (offline)")
	default:
		kinds = append(kinds, "plan")
	}
	if gw > 0 {
		kinds = append(kinds, "gw")
	}
	if local > 0 {
		kinds = append(kinds, "local")
	}
	if len(models) > 4 {
		models = append(models[:4], fmt.Sprintf("+%d more", len(models)-4))
	}
	if gw > 0 {
		models = append(models, fmt.Sprintf("+%d via gateway", gw))
	}
	if local > 0 {
		models = append(models, fmt.Sprintf("+%d local", local))
	}
	if len(kinds) == 0 {
		return "—", models
	}
	return strings.Join(kinds, "+"), models
}

// usageText is a pool's headroom in words.
func usageText(p router.Pool) string {
	var parts []string
	switch {
	case p.HeadroomPct != nil:
		// A window of another length (a month, say), or one the CLI
		// didn't name: it is not called the 5-hour window.
		w := "this period"
		switch p.Window {
		case "weekly":
			w = "week"
		case "5h":
			w = "5h"
		}
		parts = append(parts, fmt.Sprintf("%s %.0f%% left", w, *p.HeadroomPct))
	case p.QuotaSource == router.SourceSignedOut:
		return "not signed in"
	case p.QuotaSource == router.SourceAPIKey:
		return "on an API key, pay-per-token"
	case p.QuotaSource == router.SourceUnknown:
		return "usage unknown"
	}
	if p.WeeklyUsedPct != nil && p.Window != "weekly" {
		parts = append(parts, fmt.Sprintf("week %.0f%% left", 100-*p.WeeklyUsedPct))
	}
	if noLimit(p.LimitWindows, "5h") {
		parts = append(parts, "no 5-hour limit")
	}
	if noLimit(p.LimitWindows, "weekly") {
		parts = append(parts, "no weekly limit")
	}
	return strings.Join(parts, " · ")
}

func (s panelSource) Benchmarks(ctx context.Context, task string) (*tui.BenchView, error) {
	return s.benchmarkInventory(ctx, task, true)
}

func scoreSources(b router.Benchmark) []string {
	var sources []string
	for _, part := range b.Parts {
		if part.Weight <= 0 {
			continue
		}
		name := part.Name
		if name == "" {
			name = part.Source
		}
		if name != "" {
			sources = append(sources, name)
		}
	}
	if len(sources) == 0 && b.Name != "" {
		name, _, _ := strings.Cut(b.Name, " #")
		sources = append(sources, name)
	}
	return sources
}

func (s panelSource) benchmarkInventory(ctx context.Context, task string, explain bool) (*tui.BenchView, error) {
	r, settings, err := s.c.Router(ctx, s.repo)
	if err != nil {
		return nil, err
	}
	stage, risk, err := router.TaskRoute(task, "balanced")
	if err != nil {
		return nil, err
	}
	tc := router.TaskClass(stage, risk, []string{"code"}, 1, 0)
	outcomes := s.c.LearningReport(runrec.Load(runrec.DirFor(s.c.Home, s.getenv), time.Now().Add(-core.OutcomeMaxAge)), s.repo).Stats
	v := &tui.BenchView{Task: task}
	trialDir := statedir.Dir(s.c.Home, s.getenv)
	names := map[string]bool{}
	// Some installed harnesses report a list even though automatic
	// selection doesn't support their plans. Include those for inspection.
	for _, h := range harness.Names() {
		if _, asked := r.Probe.Harnesses[h]; asked || settings.Disabled[h] {
			continue
		}
		if a, ok := s.c.AccountOf(ctx, settings, h); ok && a.ModelsKnown {
			r.Probe.Harnesses[h] = router.HarnessState{Installed: true, ModelsKnown: true, Models: a.Models, AskedAt: a.At}
		}
	}
	for _, c := range r.Inventory(settings.AllowMetered) {
		hs := r.Probe.Harnesses[c.Harness]
		if (!hs.Installed && c.LaunchClass != router.LocalLaunch) || settings.Disabled[c.Harness] {
			continue
		}
		via := engine.Route{Harness: c.Harness, LaunchClass: c.LaunchClass}
		cost, note := r.InventoryCost(c)
		source, price, endpoint := "catalog", "", ""
		addNote := func(s string) {
			if note != "" {
				note += " · "
			}
			note += s
		}
		label := c.Harness
		switch {
		case via.IsLocal():
			via.Engine = localEngineOf(r, c.EngineURL())
			source = "local engine · " + via.Engine
			if !hs.Installed {
				label = "direct"
				addNote("direct trial only · CLI unavailable for routing")
			}
			endpoint = engine.Route{GatewayURL: c.EngineURL()}.Redacted().GatewayURL
		case via.IsGateway():
			if !r.Probe.Harnesses[router.GatewayKey].Online {
				continue
			}
			via.GatewayKind, via.Model = gatewayKindFor(settings), c.Model
			source = "gateway · " + via.GatewayKind
		case hs.ModelsKnown:
			source = "CLI report"
			if hs.AskedAt > 0 {
				source += " " + time.Unix(hs.AskedAt, 0).UTC().Format("2006-01-02 15:04 UTC")
			}
		}
		if r.Keyed(c) {
			if _, aside := r.KeySetAside(c.Harness); aside || !settings.AllowMetered {
				continue
			}
		} else if p, ok := r.Probe.Pools[c.EntitlementPool]; ok && (p.State == "exhausted" || p.State == "offline" || p.State == "auth_required") {
			if !hs.ModelsKnown {
				continue
			}
			addNote(p.State)
		}
		if c.Harness == "opencode" && strings.HasPrefix(c.Model, "opencode/") {
			if prices := r.Probe.OpenCodePrices; prices != nil && !prices.Checked.IsZero() {
				price = "models.dev " + prices.Checked.UTC().Format("2006-01-02 15:04 UTC")
			}
			if cost == "unknown" {
				if settings.BenchSourceOn("modelsdev") {
					addNote("price unverified · run afk bench sync")
				} else {
					addNote("price unverified · models.dev disabled")
				}
			}
			if cost == "free" {
				addNote("remote · provider receives prompts")
				if c.Model == "opencode/big-pickle" {
					addNote("temporary free offer · OpenCode may use data to improve the model")
				}
			}
		}
		if settings.ZeroSpend && cost != "local" && cost != "free" {
			addNote("excluded by route.zero_spend")
		}
		bm := c.Benchmarks[tc]
		row := tui.BenchRow{Endpoint: endpoint, Model: c.Model, Harness: label, Via: []engine.Route{via}, Cost: cost, Source: source, Price: price, Note: note, Score: bm.Score, Basis: bm.Basis}
		switch {
		case bm.Score == nil:
			row.Basis = router.BasisUnrated
		case bm.Basis == "" || bm.Basis == "estimate":
			row.Basis = "estimate"
			names[router.EstimateName] = true
		default:
			row.Evidence, row.Rank, row.Parts = bm.Name, bm.Rank, bm.Parts
			row.Raw, row.Listed = bm.Value, bm.Listed
			if bm.SyncedAt != nil {
				row.Synced = *bm.SyncedAt
			}
			if (bm.Basis == "measured" || bm.Basis == "inferred" || bm.Basis == "capped") && time.Since(time.Unix(bm.SyncedEpoch, 0)) > 14*24*time.Hour {
				row.Basis = "stale"
			}
			for _, name := range scoreSources(bm) {
				names[name] = true
			}
		}
		for kind, b := range c.Benchmarks {
			if b.Score != nil && b.Basis == "measured" {
				row.Measured = append(row.Measured, kind)
			}
		}
		sort.Strings(row.Measured)
		st := outcomes[router.OutcomeKeyFor(c.Harness, c.CanonicalModel, c.Model, tc)]
		row.Solved, row.Partly, row.Wrong = st.Solved, st.Partly, st.Wrong
		row.Seen = st.Seen
		if learned := r.Outcomes[router.OutcomeKeyFor(c.Harness, c.CanonicalModel, c.Model, tc)]; learned.Moves() {
			adj := learned.Adjustment()
			row.Adjustment = &adj
			row.Seen = learned.Seen
		}
		if cost == "free" || cost == "local" {
			row.TrialBlocked = cost == "local" && !core.TrialEndpoint(c.EngineURL())
			row.Trial = benchtrial.Latest(trialDir, c.Model, cost, c.EngineURL())
		}
		row.Confidence = row.Basis
		if row.Basis == "measured" {
			row.Confidence = "single board"
			if len(scoreSources(bm)) > 1 {
				row.Confidence = "blend"
			}
		}
		v.Rows = append(v.Rows, row)
	}
	tui.SortBench(v.Rows, false, false)
	var bn []string
	for n := range names {
		bn = append(bn, n)
	}
	sort.Strings(bn)
	if len(bn) > 1 && bn[0] == router.EstimateName {
		bn = append(bn[1:], bn[0])
	}
	src := ""
	if len(bn) > 0 {
		src = bn[0]
		if len(bn) > 1 {
			src += fmt.Sprintf(" +%d more", len(bn)-1)
		}
	}
	if r.Catalog != nil && r.Catalog.UpdatedAt != "" {
		if src != "" {
			src += " · "
		}
		src += "catalog " + r.Catalog.UpdatedAt
	}
	v.Source = src
	if !explain {
		return v, nil
	}
	ex, err := s.c.Explain(ctx, engine.RouteFlags{Task: task, Repo: s.repo}, "")
	if err != nil {
		v.Problems = "effective scores: " + err.Error()
	} else {
		v.Routes = ex.ByHarness
	}
	v.Sources = benchSources(r.Catalog, settings)
	v.Learn = settings.Learn
	v.Mine = mineView(outcomes, tc, settings.Learn)
	return v, nil
}

// mineView is the Your runs view's rows for one task class: the same
// rows and cells as afk bench mine, with every signal as a column.
func mineView(stats map[router.OutcomeKey]router.OutcomeStats, tc string, learn bool) []tui.MineRow {
	var out []tui.MineRow
	for _, r := range mineRows(stats, "") {
		if r.TaskClass != tc {
			continue
		}
		row := tui.MineRow{Harness: r.Harness, Model: r.Model, Runs: r.Runs, Effect: effectText(r, learn)}
		have := map[string]router.Signal{}
		for _, sig := range r.Stats.Signals() {
			have[sig.Name] = sig
		}
		for _, c := range mineColumns {
			sig, ok := have[c.name]
			ms := tui.MineSignal{Head: c.head, Cell: "—", Label: "no run gave this signal yet"}
			if ok {
				ms = tui.MineSignal{Head: c.head, Cell: mineCell(sig), Label: sig.Label, Counted: sig.Counted(), Points: sig.Points, Min: sig.Min}
			}
			row.Signals = append(row.Signals, ms)
		}
		out = append(out, row)
	}
	return out
}

// benchSources are the places scores come from, with what each measures,
// which tasks use it, whether it is on and what the last sync said.
func benchSources(cat *router.Catalog, st core.Settings) []tui.BenchSource {
	rec := map[string]any{}
	if cat != nil && cat.SyncReceipt != nil {
		rec = cat.SyncReceipt
	}
	feed := func(k string) string {
		switch s, _ := rec[k].(string); s {
		case "":
			return "never synced"
		case "live_synced":
			return "read"
		default:
			return strings.ReplaceAll(s, "_", " ")
		}
	}
	when := ""
	if s, _ := rec["synced_at"].(string); s != "" {
		when = " · " + s
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			when = " · " + t.Local().Format("Jan 2 15:04")
		}
	}
	on := func(src string) bool { return st.BenchSourceOn(src) }
	out := []tui.BenchSource{
		{Key: "bench.sources.lmarena.enabled", ID: "lmarena", Weight: weightText(st.BenchWeights, "lmarena", []string{"coding_standard", "coding_complex", "coding_review", "architecture", "webdev", "research"}, 1), Name: "LMArena", Measures: "rank on human-vote leaderboards", UsedFor: "coding, complex, review, architecture, webdev, research",
			On: on("lmarena"), Read: true, Status: "agent " + feed("lmarena_agent") + ", webdev " + feed("lmarena_webdev") + ", text " + feed("lmarena_text") + ", coding " + feed("lmarena_coding") + when,
			About: "Coding measures preference on coding conversations. Agent informs complex builds, reviews and architecture. WebDev covers web work. Text informs research and 40% of architecture."},
		{Key: "bench.sources.modelsdev.enabled", Name: "models.dev", Measures: "context windows and OpenCode prices", UsedFor: "window fit, free models",
			On: on("modelsdev"), Read: true, Status: feed("models_dev") + when,
			About: "Context windows and OpenCode provider prices. Disabling this source stops automatic free OpenCode routing."},
		{Key: "route.learn", Name: "Your runs", Measures: "ratings, races, exits, picks", UsedFor: "every task, after a few runs",
			On: st.Learn, Read: true,
			About: "What your run records say moves that model's routes for that kind of task up or down: your ratings after runs (the strongest), the side of a race you kept and its check, the exit status, whether you launched AFK's pick from the route card or another row, and the same task sent again elsewhere. Each counts once it has a few runs; Your runs ( ] ) shows them all."},
		{Name: "Built-in estimates", Measures: "AFK's own catalog figures", UsedFor: "tasks nothing else scores",
			On: true, Read: true,
			About: "A figure shipped with AFK for a model and kind of task that no leaderboard covers. It is always marked estimate, never measured."},
	}
	srcState, _ := rec["sources"].(map[string]any)
	for _, b := range benchSourceList(st, os.Getenv) {
		key := benchEnabledKey(b)
		status := "not synced yet"
		if x, _ := srcState[b.ID].(string); x != "" {
			status = strings.ReplaceAll(x, "_", " ") + when
		} else if !b.On {
			status = "off"
		}
		if b.On && b.KeyEnv != "" && b.Key == "" && b.KeyFrom == nil {
			status = "needs your key in " + b.KeyEnv
		}
		about := b.About
		if b.KeyEnv != "" && !b.Builtin {
			about += " Its key is read from " + b.KeyEnv + "."
		}
		out = append(out, tui.BenchSource{Key: key, ID: b.ID, Name: b.Name, Measures: b.Measures, UsedFor: tasksText(b.Tasks),
			On: b.On, Read: true, Status: status, About: about, Own: !b.Builtin && b.Pack == "", Where: map[bool]string{true: "", false: sourceWhere(b)}[b.Builtin],
			Weight: weightText(st.BenchWeights, b.ID, b.Tasks, b.Weight)})
	}
	return out
}

// tasksText is a source's task kinds in their short names.
func tasksText(kinds []string) string {
	short := map[string]string{"coding_complex": "complex", "coding_standard": "standard", "coding_review": "review", "frontier_synthesis": "frontier"}
	var out []string
	for _, k := range kinds {
		if s, ok := short[k]; ok {
			k = s
		}
		out = append(out, k)
	}
	return strings.Join(out, ", ")
}

// weightText is a source's weight: one number when it is the same for
// every task, else each task's.
func weightText(w map[string]map[string]float64, id string, tasks []string, def float64) string {
	var parts []string
	same, first := true, -1.0
	for _, k := range tasks {
		v := def
		if x, ok := w[k][id]; ok {
			v = x
		}
		if first < 0 {
			first = v
		} else if v != first {
			same = false
		}
		parts = append(parts, tasksText([]string{k})+" "+strconv.FormatFloat(v, 'f', -1, 64))
	}
	if same {
		return strconv.FormatFloat(max(first, 0), 'f', -1, 64)
	}
	return strings.Join(parts, ", ")
}

// BenchDo changes a benchmark source: add <id> <url|file> [tasks], rm
// <id>, weight <id> <weight> [tasks].
func (s panelSource) BenchDo(_ context.Context, op string, args ...string) (string, error) {
	paths := config.PathsFor(s.c.Home, s.getenv)
	st, err := config.Resolve(config.Env{Home: s.c.Home, Getenv: s.getenv})
	if err != nil {
		return "", err
	}
	list := benchSourceList(st, s.getenv)
	switch op {
	case "add":
		msg, err := addBenchSource(paths, list, args)
		if err != nil {
			return "", err
		}
		// The probe's lines are for the terminal; the tab shows the gist.
		lines := strings.Split(strings.TrimSpace(msg), "\n")
		gist := lines[len(lines)-1]
		for _, l := range lines {
			if strings.Contains(l, "matched") {
				gist = strings.TrimSpace(strings.TrimSuffix(l, ":")) + ". " + gist
				break
			}
		}
		return gist, nil
	case "rm":
		if len(args) != 1 {
			return "", errors.New("name one source")
		}
		if b, found := findSource(list, args[0]); found && b.Pack != "" {
			return "", fmt.Errorf("%s comes from the pack %s; turn it off, or remove the pack in the Config tab", args[0], b.Pack)
		}
		ok, err := config.RemoveSection(paths, "bench.custom."+args[0])
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("no source of yours called %s", args[0])
		}
		return "Removed " + args[0] + ".", nil
	case "weight":
		if len(args) < 2 || len(args) > 3 {
			return "", errors.New("a weight is a number, then optionally the tasks it is for")
		}
		return setBenchWeight(paths, list, args)
	}
	return "", fmt.Errorf("unknown source action %s", op)
}

func localEngineOf(r *router.Router, u string) string {
	for _, le := range r.Probe.Local {
		if le.URL == u {
			return le.Engine
		}
	}
	return ""
}

func gatewayKindFor(s core.Settings) string {
	if name, g, ok := s.GatewayFor(s.GatewayURL); ok && name != "" {
		return g.Kind
	}
	return ""
}

func (s panelSource) Status(ctx context.Context) (*tui.StatusView, error) {
	r, settings, err := s.c.Router(ctx, s.repo)
	if err != nil {
		return nil, err
	}
	v := &tui.StatusView{Updated: time.Now()}
	recs := runrec.Load(runrec.DirFor(s.c.Home, s.getenv), time.Now().Add(-30*24*time.Hour))
	runsToday := map[string]int{}
	y, m, d := v.Updated.Date()
	for _, rec := range recs {
		if t, err := time.Parse(time.RFC3339, rec.StartedAt); err == nil && !rec.Route.IsLocal() {
			if ty, tm, td := t.In(v.Updated.Location()).Date(); ty == y && tm == m && td == d {
				runsToday[rec.Route.Harness]++
			}
		}
	}
	found := map[string]harness.Info{}
	disc := s.discover(ctx).Harnesses
	for _, h := range disc {
		found[h.Name] = h
	}
	for _, h := range mainPlans {
		if !r.Probe.Harnesses[h].Installed {
			continue
		}
		pid := planPool[h]
		p, ok := r.Probe.Pools[pid]
		if !ok {
			continue
		}
		// Sign-in is what the CLI itself (or, failing that, its login on
		// disk) says: never "ok" by default.
		row := tui.PlanRow{Harness: h, Plan: planLabel(pid, p.Plan), SignIn: "unknown"}
		if in, ok := found[h]; ok {
			row.SignIn = signInText(in)
		}
		if p.Window == "weekly" {
			row.Week = p.HeadroomPct
			if p.FiveHourUsedPct != nil {
				f := 100 - *p.FiveHourUsedPct
				row.FiveHour = &f
			}
		} else {
			// Only a figure the CLI gave for the 5-hour window goes in
			// that column: the main figure when it named that window,
			// else the window's own figure when it reported one.
			switch {
			case p.Window == "5h":
				row.FiveHour = p.HeadroomPct
			case p.FiveHourUsedPct != nil:
				f := 100 - *p.FiveHourUsedPct
				row.FiveHour = &f
			}
			if p.WeeklyUsedPct != nil {
				w := 100 - *p.WeeklyUsedPct
				row.Week = &w
			}
		}
		row.NoFiveHour, row.NoWeek = noLimit(p.LimitWindows, "5h"), noLimit(p.LimitWindows, "weekly")
		if p.SetAside {
			row.SetAside, row.Note = true, setAsideNote(p, v.Updated)
		} else if p.ObservedAt != nil && p.HeadroomPct != nil {
			if a := engine.ReadAgo(*p.ObservedAt, v.Updated); a != "" {
				row.Note = "as " + h + " reported it " + a
			}
		}
		if p.QuotaSource == router.SourceVendor && !p.SetAside {
			row.Note = "from " + vendorOf(h) + "'s usage service, with " + h + "'s saved login (you turned this on)"
		}
		if p.Window != "5h" && p.Window != "weekly" && p.HeadroomPct != nil && !p.SetAside {
			row.Note = strings.TrimPrefix(fmt.Sprintf("%.0f%% left this period · %s", *p.HeadroomPct, row.Note), " · ")
			row.Note = strings.TrimSuffix(row.Note, " · ")
		}
		switch p.QuotaSource {
		case router.SourceSignedOut:
			row.SignIn = "signed out"
			if fh := found[h]; fh.AuthExpired {
				// Its CLI has a saved login it says it can't use.
				row.SignIn = "login expired"
				row.Note = "offline: the saved login has expired; sign in again with " + harnessLogin(h) + ", and AFK routes here again"
			}
		case router.SourceUnknown:
			row.Note = h + " hasn't reported its plan usage, so AFK shows none"
			if p.UsageNote != "" {
				// The CLI's own module says why it has no figure.
				row.Note = p.UsageNote + ", so AFK shows none"
			}
		}
		// A CLI on an API key says so first. A figure its plan still
		// reports is the plan's, and stays.
		if why := r.OnAPIKey(h); why != "" {
			row.SignIn = "API key"
			row.Note = joinNotes(apiKeyNote(r, h, why, settings.AllowMetered), row.Note)
		}
		if x := extraText(p.Extra); x != "" {
			if row.Note != "" {
				row.Note += " · "
			}
			row.Note += x
			if router.OnExtra(p) {
				if settings.AllowMetered {
					row.Note += " · plan spent: used as a last resort"
				} else {
					row.Note += " · plan spent: used only with route.allow_metered on"
				}
			}
		}
		if p.ResetsAt != nil && (p.Window == "5h" || p.Window == "weekly") {
			if t, err := time.Parse(time.RFC3339, *p.ResetsAt); err == nil {
				row.Resets, row.ResetsWindow = t, p.Window
			}
		}
		row.Limits = modelLimitRows(p.ModelLimits)
		row.Limits = append(row.Limits, groupLimitRows(r.Probe.Harnesses[h].Windows, v.Updated)...)
		row.Limits = append(row.Limits, labelLimitRows(r.Probe.Harnesses[h].Windows, v.Updated)...)
		row.Pace, row.Leans = paceText(p.Pacing, v.Updated, settings.Pacing)
		row.RunsToday = runsToday[h]
		v.Plans = append(v.Plans, row)
	}
	// Every other CLI that is installed gets a card too: what it reports
	// about its plan, or that it reports nothing.
	others, out := s.otherPlans(ctx, r, settings, disc, runsToday, v.Updated)
	v.Plans = append(v.Plans, others...)
	v.SignedOut = out
	if settings.GatewayURL != "" {
		g := r.Probe.Harnesses[router.GatewayKey]
		row := &tui.GatewayRow{Name: settings.GatewayName, State: "down", Detail: redactHost(settings.GatewayURL)}
		if row.Name == "" || row.Name == "default" {
			row.Name = "gateway"
		}
		if name, cfg, ok := settings.GatewayFor(settings.GatewayURL); ok {
			row.Name, row.Kind, row.Engine, row.EngineHost = name, cfg.Kind, cfg.Engine, cfg.Host
		}
		if g.Online {
			row.State = "up"
			row.Detail += " · " + fmt.Sprintf("%d models", len(g.Models))
		} else if g.UsageNote != "" {
			row.Detail += " · " + g.UsageNote
		}
		v.Gateway = row
	}
	for _, le := range r.Probe.Local {
		where := "this PC"
		if r.Probe.LocalGPU != "" {
			where += " · " + r.Probe.LocalGPU
		}
		v.Engines = append(v.Engines, tui.EngineRow{Engine: le.Engine, State: le.State, Where: where, Models: le.Models, Embedding: le.Embedding})
	}
	for _, le := range r.Probe.LocalNoAPI {
		v.Engines = append(v.Engines, tui.EngineRow{Engine: le.Engine, Where: "this PC", Models: le.Models, NoAPI: true, Embedding: le.Embedding})
	}
	for _, le := range r.Probe.LocalEmbed {
		v.Engines = append(v.Engines, tui.EngineRow{Engine: le.Engine, State: le.State, Where: "this PC", Embedding: le.Embedding, EmbedOnly: true})
	}
	for _, rec := range recs {
		row := tui.RunRow{ID: rec.ID, Task: rec.Task, Previous: rec.Previous, Where: rec.Where, CLI: rec.Route.Harness, Model: rec.Route.Model, Effort: rec.Route.Effort, Exit: rec.Exit,
			Duration: time.Duration(rec.DurationS) * time.Second, PoolBefore: rec.PoolBefore, PoolAfter: rec.PoolAfter,
			Files: rec.FilesChanged, Commits: rec.Commits}
		row.Checkpoint = checkpointAvailable(rec)
		if rec.Route.IsLocal() && rec.Route.Engine != "" {
			row.CLI = rec.Route.Engine
		}
		if rec.Outcome != nil {
			row.Outcome = *rec.Outcome
		}
		if t, err := time.Parse(time.RFC3339, rec.StartedAt); err == nil {
			row.Started = t
		}
		// A run's changes still wait while its worktree is there; once
		// applied with --discard, or discarded, the row says nothing.
		if rec.Worktree != "" {
			if wt, err := worktree.Load(worktreeRoot(), rec.ID); err == nil {
				row.Worktree = wt.Branch
			}
		}
		v.Runs = append(v.Runs, row)
		if len(v.Runs) >= 50 {
			break
		}
	}
	return v, nil
}

// redactHost is a URL's host only (never user info or a query).
func redactHost(u string) string {
	r := engine.Route{GatewayURL: u}.Redacted()
	h := strings.TrimPrefix(strings.TrimPrefix(r.GatewayURL, "https://"), "http://")
	return strings.TrimRight(h, "/")
}

func (s panelSource) Config(ctx context.Context) (*tui.ConfigView, error) {
	paths := config.PathsFor(s.c.Home, s.getenv)
	v := &tui.ConfigView{Path: paths.Config}
	if _, err := os.Stat(paths.Config); err == nil {
		v.Exists = true
	}
	repo := s.repo
	if repo == "" {
		repo = s.c.Cwd
	}
	st, err := s.c.LoadSettings(repo)
	if err != nil {
		return nil, err
	}
	yes := map[bool]string{true: "on", false: "off"}
	add := func(k, val string) { v.Rows = append(v.Rows, [2]string{k, val}) }
	v.Edit = map[string]tui.ConfigEdit{
		"route.prefer":        {Choices: []string{"balanced", "cheap", "best"}},
		"route.failover":      {Choices: []string{"any", "same-pool", "none"}},
		"permissions.default": {Choices: []string{"read-only", "ask", "edits", "auto"}},
		"trust.repos":         {Value: strings.Join(st.TrustedDirs, ", "), Hint: "folders where yolo is allowed, separated by commas"},
	}
	for _, k := range []string{"alerts.pace", "alerts.desktop", "route.learn", "route.pacing", "route.prefer_free", "route.zero_spend", "route.allow_metered", "route.allow_free_reviewers", "bench.autosync", "discovery.auto"} {
		v.Edit[k] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	}
	add("route.prefer", st.Prefer)
	add("route.failover", st.Failover)
	add("route.learn", yes[st.Learn])
	add("route.pacing", yes[st.Pacing])
	add("route.prefer_free", yes[st.PreferFree])
	add("route.zero_spend", yes[st.ZeroSpend])
	add("route.allow_metered", yes[st.AllowMetered])
	add("route.allow_free_reviewers", yes[st.AllowFreeReviewers])
	// Route rules: each of yours field by field, the project's as they
	// are (the project's file is the project's to change), and a row to
	// add one.
	orAny := func(list []string, none string) string {
		if len(list) == 0 {
			return none
		}
		return strings.Join(list, ", ")
	}
	for _, ru := range st.Rules {
		if ru.Project {
			add(ruleProject+ru.Name, ruleSummary(ru.RouteRule))
			continue
		}
		if ru.Pack != "" {
			add(rulePack+ru.Pack+"."+ru.Name, ruleSummary(ru.RouteRule))
			continue
		}
		sec := ruleKey + ru.Name
		add(sec+".name", ruleSummary(ru.RouteRule))
		v.Edit[sec+".name"] = tui.ConfigEdit{Value: ru.Name, Hint: "the rule's name", Remove: sec}
		add(sec+".task", orAny(ru.Task, "every kind of task"))
		v.Edit[sec+".task"] = tui.ConfigEdit{Value: strings.Join(ru.Task, ", "), Hint: "kinds of task, separated by commas (" + strings.Join(config.RuleTasks, ", ") + "); empty for every kind", Remove: sec}
		repo := ru.Repo
		if repo == "" {
			repo = "anywhere"
		}
		add(sec+".repo", repo)
		v.Edit[sec+".repo"] = tui.ConfigEdit{Value: ru.Repo, Hint: "a path pattern for the repository, such as ~/work/acme/** ; empty for anywhere", Remove: sec}
		add(sec+".use", orAny(ru.Use, "not set"))
		v.Edit[sec+".use"] = tui.ConfigEdit{Value: strings.Join(ru.Use, ", "), Hint: "only these may take the task: CLIs, pools, or plan, free, local, gateway, metered", Remove: sec}
		add(sec+".never", orAny(ru.Never, "not set"))
		v.Edit[sec+".never"] = tui.ConfigEdit{Value: strings.Join(ru.Never, ", "), Hint: "these may not take the task: CLIs, pools, or plan, free, local, gateway, metered", Remove: sec}
	}
	add(ruleNew, "↵ to add one")
	// Hooks: each by its number, its event and what it runs.
	for i, h := range st.Hooks {
		sec := fmt.Sprintf("%s%d", hookKey, i+1)
		on := h.On
		if msg := h.Problem(); msg != "" {
			on += " · ignored: " + msg
		}
		add(sec+".on", on)
		v.Edit[sec+".on"] = tui.ConfigEdit{Choices: config.HookEvents, Remove: sec}
		add(sec+".run", config.JoinArgs(h.Run))
		v.Edit[sec+".run"] = tui.ConfigEdit{Value: config.JoinArgs(h.Run), Hint: "the program and its arguments, such as notify-send AFK \"{text}\"", Remove: sec}
	}
	add(hookNew, "↵ to add one")
	v.Edit[hookNew] = tui.ConfigEdit{Hint: "the event, then the program and its arguments: run.end notify-send AFK \"{text}\""}
	s.packRows(st, v, add)
	v.Edit[ruleNew] = tui.ConfigEdit{Hint: "a name for the rule, for example: client code stays on paid plans"}
	// Project instructions: the two settings, this project's state for
	// each installed CLI, and a row for each thing AFK can do about it.
	add("instructions.warn", yes[st.InstructionsWarn])
	add("instructions.commit", yes[st.InstructionsCommit])
	v.Edit["instructions.warn"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	v.Edit["instructions.commit"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	s.instructionRows(ctx, add, v.Edit)
	// Limit alerts: when AFK tells you about a plan's usage.
	al := st.Alerts
	ats := make([]string, len(al.At))
	for i, n := range al.At {
		ats[i] = strconv.Itoa(n)
	}
	atShown := "off"
	if len(ats) > 0 {
		atShown = strings.Join(ats, ", ") + " % used"
	}
	add("alerts.at", atShown)
	v.Edit["alerts.at"] = tui.ConfigEdit{Value: strings.Join(ats, ", "), Hint: "percent of a window used at which to alert, separated by commas; off for none"}
	add("alerts.pace", yes[al.Pace])
	unusedShown := "off"
	if al.Unused > 0 {
		unusedShown = fmt.Sprintf("%d %% or more", al.Unused)
	}
	add("alerts.unused", unusedShown)
	v.Edit["alerts.unused"] = tui.ConfigEdit{Value: strconv.Itoa(al.Unused), Hint: "percent projected unused at a reset that is worth an alert; 0 or off for none"}
	add("alerts.unused_within", config.FormatSpan(al.UnusedWithin))
	v.Edit["alerts.unused_within"] = tui.ConfigEdit{Value: config.FormatSpan(al.UnusedWithin), Hint: "how close to the reset, such as 6h, 90m or 1d"}
	add("alerts.desktop", yes[al.Desktop])
	// The limits on each plan's unattended runs (afk bg, afk queue).
	pl := st.PlanLimits
	add("limits.plan.shared", yes[st.SharedPlanLimits])
	v.Edit["limits.plan.shared"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	offOr := func(n int, unit string) string {
		if n == 0 {
			return "off"
		}
		return fmt.Sprintf("%d %s", n, unit)
	}
	add("limits.plan.concurrent", offOr(pl.Concurrent, "at a time"))
	v.Edit["limits.plan.concurrent"] = tui.ConfigEdit{Value: strconv.Itoa(pl.Concurrent), Hint: fmt.Sprintf("background runs on one plan at once, up to %d; 0 or off for no limit", config.MaxPlanConcurrent)}
	add("limits.plan.per_hour", offOr(pl.PerHour, "an hour"))
	v.Edit["limits.plan.per_hour"] = tui.ConfigEdit{Value: strconv.Itoa(pl.PerHour), Hint: fmt.Sprintf("background runs started on one plan in an hour, up to %d; 0 or off for no limit", config.MaxPlanPerHour)}
	add("limits.plan.reserve", offOr(pl.Reserve, "% kept for you"))
	v.Edit["limits.plan.reserve"] = tui.ConfigEdit{Value: strconv.Itoa(pl.Reserve), Hint: fmt.Sprintf("percent of each window background runs leave for you, up to %d; 0 or off for none", config.MaxPlanReserve)}
	s.hostRows(st, add, v.Edit)
	s.webRows(st, add, v.Edit)
	pilotRows(runtime.GOOS, st.Pilot, add, v.Edit)
	if runtime.GOOS == "linux" {
		add(tui.PilotInspectKey, "read-only")
		v.Edit[tui.PilotInspectKey] = tui.ConfigEdit{Action: "list windows", Confirm: "List local Linux apps and choose one window to inspect? No text or screenshots are collected."}
		add(tui.PilotStopTestKey, "temporary")
		v.Edit[tui.PilotStopTestKey] = tui.ConfigEdit{Action: "open test", Confirm: "Open the global Stop test? It asks again before requesting a shortcut."}
		add(tui.PilotTalkKey, "local first")
		v.Edit[tui.PilotTalkKey] = tui.ConfigEdit{Action: "start chat", Confirm: "Open Pilot in this terminal? You review each send and recording."}
		add(tui.PilotVoiceKey, "local CPU")
		v.Edit[tui.PilotVoiceKey] = tui.ConfigEdit{Action: "choose model", Confirm: "Choose a local speech model? A separate code is required to record."}
		add(tui.PilotWriterKey, "exact text")
		v.Edit[tui.PilotWriterKey] = tui.ConfigEdit{Action: "enter text", Confirm: "Start a temporary Writer session? Opening Writer and each action require separate approval."}
		add(tui.PilotComposeKey, "review first")
		v.Edit[tui.PilotComposeKey] = tui.ConfigEdit{Action: "choose route", Confirm: "Start a Writer draft? Review the destination and cost before sending."}
	}
	add(pilotOpenKey, "text companion")
	v.Edit[pilotOpenKey] = tui.ConfigEdit{Action: "open it", Confirm: "Open Pilot in your browser? Review each route before sending. Quit in Pilot to close it."}
	add("session.follow", yes[st.SessionFollow])
	v.Edit["session.follow"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("runs.titles", yes[st.RunTitles])
	v.Edit["runs.titles"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("session.no_compact", yes[st.SessionNoCompact])
	v.Edit["session.no_compact"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("session.rollover", st.Rollover)
	v.Edit["session.rollover"] = tui.ConfigEdit{Choices: config.Rollovers}
	add("session.rollover_at", offOr(st.RolloverAt, "% of the window"))
	v.Edit["session.rollover_at"] = tui.ConfigEdit{Value: strconv.Itoa(st.RolloverAt), Hint: fmt.Sprintf("percent of the window the CLI reported, up to %d; 0 or off to never roll over by share", config.MaxRolloverAt)}
	add("session.rollover_tokens", offOr(st.RolloverTokens, "tokens"))
	v.Edit["session.rollover_tokens"] = tui.ConfigEdit{Value: strconv.Itoa(st.RolloverTokens), Hint: "tokens the session may hold before AFK rolls over, for any CLI; 0 or off for none"}
	add("session.checkpoints", yes[st.SessionCheckpoints])
	v.Edit["session.checkpoints"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("session.rollover_summary", yes[st.RolloverSummary])
	v.Edit["session.rollover_summary"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("terminal.status", st.TerminalStatus)
	v.Edit["terminal.status"] = tui.ConfigEdit{Choices: config.TerminalStatuses}
	add("secrets.backend", st.SecretsBackend)
	v.Edit["secrets.backend"] = tui.ConfigEdit{Choices: config.SecretBackends}
	sv, op := st.SecretsVault, st.SecretsOnePassword
	add("secrets.vault.addr", orNone(sv.Addr))
	v.Edit["secrets.vault.addr"] = tui.ConfigEdit{Value: sv.Addr, Hint: "the Vault or OpenBao server, such as https://vault.example:8200 (empty uses VAULT_ADDR)"}
	add("secrets.vault.auth", cmp.Or(sv.Auth, "token"))
	v.Edit["secrets.vault.auth"] = tui.ConfigEdit{Choices: config.VaultAuths}
	add("secrets.vault.role", orNone(sv.Role))
	v.Edit["secrets.vault.role"] = tui.ConfigEdit{Value: sv.Role, Hint: "the AppRole's role_id, or the Kubernetes auth role"}
	add("secrets.vault.key", orNone(sv.Key))
	v.Edit["secrets.vault.key"] = tui.ConfigEdit{Secret: true, Hint: "paste the Vault token (or AppRole secret_id) and AFK keeps it in " + secrets.Default().Name() + ", or type where it is: keychain:NAME, cmd:..."}
	add("secrets.vault.namespace", orNone(sv.Namespace))
	v.Edit["secrets.vault.namespace"] = tui.ConfigEdit{Value: sv.Namespace, Hint: "the namespace, on Vault Enterprise or OpenBao; empty for none"}
	add("secrets.vault.mount", orNone(sv.Mount))
	v.Edit["secrets.vault.mount"] = tui.ConfigEdit{Value: sv.Mount, Hint: "where the sign-in method is mounted, when not at approle or kubernetes"}
	add("secrets.vault.ca_cert", orNone(sv.CACert))
	v.Edit["secrets.vault.ca_cert"] = tui.ConfigEdit{Value: sv.CACert, Hint: "a PEM file of the CA that signed the server's certificate, when your system doesn't trust it"}
	add("secrets.onepassword.auth", cmp.Or(op.Auth, "app"))
	v.Edit["secrets.onepassword.auth"] = tui.ConfigEdit{Choices: config.OnePasswordAuths}
	add("secrets.onepassword.connect_host", orNone(op.ConnectHost))
	v.Edit["secrets.onepassword.connect_host"] = tui.ConfigEdit{Value: op.ConnectHost, Hint: "the Connect server, such as http://op-connect:8080"}
	add("secrets.onepassword.key", orNone(op.Key))
	v.Edit["secrets.onepassword.key"] = tui.ConfigEdit{Secret: true, Hint: "paste the service account's (or Connect's) token and AFK keeps it in " + secrets.Default().Name() + ", or type where it is: keychain:NAME, cmd:..."}
	add("permissions.default", st.Mode)
	gw := "none"
	if st.GatewayURL != "" {
		gw = redactHost(st.GatewayURL)
		if st.GatewayName != "" {
			gw = st.GatewayName + " · " + gw
		}
	}
	add("gateway", gw)
	// Each gateway in config.toml, field by field, and a row to add one.
	gwNames := make([]string, 0, len(st.Gateways))
	for n := range st.Gateways {
		gwNames = append(gwNames, n)
	}
	sort.Strings(gwNames)
	for _, n := range gwNames {
		g, sec := st.Gateways[n], "gateway."+n
		orNone := func(s string) string {
			if s == "" {
				return "not set"
			}
			return s
		}
		// An address can carry a password; it is shown without one, and
		// the input then starts empty.
		shown, start := orNone(redactHost(g.URL)), g.URL
		if u, err := url.Parse(g.URL); err == nil && u.User != nil {
			start = ""
		}
		add(sec+".url", shown)
		v.Edit[sec+".url"] = tui.ConfigEdit{Value: start, Hint: "the gateway's base address, such as https://gw.example:4000", Remove: sec}
		add(sec+".key", orNone(g.Key))
		v.Edit[sec+".key"] = tui.ConfigEdit{Secret: true, Remove: sec,
			Hint: "paste the key and AFK keeps it in " + secrets.Default().Name() + ", or type where it already is: op://vault/item/field, keychain:NAME, cmd:..."}
		add(sec+".default", yes[g.Default])
		v.Edit[sec+".default"] = tui.ConfigEdit{Choices: []string{"on", "off"}, Remove: sec}
		add(sec+".kind", orNone(g.Kind))
		v.Edit[sec+".kind"] = tui.ConfigEdit{Value: g.Kind, Hint: "what it is, for the route card: litellm, openrouter, agentgateway, ...", Remove: sec}
		add(sec+".engine", orNone(g.Engine))
		v.Edit[sec+".engine"] = tui.ConfigEdit{Value: g.Engine, Hint: "what serves its models, for the route card: vllm, ollama, ...", Remove: sec}
		add(sec+".host", orNone(g.Host))
		v.Edit[sec+".host"] = tui.ConfigEdit{Value: g.Host, Hint: "where that runs, for the route card", Remove: sec}
	}
	s.gatewayModelRows(ctx, repo, add, v)
	add(gatewayNew, "↵ to add one")
	v.Edit[gatewayNew] = tui.ConfigEdit{Hint: gatewayAddHint, MaskAfterAddress: true}
	local := "off"
	if len(st.LocalURLs) > 0 {
		local = fmt.Sprintf("auto · %d addresses on this PC", len(st.LocalURLs))
	}
	add("local.engines", local)
	v.Edit["local.engines"] = tui.ConfigEdit{Choices: []string{"auto", "off"}}
	add("local.installs", map[bool]string{true: "on", false: "off"}[st.LocalInstalls])
	v.Edit["local.installs"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	idle := "off"
	if st.LocalIdle > 0 {
		idle = idleText(st.LocalIdle)
	}
	add("local.idle", idle)
	v.Edit["local.idle"] = tui.ConfigEdit{Value: idle, Hint: "how long a model AFK loaded stays after its last run: 10m, 30m, 1h, or off"}
	add("local.idle_others", map[bool]string{true: "on", false: "off"}[st.LocalIdleOthers])
	v.Edit["local.idle_others"] = tui.ConfigEdit{Choices: []string{"off", "on"}}
	add("local.start_on_route", map[bool]string{true: "on", false: "off"}[st.LocalStartOnRoute])
	v.Edit["local.start_on_route"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("local.busy_gate", map[bool]string{true: "on", false: "off"}[st.LocalBusyGate])
	v.Edit["local.busy_gate"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	add("local.vllm_sleep", map[bool]string{true: "on", false: "off"}[st.LocalVLLMSleep])
	v.Edit["local.vllm_sleep"] = tui.ConfigEdit{Choices: []string{"off", "on"}}
	if st.LocalGPU != "" {
		add("local.gpu", st.LocalGPU)
	}
	// Where the lists of local models come from; the Local tab's Sources
	// view shows the same, with catalogs of the user's own.
	for _, src := range localsources.List(st.LocalSources, statedir.CacheDir(s.c.Home, s.getenv), s.c.Home) {
		if !src.Builtin {
			continue
		}
		add(src.Setting, map[bool]string{true: "on", false: "off"}[src.On])
		v.Edit[src.Setting] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	}
	add(hfTokenKey, orNone(st.LocalSources.HuggingFaceToken))
	v.Edit[hfTokenKey] = tui.ConfigEdit{Secret: true, Hint: "paste your Hugging Face token and AFK keeps it in " + secrets.Default().Name() + ", or type where it is: op://..., keychain:NAME, env:HF_TOKEN"}
	var off []string
	for h, d := range st.Disabled {
		if d {
			off = append(off, h)
		}
	}
	sort.Strings(off)
	if len(off) > 0 {
		add("harness (off)", strings.Join(off, ", "))
	}
	// One switch per CLI whose vendor can be asked for usage. Turning it
	// on shows the warning and takes one more enter; off asks nothing.
	for _, l := range harness.VendorLookups() {
		k := "harness." + l.Harness + ".vendor_usage"
		add(k, yes[st.VendorUsage[l.Harness]])
		v.Edit[k] = tui.ConfigEdit{Choices: []string{"on", "off"}, Confirm: vendorUsageWarning(l)}
	}
	// afk serve: where it listens, and whether a call through an AFK key
	// may run a CLI on its own sign-in (on shows the warning first).
	add("serve.agent_gateway", st.ServeAgentGateway)
	v.Edit["serve.agent_gateway"] = tui.ConfigEdit{Value: st.ServeAgentGateway, Hint: "configured free OpenAI Chat gateway name for afk/agent"}
	add("serve.agent_model", st.ServeAgentModel)
	v.Edit["serve.agent_model"] = tui.ConfigEdit{Value: st.ServeAgentModel, Hint: "exact upstream model name for afk/agent"}
	add("serve.listen", st.ServeListen)
	v.Edit["serve.listen"] = tui.ConfigEdit{Value: st.ServeListen, Hint: "where afk serve listens: 127.0.0.1:8484 is this PC only, 0.0.0.0:8484 every network"}
	add("serve.plan_runs", yes[st.ServePlanRuns])
	v.Edit["serve.plan_runs"] = tui.ConfigEdit{Choices: []string{"on", "off"}, Confirm: strings.Join(serve.PlanRunsWarning(), " ")}
	add("serve.worktrees", yes[st.ServeWorktrees])
	v.Edit["serve.worktrees"] = tui.ConfigEdit{Choices: []string{"on", "off"}}
	s.assistRows(st, add, v.Edit)
	add("discovery.auto", yes[st.AutoDiscover])
	add("trust.repos", fmt.Sprintf("%d trusted", len(st.TrustedDirs)))
	add("bench.autosync", yes[st.BenchAutosync])
	for _, w := range st.Warnings {
		v.Warnings = append(v.Warnings, w.String())
	}
	return v, nil
}

// assistRows are [assist] on the Config tab: each slot's source and
// model, where its text goes, and the metered switch and cap.
func (s panelSource) assistRows(st config.Settings, add func(k, v string), edit map[string]tui.ConfigEdit) {
	a := st.Assist
	srcs := []string{"off", "local"}
	for _, n := range sortedNames(st.Gateways) {
		srcs = append(srcs, "gateway:"+n)
	}
	plans := slices.Clone(srcs)
	for _, n := range harness.Names() {
		if m, ok := harness.ManifestFor(n); ok && m.CanAnswer(true) {
			plans = append(plans, "plan:"+n)
		}
	}
	for _, sl := range []struct {
		slot, v, model string
		choices        []string
		hint           string
	}{
		{assist.Fast, a.Fast, a.FastModel, srcs, "the model the fast slot asks (as the engine or gateway lists it)"},
		{assist.Reasoning, a.Reasoning, a.ReasoningModel, plans, "the model the reasoning slot asks (for plan:<cli>, empty is the CLI's default)"},
	} {
		k := "assist." + sl.slot
		choices := sl.choices
		if !slices.Contains(choices, sl.v) {
			choices = append(slices.Clone(choices), sl.v)
		}
		add(k, sl.v)
		edit[k] = tui.ConfigEdit{Choices: choices}
		add(k+"_model", orNone(sl.model))
		edit[k+"_model"] = tui.ConfigEdit{Value: sl.model, Hint: sl.hint}
		if src, err := assist.SourceFor(a, sl.slot); err == nil && src.Kind != "off" {
			add(k+" (text goes to)", src.Where(st.Gateways))
		}
	}
	add("assist.allow_metered", map[bool]string{true: "on", false: "off"}[a.AllowMetered])
	edit["assist.allow_metered"] = tui.ConfigEdit{Choices: []string{"on", "off"}, Confirm: "On lets assist use a gateway whose cost isn't \"free\", until the tokens the gateway reports reach assist.monthly_tokens for the month (the call that crosses it can go over). That can cost money. If an answer comes back without its usage, AFK stops metered assist for the rest of the month, since it never estimates."}
	add("assist.monthly_tokens", fmt.Sprintf("%d", a.MonthlyTokens))
	edit["assist.monthly_tokens"] = tui.ConfigEdit{Value: fmt.Sprintf("%d", a.MonthlyTokens), Hint: "assist starts no new metered call once the month's reported tokens reach this (the last call can go over); 0 uses none"}
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// vendorUsageWarning is what the Config tab says before the vendor usage
// lookup is switched on for a CLI.
func vendorUsageWarning(l harness.VendorLookup) string {
	login := "the login " + l.Display + " saved on this PC"
	if l.Login != "" {
		login = l.Login
	}
	return "On lets AFK read " + login + " and ask " + l.Vendor +
		" for your plan usage, the way " + l.Display + "'s own usage screen does. " + l.Vendor +
		"'s terms may not allow another tool to use that login, so AFK asks first. " +
		"AFK only reads the login, sends it to " + l.Vendor + " alone, and never stores or renews it."
}

// gatewayModelRow is the Config tab's key for one setting of one model of
// the gateway in use: where it goes in config.toml,
// gateway.<gateway>.models."<model>".<is|cost>.
func gatewayModelRow(gw, model, field string) string {
	return "gateway." + gw + ".models.\"" + model + "\"." + field
}

// parseGatewayModelRow reads a gatewayModelRow key.
func parseGatewayModelRow(key string) (gw, model, field string, ok bool) {
	rest, ok := strings.CutPrefix(key, "gateway.")
	if !ok {
		return "", "", "", false
	}
	gw, rest, ok = strings.Cut(rest, ".models.\"")
	i := strings.LastIndex(rest, "\".")
	if !ok || i <= 0 || strings.Contains(gw, ".") {
		return "", "", "", false
	}
	return gw, rest[:i], rest[i+2:], true
}

// gatewayCostAuto is the cost choice that goes back to what the gateway
// reports.
const gatewayCostAuto = "as reported"

// gatewayModelRows are two rows per model of the gateway in use: what it
// is and what it costs. Only the gateway is asked, and only when it has a
// name in config.toml (the rows are saved there).
func (s panelSource) gatewayModelRows(ctx context.Context, repo string, add func(k, v string), v *tui.ConfigView) {
	models, gw, name, err := s.c.GatewayModels(ctx, repo)
	if err != nil || name == "" || !gw.Online {
		return
	}
	for _, m := range models {
		if strings.ContainsAny(m.Name, "\"\\") {
			// Not a name a row key can carry; afk gateway set can.
			continue
		}
		is := "unknown"
		edit := tui.ConfigEdit{Value: m.Is, Hint: "the model behind this name, such as gpt-6-astra or Qwen/Qwen3.6-27B; empty goes back to what the gateway reports"}
		switch {
		case m.Is != "":
			is = m.Is + " (" + m.IsFrom + ")"
		case m.Suggested != "":
			is = "looks like " + m.Suggested + "? ↵ ↵ to confirm"
			edit.Value = m.Suggested
		}
		key := gatewayModelRow(name, m.Name, "is")
		add(key, is)
		v.Edit[key] = edit
		cost := m.Cost
		if m.CostFrom != "" {
			cost += " (" + m.CostFrom + ")"
		}
		if m.Info != nil && m.Info.InPerMTok != nil && m.Info.OutPerMTok != nil && (*m.Info.InPerMTok > 0 || *m.Info.OutPerMTok > 0) {
			cost += fmt.Sprintf(" · $%g in / $%g out per M tokens", *m.Info.InPerMTok, *m.Info.OutPerMTok)
		}
		if !m.Routable {
			cost += " · not routed: " + m.Why
		}
		key = gatewayModelRow(name, m.Name, "cost")
		add(key, cost)
		// Unless you set the cost, "as reported" is the choice in effect,
		// so enter steps on to "free" instead of saving "as reported"
		// again.
		chosen := gatewayCostAuto
		if m.CostFrom == router.FromYou {
			chosen = m.Cost
		}
		v.Edit[key] = tui.ConfigEdit{Choices: append(append([]string(nil), router.GatewayCosts...), gatewayCostAuto), Value: chosen}
	}
}

// gatewayNew is the Config tab's row that adds a gateway.
const gatewayNew = "gateway (add)"

// The Config tab's keys for a project's instructions.
const (
	instrProject = "project instructions"
	instrCLI     = "instructions: "
	instrSync    = "instructions (sync)"
	instrLink    = "instructions (link "
	instrAdopt   = "instructions (adopt "
)

// instructionsRoot is the project the panel is about.
func (s panelSource) instructionsRoot() string {
	dir := s.repo
	if dir == "" {
		dir = s.c.Cwd
	}
	return core.InstructionsRoot(dir)
}

// instructionRows adds this project's instructions to the Config tab:
// its source, each installed CLI's state, and the fixes as rows to press
// enter on.
func (s panelSource) instructionRows(ctx context.Context, add func(k, v string), edit map[string]tui.ConfigEdit) {
	root := s.instructionsRoot()
	readers := s.c.InstructionReaders(ctx)
	st := instructions.Scan(root, readers)
	// Each row's question carries the fingerprint of the plan it describes
	// (Token). A yes brings it back, so it is a yes to that plan and to no
	// other, however often the tab was loaded again in between.
	says := func(plan []instructions.Action) string {
		var what []string
		for _, a := range plan {
			what = append(what, a.Says())
		}
		return strings.Join(what, "; ")
	}
	switch {
	case st.Source != "":
		add(instrProject, st.Source+" in "+root)
	case len(st.Files) > 0:
		add(instrProject, "no "+instructions.Source+" yet in "+root)
	default:
		add(instrProject, "no instructions file in "+root)
	}
	for _, r := range st.Rows {
		mark := ""
		if r.Starts() {
			mark = "! "
		}
		add(instrCLI+r.Harness, mark+r.Note)
	}
	if plan, err := instructions.Plan(root, readers); err == nil && len(plan) > 0 {
		add(instrSync, "↵ writes "+plan[0].Path)
		edit[instrSync] = tui.ConfigEdit{Action: "write", Token: instructions.Fingerprint(plan),
			Confirm: says(plan) + ". No file you wrote is changed."}
	}
	seen := map[string]bool{}
	for _, r := range st.Rows {
		if !r.Starts() || r.File == "" || seen[r.File] || (r.Fix != instructions.FixLink && r.Fix != instructions.FixAdopt) {
			continue
		}
		seen[r.File] = true
		if r.Fix == instructions.FixLink {
			if plan, err := instructions.PlanLink(root, r.File, readers); err == nil && len(plan) > 0 {
				k := instrLink + r.File + ")"
				add(k, "↵ adds a line that includes "+instructions.Source)
				edit[k] = tui.ConfigEdit{Action: "add the line", Token: instructions.Fingerprint(plan),
					Confirm: "You wrote " + r.File + ", so AFK asks first. " + says(plan) + "; the rest of it stays as it is."}
			}
		}
		// The Config tab never replaces a source that says something else:
		// that takes afk instructions adopt <file> --replace, typed out.
		if plan, err := instructions.PlanAdopt(root, r.File, readers, false); err == nil && len(plan) > 0 {
			k := instrAdopt + r.File + ")"
			add(k, "↵ makes it the source")
			edit[k] = tui.ConfigEdit{Action: "make it the source", Token: instructions.Fingerprint(plan),
				Confirm: "You wrote " + r.File + ", so AFK asks first. " + says(plan) + "."}
		}
	}
}

// instructionDo runs one of the instruction rows' actions: the plan the
// question described, and nothing else. shown is that plan's fingerprint,
// as the question carried it. When the project's files changed since, the
// plan is another one, and nothing is written.
func (s panelSource) instructionDo(ctx context.Context, key, shown string) (string, bool, error) {
	root := s.instructionsRoot()
	var plan []instructions.Action
	var err error
	var readers []instructions.Reader
	switch {
	case key == instrSync:
		readers = s.c.InstructionReaders(ctx)
		plan, err = instructions.Plan(root, readers)
	case strings.HasPrefix(key, instrLink):
		readers = s.c.InstructionReaders(ctx)
		plan, err = instructions.PlanLink(root, strings.TrimSuffix(strings.TrimPrefix(key, instrLink), ")"), readers)
	case strings.HasPrefix(key, instrAdopt):
		readers = s.c.InstructionReaders(ctx)
		plan, err = instructions.PlanAdopt(root, strings.TrimSuffix(strings.TrimPrefix(key, instrAdopt), ")"), readers, false)
	default:
		return "", false, nil
	}
	if errors.Is(err, instructions.ErrDiffers) {
		return "", true, fmt.Errorf("this project now has an %s that says something else; nothing was changed. Open the Config tab again to see what can be done", instructions.Source)
	}
	if err != nil {
		return "", true, err
	}
	if shown == "" || shown != instructions.Fingerprint(plan) {
		return "", true, errors.New("this project's instruction files changed since this row was shown; nothing was changed. Open the Config tab again to see what it would do now")
	}
	done, err := instructions.Apply(root, plan)
	_ = instrExclude(s.c, root, readers, done)
	var names []string
	for _, a := range done {
		names = append(names, a.Path)
	}
	switch {
	case err != nil && len(done) > 0:
		return "", true, fmt.Errorf("%w (before that, AFK wrote %s)", err, strings.Join(names, ", "))
	case err != nil:
		return "", true, err
	case len(done) == 0:
		return "nothing to change", true, nil
	}
	return "wrote " + strings.Join(names, ", "), true, nil
}

// The Config tab's keys for route rules: one row per field of each of
// your rules (route.rule.<name>.<field>), a row per project rule, and the
// row that adds one.
const (
	ruleKey     = "route.rule."
	ruleProject = "project rule."
	rulePack    = "pack rule."
	ruleNew     = "route rule (add)"
)

// The Config tab's keys for hooks: hook.<n>.on and hook.<n>.run, and
// the row that adds one.
const (
	hookKey = "hook."
	hookNew = "hook (add)"
)

// hookRow splits a hook row's key into the hook's number and the field.
func hookRow(key string) (n int, field string, ok bool) {
	rest, found := strings.CutPrefix(key, hookKey)
	num, field, cut := strings.Cut(rest, ".")
	n, err := strconv.Atoi(num)
	if !found || !cut || err != nil || n < 1 {
		return 0, "", false
	}
	return n, field, true
}

// addHook adds the hook typed on the add row: the event, then what to run.
func (s panelSource) addHook(value string) (string, error) {
	args, err := config.SplitArgs(value)
	if err != nil {
		return "", err
	}
	if len(args) < 2 {
		return "", errors.New("type the event, then the program and its arguments: run.end notify-send AFK \"{text}\"")
	}
	h := config.Hook{On: args[0], Run: args[1:]}
	if err := config.AddHook(config.PathsFor(s.c.Home, s.getenv), h); err != nil {
		return "", err
	}
	return "hook added: on " + h.On + " · afk hooks test " + h.On + " tries it", nil
}

// ruleRow splits a rule row's key into the rule's name and the field. A
// name can hold dots; the field is what follows the last one.
func ruleRow(key string) (name, field string, ok bool) {
	rest, found := strings.CutPrefix(key, ruleKey)
	i := strings.LastIndex(rest, ".")
	if !found || i <= 0 {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

var gatewayNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// gatewayAddHint is what the add-a-gateway row asks for.
const gatewayAddHint = "its address, such as https://gw.example:4000 (a name first is optional) · its key is asked for next"

// addGateway writes a new [gateway.<name>] from one typed (or pasted)
// line: [name] address [key reference]. Without a name, one is made from
// the address's host. The key reference is any form a key row takes
// (env:, file:, cmd:, op://, keychain:); a key itself is refused and
// nothing is written. The address and the key are written together.
// next is the key row when no key was given, for the panel to open.
func (s panelSource) addGateway(value string) (msg, next string, err error) {
	f := strings.Fields(value)
	at := slices.IndexFunc(f, func(x string) bool { return strings.Contains(x, "://") && !strings.HasPrefix(x, "op://") })
	if at < 0 || at > 1 {
		return "", "", fmt.Errorf("type the gateway's address, for example: https://gw.example:4000 env:GW_KEY (a name first is optional)%w", hidden)
	}
	addr := f[at]
	// An address with user info may carry a password: whatever is wrong
	// with it, the line isn't shown again.
	if strings.Contains(addr, "@") {
		return "", "", fmt.Errorf("leave the password out of the address; give where the key is after it instead (env:NAME, op://..., ...)%w", hidden)
	}
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", fmt.Errorf("the address must start with http:// or https://%w", hidden)
	}
	// The reference is kept as typed after the address, so spaces in a
	// path or a command's arguments stay as they are.
	key := ""
	if i := strings.Index(value, addr); i >= 0 {
		key = strings.TrimSpace(value[i+len(addr):])
	}
	// A key pasted after the address is kept in AFK's secret store, and
	// the gateway gets its reference.
	rawKey := ""
	if key != "" {
		if _, err := config.ParseSecretRef(key); err != nil {
			if !errors.Is(err, config.ErrNotReference) {
				return "", "", fmt.Errorf("the key %w%w", err, hidden)
			}
			if strings.ContainsAny(key, " \t") {
				return "", "", fmt.Errorf("after the address comes the key, or where it is (op://..., keychain:NAME); that has spaces in it%w", hidden)
			}
			rawKey = key
		}
	}
	paths := config.PathsFor(s.c.Home, s.getenv)
	taken := map[string]bool{}
	if cf, err := config.Load(paths.Config); err == nil && cf.Exists {
		for n := range cf.Config.Gateway {
			taken[n] = true
		}
	}
	var name string
	if at == 1 {
		name = f[0]
		if looksLikeKey(name) {
			return "", "", fmt.Errorf("the word before the address looks like a key, not a name; give where the key is after the address instead%w", hidden)
		}
		if !gatewayNameRE.MatchString(name) {
			return "", "", fmt.Errorf("a gateway name is lower-case letters, digits, - or _%w", hidden)
		}
		if taken[name] {
			err := fmt.Errorf("there is already a gateway called %s; change its rows instead", name)
			if rawKey != "" {
				// The line holds a key: it isn't put back on the screen. A
				// line with only an address and a reference is, to fix.
				err = fmt.Errorf("%v%w", err, hidden)
			}
			return "", "", err
		}
	} else {
		name = gatewayName(u.Hostname(), taken)
	}
	sec := "gateway." + name
	var stored *secrets.Store
	if rawKey != "" {
		stored = s.secretStore()
		ctx, cancel := context.WithTimeout(context.Background(), secrets.Timeout)
		defer cancel()
		// Create checks and writes under the store's lock: a key already
		// stored under the name (or one another afk stores meanwhile) is
		// never replaced.
		if err := stored.Create(ctx, sec, rawKey); errors.Is(err, secrets.ErrExists) {
			return "", "", fmt.Errorf("AFK already has a key stored as %s; give the gateway another name, or afk secret rm %s first%w", sec, sec, hidden)
		} else if err != nil && !errors.Is(err, secrets.ErrUnlisted) {
			return "", "", fmt.Errorf("the key couldn't be stored, so nothing was saved: %v%w", err, hidden)
		}
		key = "afk:" + sec
	}
	kv := [][2]string{{sec + ".url", addr}}
	if key != "" {
		kv = append(kv, [2]string{sec + ".key", key})
	}
	if _, err := config.SetKeys(paths, kv, false); err != nil {
		if stored != nil {
			// Only the value this add stored is taken back.
			ctx, cancel := context.WithTimeout(context.Background(), secrets.Timeout)
			defer cancel()
			_, _ = stored.DeleteIf(ctx, sec, rawKey)
		}
		if rawKey != "" {
			return "", "", fmt.Errorf("%v%w", err, hidden)
		}
		return "", "", err
	}
	if stored != nil {
		return "gateway \"" + name + "\" added · its key is in " + stored.B.Name() + " (afk:" + sec + ")", "", nil
	}
	if key != "" {
		return "gateway \"" + name + "\" added, with its key from " + key, "", nil
	}
	return "gateway \"" + name + "\" added · now paste its key and AFK keeps it in " + secrets.Default().Name() + ". esc if it needs none", sec + ".key", nil
}

// secretStore is AFK's own secret store, with its index in the state
// folder.
func (s panelSource) secretStore() *secrets.Store {
	return secrets.Open(statedir.Dir(s.c.Home, s.getenv))
}

// gatewayKeyRow is the gateway a gateway.<name>.key row belongs to.
func gatewayKeyRow(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, "gateway.")
	name, found := strings.CutSuffix(rest, ".key")
	if !ok || !found || name == "" || strings.Contains(name, ".") {
		return "", false
	}
	return name, true
}

// keyRowStoreName is the name a key pasted into a key row is stored
// under: gateway.<name> for a gateway, vault and onepassword for the
// tokens AFK signs in to them with.
func keyRowStoreName(key string) (string, bool) {
	if g, ok := gatewayKeyRow(key); ok {
		return "gateway." + g, true
	}
	switch key {
	case hfTokenKey:
		return hfTokenName, true
	case "secrets.vault.key":
		return "vault", true
	case "secrets.onepassword.key":
		return "onepassword", true
	}
	return "", false
}

// storeGatewayKey keeps a key pasted into a gateway's key row in AFK's
// secret store and points the row at it. The key is never written to
// config.toml, shown again, or put in a message.
func (s panelSource) storeGatewayKey(ctx context.Context, key, name, value string) (string, error) {
	if secrets.ValidName(name) != nil {
		return "", fmt.Errorf("this gateway's name can't name a stored key (lower-case letters, digits, - and _ only); give where the key is instead (op://..., keychain:NAME)%w", hidden)
	}
	// A paste of two lines, or of NAME=key, arrives with spaces in it.
	if strings.ContainsAny(strings.TrimSpace(value), " \t") {
		return "", fmt.Errorf("that has spaces in it, so it isn't one key; paste just the key%w", hidden)
	}
	st := s.secretStore()
	ctx, cancel := context.WithTimeout(ctx, secrets.Timeout)
	defer cancel()
	if err := st.Set(ctx, name, value); err != nil && !errors.Is(err, secrets.ErrUnlisted) {
		return "", fmt.Errorf("the key couldn't be stored: %v%w", err, hidden)
	}
	if _, err := config.SetKey(config.PathsFor(s.c.Home, s.getenv), key, "afk:"+name, false); err != nil {
		return "", fmt.Errorf("the key is stored, but %s wasn't saved: %v", key, err)
	}
	return key + " · the key is in " + secrets.NameOf(st.B, name) + "; config.toml holds only afk:" + name, nil
}

// hidden marks an add-a-gateway refusal whose line may hold a key, so the
// panel doesn't show the line again. It adds nothing to the message.
var hidden = quietErr{tui.ErrClearInput}

type quietErr struct{ error }

func (quietErr) Error() string   { return "" }
func (q quietErr) Unwrap() error { return q.error }

// looksLikeKey is a word that is more likely a pasted key than a name: a
// key prefix (sk-, sk_), or a long run of letters and digits with no
// separator, as keys are and names (litellm-prod-2024-eu1) aren't.
func looksLikeKey(s string) bool {
	l := strings.ToLower(s)
	if strings.HasPrefix(l, "sk-") || strings.HasPrefix(l, "sk_") {
		return true
	}
	letters, digits := 0, 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			letters++
		default:
			return false
		}
	}
	return len(s) >= 20 && digits >= 4 && letters >= 4
}

// gatewayName makes a gateway's name from its host: the first label of a
// name (litellm.example.org is litellm), else "gateway"; a name already
// used gets -2, -3, ...
func gatewayName(host string, taken map[string]bool) string {
	base := "gateway"
	if net.ParseIP(host) == nil {
		label, _, _ := strings.Cut(strings.ToLower(host), ".")
		label = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				return r
			}
			return '-'
		}, label)
		label = strings.Trim(label, "-_")
		if len(label) > 24 {
			label = label[:24]
		}
		if gatewayNameRE.MatchString(label) {
			base = label
		}
	}
	name := base
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// ConfigRemove takes a gateway out of config.toml.
func (s panelSource) ConfigRemove(_ context.Context, section string) (string, error) {
	if msg, ok, err := s.packRemove(section); ok {
		return msg, err
	}
	if r, ok := pilotHotkey(config.Pilot{}, section); ok {
		_, err := config.SetKey(config.PathsFor(s.c.Home, s.getenv), section, "", false)
		return r.Title + " has no key now", err
	}
	if name, ok := strings.CutPrefix(section, ruleKey); ok {
		removed, err := config.RemoveRule(config.PathsFor(s.c.Home, s.getenv), name)
		if err != nil {
			return "", err
		}
		if !removed {
			return "config.toml has no rule called " + name, nil
		}
		return "rule \"" + name + "\" removed from config.toml", nil
	}
	if num, ok := strings.CutPrefix(section, hookKey); ok {
		n, err := strconv.Atoi(num)
		if err != nil {
			return "", fmt.Errorf("%s can't be removed here", section)
		}
		removed, err := config.RemoveHook(config.PathsFor(s.c.Home, s.getenv), n)
		if err != nil {
			return "", err
		}
		if !removed {
			return fmt.Sprintf("config.toml has no hook %d", n), nil
		}
		return fmt.Sprintf("hook %d removed from config.toml", n), nil
	}
	if !strings.HasPrefix(section, "gateway.") || strings.Count(section, ".") != 1 {
		return "", fmt.Errorf("%s can't be removed here", section)
	}
	paths := config.PathsFor(s.c.Home, s.getenv)
	// A key AFK stored for this gateway goes with it: the one its key row
	// points at, or one stored under its name (gateway.<name>, which is
	// the gateway's by name) before the row was changed to another kind of
	// reference, listed or not.
	ownKey := false
	if cf, err := config.Load(paths.Config); err == nil && cf.Exists {
		ownKey = cf.Config.Gateway[strings.TrimPrefix(section, "gateway.")].Key == "afk:"+section
	}
	ok, err := config.RemoveSection(paths, section)
	if err != nil {
		return "", err
	}
	if !ok {
		return section + " is not in config.toml", nil
	}
	msg := section + " removed from config.toml"
	if ownKey && len(secretUsers(paths, section)) > 0 {
		msg += "; its stored key is kept, since " + strings.Join(secretUsers(paths, section), ", ") + " still uses it"
	} else if len(secretUsers(paths, section)) == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), secrets.Timeout)
		defer cancel()
		had, err := s.secretStore().Delete(ctx, section)
		switch {
		case err != nil && ownKey:
			msg += ", but its stored key couldn't be deleted (" + err.Error() + "); afk secret rm " + section + " tries again"
		case err != nil:
			msg += "; AFK couldn't check for a key stored as " + section + " (" + err.Error() + "); afk secret rm " + section + " removes one if there is"
		case err == nil && had:
			msg += ", and its key from AFK's secret store"
		}
	}
	return msg, nil
}

// ConfigSetNext is ConfigSet, and the row to fill in next: a gateway
// added without its key opens its key row.
func (s panelSource) ConfigSetNext(ctx context.Context, key, value string) (string, string, error) {
	if key == gatewayNew {
		return s.addGateway(value)
	}
	msg, err := s.ConfigSet(ctx, key, value)
	return msg, "", err
}

// ConfigSet writes one setting to the user's config.toml, as afk config
// set does: the file's comments and order are kept, and the value is
// checked before anything is written.
func (s panelSource) ConfigSet(ctx context.Context, key, value string) (string, error) {
	if key == gatewayNew {
		msg, _, err := s.addGateway(value)
		return msg, err
	}
	if key == hostServiceKey {
		return s.setHostService(value)
	}
	if key == pilotOpenKey {
		return openPilot(ctx)
	}
	if key == webOpenKey {
		return s.openWeb(ctx)
	}
	if msg, ok, err := s.instructionDo(ctx, key, value); ok {
		return msg, err
	}
	if msg, ok, err := s.packSet(ctx, key, value); ok {
		return msg, err
	}
	if gw, model, field, ok := parseGatewayModelRow(key); ok {
		if field == "cost" && value == gatewayCostAuto {
			value = ""
		}
		if err := config.SetGatewayModel(config.PathsFor(s.c.Home, s.getenv), gw, model, field, value); err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return model + "'s " + gatewayFieldNoun(field) + " is back to what the gateway reports", nil
		}
		return model + ": " + field + " = " + strings.TrimSpace(value) + " · saved", nil
	}
	if key == ruleNew {
		name := strings.TrimSpace(value)
		if err := config.AddRule(config.PathsFor(s.c.Home, s.getenv), config.RouteRule{Name: name}); err != nil {
			return "", err
		}
		return "rule \"" + name + "\" added · it does nothing until you set who it uses or never uses", nil
	}
	if key == hookNew {
		return s.addHook(value)
	}
	if n, field, ok := hookRow(key); ok {
		if err := config.SetHook(config.PathsFor(s.c.Home, s.getenv), n, field, value); err != nil {
			return "", err
		}
		return fmt.Sprintf("hook %d: %s saved", n, field), nil
	}
	if name, ok := keyRowStoreName(key); ok && value != "" {
		if _, err := config.ParseSecretRef(value); errors.Is(err, config.ErrNotReference) {
			if key == hfTokenKey {
				// The same reference now holds another token.
				defer hfTokenForget()
			}
			return s.storeGatewayKey(ctx, key, name, value)
		}
	}
	if name, field, ok := ruleRow(key); ok {
		if err := config.SetRuleField(config.PathsFor(s.c.Home, s.getenv), name, field, value); err != nil {
			return "", err
		}
		return "rule \"" + name + "\": " + field + " saved", nil
	}
	raw := value
	if config.KeyType(key) == "bool" {
		switch value {
		case "on":
			raw = "true"
		case "off":
			raw = "false"
		}
	}
	switch key {
	case "alerts.at":
		raw = strings.ReplaceAll(raw, "%", "")
	case "alerts.unused", "limits.plan.concurrent", "limits.plan.per_hour", "limits.plan.reserve", "session.rollover_at", "session.rollover_tokens":
		if raw = strings.TrimSpace(strings.ReplaceAll(raw, "%", "")); raw == "off" {
			raw = "0"
		}
	}
	if key == "trust.repos" {
		// The same checks as afk trust add, for each folder that wasn't
		// already trusted: it must exist, be a repository or hold some,
		// and be below home. Entries already saved are kept as they are.
		v, err := s.trustReposValue(raw)
		if err != nil {
			return "", err
		}
		raw = v
	}
	if strings.HasPrefix(key, "harness.") && strings.HasSuffix(key, ".vendor_usage") {
		h := strings.TrimSuffix(strings.TrimPrefix(key, "harness."), ".vendor_usage")
		if !harness.HasVendorLookup(h) {
			return "", fmt.Errorf("AFK has no vendor usage lookup for %s", h)
		}
		if raw != "true" && raw != "false" {
			return "", errors.New("on or off")
		}
	}
	paths := config.PathsFor(s.c.Home, s.getenv)
	raw, err := pilotHotkeyValue(paths, key, raw)
	if err != nil {
		return "", err
	}
	if _, err := config.SetKey(paths, key, raw, false); err != nil {
		return "", err
	}
	if r, ok := pilotHotkey(config.Pilot{}, key); ok && raw != "" {
		return r.Title + ": " + r.Label(raw) + " · saved", nil
	}
	msg := key + " = " + value + " · saved"
	// The tab shows the setting in effect. When something else still
	// decides it, say so instead of leaving the row looking unchanged.
	repo := s.repo
	if repo == "" {
		repo = s.c.Cwd
	}
	if st, err := s.c.LoadSettings(repo); err == nil {
		eff := map[string]string{"route.prefer": st.Prefer, "route.failover": st.Failover, "permissions.default": st.Mode}
		if now, ok := eff[key]; ok && now != value {
			msg += ", but " + now + " is still in effect here (an AFK_* variable or this project's .afk/config.json decides it)"
		}
	}
	if key == "local.engines" && value != "off" && s.getenv("AFK_LOCAL_ENGINES") == "off" {
		msg += ", but AFK_LOCAL_ENGINES=off still turns them off here"
	}
	if key == "local.installs" && value != "off" && s.getenv("AFK_LOCAL_INSTALLS") == "off" {
		msg += ", but AFK_LOCAL_INSTALLS=off still turns them off here"
	}
	return msg, nil
}

// trustReposValue checks a comma-separated trust.repos value from the
// Config tab the way afk trust add checks one folder, and returns it with
// each new folder replaced by what afk trust add would save (the
// repository root for a folder inside one).
func (s panelSource) trustReposValue(raw string) (string, error) {
	repo := s.repo
	if repo == "" {
		repo = s.c.Cwd
	}
	saved := map[string]bool{}
	if st, err := s.c.LoadSettings(repo); err == nil {
		for _, t := range st.TrustedDirs {
			saved[t] = true
		}
	}
	var out []string
	for _, e := range strings.Split(raw, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if saved[e] {
			out = append(out, e)
			continue
		}
		d, _, err := config.CheckTrustable(s.c.Home, e)
		if err != nil {
			return "", err
		}
		// The row is saved as a comma-separated list: a folder whose
		// real path has a comma would be split into two others.
		if strings.Contains(d, ",") {
			return "", fmt.Errorf("%s has a comma in its path, which the Trusted folders row can't hold; use afk trust add", d)
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return strings.Join(out, ", "), nil
}

// Ran is told the afk command the panel just ran in the terminal: one
// that stored or forgot the Hugging Face token did so in its own
// process, so the copy kept here is dropped.
func (s panelSource) Ran(cmd string) {
	if strings.HasPrefix(cmd, "afk local sources token") {
		hfTokenForget()
	}
}

func (s panelSource) Command(args ...string) []string {
	exe, err := os.Executable()
	if err != nil {
		exe = "afk"
	}
	return append([]string{exe}, args...)
}

const statusHelp = `Usage: afk status [--tab harnesses|bench|skills|mcp|usage|config|api|local]

Opens AFK's control panel full screen on the Usage tab (or the one --tab
names): plan usage, the gateway and local engines, and recent runs. 1-9
switch tabs, q quits. Nothing is changed unless you press an action key.
`

// statusCmd is `afk status`: the control panel on its own.
func statusCmd(argv []string, stdout, stderr io.Writer) int {
	tab := tui.TabRuns
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(stdout, statusHelp)
			return 0
		case a == "--tab" && i+1 < len(argv):
			i++
			t, ok := tui.TabFor(argv[i])
			if !ok || t == tui.TabRoute {
				fmt.Fprintf(stderr, "afk status: unknown tab %q\n", argv[i])
				return 2
			}
			tab = t
		default:
			fmt.Fprintf(stderr, "afk status: unknown argument %q\n\n%s", a, statusHelp)
			return 2
		}
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		fmt.Fprintln(stderr, "afk status: needs a terminal (for scripts: afk harness --json, afk --explain --json)")
		return 2
	}
	dark := true
	if os.Getenv("NO_COLOR") == "" {
		dark = lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	}
	logos, overlay := setupLogos()
	theme := tui.NewTheme(dark).WithLogos(logos)
	p := tui.NewPanel(context.Background(), newPanelSource(core.New(), ""), theme, tab, headerInfo().Version, nil).Standalone()
	if _, err := tea.NewProgram(tui.WithKittyLogos(tui.WithOverlay(tui.PanelModel{P: p}, overlay), logos)).Run(); err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	return 0
}

func (s panelSource) skills() skillsDeps {
	t, u := skillTargets(s.c.Harness)
	return skillsDeps{env: skillsEnvFor(s.c.Home, s.getenv), targets: t, unsupported: u}
}

// Skills is the Skills tab.
func (s panelSource) Skills(ctx context.Context) (*tui.SkillsView, error) {
	d := s.skills()
	st, err := d.env.Scan(d.targets)
	if err != nil {
		return nil, err
	}
	v := skillsView(d, st, s.c.Home)
	if p := s.projectSkills(); p != nil {
		if err := addProjectSkills(v, p, s.c.Home); err != nil {
			v.Problems = append(v.Problems, "project skills: "+err.Error())
		}
	}
	return v, nil
}

// projectSkills is the repository's .agents/skills, if it has one.
func (s panelSource) projectSkills() *projectSkills {
	repo := s.repo
	if repo == "" {
		repo = s.c.Cwd
	}
	if repo == "" {
		return nil
	}
	return projectSkillsFor(repoRoot(repo), s.c.Harness, s.getenv)
}

// addProjectSkills adds the project's skills as rows under the central
// ones, in the same CLI columns.
func addProjectSkills(v *tui.SkillsView, p *projectSkills, home string) error {
	st, err := p.deps.env.Scan(p.deps.targets)
	if err != nil {
		return err
	}
	tilde := func(x string) string {
		if home != "" && strings.HasPrefix(x, home+string(os.PathSeparator)) {
			return "~" + strings.TrimPrefix(x, home)
		}
		return x
	}
	v.Project = tilde(st.Central)
	native := map[string]bool{}
	for _, n := range p.native {
		native[n] = true
	}
	for _, sk := range st.Skills {
		r := tui.SkillRow{Name: sk.Name, Central: sk.Central, Project: true, Scope: sk.Scope, Cells: map[string]string{}}
		if sk.Central {
			dir := filepath.Join(st.Central, sk.Name)
			r.Dir = tilde(dir)
			r.Desc, r.Files, r.Modified = skillInfo(dir)
		}
		for _, c := range v.Cols {
			switch {
			case native[c] && sk.Central:
				r.Cells[c] = "native"
			case native[c]:
				r.Cells[c] = "unmanaged"
			default:
				if cell, ok := sk.Cells[c]; ok {
					r.Cells[c] = string(cell)
				} else {
					r.Cells[c] = "unsupported"
				}
			}
		}
		if sk.Central && sk.Scope == "" {
			v.Undecided++
		}
		v.Rows = append(v.Rows, r)
	}
	v.Pending += len(st.Actions)
	v.Problems = append(v.Problems, st.Problems...)
	dirs := map[string]string{}
	for _, t := range st.Targets {
		dirs[t.Harness] = tilde(t.Dir)
	}
	for _, dr := range st.Drift {
		v.Drift = append(v.Drift, tui.SkillDrift{Skill: dr.Skill, Harness: dr.Harness, Dir: dirs[dr.Harness], Project: true,
			Modified: dr.Modified, Lines: p.deps.env.Changed(st.Targets, dr.Skill, dr.Harness)})
	}
	return nil
}

func skillsView(d skillsDeps, st *skills.Status, home string) *tui.SkillsView {
	tilde := func(p string) string {
		if home != "" && strings.HasPrefix(p, home+string(os.PathSeparator)) {
			return "~" + strings.TrimPrefix(p, home)
		}
		return p
	}
	v := &tui.SkillsView{Source: tilde(st.Central), Cols: harnessNames(st.Targets), Unsupported: d.unsupported,
		Pending: len(st.Actions), Problems: st.Problems}
	for _, sk := range st.Skills {
		r := tui.SkillRow{Name: sk.Name, Central: sk.Central, Cells: map[string]string{}}
		if sk.Central {
			dir := filepath.Join(st.Central, sk.Name)
			r.Dir = tilde(dir)
			r.Desc, r.Files, r.Modified = skillInfo(dir)
		}
		for h, c := range sk.Cells {
			r.Cells[h] = string(c)
		}
		v.Rows = append(v.Rows, r)
	}
	dirs := map[string]string{}
	for _, t := range st.Targets {
		dirs[t.Harness] = tilde(t.Dir)
	}
	for _, dr := range st.Drift {
		v.Drift = append(v.Drift, tui.SkillDrift{Skill: dr.Skill, Harness: dr.Harness, Dir: dirs[dr.Harness],
			Modified: dr.Modified, Lines: d.env.Changed(st.Targets, dr.Skill, dr.Harness)})
	}
	return v
}

// SkillsDo runs a skills action for the tab's keys. "project:" in front
// of op runs it on the repository's own skills.
func (s panelSource) SkillsDo(ctx context.Context, op string, args ...string) (string, error) {
	d := s.skills()
	if rest, ok := strings.CutPrefix(op, "project:"); ok {
		p := s.projectSkills()
		if p == nil {
			return "", fmt.Errorf("this repository has no %s folder", projectSkillsDir)
		}
		return projectSkillsDo(p, rest, args...)
	}
	two := func() (string, string, error) {
		if len(args) != 2 {
			return "", "", fmt.Errorf("skills %s needs a skill and a CLI", op)
		}
		return args[0], args[1], nil
	}
	switch op {
	case "remove":
		if len(args) != 1 {
			return "", errors.New("skills remove needs a skill")
		}
		backup, err := d.env.Remove(args[0])
		if err != nil {
			return "", err
		}
		where := "it was a link; what it pointed to is untouched"
		if backup != "" {
			where = "moved to " + tildePath(backup)
		}
		return "Took " + args[0] + " out of the central folder (" + where + "). s takes AFK's copies out of your CLIs.", nil
	case "sync":
		res, err := d.env.Sync(d.targets)
		if err != nil {
			return "", err
		}
		n := len(res.Done)
		if p := s.projectSkills(); p != nil {
			pres, err := p.sync()
			if err != nil {
				return "", err
			}
			n += len(pres.Done)
		}
		if n == 0 {
			return "Everything is in sync.", nil
		}
		return fmt.Sprintf("Synced %s.", plural(n, "change")), nil
	case "keep", "restore":
		sk, h, err := two()
		if err != nil {
			return "", err
		}
		if op == "keep" {
			if _, err := d.env.Keep(d.targets, sk, h); err != nil {
				return "", err
			}
			return fmt.Sprintf("Central %s is now %s's copy. Press s to copy it into the other CLIs.", sk, h), nil
		}
		if _, err := d.env.Restore(d.targets, sk, h); err != nil {
			return "", err
		}
		return fmt.Sprintf("Put central %s back in %s (its copy is backed up).", sk, h), nil
	case "enable", "disable":
		sk, h, err := two()
		if err != nil {
			return "", err
		}
		if err := d.env.SetEnabled(sk, h, op == "enable"); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s %sd for %s. Press s to apply it.", sk, op, h), nil
	}
	if op == "new" {
		if len(args) < 1 {
			return "", errors.New("a new skill needs a name")
		}
		desc := ""
		if len(args) > 1 {
			desc = args[1]
		}
		p, err := d.env.New(args[0], desc)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Created %s. Press e on it to write its steps, then s to copy it into your CLIs.", tildePath(p)), nil
	}
	return "", fmt.Errorf("unknown skills action %q", op)
}

func (s panelSource) mcp() (mcpDeps, error) {
	repo := s.repo
	if repo == "" {
		repo = s.c.Cwd
	}
	st, err := s.c.LoadSettings(repo)
	if err != nil {
		return mcpDeps{}, err
	}
	t, u := mcpTargets(s.c.Harness)
	d := mcpDeps{env: mcpEnvFor(s.c.Home, s.getenv, st), targets: t, unsupported: u, getenv: s.getenv}
	user, he := d, s.c.Harness
	d.project = func() *projectMCP {
		if repo == "" {
			return nil
		}
		return projectMCPFor(repoRoot(repo), he, s.getenv, user)
	}
	return d, nil
}

// MCP is the MCP tab.
func (s panelSource) MCP(ctx context.Context) (*tui.MCPView, error) {
	d, err := s.mcp()
	if err != nil {
		return nil, err
	}
	st, err := d.env.Scan(d.targets)
	if err != nil {
		return nil, err
	}
	v := mcpView(d, st, s.c.Home, time.Now())
	if found, err := d.env.Found(d.targets); err == nil {
		for _, f := range found {
			v.Found = append(v.Found, tui.MCPFound{Name: f.Name, In: f.In, Where: f.Where(), Why: f.Why, Left: f.Left, Differs: f.Differs})
		}
	}
	if p := d.project(); p != nil {
		if err := addProjectMCP(v, p, s.c.Home, time.Now()); err != nil {
			v.Problems = append(v.Problems, "project servers: "+err.Error())
		}
	}
	return v, nil
}

// addProjectMCP adds the project's servers as rows under mcp.toml's, in
// the same CLI columns.
func addProjectMCP(v *tui.MCPView, p *projectMCP, home string, now time.Time) error {
	st, err := p.deps.env.Scan(p.deps.targets)
	if err != nil {
		return err
	}
	pv := mcpView(p.deps, st, home, now)
	v.Project = pv.Source
	native := map[string]bool{}
	for _, n := range p.native {
		native[n] = true
	}
	for _, r := range pv.Rows {
		r.Project = true
		for _, sr := range st.Rows {
			if sr.Name == r.Name {
				r.Scope = sr.Scope
			}
		}
		if r.Notes == nil {
			r.Notes = map[string]string{}
		}
		for _, c := range v.Cols {
			switch {
			case native[c] && r.Listed:
				r.Cells[c] = "native"
			case native[c]:
				r.Cells[c] = "unmanaged"
			case r.Cells[c] == "":
				r.Cells[c] = "unsupported"
				r.Notes[c] = p.notes[c]
				if r.Notes[c] == "" {
					r.Notes[c] = c + " has no project MCP file AFK knows"
				}
			}
		}
		if r.Listed && r.Scope == "" {
			v.Undecided++
		}
		v.Rows = append(v.Rows, r)
	}
	for _, dr := range pv.Drift {
		dr.Project = true
		v.Drift = append(v.Drift, dr)
	}
	v.Pending += pv.Pending
	for _, pr := range pv.Problems {
		v.Problems = append(v.Problems, "skipped "+pr)
	}
	return nil
}

func mcpView(d mcpDeps, st *mcp.Status, home string, now time.Time) *tui.MCPView {
	tilde := func(p string) string {
		if home != "" && strings.HasPrefix(p, home+string(os.PathSeparator)) {
			return "~" + strings.TrimPrefix(p, home)
		}
		return p
	}
	v := &tui.MCPView{Source: tilde(st.Config), Unsupported: d.unsupported, Pending: len(st.Actions), Problems: st.Problems}
	for _, t := range st.Targets {
		v.Cols = append(v.Cols, t.Harness)
	}
	byName := map[string]mcp.Server{}
	for _, sv := range st.Servers {
		byName[sv.Name] = sv
	}
	files := map[string]string{}
	for _, t := range st.Targets {
		files[t.Harness] = tilde(t.File)
	}
	for _, r := range st.Rows {
		sv := byName[r.Name]
		row := tui.MCPRow{Name: r.Name, Via: sv.Via, Listed: r.Listed, Tools: -1, Status: "untested", Cells: map[string]string{}, Notes: r.Notes,
			Token: cmp.Or(sv.BearerRef, sv.BearerEnv), Env: sv.Env, Files: files}
		if sv.Kind == "http" {
			row.Where = sv.URL
		} else if sv.Command != "" {
			row.Where = strings.TrimSpace(sv.Command + " " + strings.Join(sv.Args, " "))
		}
		if tr, ok := st.Tested[r.Name]; ok && !tr.At.IsZero() {
			row.Status, row.Tested, row.TestError = "down", ago(now.Sub(tr.At)), tr.Error
			if tr.OK {
				row.Status, row.Tools = "up", tr.Tools
			}
		}
		for h, c := range r.Cells {
			row.Cells[h] = string(c)
		}
		v.Rows = append(v.Rows, row)
	}
	for _, dr := range st.Drift {
		v.Drift = append(v.Drift, tui.MCPDrift{Server: dr.Server, Harness: dr.Harness, File: tilde(dr.File)})
	}
	return v
}

// projectOnly is d working on the repository's .mcp.json alone, so a
// project server is found even when mcp.toml has one of the same name.
func projectOnly(d mcpDeps) (mcpDeps, error) {
	p := d.project()
	if p == nil {
		return d, fmt.Errorf("this repository has no %s", mcp.ProjectFile)
	}
	return mcpDeps{env: p.deps.env, targets: p.deps.targets, getenv: d.getenv}, nil
}

// MCPTools lists a server's tools for the MCP tab's ↵. "project:" in
// front of the name is the repository's own server.
func (s panelSource) MCPTools(ctx context.Context, server string) ([]tui.MCPTool, error) {
	d, err := s.mcp()
	if err != nil {
		return nil, err
	}
	if name, ok := strings.CutPrefix(server, "project:"); ok {
		if d, err = projectOnly(d); err != nil {
			return nil, err
		}
		server = name
	}
	tools, err := testMCPServer(ctx, d, server)
	if err != nil {
		return nil, err
	}
	out := make([]tui.MCPTool, 0, len(tools))
	for _, t := range tools {
		out = append(out, tui.MCPTool{Name: t.Name, Description: t.Description})
	}
	return out, nil
}

// MCPDo runs an MCP action for the tab's keys.
func (s panelSource) MCPDo(ctx context.Context, op string, args ...string) (string, error) {
	d, err := s.mcp()
	if err != nil {
		return "", err
	}
	two := func() (string, string, error) {
		if len(args) != 2 {
			return "", "", fmt.Errorf("mcp %s needs a server and a CLI", op)
		}
		return args[0], args[1], nil
	}
	if rest, ok := strings.CutPrefix(op, "project:"); ok && rest != "test" {
		p := d.project()
		if p == nil {
			return "", fmt.Errorf("this repository has no %s", mcp.ProjectFile)
		}
		return projectMCPDo(p, rest, args...)
	} else if ok {
		if d, err = projectOnly(d); err != nil {
			return "", err
		}
		op = rest
	}
	switch op {
	case "remove":
		if len(args) != 1 {
			return "", errors.New("mcp remove needs a server")
		}
		if err := removeMCPServer(d, args[0]); err != nil {
			return "", err
		}
		return "Removed " + args[0] + " from mcp.toml. s takes AFK's copies out of your CLIs.", nil
	case "import":
		done, err := d.env.Import(d.targets, args)
		if len(done) > 0 {
			msg := fmt.Sprintf("Added %s to mcp.toml. s gives them to your other CLIs.", strings.Join(done, ", "))
			if err != nil {
				msg += " " + err.Error()
			}
			return msg, nil
		}
		if err != nil {
			return "", err
		}
		return "Nothing to import.", nil
	case "sync":
		res, err := d.env.Sync(d.targets)
		if err != nil {
			return "", err
		}
		n := len(res.Done)
		if p := d.project(); p != nil {
			pres, err := p.sync()
			if err != nil {
				return "", err
			}
			n += len(pres.Done)
		}
		if n == 0 {
			return "Everything is in sync.", nil
		}
		return fmt.Sprintf("Synced %s.", plural(n, "change")), nil
	case "test":
		if len(args) != 1 {
			return "", fmt.Errorf("mcp test needs a server")
		}
		tools, err := testMCPServer(ctx, d, args[0])
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s is up: %s.", args[0], plural(len(tools), "tool")), nil
	case "keep", "restore":
		sv, h, err := two()
		if err != nil {
			return "", err
		}
		if op == "keep" {
			if _, err := d.env.Keep(d.targets, sv, h); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s in %s is now yours; AFK won't change it again.", sv, h), nil
		}
		if _, err := d.env.Restore(d.targets, sv, h); err != nil {
			return "", err
		}
		return fmt.Sprintf("Wrote AFK's %s back into %s (the file is backed up).", sv, h), nil
	case "enable", "disable":
		sv, h, err := two()
		if err != nil {
			return "", err
		}
		if err := d.env.SetEnabled(sv, h, op == "enable"); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s %sd for %s. Press s to apply it.", sv, op, h), nil
	}
	if op == "add" {
		if len(args) != 1 {
			return "", errors.New("a new server needs a name and where it is")
		}
		name, err := addMCPServer(d, args[0])
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s is in %s. Press s to add it to your CLIs, t to test it.", name, tildePath(d.env.Config)), nil
	}
	return "", fmt.Errorf("unknown mcp action %q", op)
}

// extraText is a plan's usage beyond its windows, as its CLI reported it:
// "extra usage: credits 56656.97". "" when it reported none.
func extraText(x *harness.Extra) string {
	if x == nil || x.FreeResets == 0 {
		return extraUsageText(x)
	}
	t := ""
	// An Extra made only to carry the free resets says nothing about
	// extra usage itself.
	if x.Enabled || x.Unlimited || x.Balance != "" || x.Limit != "" {
		t = extraUsageText(x)
	}
	resets := fmt.Sprintf("%d free limit resets", x.FreeResets)
	if x.FreeResets == 1 {
		resets = "1 free limit reset"
	}
	return joinNotes(t, resets+" to use in the CLI")
}

// extraUsageText is extraText without the free resets.
func extraUsageText(x *harness.Extra) string {
	t := extraUsageWords(x)
	if x != nil && x.Enabled && x.Blocked {
		t += ", blocked by the workspace"
	}
	return t
}

func extraUsageWords(x *harness.Extra) string {
	switch {
	case x == nil:
		return ""
	case !x.Enabled:
		return "extra usage: off"
	case x.Unlimited:
		return "extra usage: unlimited"
	case x.Limit != "":
		spent := x.Spent
		if spent == "" {
			spent = "an unknown amount"
		}
		t := "extra usage: " + spent + " of " + x.Limit
		if x.Currency != "" {
			t += " " + x.Currency
		}
		t += " used"
		if x.Balance != "" {
			t += ", credits " + balanceText(x.Balance)
		}
		return t
	case x.Balance != "":
		return "extra usage: credits " + balanceText(x.Balance)
	}
	return "extra usage: on"
}

// vendorOf names who a CLI's vendor usage lookup asks ("Anthropic").
func vendorOf(h string) string {
	for _, l := range harness.VendorLookups() {
		if l.Harness == h {
			return l.Vendor
		}
	}
	return "the vendor"
}

// balanceText is a credit balance for people: a plain number is shown to
// two places ("56656.9766350000" is "56656.98"); anything else as it came.
func balanceText(b string) string {
	if f, err := strconv.ParseFloat(b, 64); err == nil && !strings.ContainsAny(b, "eE") {
		return strconv.FormatFloat(f, 'f', 2, 64)
	}
	return b
}

// paceText says where a plan's window is heading at the rate so far, and
// whether route.pacing leans toward it. "" when AFK has no measured pace.
// With route.pacing off nothing leans, whatever the projection says.
func paceText(pc *router.Pacing, now time.Time, pacing bool) (string, bool) {
	if pc == nil {
		return "", false
	}
	switch {
	case pc.RunsOutAt != nil:
		// Only a time still ahead is named.
		if t, err := time.Parse(time.RFC3339, *pc.RunsOutAt); err == nil && t.After(now) {
			return "may run out " + t.Local().Format("Mon 15:04") + ", before the reset", false
		}
		return "was heading to run out before the reset", false
	case pc.RunsOut:
		// Projected by a reading old enough that the time has passed.
		return "was heading to run out before the reset", false
	case pc.UnusedAtResetPct != nil && *pc.UnusedAtResetPct >= 5:
		txt := fmt.Sprintf("~%.0f%% may go unused", *pc.UnusedAtResetPct)
		if pacing && pc.Adjustment > 0 {
			return txt + ", so AFK leans to it", true
		}
		return txt, false
	}
	return "on track", false
}

// HarnessFiles is one CLI's own files for the Harnesses tab (f).
func (s panelSource) HarnessFiles(ctx context.Context, name string) (*tui.FilesView, error) {
	d := hostHarnessFiles()
	t, err := d.target(name)
	if err != nil {
		return nil, err
	}
	r, err := d.env.Scan([]harnessfiles.Target{t}, nil)
	if err != nil {
		return nil, err
	}
	v := filesView(r.Harnesses[0])
	addExtensions(ctx, v, hostExtensions(), name, s.repo)
	return v, nil
}

// addExtensions puts a CLI's extensions (those of the panel's project
// too: repoFlag, else the folder AFK was started in) under its files.
func addExtensions(ctx context.Context, v *tui.FilesView, d extDeps, name, repoFlag string) {
	t, ok := findExtTarget(d.targets, name)
	if !ok {
		return
	}
	repo, err := d.repoFor(repoFlag)
	if err != nil {
		v.Problems = append(v.Problems, err.Error())
	}
	r, err := d.env.Extensions(ctx, []harnessfiles.ExtTarget{t}, nil, repo, d.run)
	if err != nil {
		v.Problems = append(v.Problems, err.Error())
		return
	}
	h := r.Harnesses[0]
	for _, x := range h.Items {
		v.Extensions = append(v.Extensions, tui.ExtRow{Kind: x.Kind, Name: x.Name, Scope: x.Scope, On: x.On, Switch: x.Switch, Run: x.Run, Path: x.Path, Version: x.Version})
	}
	for _, k := range h.Kinds {
		if k.Note != "" && !slices.Contains(v.ExtNotes, k.Kind+": "+k.Note) {
			v.ExtNotes = append(v.ExtNotes, k.Kind+": "+k.Note)
		}
	}
	v.Problems = append(v.Problems, h.Problems...)
}

func filesView(h harnessfiles.Harness) *tui.FilesView {
	v := &tui.FilesView{Harness: h.Harness, Display: h.Display, SettingsFile: h.SettingsFile, Other: h.Other, Problems: h.Problems}
	for _, it := range h.Items {
		v.Items = append(v.Items, tui.FileRow{Kind: it.Kind, Name: it.Name, Title: it.Title, Path: it.Path, Exists: it.Exists, Bytes: it.Bytes, Lines: it.Lines, Model: it.Model, Managed: it.Managed, Changed: it.Changed})
	}
	for _, x := range h.Settings {
		v.Settings = append(v.Settings, tui.SettingRow{Name: x.Name, Value: x.Value, Kind: x.Kind, Note: x.Note, Set: x.Set, Values: x.Values, Loosens: x.Loosens})
	}
	return v
}

// HarnessFilesDo changes a CLI's file or setting for the files view:
// set <cli> <setting> <value>, unset <cli> <setting>, adopt <cli>,
// forget <cli> <kind> [name].
func (s panelSource) HarnessFilesDo(ctx context.Context, op string, args ...string) (string, error) {
	d := hostHarnessFiles()
	d.repo = s.repo
	return harnessFilesDo(d, op, args...)
}

func harnessFilesDo(d harnessFilesDeps, op string, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("%s needs a CLI", op)
	}
	t, err := d.target(args[0])
	if err != nil {
		return "", err
	}
	switch op {
	case "set", "unset":
		if op == "set" && len(args) != 3 || op == "unset" && len(args) != 2 {
			return "", fmt.Errorf("%s takes a setting%s", op, map[bool]string{true: " and a value", false: ""}[op == "set"])
		}
		val := ""
		if op == "set" {
			val = args[2]
		}
		ch, err := d.env.Set(t, args[1], val, op == "unset")
		if err != nil {
			return "", err
		}
		if op == "unset" {
			if !ch.WasSet {
				return args[1] + " wasn't set.", nil
			}
			return "Removed " + args[1] + " from " + ch.File + ".", nil
		}
		msg := "Set " + args[1] + " to " + ch.After + " in " + ch.File + "."
		if sv, err := harnessfiles.Setting(t, args[1]); err == nil && harnessfiles.Loosens(sv, ch.After) {
			msg += " " + t.Harness + " now does more without asking you first."
		}
		return msg, nil
	case "adopt":
		r, err := d.env.Scan([]harnessfiles.Target{t}, nil)
		if err != nil {
			return "", err
		}
		var paths []string
		for _, it := range r.Harnesses[0].Items {
			if it.Exists && (!it.Managed || it.Changed) {
				paths = append(paths, it.Path)
			}
		}
		if len(paths) == 0 {
			return "Nothing new to adopt.", nil
		}
		if err := d.env.Record(d.targets, paths...); err != nil {
			return "", err
		}
		return fmt.Sprintf("Noted %s as they are; nothing in them changed.", plural(len(paths), "file")), nil
	case "forget":
		_, _, p, err := d.fileArgs(args)
		if err != nil {
			return "", err
		}
		if err := d.env.Forget(p); err != nil {
			return "", err
		}
		return "AFK no longer notes " + p + ".", nil
	case "ext-on", "ext-off":
		// <cli> <kind> <scope> <name> <path>
		if len(args) != 5 {
			return "", fmt.Errorf("%s takes a kind, a scope, a name and a path", op)
		}
		var out, errb strings.Builder
		state := strings.TrimPrefix(op, "ext-")
		argv := []string{state, args[0], args[1], args[3], "--scope", args[2]}
		if args[4] != "" {
			argv = append(argv, "--path", args[4])
		}
		if d.repo != "" {
			argv = append(argv, "--repo", d.repo)
		}
		if runHarnessExtensions(hostExtensions(), argv, &out, &errb) != 0 {
			return "", errors.New(strings.TrimPrefix(strings.TrimSpace(errb.String()), "afk harness extensions: "))
		}
		return strings.ReplaceAll(strings.TrimSpace(out.String()), "\n", " "), nil
	}
	return "", fmt.Errorf("unknown files action %q", op)
}

// otherPlans are the plan cards of the installed CLIs that aren't
// mainPlans: each shows what its CLI reports about the plan (often
// nothing, and then the card says so). A CLI that says it is signed out
// gets no card; its name is in out instead.
func (s panelSource) otherPlans(ctx context.Context, r *router.Router, settings core.Settings, disc []harness.Info, runsToday map[string]int, now time.Time) (rows []tui.PlanRow, out []string) {
	var names []string
	found := map[string]harness.Info{}
	for _, h := range disc {
		if !h.Installed || slices.Contains(mainPlans, h.Name) {
			continue
		}
		// Only the CLI's own status command saying so takes the card
		// away: a login missing from disk may be in a keyring.
		if h.Auth == harness.AuthSignedOut && h.AuthChecked == harness.AuthByStatus {
			out = append(out, h.Display)
			continue
		}
		found[h.Name] = h
		names = append(names, h.Name)
	}
	accts := make([]harness.Account, len(names))
	asked := make([]bool, len(names))
	var wg sync.WaitGroup
	for i, h := range names {
		// The probe already asked the CLIs it routes to.
		if st, ok := r.Probe.Harnesses[h]; ok && st.Installed && (st.AskedAt != 0 || st.UsageNote != "" || st.ModelsKnown) {
			accts[i] = harness.Account{Harness: h, Plan: st.Plan, Windows: st.Windows, ModelWindows: st.ModelWindows, Extra: st.Extra, UsageNote: st.UsageNote, UsageSource: st.UsageSource, At: st.AskedAt}
			asked[i] = true
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			accts[i], asked[i] = s.c.AccountOf(ctx, settings, h)
		}()
	}
	wg.Wait()
	for i, h := range names {
		info := found[h]
		row := tui.PlanRow{Harness: h, Plan: planLabel("", accts[i].Plan), SignIn: signInText(info), RunsToday: runsToday[h]}
		if row.Plan == "" {
			row.Plan = info.Display
		} else {
			row.Plan = info.Display + " · " + row.Plan
		}
		a := accts[i]
		if asked[i] {
			planWindows(&row, a.Windows, now)
			row.Limits = append(modelLimitRows(accountModelLimits(a.ModelWindows, now)), groupLimitRows(a.Windows, now)...)
			row.Limits = append(row.Limits, labelLimitRows(a.Windows, now)...)
		}
		switch {
		case !asked[i]:
			row.Note = "AFK couldn't ask " + info.Display + " about its plan here"
		case len(a.Windows) == 0 && a.UsageNote != "":
			row.Note = a.UsageNote
		case len(a.Windows) == 0:
			row.Note = info.Display + " doesn't report plan usage"
		}
		if x := extraText(a.Extra); x != "" {
			row.Note = joinNotes(row.Note, x)
		}
		if why := r.OnAPIKey(h); why != "" {
			row.SignIn = "API key"
			row.Note = joinNotes(router.APIKeyNote(h, why), row.Note)
		}
		rows = append(rows, row)
	}
	return rows, out
}

// planWindows fills a card's 5-hour and weekly figures from the windows a
// CLI reported over its whole plan (not those on some models alone or on
// one group of them).
func planWindows(row *tui.PlanRow, ws []harness.Window, now time.Time) {
	var kinds []string
	// A plan split into one group of models alone is that group: its
	// figure is the plan's (groupLimitRows then shows no row for it).
	one := len(groupLimitRows(ws, now)) == 0
	for _, w := range ws {
		if w.Model != "" || w.Scope != "" && !one {
			continue
		}
		kind := router.WindowKind(w.Minutes)
		if kind == "" {
			kind = "other"
		}
		kinds = append(kinds, kind)
		if w.ResetsAt != 0 && w.ResetsAt <= now.Unix() {
			continue
		}
		left := 100 - max(0, min(100, w.UsedPct))
		switch kind {
		case "5h":
			row.FiveHour = &left
		case "weekly":
			row.Week = &left
		default:
			continue
		}
		if w.ResetsAt != 0 && (row.ResetsWindow == "" || kind == "weekly") {
			row.Resets, row.ResetsWindow = time.Unix(w.ResetsAt, 0), kind
		}
	}
	if len(kinds) > 0 {
		row.NoFiveHour, row.NoWeek = noLimit(kinds, "5h"), noLimit(kinds, "weekly")
	}
}

// accountModelLimits are an account report's limits on some models
// alone, as the router keeps them.
func accountModelLimits(ws []harness.Window, now time.Time) []router.ModelLimit {
	var out []router.ModelLimit
	for _, w := range ws {
		if w.Model != "" {
			out = append(out, router.ModelLimitOf(w, now.Unix()))
		}
	}
	return out
}

// modelLimitRows are the lines a card shows for the limits a plan puts on
// some of its models alone.
func modelLimitRows(ms []router.ModelLimit) []tui.LimitRow {
	var out []tui.LimitRow
	for _, m := range ms {
		row := tui.LimitRow{Label: m.Model, Window: m.Window}
		if m.UsedPct != nil {
			left := 100 - *m.UsedPct
			row.Left = &left
			row.Avoided = m.RoutedAround
		}
		if m.ResetsAt != nil {
			if t, err := time.Parse(time.RFC3339, *m.ResetsAt); err == nil {
				row.Resets = t
			}
		}
		out = append(out, row)
	}
	return out
}

// groupLimitRows are a plan's windows per group of models (Antigravity
// splits its plan so), each group's own figure.
func groupLimitRows(ws []harness.Window, now time.Time) []tui.LimitRow {
	groups := map[string]bool{}
	for _, w := range ws {
		if w.Scope != "" && w.Model == "" && w.Label == "" {
			groups[w.Scope] = true
		}
	}
	if len(groups) < 2 {
		// One group is the whole plan: its figure is the card's own.
		return nil
	}
	var out []tui.LimitRow
	for _, w := range ws {
		if w.Scope == "" || w.Model != "" || w.Label != "" {
			continue
		}
		row := tui.LimitRow{Label: w.Scope, Window: router.WindowKind(w.Minutes)}
		if w.ResetsAt == 0 || w.ResetsAt > now.Unix() {
			left := 100 - max(0, min(100, w.UsedPct))
			row.Left = &left
		}
		if w.ResetsAt != 0 {
			row.Resets = time.Unix(w.ResetsAt, 0)
		}
		out = append(out, row)
	}
	return out
}

// labelLimitRows are the limits over a whole plan that a vendor names
// itself, such as the monthly credit or spend cap of a business or
// enterprise seat: one row each, with the amount used when the vendor
// gave it.
func labelLimitRows(ws []harness.Window, now time.Time) []tui.LimitRow {
	var out []tui.LimitRow
	for _, w := range ws {
		if w.Label == "" || w.Model != "" {
			continue
		}
		row := tui.LimitRow{Label: w.Label, Window: w.Period, Detail: w.Amount, Plan: true}
		if row.Window == "" {
			row.Window = router.WindowKind(w.Minutes)
		}
		if w.ResetsAt == 0 || w.ResetsAt > now.Unix() {
			left := 100 - max(0, min(100, w.UsedPct))
			row.Left = &left
		}
		if w.ResetsAt != 0 {
			row.Resets = time.Unix(w.ResetsAt, 0)
		}
		out = append(out, row)
	}
	return out
}

// harnessLogin is the command that signs a CLI in, or its name.
func harnessLogin(h string) string {
	if a, ok := harness.Lookup(h); ok && a.Login != "" {
		return a.Login
	}
	return h
}

// Local is this machine's hardware, read afresh each time, and what the
// model sources that are on list for it. It downloads nothing: the
// Models view's u key does.
func (s panelSource) Local(ctx context.Context) (*tui.LocalView, error) {
	m := probeMachine(ctx)
	v := &tui.LocalView{Machine: &m}
	_, e := engineOps()
	infos := probeEngines(ctx, e, &m)
	mv, err := modelsView(ctx, modelsOpts{machine: &m, infos: infos})
	if err != nil {
		v.Models.Err = err.Error()
	} else {
		v.Models.View = mv
	}
	v.Models.Token = hfTokenState()
	v.Engines = append(engineRows(e, infos), runRows(ctx, e)...)
	return v, nil
}

// LocalCatalogUpdate reads again what the sources that are on list.
// LocalSearch searches Hugging Face for GGUF models, or checks one repo's.
func (s panelSource) LocalSearch(ctx context.Context, q string) (*localsearch.Report, error) {
	r, err := runLocalSearch(ctx, q, "", localmodels.TargetCtx, 20)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s panelSource) LocalCatalogUpdate(ctx context.Context) (string, error) {
	return refreshSources(ctx)
}

// idleText is a duration as you would type it: 10m, 1h30m.
func idleText(d time.Duration) string {
	t := d.String()
	if strings.HasSuffix(t, "m0s") {
		t = strings.TrimSuffix(t, "0s")
	}
	if strings.HasSuffix(t, "h0m") {
		t = strings.TrimSuffix(t, "0m")
	}
	return t
}
