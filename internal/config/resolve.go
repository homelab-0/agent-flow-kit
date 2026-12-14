package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Repo is what a repository's .afk/config.json may set. A cloned
// repository is someone else's file, so it may only make routing choices
// for itself: never a gateway, a key, an install, telemetry, a work
// source, or a looser permission mode. Any other key is ignored with a
// warning that names it.
type Repo struct {
	Path   string
	Exists bool
	// Route preferences.
	Prefer     string
	PreferFree *bool
	// Permission mode: may only be stricter than yours (reserved).
	// ModeFile is the file it is set in.
	Mode     string
	ModeFile string
	// Rules are the project's route rules. They can only narrow routing.
	// RuleFiles names the file each one came from.
	Rules     []RouteRule
	RuleFiles []string
	// The old "router" block, read as before for compatibility.
	Legacy   LegacyRepo
	Warnings []Problem
}

// LegacyRepo is what is still read from the router block older AFK
// versions read from a project: its route preference only.
type LegacyRepo struct {
	PreferFree *bool
}

// repoAllowed are the keys a repository may set, by section.
var repoAllowed = map[string][]string{
	"route":       {"prefer", "prefer_free", "rules"},
	"permissions": {"default"},
}

// LoadRepo reads the project's files for a folder: its own
// .afk/config.json, and the one of every folder above it up to the root
// of the git repository it is in. A project's settings hold in its
// subfolders, and going deeper can only add to them:
//
//   - every file's rules hold
//   - the strictest permissions.default of them holds
//   - a route preference comes from the nearest file that sets one
//
// Path is the nearest file there is.
func LoadRepo(repo string) *Repo {
	if repo == "" {
		return &Repo{}
	}
	r := loadRepoFile(repo)
	if r.Mode != "" {
		r.ModeFile = r.Path
	}
	root := GitRoot(repo)
	if root == "" {
		return r
	}
	for d := realDir(repo); d != root && filepath.Dir(d) != d; {
		d = filepath.Dir(d)
		up := loadRepoFile(d)
		// A file above that can't be read still has its warning passed on.
		r.Warnings = append(r.Warnings, up.Warnings...)
		if !up.Exists {
			continue
		}
		if !r.Exists {
			r.Path, r.Exists = up.Path, true
		}
		r.Rules = append(r.Rules, up.Rules...)
		r.RuleFiles = append(r.RuleFiles, up.RuleFiles...)
		if up.Mode != "" && (r.Mode == "" || ModeRank(up.Mode) < ModeRank(r.Mode)) {
			r.Mode, r.ModeFile = up.Mode, up.Path
		}
		if r.Prefer == "" {
			r.Prefer = up.Prefer
		}
		// The nearest file that says anything about free routes decides,
		// under the new key or the old one: a subfolder's old key is not
		// outvoted by the new key in a folder above it.
		if r.PreferFree == nil && r.Legacy.PreferFree == nil {
			r.PreferFree, r.Legacy.PreferFree = up.PreferFree, up.Legacy.PreferFree
		}
	}
	return r
}

// SameDir reports whether two paths are one folder, however each was
// written (a symlink, another spelling on a file system that ignores
// case).
func SameDir(a, b string) bool {
	return SameFile(a, b) || realDir(a) == realDir(b)
}

