// Package core is AFK's routing and launch engine in Go: it decides the
// route for a task (internal/router), builds the launch plan for the
// chosen CLI, reports pool usage, and runs one-shot answers (-p).
package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// Routable are the CLIs AFK routes to and launches, in the order the bash
// engine lists them.
var Routable = []string{"claude", "codex", "opencode", "grok", "agy", "pi"}

// Core is the Go engine for one machine.
type Core struct {
	Home   string
	Getenv func(string) string
	// Harness is how CLIs are found.
	Harness harness.Env
	// Cwd is where a launched CLI starts.
	Cwd string
	// Live turns on the network probes (Claude usage, gateway).
	Live bool
	// Now is the clock (tests).
	Now func() time.Time
	// Installed overrides the installed-and-answering check (tests).
	Installed func(string) bool
	// Environ is the environment a launch starts from (os.Environ).
	Environ func() []string
	// CodexLogin reports how Codex is signed in (tests; nil asks Codex's
	// own status command when Live).
	CodexLogin func(ctx context.Context) string
	// SignIn reports whether a CLI's own status command says it is signed
	// in (tests; nil asks the CLI when Live).
	SignIn func(ctx context.Context, harness string) (signedIn, known bool)

	// Accounts asks a CLI what this account has (tests; nil asks the CLI
	// through its module in internal/harness).
	Accounts func(ctx context.Context, harness string) (harness.Account, bool)
	// Hooks runs config.toml's hooks (tests; nil runs them as written).
	Hooks HookRunner

	acctMu         sync.Mutex
	acctMemo       map[string]accountEntry
	signMu         sync.Mutex
	signMemo       map[string]signAnswer
	signGeneration uint64
	// ReuseSignIn lets this run use a sign-in answer another run got in
	// the last five minutes, instead of starting each CLI's status
	// command again. It is for a command a status bar or a timer runs
	// every minute.
	ReuseSignIn bool
	// NoVendorUsage limits usage discovery to the CLI's own reports,
	// even when the user enabled direct vendor probes for other commands.
	NoVendorUsage bool
	// NoTerminal says afk's output is not a terminal. A CLI started that
	// way skips its own "trust this folder?" question, as a one-shot run
	// does.
	NoTerminal bool
	// TrustDir, when set, is the folder whose trust decides yolo instead
	// of the one the CLI runs in: a run in AFK's worktree of a trusted
	// checkout is as trusted as the checkout.
	TrustDir string
	// OwnWorktree says the run is in a throwaway worktree of its own (afk
	// race, afk bg and afk queue), where nothing it writes reaches your
	// checkout until you merge its branch. There a CLI with no edits mode
	// steps up to auto rather than down to a read-only one, which could
	// change nothing (harness.Manifest.EditsStepUp).
	OwnWorktree bool
	// repoCap is the repository's permissions.default, read once for an
	// OwnWorktree run (repoAllows).
	repoCapOnce sync.Once
	repoCap     string
	// Headless runs a print-mode CLI (tests; nil runs it for real).
	Headless Headless
}

// New is the engine for this machine.
func New() *Core {
	he := harness.HostEnv()
	cwd, _ := os.Getwd()
	return &Core{Home: he.Home, Getenv: os.Getenv, Harness: he, Cwd: cwd, Live: true, Now: time.Now, Environ: os.Environ}
}

// CodexLoginMode is how Codex says it is signed in ("chatgpt", "apikey"
// or ""), asked the way the pool probe asks: a kept answer is used, and
// auto_discover decides as it does there.
func (c *Core) CodexLoginMode(ctx context.Context) string {
	s, _ := c.LoadSettings(c.Cwd)
	ask := c.codexLoginMode(s.AutoDiscover)
	if ask == nil {
		return ""
	}
	return ask(ctx)
}

// codexLoginMode is how the pool probe learns whether Codex uses the
// ChatGPT plan or an API key, from Codex's own status command and
// without opening Codex's auth.json. The answer is kept like a sign-in
// answer (see signedIn), also when Codex names neither kind. A command
// that didn't start or didn't come back is no answer and isn't kept.
func (c *Core) codexLoginMode(auto bool) func(ctx context.Context) string {
	if c.CodexLogin != nil {
		return c.CodexLogin
	}
	if !c.Live {
		return nil
	}
	return func(ctx context.Context) string {
		a, ok := harness.Lookup("codex")
		if !ok {
			return ""
		}
		const key = "codex:login"
		// A kept answer with no mode is Codex having said neither kind
		// (it is signed out, say). That is kept too, so a status bar
		// doesn't start Codex every minute to hear it again.
		if e, ok := c.keptSignIn(key, a, auto); ok {
			return e.Mode
		}
		asked := c.beforeSignIn(a)
		mode, answered := harness.CodexLogin(ctx, c.Harness)
		if answered && ctx.Err() == nil {
			c.keepSignIn(ctx, key, a, signInEntry{Mode: mode}, asked)
		}
		return mode
	}
}

// signedIn is how the pool probe asks a CLI's own status command whether
// it is signed in. An answer is kept for half a minute in this process,
// so the few probes one afk makes at startup ask each CLI once. It is
// also written down, and read back by a command that is run over and
// over (ReuseSignIn: the status line and afk pools check) for five
// minutes, and by every command while discovery.auto is off, until the
// next scan. An answer the CLI didn't give is never kept.
func (c *Core) signedIn(auto bool) func(ctx context.Context, h string) (bool, bool) {
	if c.SignIn != nil {
		return c.SignIn
	}
	if !c.Live {
		return nil
	}
	return func(ctx context.Context, h string) (bool, bool) {
		c.signMu.Lock()
		if hit, ok := c.signMemo[h]; ok && time.Since(hit.at) < 30*time.Second {
			c.signMu.Unlock()
			return hit.in, hit.known
		}
		generation := c.signGeneration
		c.signMu.Unlock()
		a, ok := harness.Lookup(h)
		if !ok {
			return false, false
		}
		// The pool probe keeps only a "signed out". A check that can't
		// give one (Antigravity's only reads a yes) isn't
		// worth starting.
		if !a.CanSayNo() {
			return false, false
		}
		memo := func(in, known bool) {
			c.signMu.Lock()
			defer c.signMu.Unlock()
			if generation != c.signGeneration {
				return // a scan cleared the memo during this probe
			}
			if c.signMemo == nil {
				c.signMemo = map[string]signAnswer{}
			}
			c.signMemo[h] = signAnswer{in: in, known: known, at: time.Now()}
		}
		if e, ok := c.keptSignIn(h, a, auto); ok {
			memo(e.In, true)
			return e.In, true
		}
		asked := c.beforeSignIn(a)
		st, known := harness.StatusSignIn(ctx, c.Harness, a, 5*time.Second)
		if ctx.Err() == nil && (!known || c.keepSignIn(ctx, h, a, signInEntry{In: st == harness.AuthOK}, asked)) {
			memo(st == harness.AuthOK, known)
		}
		return st == harness.AuthOK, known
	}
}

type signAnswer struct {
	in, known bool
	at        time.Time
}

func (c *Core) getenv(k string) string {
	if c.Getenv == nil {
		return ""
	}
	return c.Getenv(k)
}

func (c *Core) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now()
}

// Settings are the effective settings: see config.Resolve for where each
// comes from.
type Settings = config.Settings

// LoadSettings reads the settings for a project directory: the
// environment, the project's .afk/config.json, config.toml (or, while it
// doesn't exist, ~/.config/afk/router.json), then defaults. A config.toml
// that doesn't validate is an error naming the file, line and key.
func (c *Core) LoadSettings(repo string) (Settings, error) {
	s, err := config.Resolve(config.Env{Home: c.Home, Getenv: c.getenv, Repo: repo})
	if c.NoVendorUsage {
		s.VendorUsage = nil
	}
	return s, err
}

// SharedPlanBlocks previews current capacity without reserving a start.
// Print still enforces the limit immediately before launching the CLI.
func (c *Core) SharedPlanBlocks(s Settings) (map[string]string, error) {
	lim := bg.Limits(s.PlanLimits)
	if !s.SharedPlanLimits || (lim.Concurrent == 0 && lim.PerHour == 0) {
		return nil, nil
	}
	return bg.SharedBlocked(c.stateDir(), lim, c.now())
}

// InstalledRoutable lists the routable CLIs found on this machine.
func (c *Core) InstalledRoutable() []string {
	var out []string
	disabled := map[string]bool{}
	if s, err := c.LoadSettings(""); err == nil {
		disabled = s.Disabled
	}
	for _, h := range Routable {
		a, ok := harness.Lookup(h)
		if ok && !disabled[h] && harness.Locate(c.Harness, a) != "" {
			out = append(out, h)
		}
	}
	return out
}

// NotRoutableReason says why h is not among InstalledRoutable: turned
// off, found but not one AFK runs yet, or not installed.
func (c *Core) NotRoutableReason(h string) string {
	a, ok := harness.Lookup(h)
	found := ok && harness.Locate(c.Harness, a) != ""
	switch {
	case found && contains(Routable, a.Name):
		if s, err := c.LoadSettings(""); err == nil && s.Disabled[a.Name] {
			return h + " is turned off (turn it on again with afk config set harness." + a.Name + ".enabled true)"
		}
	case found:
		return h + " is installed, but AFK can't run it yet: it finds it and shows its plan, and routes only to " + strings.Join(Routable, ", ")
	case ok && !contains(Routable, a.Name):
		return h + " is not installed here, and AFK can't run it yet (it routes to " + strings.Join(Routable, ", ") + ")"
	}
	return h + " is not installed here"
}