// SameFile reports whether two paths are one file.
func SameFile(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

// readProblem is why a file couldn't be read, without its path (the
// warning names the file already).
func readProblem(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// loadRepoFile reads <dir>/.afk/config.json.
func loadRepoFile(dir string) *Repo {
	r := &Repo{}
	r.Path = filepath.Join(dir, ".afk", "config.json")
	b, err := os.ReadFile(r.Path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return r
	}
	if err != nil {
		// It is there and can't be read: whatever rules or mode it holds
		// are not applied, and that is said, not passed over.
		r.Warnings = append(r.Warnings, Problem{File: r.Path, Msg: "can't be read (" + readProblem(err) + "); the rules and the mode it may set are not applied"})
		return r
	}
	r.Exists = true
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		r.Warnings = append(r.Warnings, Problem{File: r.Path, Msg: "not valid JSON; ignored"})
		return r
	}
	warn := func(key, msg string) {
		r.Warnings = append(r.Warnings, Problem{File: r.Path, Key: key, Msg: msg})
	}
	for _, k := range sortedKeys(top) {
		switch k {
		case "router":
			// The older block: only its route preference is still read. A
			// gateway, keys, metered models, free reviewers or security
			// models from someone else's repository are ignored, trusted
			// or not.
			var sec map[string]json.RawMessage
			if json.Unmarshal(top[k], &sec) != nil {
				warn(k, "not an object; ignored")
				continue
			}
			for _, sk := range sortedKeys(sec) {
				if sk != "prefer_free_for_low_risk" {
					warn("router."+sk, "a repository can't set this (only route.prefer, route.prefer_free, route.rules and a stricter permissions.default); ignored")
					continue
				}
				var b bool
				if json.Unmarshal(sec[sk], &b) != nil {
					warn("router."+sk, "must be true or false; ignored")
					continue
				}
				r.Legacy.PreferFree = &b
			}
		case "route", "permissions":
			var sec map[string]json.RawMessage
			if json.Unmarshal(top[k], &sec) != nil {
				warn(k, "not an object; ignored")
				continue
			}
			for _, sk := range sortedKeys(sec) {
				if !contains(repoAllowed[k], sk) {
					warn(k+"."+sk, "a repository can't set this; ignored")
					continue
				}
				r.set(k+"."+sk, sec[sk], warn)
			}
		default:
			warn(k, "a repository can set only route preferences (route.prefer, route.prefer_free), route rules (route.rules) and a stricter permissions.default; ignored")
		}
	}
	r.RuleFiles = make([]string, len(r.Rules))
	for i := range r.RuleFiles {
		r.RuleFiles[i] = r.Path
	}
	return r
}

func (r *Repo) set(key string, raw json.RawMessage, warn func(key, msg string)) {
	switch key {
	case "route.rules":
		r.repoRules(raw, warn)
	case "route.prefer":
		var s string
		if json.Unmarshal(raw, &s) != nil || !contains(Prefers, s) {
			warn(key, "must be one of "+strings.Join(Prefers, ", ")+"; ignored")
			return
		}
		r.Prefer = s
	case "route.prefer_free":
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			warn(key, "must be true or false; ignored")
			return
		}
		r.PreferFree = &b
	case "permissions.default":
		var s string
		if json.Unmarshal(raw, &s) != nil || ModeRank(s) < 0 {
			warn(key, "must be one of "+strings.Join(Modes, ", ")+"; ignored")
			return
		}
		r.Mode = s
	}
}

// legacyUser is ~/.config/afk/router.json, the settings file before
// config.toml.
type legacyUser struct {
	GatewayURL   string   `json:"litellm_base_url"`
	Security     []string `json:"security_models"`
	TrustedRepos []string `json:"trusted_repos"`
}

func readLegacyUser(path string) (legacyUser, bool) {
	var u legacyUser
	b, err := os.ReadFile(path)
	if err != nil {
		return u, false
	}
	return u, json.Unmarshal(b, &u) == nil
}

// Settings are the effective routing settings for one run.
type Settings struct {
	Prefer string
	// Failover is where a failed one-shot run may go next: any, same-pool
	// or none.
	Failover string
	// Learn is whether your past runs (ratings and other signals) move route scores.
	Learn bool
	// Pacing is whether a plan window's projection moves route scores.
	Pacing      bool
	GatewayURL  string
	GatewayName string
	GatewayKey  *SecretRef // the default gateway's key reference, if config names one
	// Gateways are config.toml's gateways, by name, for matching a route's
	// gateway URL to its own key.
	Gateways map[string]Gateway
	// LocalURLs are where to look for inference engines on this machine
	// (none when local.engines is off); LocalGPU is local.gpu.
	LocalURLs []string
	LocalGPU  string
	// LocalInstalls is false when local.installs (or AFK_LOCAL_INSTALLS)
	// is off: AFK installs, updates and removes no engine.
	LocalInstalls bool
	// LocalSources is [local.sources] as written: where the lists of
	// local models come from.
	LocalSources LocalSources
	// LocalIdle is how long a model AFK loaded stays after its last run
	// (0: AFK never unloads one); LocalIdleOthers lets it unload models
	// you loaded too. LocalStartOnRoute lets routing pick a server AFK
	// stopped, or an engine AFK installed, and AFK starts it.
	LocalIdle         time.Duration
	LocalIdleOthers   bool
	LocalStartOnRoute bool
	// LocalBusyGate reads the GPUs before routing to a local model.
	LocalBusyGate bool
	// LocalVLLMSleep starts vLLM recipes in sleep mode.
	LocalVLLMSleep     bool
	AllowMetered       bool
	ZeroSpend          bool
	PreferFree         bool
	AllowFreeReviewers bool
	SecurityModels     []string
	// Disabled are CLIs config keeps out of routing.
	Disabled map[string]bool
	// VendorUsage are the CLIs whose saved login AFK may use to ask the
	// vendor for plan usage (harness.<name>.vendor_usage).
	VendorUsage map[string]bool
	// BenchAutosync is whether the daily catalog refresh runs.
	BenchAutosync bool
	// AutoDiscover is discovery.auto: whether AFK asks each CLI again for
	// its plan, models and usage when its last answer is a few minutes
	// old. Off, the last answer is kept until afk harness scan.
	AutoDiscover bool
	// InstructionsWarn is instructions.warn: say when the chosen CLI
	// would start without the project's instructions. InstructionsCommit
	// is instructions.commit: leave AFK's files for a CLI out of
	// .git/info/exclude.
	InstructionsWarn, InstructionsCommit bool
	// RunTitles is runs.titles: run records keep each task's first line.
	RunTitles bool
	// HostServe is host.serve: afk host also answers the model API.
	HostServe bool
	// HostUsageEvery is host.usage_every: how often afk host reads the
	// plans' usage (0: it doesn't).
	HostUsageEvery time.Duration
	// WebEnabled, WebListen and WebControl are [web]: whether afk host
	// serves the web UI, where, and what a browser may do there.
	WebEnabled bool
	WebListen  string
	WebControl string
	// SessionFollow is session.follow: a prompt after an answer carries
	// on the conversation with the CLI that gave it.
	SessionFollow      bool
	SessionCheckpoints bool
	// SessionNoCompact is session.no_compact: turn the CLI's own
	// auto-compaction off for each session AFK starts, where it can.
	SessionNoCompact bool
	// Rollover is session.rollover (auto, ask or off); RolloverAt and
	// RolloverTokens when it happens (0 is off); RolloverSummary whether
	// the outgoing session is asked for a summary.
	Rollover                   string
	RolloverAt, RolloverTokens int
	RolloverSummary            bool
	// TerminalStatus is terminal.status: auto, on or off.
	TerminalStatus string
	// SecretsBackend is secrets.backend: auto, keychain or vault.
	SecretsBackend string
	// SecretsVault and SecretsOnePassword are [secrets.vault] and
	// [secrets.onepassword], as written.
	SecretsVault       SecretsVault
	SecretsOnePassword SecretsOnePassword
	// BenchSources says which feeds a sync reads (a missing name is on).
	BenchSources map[string]bool
	// BenchWeights is bench.weights; BenchCustom the user's own sources.
	BenchWeights map[string]map[string]float64
	BenchCustom  map[string]BenchCustom
	// BenchFrom names the pack each of BenchCustom's sources came from;
	// a source of your own isn't in it.
	BenchFrom map[string]string
	// Mode is the default permission mode: permissions.default, else ask,
	// made stricter by the project's permissions.default.
	Mode string
	// TaskModes are permissions.task.<kind>; RepoMode is the project's
	// permissions.default (it can only tighten).
	TaskModes map[string]string
	RepoMode  string
	// TrustedDirs are trust.repos: where yolo is allowed.
	TrustedDirs []string
	// DefaultMode is permissions.default as written ("" when unset).
	DefaultMode string
	// ServeListen is where afk serve listens; ServePlanRuns is whether a
	// call through an AFK key may run a CLI on its own sign-in.
	ServeAgentGateway, ServeAgentModel string
	ServeListen                        string
	ServePlanRuns                      bool
	// ServeWorktrees is serve.worktrees: a served call that may edit
	// works in a worktree of its own (default true).
	ServeWorktrees bool
	// Rules are the route rules in effect: config.toml's, then the
	// project's. Each only narrows routing; a project can add rules but
	// never loosen yours.
	Rules []Rule
	// Alerts is when AFK tells you about a plan's limits ([alerts]).
	// Only config.toml sets it, never a repository.
	Alerts AlertSettings
	// PlanLimits are the limits on each plan's unattended runs
	// ([limits.plan]). Only config.toml sets them, never a repository.
	PlanLimits       PlanLimitSettings
	SharedPlanLimits bool
	// Assist is [assist]. Only config.toml sets it, never a repository:
	// it decides where your text goes and what it may spend.
	Assist AssistSettings
	// Hooks are config.toml's [[hook]]s, in the file's order, those AFK
	// can't run too (Hook.Problem; they never fire), so a hook's number is
	// its place in the file. Only config.toml has them: a repository can't
	// run a command of its own through AFK.
	Hooks []Hook
	// Packs are the packs afk.lock lists (afk pack), each with what it
	// brought or why it brought nothing.
	Packs []Pack
	// Warnings from config.toml and the project's file.
	Warnings []Problem
	// FromTOML says whether config.toml was found (else router.json, if
	// any, was used).
	FromTOML bool
}