// state is what one routing session reads once: catalog, pools, models.
type state struct {
	r        *router.Router
	settings Settings
	// roots are the folders route rules are matched against: the git
	// root of where the task runs, by each path it is known by, and the
	// project's when --repo names another. home is the home directory
	// for "~".
	roots []string
	home  string

	// held keeps the answer for each path pattern asked about: one
	// routing question asks about the same rules several times, and a
	// pattern with wildcards is looked up on disk.
	heldMu sync.Mutex
	held   map[string]config.Match
}

// lookup is how a path pattern fares here, looked up once.
func (st *state) lookup(pattern string) config.Match {
	st.heldMu.Lock()
	defer st.heldMu.Unlock()
	m, asked := st.held[pattern]
	if !asked {
		m = config.LookupAny(pattern, st.roots, st.home)
		if st.held == nil {
			st.held = map[string]config.Match{}
		}
		st.held[pattern] = m
	}
	return m
}

// applies reports whether a rule's conditions hold for a kind of task
// here.
func (st *state) applies(ru config.Rule, task string) bool {
	return ru.AppliesWhere(task, func(pattern string) bool { return st.lookup(pattern) != config.NoMatch })
}

// appliesNote says when a rule that applies here does so only because
// there was more under its repo pattern than AFK looks through.
func (st *state) appliesNote(ru config.Rule) string {
	if !ru.Project && ru.Repo != "" && st.lookup(ru.Repo) == config.TakenToMatch {
		return config.TakenToMatchNote
	}
	return ""
}

// The spend limit participates in selection and explanations only.
// It must never shadow a pack rule or become an editable route.rule.
func (st *state) routingRules() []config.Rule {
	if !st.settings.ZeroSpend {
		return st.settings.Rules
	}
	limit := config.Rule{RouteRule: config.RouteRule{Name: "route.zero_spend", Use: []string{"local", "free"}}}
	return append([]config.Rule{limit}, st.settings.Rules...)
}

// rulesFor are the route rules whose conditions hold for a kind of task
// here. A rule with no effect yet is left out.
func (st *state) rulesFor(task string) []router.Rule {
	var out []router.Rule
	for _, ru := range st.routingRules() {
		if ru.Does() && st.applies(ru, task) {
			out = append(out, router.Rule{Name: ru.Name, Project: ru.Project, Pack: ru.Pack, Use: ru.Use, Never: ru.Never})
		}
	}
	return out
}

// ruleInfo lists every rule for the explain document: whether it applies
// to this kind of task here and, from the routing that was done, how
// many usable routes it removed.
func (st *state) ruleInfo(task string, effects []router.RuleEffect) []engine.RuleInfo {
	var out []engine.RuleInfo
	// effects are in the order rulesFor gave the rules to the router, so
	// the nth rule that applies is the nth effect: two project files can
	// each have a rule of the same name.
	nth := 0
	for _, ru := range st.routingRules() {
		info := engine.RuleInfo{Name: ru.Name, Source: "config", Task: ru.Task, Repo: ru.Repo, Use: ru.Use, Never: ru.Never,
			Applies: ru.Does() && st.applies(ru, task)}
		switch {
		case ru.Project:
			info.Source = "project"
		case ru.Pack != "":
			info.Source, info.Pack = "pack", ru.Pack
		}
		if info.Applies {
			info.Note = st.appliesNote(ru)
			if nth < len(effects) && effects[nth].Name == info.Name && effects[nth].Source == info.Source && effects[nth].Pack == info.Pack {
				info.Removed, info.Unsure = effects[nth].Removed, effects[nth].Unsure
			}
			nth++
		}
		out = append(out, info)
	}
	return out
}

func (c *Core) load(ctx context.Context, repo string) (*state, error) {
	return c.loadForTurn(ctx, repo, false, "")
}

func (c *Core) loadForTurn(ctx context.Context, repo string, refreshGatewayInfo bool, prompt string) (*state, error) {
	cat, err := router.LoadCatalog(c.Home, c.getenv)
	if err != nil {
		return nil, err
	}
	s, err := c.LoadSettings(repo)
	if err != nil {
		return nil, err
	}
	installed := c.Installed
	if installed == nil {
		installed = router.VerifyBinaries(ctx, c.Harness, c.getenv)
	}
	env := c.probeEnv(s, installed)
	env.RefreshGatewayInfo = refreshGatewayInfo
	probe := router.ProbePools(ctx, cat, env)
	prices := modelprice.Snapshot{}
	if s.BenchSourceOn("modelsdev") {
		prices = modelprice.Load(c.Home, c.getenv)
	}
	probe.OpenCodePrices = &prices
	c.keepUsage(probe)
	r := &router.Router{Catalog: cat, Probe: probe, Discovered: c.discovered(), Pacing: s.Pacing, Gateway: gatewaySettings(s)}
	if len(probe.Local) > 0 {
		r.LoadTimes = loadtime.All(loadtime.Read(filepath.Join(statedir.Dir(c.Home, c.getenv), "local-engines")))
	}
	if s.Learn {
		l := c.LearningReport(runrec.Load(runrec.DirFor(c.Home, c.getenv), c.now().Add(-OutcomeMaxAge)), repo)
		r.Outcomes = l.Stats
		if len(l.Areas) > 0 {
			area := evidence.TaskArea(prompt)
			for k, samples := range l.Areas {
				if a, ok := samples[area]; ok {
					s := r.Outcomes[k]
					s.Area = a.AreaRating
					r.Outcomes[k] = s
				}
			}
		}
	}
	// The CLI starts in the working directory whatever --repo says, so
	// the rules for that folder hold as well: its path rules, and its own
	// project's rules. --repo can add rules, never take one away.
	roots := config.RuleRoots(repo)
	if here := c.cwd(); !config.SameDir(here, repo) {
		for _, root := range config.RuleRoots(here) {
			if !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
		// The folders may share files (two folders of one repository):
		// a rule both read is one rule.
		mine := config.LoadRepo(here)
		for i, ru := range mine.Rules {
			dup := false
			for _, have := range s.Rules {
				dup = dup || (have.Project && have.Name == ru.Name && (have.File == mine.RuleFiles[i] || config.SameFile(have.File, mine.RuleFiles[i])))
			}
			if !dup {
				s.Rules = append(s.Rules, config.Rule{RouteRule: ru, Project: true, File: mine.RuleFiles[i]})
			}
		}
		for _, w := range mine.Warnings {
			if !slices.Contains(s.Warnings, w) {
				s.Warnings = append(s.Warnings, w)
			}
		}
	}
	return &state{r: r, settings: s, roots: roots, home: c.Home}, nil
}

// probeEnv is what the pool probe reads, for these settings.
func (c *Core) probeEnv(s config.Settings, installed func(string) bool) router.ProbeEnv {
	key, refused := c.probeGatewayKey(s)
	var stopped func([]router.LocalEngine) []router.LocalEngine
	if s.LocalStartOnRoute {
		stopped = StoppedEngines
	}
	var busy func(context.Context) *router.GPUBusy
	if s.LocalBusyGate {
		busy = GPUBusy
	}
	return router.ProbeEnv{
		Stopped: stopped, GPUBusy: busy, CanWake: CanWake, WakeNeed: WakeNeed,
		Home: c.Home, Getenv: c.getenv, Now: c.now(), GatewayURL: s.GatewayURL, GatewayKey: key, GatewayKeyRefused: refused,
		GatewayKind: gatewaySettings(s).Kind,
		LocalURLs:   s.LocalURLs, GPU: gpuName(s.LocalGPU),
		Installed: installed, Live: c.Live, CodexLoginMode: c.codexLoginMode(s.AutoDiscover), SignedIn: c.signedIn(s.AutoDiscover), Account: c.account(s.VendorUsage, s.AutoDiscover),
	}
}

// gatewaySettings are config.toml's settings for the gateway in use:
// its kind and cost, and what you said about each of its models.
func gatewaySettings(s config.Settings) router.GatewaySettings {
	name, g, ok := s.GatewayFor(s.GatewayURL)
	if !ok {
		return router.GatewaySettings{}
	}
	out := router.GatewaySettings{Name: name, Kind: g.Kind, Cost: g.Cost, Models: map[string]router.GatewayModelSetting{}}
	for m, gm := range g.Models {
		out.Models[m] = router.GatewayModelSetting{Is: gm.Is, Cost: gm.Cost}
	}
	return out
}

// GatewayModels are the gateway's models as routing sees them (see
// router.Router.GatewayModels), with only the gateway asked, and the
// gateway's config.toml name ("" when it is set only by AFK_GATEWAY_URL).
func (c *Core) GatewayModels(ctx context.Context, repo string) ([]router.GatewayModel, router.HarnessState, string, error) {
	s, err := c.LoadSettings(repo)
	if err != nil {
		return nil, router.HarnessState{}, "", err
	}
	cat, err := router.LoadCatalog(c.Home, c.getenv)
	if err != nil {
		return nil, router.HarnessState{}, "", err
	}
	e := c.probeEnv(s, func(string) bool { return false })
	probe := router.ProbeGateway(ctx, e)
	r := &router.Router{Catalog: cat, Probe: probe, Gateway: gatewaySettings(s)}
	return r.GatewayModels(), probe.Harnesses[router.GatewayKey], r.Gateway.Name, nil
}

// LocalEngines are the inference engines on this machine, with their
// chat and embedding models. Only the engines are probed.
func (c *Core) LocalEngines(ctx context.Context) ([]router.LocalEngine, error) {
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		return nil, err
	}
	e := router.ProbeEnv{Home: c.Home, Getenv: c.getenv, Now: c.now(), LocalURLs: s.LocalURLs, Live: c.Live}
	usable, noAPI, embed := router.ProbeLocal(ctx, e)
	return append(append(usable, noAPI...), embed...), nil
}