// AssistSettings is [assist] in effect: each slot's source ("off" when
// unset) and model, and the metered switch and cap.
type AssistSettings struct {
	Fast, FastModel           string
	Reasoning, ReasoningModel string
	AllowMetered              bool
	MonthlyTokens             int
}

func (a Assist) settings() AssistSettings {
	s := AssistSettings{Fast: a.Fast, FastModel: a.FastModel, Reasoning: a.Reasoning, ReasoningModel: a.ReasoningModel,
		AllowMetered: a.AllowMetered != nil && *a.AllowMetered, MonthlyTokens: a.MonthlyTokens}
	if s.Fast == "" {
		s.Fast = "off"
	}
	if s.Reasoning == "" {
		s.Reasoning = "off"
	}
	return s
}

// Env is what Resolve reads.
type Env struct {
	Home   string
	Getenv func(string) string
	// Repo is the project directory whose .afk/config.json applies.
	Repo string
}

func (e Env) getenv(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

func truthy(v string) bool { return v == "true" || v == "1" }

// Resolve works out the settings. Each is taken from the first of: the
// environment, the project's .afk/config.json (the keys it may set),
// config.toml, defaults. While config.toml is absent, ~/.config/afk/
// router.json is read in its place, so an existing setup works unchanged.
// Command-line flags are applied on top by the caller.
func Resolve(e Env) (Settings, error) {
	paths := PathsFor(e.Home, e.Getenv)
	f, err := Load(paths.Config)
	if err != nil {
		return Settings{}, err
	}
	s := Settings{Prefer: "balanced", BenchAutosync: true, AutoDiscover: true, InstructionsWarn: true, SessionFollow: true, RunTitles: true, HostUsageEvery: DefaultUsageEvery, WebListen: DefaultWebListen, WebControl: "manage", SessionNoCompact: true, Rollover: "auto", RolloverAt: DefaultRolloverAt, RolloverSummary: true, TerminalStatus: "auto", SecretsBackend: "auto", FromTOML: f.Exists, Disabled: map[string]bool{}, BenchSources: map[string]bool{}}
	s.Warnings = append(s.Warnings, f.Warnings...)
	c := f.Config

	// The user's own settings: config.toml, else router.json.
	userGateway, userSecurity := "", []string(nil)
	if f.Exists {
		if name, g, ok := c.DefaultGateway(); ok {
			userGateway, s.GatewayName = g.URL, name
			if g.Key != "" {
				if r, err := ParseSecretRef(g.Key); err == nil {
					s.GatewayKey = &r
				}
			}
		}
		userSecurity = c.Route.SecurityModels
		s.Gateways = c.Gateway
	} else if u, ok := readLegacyUser(paths.Legacy); ok {
		userGateway, userSecurity = u.GatewayURL, u.Security
	}

	repo := LoadRepo(e.Repo)
	s.Warnings = append(s.Warnings, repo.Warnings...)
	lr := repo.Legacy

	// The gateway gets the gateway key at launch, so its address comes
	// only from you: the environment or your own config. A repository can
	// never point your key at its own server.
	s.GatewayURL = GatewayEnv(e.getenv)
	if GatewayEnvName(e.getenv) == "AFK_LITELLM_BASE_URL" {
		s.Warnings = append(s.Warnings, Problem{File: "the environment", Key: "AFK_LITELLM_BASE_URL", Msg: "is now AFK_GATEWAY_URL; the old name is read until the release after next"})
	}
	if s.GatewayURL != "" {
		s.GatewayName = "default"
	}
	if s.GatewayURL == "" {
		s.GatewayURL = userGateway
	}

	// A key sent over plain http to another network can be read on the
	// way. Said once per address; the launch still goes ahead.
	plainSeen := map[string]bool{}
	warnPlain := func(key, raw string) {
		if !PlainHTTP(raw) || plainSeen[raw] {
			return
		}
		plainSeen[raw] = true
		s.Warnings = append(s.Warnings, Problem{File: paths.Config, Key: key, Msg: "the gateway address " + hostOf(raw) + " is plain http on what looks like a public host, so its key travels unencrypted; use https"})
	}
	warnPlain("gateway", s.GatewayURL)
	// A route can pick any named gateway, not only the default.
	names := make([]string, 0, len(s.Gateways))
	for n := range s.Gateways {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		warnPlain("gateway."+n+".url", s.Gateways[n].URL)
	}

	pick := func(env string, repoV, legacyV, cfgV *bool) bool {
		if v := e.getenv(env); v != "" {
			return truthy(v)
		}
		for _, p := range []*bool{repoV, legacyV, cfgV} {
			if p != nil {
				return *p
			}
		}
		return false
	}
	// Local engines: the usual ports (unless local.engines is off) and
	// local.urls. AFK_LOCAL_ENGINES=off turns both off.
	switch m := e.getenv("AFK_LOCAL_ENGINES"); {
	case m == "off":
	case m == "" && c.Local.Engines == "off":
		s.LocalURLs = append(s.LocalURLs, c.Local.URLs...)
	default:
		s.LocalURLs = append(DefaultLocalURLs(), c.Local.URLs...)
		// The containers AFK started (afk local run) listen where it
		// put them, which may be no usual port.
		if ExtraLocalURLs != nil {
			for _, u := range ExtraLocalURLs() {
				if !slices.Contains(s.LocalURLs, u) {
					s.LocalURLs = append(s.LocalURLs, u)
				}
			}
		}
	}
	s.LocalGPU = c.Local.GPU
	s.LocalSources = c.Local.Sources
	s.LocalInstalls = c.Local.Installs != "off" && e.getenv("AFK_LOCAL_INSTALLS") != "off"
	s.LocalIdle, _ = ParseIdle(c.Local.Idle) // checked when config is read
	s.LocalIdleOthers = c.Local.IdleOthers == "on"
	s.LocalStartOnRoute = c.Local.StartOnRoute != "off"
	s.LocalBusyGate = c.Local.BusyGate != "off"
	s.LocalVLLMSleep = c.Local.VLLMSleep == "on"
	s.AllowMetered = pick("AFK_ROUTER_ALLOW_METERED_API", nil, nil, c.Route.AllowMetered)
	s.PreferFree = pick("AFK_ROUTER_PREFER_FREE", repo.PreferFree, lr.PreferFree, c.Route.PreferFree)
	s.AllowFreeReviewers = pick("AFK_ROUTER_ALLOW_FREE_REVIEWERS", nil, nil, c.Route.AllowFreeReviewers)
	switch {
	case e.getenv("AFK_SECURITY_MODELS") != "":
		s.SecurityModels = strings.Split(e.getenv("AFK_SECURITY_MODELS"), ",")
	default:
		s.SecurityModels = userSecurity
	}

	switch {
	case repo.Prefer != "":
		s.Prefer = repo.Prefer
	case c.Route.Prefer != "":
		s.Prefer = c.Route.Prefer
	}

	// Where a failed one-shot run may go is yours to say, never a
	// repository's. An unknown value in the environment is ignored.
	s.Failover = "any"
	if v := e.getenv("AFK_ROUTER_FAILOVER"); contains(Failovers, v) {
		s.Failover = v
	} else if c.Route.Failover != "" {
		s.Failover = c.Route.Failover
	}

	// Learning from your ratings is yours to turn off, never a
	// repository's.
	s.Learn = true
	switch strings.ToLower(e.getenv("AFK_ROUTER_LEARN")) {
	case "0", "false", "off", "no":
		s.Learn = false
	case "1", "true", "on", "yes":
	default:
		if c.Route.Learn != nil {
			s.Learn = *c.Route.Learn
		}
	}
	// So is pacing.
	s.Pacing = true
	switch strings.ToLower(e.getenv("AFK_ROUTER_PACING")) {
	case "0", "false", "off", "no":
		s.Pacing = false
	case "1", "true", "on", "yes":
	default:
		if c.Route.Pacing != nil {
			s.Pacing = *c.Route.Pacing
		}
	}

	s.TaskModes, s.RepoMode, s.DefaultMode = c.Permissions.Task, repo.Mode, c.Permissions.Default
	s.TrustedDirs = c.Trust.Repos
	s.Mode = s.ModeFor("")
	if repo.Mode != "" && ModeRank(repo.Mode) > ModeRank(s.Mode) {
		s.Warnings = append(s.Warnings, Problem{File: repo.ModeFile, Key: "permissions.default", Msg: "a repository can only make a mode stricter: this is looser than yours (" + s.Mode + "), so yours stands"})
	}

	for _, n := range sortedKeys(c.Harness) {
		h := c.Harness[n]
		if h.Enabled != nil && !*h.Enabled {
			s.Disabled[n] = true
		}
		if h.VendorUsage != nil && *h.VendorUsage {
			if s.VendorUsage == nil {
				s.VendorUsage = map[string]bool{}
			}
			s.VendorUsage[n] = true
		}
	}
	if c.Bench.Autosync != nil {
		s.BenchAutosync = *c.Bench.Autosync
	}
	s.ServeAgentGateway, s.ServeAgentModel = c.Serve.AgentGateway, c.Serve.AgentModel
	s.ServeListen = c.Serve.Listen
	if s.ServeListen == "" {
		s.ServeListen = DefaultServeListen
	}
	s.ServePlanRuns = c.Serve.PlanRuns != nil && *c.Serve.PlanRuns
	s.ServeWorktrees = c.Serve.Worktrees == nil || *c.Serve.Worktrees
	s.Alerts = c.Alerts.settings()
	s.PlanLimits = c.Limits.Plan.settings()
	s.SharedPlanLimits = c.Limits.Plan.Shared != nil && *c.Limits.Plan.Shared
	s.Assist = c.Assist.settings()
	s.Hooks = c.Hooks
	s.ZeroSpend = c.Route.ZeroSpend != nil && *c.Route.ZeroSpend
	if s.ZeroSpend {
		s.Rules = append(s.Rules, Rule{RouteRule: RouteRule{Name: "route.zero_spend", Use: []string{"local", "free"}}})
	}
	for _, ru := range c.Route.Rules {
		s.Rules = append(s.Rules, Rule{RouteRule: ru})
	}
	for i, ru := range repo.Rules {
		s.Rules = append(s.Rules, Rule{RouteRule: ru, Project: true, File: repo.RuleFiles[i]})
	}
	if c.Discovery.Auto != nil {
		s.AutoDiscover = *c.Discovery.Auto
	}
	if c.Instructions.Warn != nil {
		s.InstructionsWarn = *c.Instructions.Warn
	}
	s.InstructionsCommit = c.Instructions.Commit != nil && *c.Instructions.Commit
	if c.Session.Checkpoints != nil {
		s.SessionCheckpoints = *c.Session.Checkpoints
	}
	if c.Session.Follow != nil {
		s.SessionFollow = *c.Session.Follow
	}
	if c.Runs.Titles != nil {
		s.RunTitles = *c.Runs.Titles
	}
	if c.Host.Serve != nil {
		s.HostServe = *c.Host.Serve
	}
	if d, err := UsageEvery(c.Host.UsageEvery); err == nil {
		s.HostUsageEvery = d
	}
	if c.Web.Enabled != nil {
		s.WebEnabled = *c.Web.Enabled
	}
	if WebListenOK(c.Web.Listen) {
		s.WebListen = c.Web.Listen
	}
	if contains(WebControls, c.Web.Control) {
		s.WebControl = c.Web.Control
	}
	if c.Session.NoCompact != nil {
		s.SessionNoCompact = *c.Session.NoCompact
	}
	if contains(Rollovers, c.Session.Rollover) {
		s.Rollover = c.Session.Rollover
	}
	if v := c.Session.RolloverAt; v != nil && *v >= 0 && *v <= MaxRolloverAt {
		s.RolloverAt = *v
	}
	if v := c.Session.RolloverTokens; v != nil && *v >= 0 && *v <= MaxRolloverTokens {
		s.RolloverTokens = *v
	}
	if c.Session.RolloverSummary != nil {
		s.RolloverSummary = *c.Session.RolloverSummary
	}
	if c.Terminal.Status != "" {
		s.TerminalStatus = c.Terminal.Status
	}
	if c.Secrets.Backend != "" {
		s.SecretsBackend = c.Secrets.Backend
	}
	s.SecretsVault, s.SecretsOnePassword = c.Secrets.Vault, c.Secrets.OnePassword
	if e.getenv("AFK_SKIP_BENCHMARK_AUTOSYNC") == "1" {
		s.BenchAutosync = false
	}
	s.BenchWeights, s.BenchCustom = c.Bench.Weights, c.Bench.Custom
	s.addPacks(paths, e)
	for _, n := range sortedKeys(c.Bench.Sources) {
		if !contains(BenchSrcs, n) && s.BenchFrom[n] == "" {
			s.Warnings = append(s.Warnings, Problem{File: paths.Config, Key: "bench.sources." + n,
				Msg: "names no built-in source (" + strings.Join(BenchSrcs, ", ") + ") and no installed pack's leaderboard; it does nothing"})
			continue
		}
		if src := c.Bench.Sources[n]; src.Enabled != nil {
			s.BenchSources[n] = *src.Enabled
		}
	}
	return s, nil
}

// ModeFor is the permission mode for a kind of task, before a --mode or
// --yolo flag: permissions.task.<kind>, else permissions.default, else ask;
// then the project's permissions.default when it is stricter (a project
// can tighten your mode, never loosen it).
func (s Settings) ModeFor(task string) string {
	m := s.TaskModes[task]
	if m == "" {
		m = s.DefaultMode
	}
	if m == "" {
		m = "ask"
	}
	if s.RepoMode != "" && ModeRank(s.RepoMode) >= 0 && ModeRank(s.RepoMode) < ModeRank(m) {
		m = s.RepoMode
	}
	return m
}

// BenchSourceOn reports whether a feed is enabled (on unless config turns
// it off).
func (s Settings) BenchSourceOn(name string) bool {
	on, set := s.BenchSources[name]
	return !set || on
}

// BenchSourceOr reports whether a built-in source is on, def when
// config doesn't say.
func (s Settings) BenchSourceOr(name string, def bool) bool {
	if on, set := s.BenchSources[name]; set {
		return on
	}
	return def
}

// GatewayFor finds the config.toml gateway whose url is u (ignoring a
// trailing slash).
func (s Settings) GatewayFor(u string) (string, Gateway, bool) {
	norm := func(x string) string { return strings.TrimRight(x, "/") }
	for _, n := range sortedKeys(s.Gateways) {
		if g := s.Gateways[n]; norm(g.URL) == norm(u) {
			return n, g, true
		}
	}
	return "", Gateway{}, false
}

// DefaultGateway is the gateway marked default = true, or the only one.
func (c Config) DefaultGateway() (string, Gateway, bool) {
	names := sortedKeys(c.Gateway)
	for _, n := range names {
		if c.Gateway[n].Default {
			return n, c.Gateway[n], true
		}
	}
	if len(names) == 1 {
		return names[0], c.Gateway[names[0]], true
	}
	return "", Gateway{}, false
}

// PlainHTTP reports a gateway address that is http:// to a host that
// doesn't look local: not loopback, a private or tailnet address, a bare
// name, or a name under a local-only suffix.
func PlainHTTP(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(h); ip != nil {
		cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
		return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip))
	}
	if h == "" || !strings.Contains(h, ".") {
		return false
	}
	for _, suf := range []string{".localhost", ".local", ".lan", ".home", ".internal", ".home.arpa", ".ts.net", ".svc", ".cluster.local", ".test"} {
		if strings.HasSuffix(h, suf) {
			return false
		}
	}
	return true
}

// hostOf is an address's host, for messages (never its user info or query).
func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return "(unreadable)"
}

// DefaultLocalPorts are where an inference engine usually listens:
// Ollama, LM Studio, llama.cpp (and Strata), vLLM, SGLang, TabbyAPI,
// KoboldCpp, Xinference, Docker Model Runner, Lemonade, LMDeploy, and
// llama.cpp's own llama serve (9931 since its 1.x builds).
var DefaultLocalPorts = []string{"11434", "1234", "8080", "8000", "30000", "5000", "5001", "9997", "12434", "13305", "23333", "9931"}

// ExtraLocalURLs, when set, are more addresses of local engines AFK
// itself started; the afk command sets it.
var ExtraLocalURLs func() []string

// DefaultLocalURLs are the addresses AFK looks at for local engines.
func DefaultLocalURLs() []string {
	out := make([]string, 0, len(DefaultLocalPorts))
	for _, p := range DefaultLocalPorts {
		out = append(out, "http://127.0.0.1:"+p)
	}
	return out
}

// addPacks adds what the installed packs bring: their rules after yours
// and the project's, and their leaderboards. A rule or a leaderboard of
// yours with the same name wins, and so does the first pack by name.
func (s *Settings) addPacks(paths Paths, e Env) {
	packs, err := LoadPacks(paths, PacksDir(e.Home, e.getenv))
	if err != nil {
		s.Warnings = append(s.Warnings, Problem{File: paths.Lock, Key: "pack", Msg: "the installed packs can't be read: " + err.Error() + "; no pack is used"})
		return
	}
	s.Packs = packs
	// Only a rule of yours in config.toml shadows a pack's: a project's
	// rule of the same name must not switch a pack's rule off.
	names := map[string]bool{}
	for _, r := range s.Rules {
		if !r.Project {
			names[r.Name] = true
		}
	}
	for _, p := range packs {
		if p.Err != "" {
			s.Warnings = append(s.Warnings, Problem{File: p.Dir, Key: "pack", Msg: fmt.Sprintf("the pack %s brings nothing: %s", p.Name, p.Err)})
			continue
		}
		for _, ru := range p.Contents.Rules {
			if names[ru.Name] {
				continue
			}
			names[ru.Name] = true
			s.Rules = append(s.Rules, Rule{RouteRule: ru, Pack: p.Name})
		}
		for _, id := range sortedKeys(p.Contents.Bench) {
			if _, taken := s.BenchCustom[id]; taken {
				continue
			}
			if s.BenchFrom == nil {
				// The first source a pack brings: BenchCustom is still
				// config.toml's own map, so copy it before adding to it.
				own := make(map[string]BenchCustom, len(s.BenchCustom)+len(p.Contents.Bench))
				for k, v := range s.BenchCustom {
					own[k] = v
				}
				s.BenchCustom, s.BenchFrom = own, map[string]string{}
			}
			s.BenchCustom[id] = p.Contents.Bench[id]
			s.BenchFrom[id] = p.Name
		}
	}
}

// GatewayEnv is the gateway address from the environment: AFK_GATEWAY_URL,
// else AFK_LITELLM_BASE_URL, its older name, read until the release after
// next.
func GatewayEnv(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	if u := getenv("AFK_GATEWAY_URL"); u != "" {
		return u
	}
	return getenv("AFK_LITELLM_BASE_URL")
}

// GatewayEnvName is the variable GatewayEnv read, for messages.
func GatewayEnvName(getenv func(string) string) string {
	if getenv != nil && getenv("AFK_GATEWAY_URL") == "" && getenv("AFK_LITELLM_BASE_URL") != "" {
		return "AFK_LITELLM_BASE_URL"
	}
	return "AFK_GATEWAY_URL"
}