// OutcomeMaxAge is how far back run records count: models and CLIs
// change.
const OutcomeMaxAge = 180 * 24 * time.Hour

// OutcomesPerRoute is how many of a route's newest runs count, for each
// signal.
const OutcomesPerRoute = 30

// AskedAgainWithin is how soon after a run the same task, sent on another
// route, counts against the first one.
const AskedAgainWithin = 24 * time.Hour

// Outcomes tallies what run records (newest first) say about each CLI,
// model and task class: your ratings, which side of a race you kept, the
// race's check, the exit status, whether you launched AFK's pick from the
// route card or picked another row over it, and whether you sent the same
// task again on another route soon after. Runs with no task class don't
// count. A "wrong pick" on a route you pinned yourself says nothing about
// the router, so it is left out, and so is a pinned route's card pick.
func Outcomes(recs []runrec.Record) map[router.OutcomeKey]router.OutcomeStats {
	out, _ := OutcomeReport(recs, "")
	return out
}

// OutcomeReport adds local, repeated verification to the ordinary
// cross-project signals and returns the run IDs behind those votes.
func OutcomeReport(recs []runrec.Record, repo string) (map[router.OutcomeKey]router.OutcomeStats, map[router.OutcomeKey][]string) {
	scope := CheckoutID(repo)
	refs := map[router.OutcomeKey][]string{}
	type vote struct {
		key   router.OutcomeKey
		patch string
	}
	used := map[vote]bool{}
	out := map[router.OutcomeKey]router.OutcomeStats{}
	again := askedAgain(recs)
	room := func(a, b int) bool { return a+b < OutcomesPerRoute }
	for i, rec := range recs {
		if rec.Route.TaskClass == "" || rec.Route.Harness == "" {
			continue
		}
		k := recKey(rec)
		st := out[k]
		seen := false
		verified := false
		v := vote{k, rec.Patch}
		if rec.Proof != nil && rec.Proof.Checkout == scope && scope != "" && ValidProof(rec) && !used[v] && room(st.Improved, st.Regressed) {
			if rec.Proof.Verdict == "improved" {
				st.Improved++
			} else {
				st.Regressed++
			}
			refs[k] = append(refs[k], rec.ID)
			used[v], seen, verified = true, true, true
		}
		if rec.Outcome != nil && !(*rec.Outcome == runrec.WrongPick && rec.Route.Pinned) && st.Runs() < OutcomesPerRoute {
			switch *rec.Outcome {
			case runrec.Solved:
				st.Solved, seen = st.Solved+1, true
			case runrec.Partly:
				st.Partly, seen = st.Partly+1, true
			case runrec.WrongPick:
				st.Wrong, seen = st.Wrong+1, true
			}
		}
		if rc := rec.Race; rc != nil {
			if rc.Kept != nil && room(st.Kept, st.NotKept) {
				if *rc.Kept {
					st.Kept++
				} else {
					st.NotKept++
				}
				seen = true
			}
			if !verified && rc.Check != nil && room(st.CheckPass, st.CheckFail) {
				if *rc.Check == 0 {
					st.CheckPass++
				} else {
					st.CheckFail++
				}
				seen = true
			}
		}
		// 130 is a run you stopped; below 0 is no exit status at all.
		// A session you worked in yourself ends however you quit it, so a
		// run in AFK counts only when it was headless. Older records don't
		// say, and don't count.
		if rec.Exit >= 0 && rec.Exit != 130 && (rec.Where != "here" || rec.Headless) && room(st.ExitOK, st.ExitFailed) {
			if rec.Exit == 0 {
				st.ExitOK++
			} else {
				st.ExitFailed++
			}
			seen = true
		}
		if rec.Pick == runrec.PickAFK && !rec.Route.Pinned && room(st.Taken, st.PassedOver) {
			st.Taken, seen = st.Taken+1, true
		}
		if rec.PromptHash != "" && rec.Where == "here" && rec.Turn <= 1 && st.Asked < OutcomesPerRoute {
			st.Asked, seen = st.Asked+1, true
			if again[i] {
				st.AskedAgain++
			}
		}
		if seen {
			st.Seen++
		}
		out[k] = st
		// Picking another row is a signal about the row AFK had picked.
		// A row on the same CLI and model (another effort) is not.
		if po := rec.PassedOver; rec.Pick == runrec.PickYours && po != nil && po.Harness != "" {
			pk := router.OutcomeKey{Harness: po.Harness, Model: po.Model, TaskClass: rec.Route.TaskClass}
			if pk != k {
				if ps := out[pk]; room(ps.Taken, ps.PassedOver) {
					// Seen stays the runs of the route itself.
					ps.PassedOver++
					out[pk] = ps
				}
			}
		}
	}
	return out, refs
}

func recKey(rec runrec.Record) router.OutcomeKey {
	return router.OutcomeKeyFor(rec.Route.Harness, rec.Route.CanonicalModel, rec.Route.Model, rec.Route.TaskClass)
}

// askedAgain says, for each record (newest first), whether you sent the
// same task again on another CLI or model within AskedAgainWithin of its
// end. Only runs in AFK count (where "here") that began a conversation or
// were no part of one: a follow-up such as "continue" says nothing.
func askedAgain(recs []runrec.Record) []bool {
	out := make([]bool, len(recs))
	byHash := map[string][]int{}
	for i, r := range recs {
		if r.PromptHash != "" && r.Where == "here" && r.Route.Harness != "" && r.Turn <= 1 {
			byHash[r.PromptHash] = append(byHash[r.PromptHash], i)
		}
	}
	at := func(s string) (time.Time, bool) {
		t, err := time.Parse(time.RFC3339, s)
		return t, err == nil
	}
	for _, idx := range byHash {
		if len(idx) < 2 {
			continue
		}
		for _, i := range idx {
			a := recs[i]
			end, ok := at(a.EndedAt)
			if !ok {
				continue
			}
			ka := router.OutcomeKeyFor(a.Route.Harness, a.Route.CanonicalModel, a.Route.Model, "")
			for _, j := range idx {
				b := recs[j]
				if j == i || (a.Conversation != "" && a.Conversation == b.Conversation) {
					continue
				}
				if router.OutcomeKeyFor(b.Route.Harness, b.Route.CanonicalModel, b.Route.Model, "") == ka {
					continue
				}
				start, ok := at(b.StartedAt)
				if ok && !start.Before(end) && start.Sub(end) <= AskedAgainWithin {
					out[i] = true
					break
				}
			}
		}
	}
	return out
}

// DiscoveredMaxAge is how long ~/.config/afk/discovered-models.json is
// trusted. Only the old bash engine's model sync wrote it, and nothing
// refreshes it now, so an old copy would keep offering models a CLI may
// no longer have.
const DiscoveredMaxAge = 7 * 24 * time.Hour

// discovered reads the models the CLIs reported, if any: a file named by
// AFK_DISCOVERED_MODELS_FILE always, ~/.config/afk/discovered-models.json
// only while it is younger than DiscoveredMaxAge.
func (c *Core) discovered() []router.DiscoveredModel {
	p, explicit := c.getenv("AFK_DISCOVERED_MODELS_FILE"), true
	if p == "" {
		p, explicit = c.discoveredPath(), false
	}
	if !explicit && c.discoveredStale() {
		return nil
	}
	var d struct {
		Models []router.DiscoveredModel `json:"models"`
	}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	return d.Models
}

func (c *Core) discoveredPath() string {
	p := filepath.Join(statedir.CacheDir(c.Home, c.getenv), "discovered-models.json")
	if _, err := os.Stat(p); err != nil {
		// Older AFK versions wrote it to ~/.config/afk only.
		return filepath.Join(c.Home, ".config", "afk", "discovered-models.json")
	}
	return p
}

func (c *Core) discoveredStale() bool {
	fi, err := os.Stat(c.discoveredPath())
	return err == nil && c.now().Sub(fi.ModTime()) > DiscoveredMaxAge
}

// DiscoveredWarning is a line for the person when an old
// discovered-models.json is being ignored, or "".
func (c *Core) DiscoveredWarning() string {
	if c.getenv("AFK_DISCOVERED_MODELS_FILE") != "" || !c.discoveredStale() {
		return ""
	}
	return c.discoveredPath() + " is more than 7 days old and nothing updates it any more, so it is ignored; delete it to drop this note"
}

// A task is routed as its first round, on code.
const routeRound = 1

var routeSurfaces = []string{"code"}

// taskFields are the stage, risk and benchmark class the decision's task
// is routed as: what a route the router picks for it carries.
func (d *decision) taskFields() (stage, risk, class string) {
	stage, risk, err := router.TaskRoute(d.task, d.prefer)
	if err != nil {
		return "", "", ""
	}
	return stage, risk, router.TaskClass(stage, risk, routeSurfaces, routeRound, 0)
}

// routeIn is route with the limits in lim (OnlyHarnesses, OnlyPool,
// ExcludePools, OnlyEngineURL).
func (st *state) routeIn(task, prefer string, lim router.Input) (router.Route, bool, error) {
	stage, risk, err := router.TaskRoute(task, prefer)
	if err != nil {
		return router.Route{}, false, err
	}
	pf := st.settings.PreferFree || prefer == "cheap" || task == "quick"
	r := st.r.Select(router.Input{
		Stage: stage, Risk: risk, Round: routeRound, Surfaces: routeSurfaces,
		OnlyHarnesses: lim.OnlyHarnesses, OnlyPool: lim.OnlyPool, ExcludePools: lim.ExcludePools, OnlyPools: lim.OnlyPools, OnlyEngineURL: lim.OnlyEngineURL, DirectLocalTrial: lim.DirectLocalTrial,
		KeepModel: lim.KeepModel, Pinned: lim.Pinned, Pictures: lim.Pictures,
		Light:      task == "quick",
		Rules:      st.rulesFor(task),
		GatewayURL: st.settings.GatewayURL, AllowMetered: st.settings.AllowMetered || lim.AllowMetered,
		PreferFree: pf, AllowFreeReviewers: st.settings.AllowFreeReviewers, SecurityModels: st.settings.SecurityModels,
	})
	if r.IsFallback() {
		return r, false, nil
	}
	st.labelGateway(&r)
	if r.GatewayURL != nil {
		if g, ok := st.r.ListedGatewayModel(r.Model); ok && g.CostClass() == r.CostClass && g.CanCarryHistory(r.GatewayKind) {
			r.GatewayIdentity = g.Identity()
		}
	}
	return r, true, nil
}

// sameGateway reports whether two gateway addresses are the same gateway.
func sameGateway(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// costSaidBy says who set a gateway model's cost, for a message.
func costSaidBy(from string) string {
	switch from {
	case router.FromYou:
		return "you set it so"
	case router.FromGatewaySetting:
		return "the gateway's cost setting says so"
	}
	return "the gateway reports a price"
}

// labelGateway names the gateway a gateway route goes through, and the
// engine and host behind it, from your config.
func (st *state) labelGateway(r *router.Route) {
	if !strings.HasSuffix(r.LaunchClass, "-gateway") || r.GatewayURL == nil {
		return
	}
	if name, g, ok := st.settings.GatewayFor(*r.GatewayURL); ok {
		r.GatewayName, r.GatewayKind, r.Engine, r.EngineHost = name, g.Kind, g.Engine, g.Host
		return
	}
	if *r.GatewayURL == st.settings.GatewayURL {
		r.GatewayName = st.settings.GatewayName
	}
}

// UsageError is a request that can't be routed as asked (exit 2).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// NotInstalledError is a CLI that is not here (exit 3).
type NotInstalledError struct{ Msg string }

func (e *NotInstalledError) Error() string { return e.Msg }

// NoRouteError is a task nothing here can do (exit 4).
type NoRouteError struct{ Msg string }

func (e *NoRouteError) Error() string { return e.Msg }

// AnswerModeError is an answer-mode call (afk serve, a key with no
// folder) that only CLIs which can't run with their tools off could take.
// Harness is the CLI, when one was named.
type AnswerModeError struct{ Harness, Why string }

func (e *AnswerModeError) Error() string {
	if e.Why != "" {
		return e.Why
	}
	if e.Harness != "" {
		return e.Harness + " can't be run with its tools switched off, so a call with no folder can't reach it: it could read your files. Give the key a folder (afk keys set <name> --dir <folder>) to use " + e.Harness
	}
	return "none of the CLIs here can be run with their tools switched off, which a call with no folder needs"
}

// PlanRunsError is a request that only a CLI's own sign-in could answer,
// made with RouteFlags.NoPlan. Harness is the CLI, when one was named.
type PlanRunsError struct{ Harness string }

func (e *PlanRunsError) Error() string {
	if e.Harness != "" {
		return e.Harness + " would run on its own sign-in, and serve.plan_runs is off"
	}
	return "only a CLI on its own sign-in could answer this, and serve.plan_runs is off"
}

// planPools are the pools a CLI's own sign-in serves: every pool the
// catalog doesn't mark free.
func planPools(cat *router.Catalog) []string {
	if cat == nil {
		return nil
	}
	seen := map[string]bool{}
	for id, meta := range cat.Pools {
		if meta.CostClass != "free" || planPoolRE.MatchString(id) {
			seen[id] = true
		}
	}
	for _, c := range cat.Candidates {
		if _, known := cat.Pools[c.EntitlementPool]; !known && c.EntitlementPool != "" && c.EntitlementPool != router.LocalPool && c.EntitlementPool != gatewayPool {
			seen[c.EntitlementPool] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// In is the same engine working in another directory.
func (c *Core) In(dir string) *Core {
	return &Core{
		Home: c.Home, Getenv: c.Getenv, Harness: c.Harness, Cwd: dir, Live: c.Live, Now: c.Now,
		Installed: c.Installed, Environ: c.Environ, CodexLogin: c.CodexLogin, SignIn: c.SignIn,
		Accounts: c.Accounts, NoTerminal: c.NoTerminal, Headless: c.Headless, ReuseSignIn: c.ReuseSignIn, Hooks: c.Hooks,
		NoVendorUsage: c.NoVendorUsage,
	}
}

// decision is a routed request: the route chosen and what it was chosen
// from, so the alternatives (Explain) or the next route (Print) can be
// asked for the same way.
type decision struct {
	st        *state
	repo      string
	task      string
	prefer    string
	guessed   bool
	installed []string
	// pinH and pinM are the CLI and model after --model was resolved.
	pinH, pinM string
	// list is the CLIs the route may use.
	list   []string
	effort string
	// mode is the permission mode asked for, and where it came from.
	mode, modeSource string
	// choice is the route: a router.Route, or the pinned route's map.
	choice any
	// exclude are the pools the route must stay off (RouteFlags.NoPlan,
	// RouteFlags.AvoidPools), and only, when set, the ones it must stay on
	// (RouteFlags.OnlyPools).
	exclude, only []string
	// mcpNote says what the MCP servers the prompt names did to the
	// route; mcpHave, when set, are the only CLIs that have them.
	mcpNote string
	mcpHave []string
}

// decide routes a prompt: checks the flags, finds the installed CLIs and
// asks the router.
func (c *Core) decide(ctx context.Context, f engine.RouteFlags, prompt string) (*decision, error) {
	return c.decideHeld(ctx, f, prompt, nil, nil)
}

// enginePin identifies a discovered off-plan model. Literal model IDs
// (including IDs with a slash) take precedence over qualified aliases.
func enginePin(r *router.Router, requested string) (model, source string) {
	pr := r.Probe
	if pr == nil || requested == "" {
		return requested, ""
	}
	gateway := pr.Harnesses[router.GatewayKey].Models
	if contains(gateway, requested) {
		return requested, "gateway"
	}
	for _, le := range pr.Local {
		if contains(le.Models, requested) {
			return requested, "local"
		}
	}
	prefix, id, ok := strings.Cut(requested, "/")
	if ok && prefix != "" {
		if prefix == "gateway" && contains(gateway, id) {
			return id, "gateway"
		}
		for _, le := range pr.Local {
			if prefix == le.Engine && contains(le.Models, id) {
				return id, "local"
			}
		}
	}
	if r.Catalog != nil {
		for _, c := range r.Catalog.Candidates {
			if c.RequiresGateway && c.Harness == "claude" && c.CanonicalModel == requested && contains(gateway, c.Model) {
				return c.Model, "gateway"
			}
		}
	}
	return requested, ""
}

// decideHeld is decide for a follow-up that keeps its conversation's
// route. held is that route, and f pins its CLI and model. A route through
// a gateway or to a local model is checked against the rules as what it
// is: the pin alone would be read as the CLI on its own sign-in.
func (c *Core) decideHeld(ctx context.Context, f engine.RouteFlags, prompt string, held, restart *engine.Route) (*decision, error) {
	d, err := c.decideAny(ctx, f, prompt, held, restart)
	if err != nil || !f.Pictures {
		return d, err
	}
	// A route that was named, held or restarted skipped the router's own
	// check of what takes pictures.
	r, err := toEngineRoute(d.choice)
	if err != nil {
		return nil, err
	}
	if !d.st.r.RouteTakesPictures(r) {
		return nil, &NoRouteError{fmt.Sprintf("this task has pictures, and AFK doesn't know that %s / %s takes them", r.Harness, r.Model)}
	}
	return d, nil
}

func (c *Core) decideAny(ctx context.Context, f engine.RouteFlags, prompt string, held, restart *engine.Route) (*decision, error) {
	repo := f.Repo
	if repo == "" {
		repo = c.Cwd
	}
	settings, err := c.LoadSettings(repo)
	if err != nil {
		return nil, err
	}
	// --prefer wins over the project's and your config's route.prefer.
	prefer := f.Prefer
	if prefer == "" {
		prefer = settings.Prefer
	}
	if prefer == "" {
		prefer = "balanced"
	}
	if !contains(router.Prefers, prefer) {
		return nil, &UsageError{"--prefer must be balanced, cheap or best"}
	}
	switch f.Effort {
	case "", "low", "medium", "high":
	default:
		return nil, &UsageError{"--effort must be low, medium or high"}
	}
	task, guessed := f.Task, false
	if task == "" {
		task, guessed = router.GuessTask(prompt), true
	}
	if _, _, err := router.TaskRoute(task, prefer); err != nil {
		return nil, &UsageError{"unknown --task " + task}
	}
	installed := c.InstalledRoutable()
	// A CLI asked for by name that can't run says why, even when nothing
	// else can either.
	if f.Harness != "" && !contains(installed, f.Harness) {
		found := strings.Join(installed, ",")
		if found == "" {
			found = "none AFK can run"
		}
		return nil, &NotInstalledError{fmt.Sprintf("%s (found: %s)", c.NotRoutableReason(f.Harness), found)}
	}
	if len(installed) == 0 {
		return nil, &NotInstalledError{"none of " + strings.Join(Routable, " ") + " is installed"}
	}
	if f.Avoid != "" {
		var left []string
		for _, h := range installed {
			if h != f.Avoid {
				left = append(left, h)
			}
		}
		if f.Harness == f.Avoid {
			return nil, &UsageError{f.Avoid + " asked for this, so AFK doesn't send it back to " + f.Avoid}
		}
		if len(left) == 0 {
			return nil, &NotInstalledError{"no CLI other than " + f.Avoid + " is installed"}
		}
		installed = left
	}
	if f.Tools != "" {
		var left []string
		for _, h := range installed {
			if m, ok := harness.ManifestFor(h); ok && m.CompletionFlags("x") != nil {
				left = append(left, h)
			}
		}
		if f.Harness != "" && !contains(left, f.Harness) {
			return nil, &UsageError{f.Harness + " can't take a caller's tools yet: AFK knows how to offer them to " + strings.Join(ToolCLIs(), ", ") + " only"}
		}
		if len(left) == 0 {
			return nil, &NotInstalledError{"none of the CLIs installed can take a caller's tools (" + strings.Join(ToolCLIs(), ", ") + " can)"}
		}
		installed = left
	}
	if f.Pictures {
		installed = slices.DeleteFunc(slices.Clone(installed), func(h string) bool {
			m, _ := harness.ManifestFor(h)
			return m.Pictures.Input == ""
		})
		if len(installed) == 0 || f.Harness != "" && !contains(installed, f.Harness) {
			return nil, &NotInstalledError{"this task has pictures, and AFK knows of no way to give them to " + cmp.Or(f.Harness, "any CLI installed here")}
		}
	}
	pinH, pinM := f.Harness, f.Model
	if pinH != "" && !contains(installed, pinH) {
		return nil, &NotInstalledError{fmt.Sprintf("%s (found: %s)", c.NotRoutableReason(pinH), strings.Join(installed, ","))}
	}
	cands := installed
	if pinH != "" {
		cands = []string{pinH}
	}
	engine.ReportProgress(ctx, engine.Progress{Kind: "start", Task: task, Guessed: guessed, Prefer: prefer, Harnesses: cands})
	st, err := c.loadForTurn(ctx, repo, restart != nil && restart.IsGateway() || held != nil && held.IsGateway(), prompt)
	if err != nil {
		return nil, err
	}
	if pinM != "" && pinH == "" {
		served := st.r.ServedBy(pinM, installed, st.settings.AllowMetered)
		pinH, pinM, err = servingCLI(pinM, served, f.Stay, installed)
		if err != nil {
			// A CLI on an API key is not AFK's to pick for a model named
			// alone; the reason is said, since it may be why none serves it.
			if ue, ok := err.(*UsageError); ok && len(served) == 0 {
				// Only of a CLI that would serve it on its key: a model
				// nobody serves is not put down to a key.
				ue.Msg += apiKeyHint(st.r, st.r.KeyedServing(f.Model, installed), st.settings.AllowMetered)
				if !st.settings.AllowMetered {
					ue.Msg += extraServeHint(st.r, f.Model, installed)
				}
			}
			return nil, err
		}
	}
	mode, modeSource, err := c.permMode(settings, f.Perm, task)
	if err != nil {
		return nil, err
	}
	if f.PermIsDefault && modeSource == "flag" {
		modeSource = "default"
		if r := c.repoMode(settings); r != "" && harness.ModeRank(r) < harness.ModeRank(mode) {
			mode, modeSource = r, "project"
		}
	}
	d := &decision{
		st: st, repo: repo, task: task, prefer: prefer, guessed: guessed, installed: installed,
		pinH: pinH, pinM: pinM, list: installed, effort: f.Effort, mode: mode, modeSource: modeSource,
	}
	if pinH != "" {
		d.list = []string{pinH}
	}
	// An answer-mode call (afk serve, a key with no folder) goes only to
	// a CLI that can run with its tools, MCP servers and skills off.
	if mode == "answer" {
		var can []string
		why := ""
		for _, h := range d.list {
			man, ok := harness.ManifestFor(h)
			if !ok || !man.CanAnswer(true) {
				continue
			}
			if man.Modes.AnswerOnly != "" {
				if err := c.answerVersionOK(ctx, h, man.Modes.AnswerOnly); err != nil {
					why = err.Error()
					continue
				}
			}
			can = append(can, h)
		}
		if len(can) == 0 {
			if pinH == "" {
				why = ""
			}
			return nil, &AnswerModeError{Harness: pinH, Why: why}
		}
		d.list = can
	}
	if f.NoPlan {
		d.exclude = planPools(st.r.Catalog)
	}
	if f.OwnSignIn {
		d.exclude = append(d.exclude, gatewayPool, router.LocalPool)
	}
	if f.Pools != nil {
		d.exclude = append(d.exclude, f.Pools.Avoid...)
		d.only = f.Pools.Only
	}
	// With shared plan limits on, a plan that has no shared room now is
	// left out of an unpinned route, so the run takes another plan
	// instead of picking that one and being refused at the start. A
	// pinned CLI keeps its pick and gets the refusal, which says why.
	var sharedBusy []string
	if pinH == "" {
		if busy, err := c.SharedPlanBlocks(st.settings); err == nil {
			for pool := range busy {
				sharedBusy = append(sharedBusy, pool)
			}
			sort.Strings(sharedBusy)
		}
	}
	if restart != nil {
		return d.restartDecision(*restart)
	}
	if held != nil && pinH == held.Harness && pinM == held.Model && (held.IsGateway() || held.IsLocal()) {
		if f.NoPlan && contains(d.exclude, held.EntitlementPool) {
			return nil, &PlanRunsError{Harness: pinH}
		}
		now := *held
		if held.IsGateway() {
			// What the gateway model costs is read again every turn: a
			// model that was free or on a plan when the conversation began
			// may be billed per token now.
			// The models listed are the gateway in use's: a conversation
			// on another gateway can't be checked against them.
			if g, ok := st.r.ListedGatewayModel(held.Model); ok && sameGateway(held.GatewayURL, st.settings.GatewayURL) {
				cls := g.CostClass()
				// A conversation you began by typing a pay-per-token model
				// yourself carries on there; any other doesn't while
				// pay-per-token routes are off.
				yours := held.MeteredByYou && !f.NotYourPin
				if cls == router.MeteredPool && !st.settings.AllowMetered && !yours {
					when := " now"
					if held.CostClass == router.MeteredPool {
						when = ""
					}
					return nil, &NoRouteError{fmt.Sprintf("this conversation is on %s / %s %s, and %s is billed per token%s (%s). Pay-per-token routes are off, so it doesn't carry on there (turn on route.allow_metered to carry on, set its cost with afk gateway set %s cost ..., or start a new conversation and name %s yourself to run it billed per token)", pinH, pinM, held.HowLaunched(), pinM, when, costSaidBy(g.CostFrom), pinM, pinM)}
				}
				if cls != router.CostUnknown && cls != now.CostClass {
					now.CostClass = cls
					now = now.WithPay()
				}
			}
		}
		if name := st.r.HeldRuledOut(now.Harness, now.LaunchClass, now.EntitlementPool, now.CostClass, st.rulesFor(task)); name != "" {
			return nil, &NoRouteError{fmt.Sprintf("the rule %q doesn't allow %s / %s %s for this task here, and that is the route this conversation is on; AFK never sets a rule aside (afk rules lists them)", name, pinH, pinM, held.HowLaunched())}
		}
		d.choice = now
		return d, nil
	}
	source, qualified := "", false
	if pinH == "claude" && pinM != "" && !f.OwnSignIn && router.PlanCLI(st.r.PoolFor(pinH, f.Model)) != pinH {
		if raw, via := enginePin(st.r, f.Model); via != "" {
			pinM, source, qualified = raw, via, raw != f.Model
		}
	}
	if pinH != "" && pinM != "" && !f.OwnSignIn && (qualified || router.PlanCLI(st.r.PoolFor(pinH, pinM)) != pinH) {
		// A model the CLI's own plan doesn't serve, which it reaches
		// through a gateway or a local engine: the pin runs it there,
		// with that route's config and key. On the CLI's own sign-in it
		// would only be refused as a model the plan doesn't have.
		// Keep an engine-qualified choice on that engine even when
		// the same raw ID is offered by another provider.
		onlyPool := ""
		if qualified {
			onlyPool = router.LocalPool
			if source == "gateway" {
				onlyPool = gatewayPool
			}
		}
		keep := func(m, canonical string) bool {
			return m == pinM && (!qualified || source == "gateway" || canonical == f.Model)
		}
		// A pin you type is yours to make on a pay-per-token gateway
		// model too, as on a CLI that bills a key; a served call or a
		// follow-up didn't name one, so it keeps route.allow_metered.
		r, ok, err := st.routeIn(task, prefer, router.Input{OnlyHarnesses: []string{pinH}, OnlyPool: onlyPool, ExcludePools: d.exclude, OnlyPools: d.only, KeepModel: keep, Pinned: true,
			AllowMetered: !f.NotYourPin && held == nil})
		if err == nil && ok && r.Model == pinM && (strings.HasSuffix(r.LaunchClass, "-gateway") || r.LaunchClass == router.LocalLaunch) {
			if f.Effort != "" {
				r.Effort = f.Effort
			}
			// You typed this pay-per-token model yourself: a conversation
			// it starts carries on there with route.allow_metered off.
			r.Pinned = !f.NotYourPin && held == nil
			r.MeteredByYou = r.Pinned && r.CostClass == router.MeteredPool
			d.choice = r
			return d, nil
		}
		// A discovered local or gateway model rejected by routing
		// policy must not fall through to the CLI's own login.
		blocked := func(source string) error {
			why := "check the active route rules and pool limits"
			if task == "review" && !st.settings.AllowFreeReviewers {
				why = "review policy excludes local and gateway models (route.allow_free_reviewers)"
			}
			return &NoRouteError{fmt.Sprintf("no eligible %s route for %s / %s on %s: %s. Choose another model or clear the pin", source, pinH, pinM, task, why)}
		}
		// The gateway lists the model but its pool is set aside after a
		// failed run: say so, rather than send the model to the CLI's own
		// sign-in, which doesn't have it.
		if pr := st.r.Probe; source == "gateway" {
			if p, ok := pr.Pools[gatewayPool]; ok && p.State != "available" {
				why := p.State
				if p.DegradedReason != nil && *p.DegradedReason != "" {
					why = *p.DegradedReason
					if i := strings.IndexByte(why, '\n'); i > 0 {
						why = why[:i]
					}
				}
				return nil, &NoRouteError{fmt.Sprintf("the gateway that serves %s is set aside after a failed run (%s); afk pools clear %s tries it again", pinM, why, gatewayPool)}
			}
			for _, g := range st.r.GatewayModels() {
				if g.Name == pinM && g.Cost == router.GatewayCostMetered && !st.settings.AllowMetered && (f.NotYourPin || held != nil) {
					return nil, &NoRouteError{fmt.Sprintf("%s is billed per token (%s), and pay-per-token routes are off, so a route you didn't type yourself doesn't go there (turn on route.allow_metered, or set its cost with afk gateway set %s cost ...)", pinM, costSaidBy(g.CostFrom), pinM)}
				}
			}
			return nil, blocked("gateway")
		}
		if source == "local" {
			return nil, blocked("local")
		}
	}
	if pinH != "" && pinM != "" {
		// A pinned route runs the CLI on its own sign-in, unless the
		// catalog says that model there is free.
		// A CLI on an API key is still on its own sign-in: AFK knows of
		// the key from a variable, and that is not enough to send a
		// served call there with serve.plan_runs off.
		if pool := st.r.PoolFor(pinH, pinM); f.NoPlan && (pool == "" || contains(d.exclude, pool) || st.r.OnAPIKey(pinH) != "") {
			return nil, &PlanRunsError{Harness: pinH}
		}
		if pool := limitPool(st.r, pinH, pinM); f.Pools != nil && ((pool != "" && contains(f.Pools.Avoid, pool)) || (len(d.only) > 0 && !contains(d.only, pool))) {
			if pool == "" {
				pool = "a pool AFK can't name"
			}
			return nil, &NoRouteError{fmt.Sprintf("%s / %s draws on %s, which this run is kept off", pinH, pinM, pool)}
		}
		// A served call names its route, but the caller isn't you: a CLI
		// that bills a key is not started for it with pay-per-token
		// routes off.
		if why := st.r.OnAPIKey(pinH); why != "" && f.NotYourPin && !st.settings.AllowMetered {
			return nil, &NoRouteError{fmt.Sprintf("%s runs on an API key (%s), which is billed per token, and pay-per-token routes are off, so a route named through afk serve or afk acp doesn't go there (turn on route.allow_metered to allow it, or take the key away from the environment AFK runs in, to run on the plan)", pinH, why)}
		}
		// A model named with no CLI: the CLI is AFK's pick, whatever
		// entry of the catalog matched the model (one the CLI reaches
		// through a gateway that isn't there runs on the CLI's own
		// sign-in). With pay-per-token routes off AFK doesn't pick a CLI
		// that bills a key; naming the CLI is how you say so. (A
		// follow-up that keeps its route names its CLI, and a served
		// call was refused above.)
		if why := st.r.OnAPIKey(pinH); why != "" && f.Harness == "" && !st.settings.AllowMetered {
			return nil, &NoRouteError{fmt.Sprintf("%s would run on %s here, and %s runs on an API key (%s), which is billed per token, and pay-per-token routes are off (turn on route.allow_metered to route there, name the CLI with --harness %s to run it on the key, or take the key away to run on the plan)", pinM, pinH, pinH, why, pinH)}
		}
		// A rule holds for a route pinned by hand too.
		if name, unsure := st.r.RuledOut(pinH, pinM, st.rulesFor(task)); unsure {
			return nil, &NoRouteError{fmt.Sprintf("AFK can't tell which plan or price %s / %s runs on, so the rule %q stops it for this task here; AFK never sets a rule aside (afk rules lists them)", pinH, pinM, name)}
		} else if name != "" {
			return nil, &NoRouteError{fmt.Sprintf("the rule %q doesn't allow %s / %s for this task here; AFK never sets a rule aside (afk rules lists them)", name, pinH, pinM)}
		}
		if pinH == "opencode" && st.r.Probe.OpenCodeCost(pinM) != modelprice.Free && !st.settings.AllowMetered &&
			(held != nil || f.NotYourPin || f.Harness == "" || strings.HasPrefix(pinM, "opencode/")) {
			return nil, &NoRouteError{"OpenCode price is unverified or metered for " + pinM + ". Run afk bench sync and check afk bench models"}
		}
		// A conversation that began on the plan is not carried on to an
		// API key unasked. The CLI was AFK's pick, and with pay-per-token
		// routes off AFK doesn't pick one that bills a key.
		if why := st.r.OnAPIKey(pinH); why != "" && held != nil && held.PoolQuotaSource != router.SourceAPIKey && !st.settings.AllowMetered {
			return nil, &NoRouteError{fmt.Sprintf("this conversation is on %s / %s, and %s now runs on an API key (%s), which is billed per token, and pay-per-token routes are off (turn on route.allow_metered to carry on there, or take the key away to run on the plan)", pinH, pinM, pinH, why)}
		}
		// Extra usage is billed beyond the plan. A served call or a
		// follow-up didn't name it, so with pay-per-token routes off it
		// doesn't start there; a pin you type does, and says so.
		if pool := st.r.PoolFor(pinH, pinM); (f.NotYourPin || held != nil) && !st.settings.AllowMetered && st.r.OnAPIKey(pinH) == "" &&
			router.PlanCLI(pool) == pinH && st.r.Probe != nil && router.OnExtra(st.r.Probe.Pools[pool]) {
			return nil, &NoRouteError{fmt.Sprintf("the %s plan is spent and a run on %s / %s would draw on its extra usage, which is billed beyond the plan, and pay-per-token routes are off (turn on route.allow_metered to allow it, or wait for the plan to refill)", pool, pinH, pinM)}
		}
		choice := map[string]any{
			"harness": pinH, "model": pinM, "effort": nilIfEmpty(f.Effort), "entitlement_pool": nil,
			"reason": "pinned by --harness and --model", "pinned": true,
		}
		if pinH == "opencode" && st.r.Probe.OpenCodeCost(pinM) == modelprice.Free {
			choice["entitlement_pool"], choice["cost_class"], choice["is_free"] = "opencode-free", "free", true
		}
		// A pin is yours to make, on a CLI that bills an API key too.
		// The route says what it will cost.
		if why := st.r.OnAPIKey(pinH); why != "" {
			choice["entitlement_pool"], choice["cost_class"] = router.MeteredPool, router.MeteredPool
			choice["pool_quota_source"], choice["pool_usage_note"] = router.SourceAPIKey, router.APIKeyNote(pinH, why)
		} else if pool := st.r.PoolFor(pinH, pinM); router.PlanCLI(pool) == pinH && st.r.Probe != nil && router.OnExtra(st.r.Probe.Pools[pool]) {
			// A pin on a spent plan runs, as any pin does, and says it
			// draws on the plan's extra usage.
			p := st.r.Probe.Pools[pool]
			choice["entitlement_pool"], choice["cost_class"], choice["extra_usage"] = pool, router.MeteredPool, true
			choice["pool_usage_note"] = router.ExtraNote(pinH, p.Extra)
		}
		d.choice = choice
		return d, nil
	}
	// A prompt that names an MCP server goes to a CLI that has it, when
	// any does: one without it would run on and say it can't.
	// Answer mode runs with MCP off, so there is nothing to look for.
	// With a CLI named, every CLI is looked at, so the note can say which
	// others have the server; the route stays where it was named.
	if mode != "answer" {
		look := d.list
		if pinH != "" {
			look = d.installed
		}
		need := c.mcpNeeds(prompt, look)
		d.mcpNote = need.note(d.list)
		if pinH == "" && len(need.Have) > 0 && len(need.Have) < len(d.list) {
			d.list, d.mcpHave = need.Have, need.Have
		}
	}
	in := router.Input{OnlyHarnesses: d.list, ExcludePools: d.exclude, OnlyPools: d.only, KeepModel: subagentFilter(f.SubagentsOf), Pictures: f.Pictures}
	var r router.Route
	ok, err := false, error(nil)
	if len(sharedBusy) > 0 {
		// Try the plans with shared room first. When none is left, route
		// as before: the pick is then refused at admission with the
		// shared limit as the reason, not a misleading "no route".
		roomy := in
		roomy.ExcludePools = append(slices.Clone(d.exclude), sharedBusy...)
		if r, ok, err = st.routeIn(task, prefer, roomy); ok && err == nil {
			d.exclude = roomy.ExcludePools
		}
	}
	if !ok || err != nil {
		r, ok, err = st.routeIn(task, prefer, in)
	}
	if ok && err == nil && d.mcpNote != "" {
		r.Reason += " (" + d.mcpNote + ")"
	}
	if err != nil {
		return nil, err
	}
	if !ok && f.Pictures {
		// Pictures are the reason only when the task had a route without.
		in.Pictures = false
		if _, had, err := st.routeIn(task, prefer, in); had && err == nil {
			return nil, &NoRouteError{"this task has pictures, and none of the models AFK could use for it now on " + strings.Join(d.list, ",") + " is known to take them"}
		}
	}
	if !ok && f.NoPlan {
		return nil, &PlanRunsError{}
	}
	if !ok {
		// A rule only ever removes a route that was usable without it,
		// so when rules removed any, they are why nothing is left.
		if why := router.RulesText(r.Rules); why != "" {
			return nil, &NoRouteError{"no route is left for this task on " + strings.Join(d.list, ",") + ": the routes that were usable were removed by " + why + ". AFK never sets a rule aside to find a route (afk rules lists them)"}
		}
		return nil, &NoRouteError{"the router found no usable model for this task on " + strings.Join(d.list, ",") + signInHint(st.r.Probe, d.list) + apiKeyHint(st.r, d.list, st.settings.AllowMetered) + poolHint(st.r, d.list, st.settings.GatewayURL != "", st.settings.AllowMetered)}
	}
	if f.Effort != "" {
		r.Effort = f.Effort
	}
	d.choice = r
	return d, nil
}

// servingCLI is the CLI a model pinned with no CLI runs on, and that CLI's
// name for the model. served is each installed CLI that serves it, with
// its name for it. The one CLI that serves it takes it; among several,
// stay (the CLI of the conversation in hand) does when it is one of them,
// and otherwise the person is asked to name one.
func servingCLI(model string, served map[string]string, stay string, installed []string) (string, string, error) {
	if m, ok := served[stay]; ok && stay != "" {
		return stay, m, nil
	}
	switch len(served) {
	case 0:
		return "", "", &UsageError{fmt.Sprintf("no installed CLI is known to serve %s; name one with --harness", model)}
	case 1:
		for h, m := range served {
			return h, m, nil
		}
	}
	var hs []string
	for _, h := range installed {
		if _, ok := served[h]; ok {
			hs = append(hs, h)
		}
	}
	return "", "", &UsageError{fmt.Sprintf("%s is served by %s; choose one with --harness", model, strings.Join(hs, " and "))}
}

// Explain decides the route for a prompt and, unless a CLI is pinned, the
// best route on every installed CLI.
func (c *Core) Explain(ctx context.Context, f engine.RouteFlags, prompt string) (*engine.Explain, error) {
	d, err := c.decide(ctx, f, prompt)
	if err != nil {
		return nil, err
	}
	alts := []router.Route{}
	if d.pinH == "" {
		// One row per CLI on its own login, then the gateway and each
		// local engine as rows of their own, so a free route is shown
		// beside the plan routes rather than hiding them.
		type row struct {
			key string
			lim router.Input
		}
		offPlan := []string{gatewayPool, router.LocalPool}
		var rows []row
		// A CLI without the MCP server the prompt names is no
		// alternative to offer.
		offer := d.installed
		if d.mcpHave != nil {
			offer = d.mcpHave
		}
		for _, h := range offer {
			rows = append(rows, row{h, router.Input{OnlyHarnesses: []string{h}, ExcludePools: offPlan}})
		}
		var extra []string
		if d.st.r.Probe != nil && d.st.r.Probe.Harnesses[router.GatewayKey].Online && contains(offer, "claude") {
			rows = append(rows, row{"gateway", router.Input{OnlyHarnesses: []string{"claude"}, OnlyPool: gatewayPool}})
			extra = append(extra, "gateway")
		}
		if d.st.r.Probe != nil && contains(offer, "claude") {
			for _, le := range d.st.r.Probe.Local {
				k := localKey(le, extra)
				rows = append(rows, row{k, router.Input{OnlyHarnesses: []string{"claude"}, OnlyPool: router.LocalPool, OnlyEngineURL: le.URL}})
				extra = append(extra, k)
			}
		}
		if len(extra) > 0 {
			engine.ReportProgress(ctx, engine.Progress{Kind: "add", Harnesses: extra})
		}
		for _, rw := range rows {
			rw.lim.Pictures = f.Pictures
			r, ok, err := d.st.routeIn(d.task, d.prefer, rw.lim)
			if err != nil || !ok {
				engine.ReportProgress(ctx, engine.Progress{Kind: "skip", Harness: rw.key})
				continue
			}
			if f.Effort != "" && len(r.SupportedEfforts) > 0 {
				r.Effort = f.Effort
			}
			alts = append(alts, r)
			reportRoute(ctx, rw.key, r)
		}
		sortByScore(alts)
	}
	var effects []router.RuleEffect
	if r, ok := d.choice.(router.Route); ok {
		effects = r.Rules
	}
	doc := map[string]any{
		"schema": engine.SchemaExplain, "task": d.task, "task_guessed": d.guessed, "prefer": d.prefer,
		"choice": d.choice, "by_harness": alts, "rules": d.st.ruleInfo(d.task, effects),
		"instructions": c.instructionsInfo(ctx, d.repo, d.st.settings.InstructionsWarn),
		"mode":         d.mode, "mode_source": d.modeSource, "mode_by_harness": modesFor(d.installed, d.mode),
	}
	if d.mcpNote != "" {
		doc["mcp_note"] = d.mcpNote
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return engine.ParseExplain(b)
}

// PickRoute is the route a prompt would take now, and the pool it draws
// on, without running anything: afk bg checks it against the plan limits
// before a run starts.
func (c *Core) PickRoute(ctx context.Context, f engine.RouteFlags, prompt string) (engine.Route, string, error) {
	d, err := c.decide(ctx, f, prompt)
	if err != nil {
		return engine.Route{}, "", err
	}
	r, err := toEngineRoute(d.choice)
	if err != nil {
		return engine.Route{}, "", err
	}
	pool := r.EntitlementPool
	if pool == "" {
		pool = limitPool(d.st.r, r.Harness, r.Model)
	}
	return r, pool, nil
}

// limitPool is the pool a pinned route counts against under the plan
// limits: the catalog's for the model, or else the plan of the CLI's own
// sign-in.
func limitPool(r *router.Router, h, m string) string {
	if p := r.PoolFor(h, m); p != "" {
		return p
	}
	return router.OwnPlan(h)
}

// Pools reports plan pool usage, for the receipt.
func (c *Core) Pools(ctx context.Context) (*engine.Pools, error) {
	p, err := c.Probe(ctx)
	if err != nil {
		return nil, err
	}
	return EnginePools(p)
}

// EnginePools is a probe as the front end reads it.
func EnginePools(p *router.Probe) (*engine.Pools, error) {
	p.Schema = engine.SchemaPools
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return engine.ParsePools(b)
}

// Probe is the state of every plan pool now, as routing sees it.
func (c *Core) Probe(ctx context.Context) (*router.Probe, error) {
	cat, err := router.LoadCatalog(c.Home, c.getenv)
	if err != nil {
		return nil, err
	}
	s, err := c.LoadSettings(c.Cwd)
	if err != nil {
		return nil, err
	}
	installed := c.Installed
	if installed == nil {
		installed = router.VerifyBinaries(ctx, c.Harness, c.getenv)
	}
	p := router.ProbePools(ctx, cat, c.probeEnv(s, installed))
	c.keepUsage(p)
	return p, nil
}

// gatewayPool is the pool the model gateway's routes draw on.
const gatewayPool = "litellm-local"

// localKey names a local engine's row on the routing screen: the engine,
// or its address when two engines share a name.
func localKey(le router.LocalEngine, taken []string) string {
	k := le.Engine
	if k == "" {
		k = "local"
	}
	if contains(taken, k) {
		k = le.URL
	}
	return k
}

// gpuName names this machine's GPU: the label from config, else the GPU
// that counts for local models with the most memory, shortened ("NVIDIA
// GeForce RTX 5090" is "RTX 5090"). "" when there is none it can tell.
func gpuName(label string) func(context.Context) string {
	return func(ctx context.Context) string {
		if label != "" {
			return label
		}
		// The label only needs a name: no CUDA lookup, within the old
		// one-second budget.
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		e := hw.DefaultEnv()
		e.Quick = true
		g, ok := hw.Best(hw.GPUs(ctx, e))
		if !ok {
			return ""
		}
		return shortGPU(g.Name)
	}
}

func shortGPU(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = hw.ShortName(s)
	if len(s) > 40 || strings.ContainsAny(s, "\x00\x1b\r") {
		return ""
	}
	return s
}

// reportRoute passes a scored route to the routing screen, in the shape
// the explain payload has.
func reportRoute(ctx context.Context, h string, r router.Route) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	var er engine.Route
	if json.Unmarshal(b, &er) != nil {
		return
	}
	engine.ReportProgress(ctx, engine.Progress{Kind: "route", Harness: h, Route: &er})
}

func sortByScore(rs []router.Route) {
	for i := 1; i < len(rs); i++ {
		for j := i; j > 0 && rs[j].EffectiveScore > rs[j-1].EffectiveScore; j-- {
			rs[j], rs[j-1] = rs[j-1], rs[j]
		}
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ExitCode maps an engine error to the exit code the bash engine uses.
func ExitCode(err error) int {
	var ue *UsageError
	var ni *NotInstalledError
	var nr *NoRouteError
	var pe *engine.PlanError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ue):
		return 2
	case errors.As(err, &ni):
		return 3
	case errors.As(err, &nr), errors.As(err, &pe):
		return 4
	}
	return 1
}

// permMode is the permission mode for a run: --mode or --yolo, else
// permissions.task.<kind>, else permissions.default, else ask, made
// stricter (never looser) by the project's permissions.default. yolo is
// refused outside a trusted git repository.
func (c *Core) permMode(s Settings, flag, task string) (mode, source string, err error) {
	if flag != "" {
		mode, source = flag, "flag"
	} else {
		base, src := s.TaskModes[task], "permissions.task."+task
		if base == "" {
			base, src = s.DefaultMode, "permissions.default"
		}
		if base == "" {
			base, src = "ask", "default"
		}
		mode, source = s.ModeFor(task), src
		if mode != base {
			source = "project"
		}
	}
	if harness.ModeRank(mode) < 0 {
		return "", "", &UsageError{"--mode must be read-only, ask, edits, auto or yolo"}
	}
	if mode == "yolo" {
		if err := c.checkYoloWith(s); err != nil {
			return "", "", err
		}
	}
	return mode, source, nil
}

// checkYolo refuses yolo outside a trusted git repository, reading the
// settings as they are now.
func (c *Core) checkYolo() error {
	s, err := c.LoadSettings(c.cwd())
	if err != nil {
		return err
	}
	return c.checkYoloWith(s)
}

func (c *Core) checkYoloWith(s Settings) error {
	if err := config.CheckYolo(s, c.Home, c.trustDir()); err != nil {
		return &UsageError{err.Error()}
	}
	return nil
}

// trustDir is the folder whose trust counts for a run: TrustDir when set
// (a worktree of a checkout counts as the checkout), else where it runs.
func (c *Core) trustDir() string {
	if c.TrustDir != "" {
		return c.TrustDir
	}
	return c.cwd()
}

func (c *Core) cwd() string {
	if c.Cwd != "" {
		return c.Cwd
	}
	d, _ := os.Getwd()
	return d
}

// modesFor is what each CLI runs a mode as.
func modesFor(clis []string, mode string) map[string]engine.ModeInfo {
	out := map[string]engine.ModeInfo{}
	for _, h := range clis {
		m, ok := harness.ManifestFor(h)
		if !ok {
			continue
		}
		_, ran, note, ok := m.ModeFlags(mode, false)
		if !ok {
			out[h] = engine.ModeInfo{Mode: "", Note: note}
			continue
		}
		out[h] = engine.ModeInfo{Mode: ran, Note: note}
	}
	return out
}

// apiKeyHint says which of the given CLIs were left out because their
// runs are billed to an API key: while pay-per-token routes are off, with
// the two ways out, or because a failed run set the key aside.
// extraServeHint names the CLIs that would serve a model but whose plan
// is spent, so a run there draws on extra usage. Pinning one is yours to
// do, and the hint says what it costs.
func extraServeHint(r *router.Router, model string, installed []string) string {
	if r == nil || r.Probe == nil {
		return ""
	}
	var hs []string
	for h, m := range r.ServedBy(model, installed, true) {
		if r.OnAPIKey(h) != "" {
			continue
		}
		if pool := r.PoolFor(h, m); router.PlanCLI(pool) == h && router.OnExtra(r.Probe.Pools[pool]) {
			hs = append(hs, h)
		}
	}
	if len(hs) == 0 {
		return ""
	}
	sort.Strings(hs)
	return fmt.Sprintf("; %s serves %s, but its plan is spent and a run would draw on its extra usage, billed beyond the plan, and pay-per-token routes are off (turn on route.allow_metered, or pin --harness %s to run there anyway, billed beyond the plan)", strings.Join(hs, " and "), model, hs[0])
}

func apiKeyHint(r *router.Router, list []string, allowed bool) string {
	if r == nil {
		return ""
	}
	var off, aside []string
	for _, h := range list {
		why := r.OnAPIKey(h)
		switch p, set := r.KeySetAside(h); {
		case why == "":
		case !allowed:
			off = append(off, h+" runs on an API key ("+why+")")
		case set:
			msg := h + "'s API key (" + why + ") is set aside"
			if p.DegradedReason != nil && *p.DegradedReason != "" {
				msg += fmt.Sprintf(": a run failed with %q", cutHint(*p.DegradedReason, 80))
			}
			aside = append(aside, msg+"; if that was wrong, run: afk pools clear "+router.KeyedPool(h))
		}
	}
	out := ""
	if len(off) > 0 {
		out += "; " + strings.Join(off, " and ") + ", which is billed per token, and pay-per-token routes are off (turn on route.allow_metered to route there, or take the key away to run on the plan)"
	}
	if len(aside) > 0 {
		out += "; " + strings.Join(aside, "; ")
	}
	return out
}

// poolHint says, for each pool that the given CLIs draw on and that the
// router set aside, why and what to do about it. A sign-in failure is left
// to signInHint.
func poolHint(r *router.Router, list []string, gateway, metered bool) string {
	if r == nil || r.Probe == nil || r.Catalog == nil {
		return ""
	}
	var ids []string
	seen := map[string]bool{}
	for _, c := range r.Catalog.Candidates {
		// Gateway routes count only when a gateway is set up.
		if !gateway && strings.HasSuffix(c.LaunchClass, "-gateway") {
			continue
		}
		if c.EntitlementPool != "" && contains(list, c.Harness) && !seen[c.EntitlementPool] {
			seen[c.EntitlementPool] = true
			ids = append(ids, c.EntitlementPool)
		}
	}
	sort.Strings(ids)
	var parts []string
	for _, id := range ids {
		p, ok := r.Probe.Pools[id]
		if !ok {
			continue
		}
		var msg string
		switch p.State {
		case "exhausted":
			msg = id + " is exhausted"
			if p.UsedPct != nil {
				msg += fmt.Sprintf(" (%.0f%% used", *p.UsedPct)
				if p.QuotaSource != "" {
					msg += ", " + p.QuotaSource
				}
				msg += ")"
			}
			if p.ResetsAt != nil && *p.ResetsAt != "" {
				msg += ", resets " + *p.ResetsAt
			}
			// Its extra usage is there, but is billed beyond the plan.
			if !metered && router.OnExtra(p) {
				msg += "; its extra usage (" + router.ExtraText(p.Extra) + ") is billed beyond the plan, so AFK uses it only as a last resort with route.allow_metered on"
			}
		case "offline":
			msg = id + " is offline"
		default:
			continue
		}
		if p.DegradedReason != nil && *p.DegradedReason != "" {
			msg += fmt.Sprintf(": a run failed with %q; if that was wrong, run: afk pools clear %s", cutHint(*p.DegradedReason, 80), id)
		}
		parts = append(parts, msg)
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, "; ") + ". To use a set-aside plan anyway, pin it with --harness and --model"
}

func cutHint(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// signInHint says which of the CLIs asked for needs a sign-in, with the
// command, when that is why nothing could be routed.
func signInHint(p *router.Probe, list []string) string {
	if p == nil {
		return ""
	}
	var parts []string
	seen := map[string]bool{}
	for _, a := range p.AuthAlerts {
		m, ok := a.(map[string]any)
		if !ok {
			continue
		}
		cmd, _ := m["reauth_command"].(string)
		var hs []string
		switch v := m["harnesses"].(type) {
		case []string:
			hs = v
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					hs = append(hs, s)
				}
			}
		}
		for _, h := range hs {
			if contains(list, h) && !seen[h] {
				seen[h] = true
				msg := h + " needs sign-in"
				if cmd != "" {
					msg += " (run: " + cmd + ")"
				}
				parts = append(parts, msg)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "; " + strings.Join(parts, "; ")
}

// Router loads what routing reads (catalog, pool probe, ratings) and the
// settings of a project ("" for the current directory), for views such as
// the control panel's.
func (c *Core) Router(ctx context.Context, repo string) (*router.Router, Settings, error) {
	if repo == "" {
		repo = c.Cwd
	}
	st, err := c.load(ctx, repo)
	if err != nil {
		return nil, Settings{}, err
	}
	return st.r, st.settings, nil
}

// ToolCLIs are the CLIs afk serve can offer a caller's tools to: those
// whose manifest says how (a completion block).
func ToolCLIs() []string {
	var out []string
	for _, h := range Routable {
		if m, ok := harness.ManifestFor(h); ok && m.CompletionFlags("x") != nil {
			out = append(out, h)
		}
	}
	return out
}
