// Package config is AFK's settings: ~/.config/afk/config.toml (the schema
// below), the install record afk.lock beside it, and the few routing
// preferences a repository may set in its own .afk/config.json.
//
// Secrets never appear in config: a key is a reference (env:NAME,
// file:/path, cmd:..., op://..., keychain:NAME) that is resolved only at
// the moment it is used, and never written to disk or printed.
package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Version is the config.toml schema version this AFK reads and writes.
const Version = 1

// Config is config.toml.
type Config struct {
	Version      int                  `toml:"version"`
	Route        Route                `toml:"route"`
	Permissions  Permissions          `toml:"permissions"`
	Trust        Trust                `toml:"trust"`
	Harness      map[string]Harness   `toml:"harness"`
	Discovery    Discovery            `toml:"discovery"`
	Gateway      map[string]Gateway   `toml:"gateway"`
	Local        Local                `toml:"local"`
	Bench        Bench                `toml:"bench"`
	Serve        Serve                `toml:"serve"`
	Limits       Limits               `toml:"limits"`
	Alerts       Alerts               `toml:"alerts"`
	Instructions Instructions         `toml:"instructions"`
	Session      Session              `toml:"session"`
	Runs         Runs                 `toml:"runs"`
	Host         Host                 `toml:"host"`
	Web          Web                  `toml:"web"`
	Terminal     Terminal             `toml:"terminal"`
	Pilot        Pilot                `toml:"pilot"`
	Secrets      Secrets              `toml:"secrets"`
	Telemetry    map[string]Telemetry `toml:"telemetry"`
	Source       map[string]Source    `toml:"source"`
	Assist       Assist               `toml:"assist"`
	// Hooks are your own commands run when something happens: [[hook]].
	Hooks []Hook `toml:"hook,omitempty"`
}

// Assist is the optional model that helps AFK's own code ([assist]):
// it advises, AFK's code decides. Off unless a slot names a source.
type Assist struct {
	// Fast is the slot for jobs in the routing path, which must answer
	// in well under a second: off (the default), local or
	// gateway:<name>.
	Fast string `toml:"fast,omitempty"`
	// Reasoning is the slot for jobs you start and wait on (afk assist
	// shorten): off, local, gateway:<name> or plan:<cli>, a CLI on its
	// own sign-in, run as an ordinary AFK run.
	Reasoning string `toml:"reasoning,omitempty"`
	// FastModel and ReasoningModel are the models each slot asks (for
	// plan:<cli>, "" is the CLI's own default).
	FastModel      string `toml:"fast_model,omitempty"`
	ReasoningModel string `toml:"reasoning_model,omitempty"`
	// AllowMetered lets a slot use a gateway whose cost is metered (or
	// not said), within MonthlyTokens a calendar month, counted from the
	// usage the gateway reports.
	AllowMetered  *bool `toml:"allow_metered,omitempty"`
	MonthlyTokens int   `toml:"monthly_tokens,omitempty"`
}

// AssistSource checks one assist slot's value: off, local,
// gateway:<name> or (when plan is true) plan:<cli>.
func AssistSource(v string, plan bool) error {
	kind, name, _ := strings.Cut(v, ":")
	switch {
	case v == "" || v == "off" || v == "local":
		return nil
	case kind == "gateway" && name != "":
		return nil
	case kind == "plan" && name != "" && plan:
		return nil
	case kind == "plan" && !plan:
		return errors.New("a plan can only be the reasoning slot: the fast slot is in the routing path, and a CLI run takes seconds and draws on the plan AFK is rationing")
	}
	if plan {
		return fmt.Errorf("%q is not off, local, gateway:<name> or plan:<cli>", plain(v))
	}
	return fmt.Errorf("%q is not off, local or gateway:<name>", plain(v))
}

// Session is how prompts typed into AFK make a conversation.
type Session struct {
	Checkpoints *bool `toml:"checkpoints,omitempty"`
	// Follow false makes every prompt a new conversation, routed afresh.
	// On (the default), a prompt after an answer carries on the
	// conversation with the CLI that gave it.
	Follow *bool `toml:"follow,omitempty"`
	// NoCompact false lets a CLI compact (summarise) the sessions AFK
	// starts on its own. On (the default), AFK turns the CLI's
	// auto-compaction off for each launch where the CLI has a way to.
	NoCompact *bool `toml:"no_compact,omitempty"`
	// Rollover is what AFK does when a conversation's session passes
	// RolloverAt or RolloverTokens: auto (the default) starts a fresh
	// session with the context carried over in a note, ask shows the note
	// first, off leaves the session as it is.
	Rollover string `toml:"rollover,omitempty"`
	// RolloverAt is the share of the window the CLI reported, in percent
	// (default 70; 0 turns it off).
	RolloverAt *int `toml:"rollover_at,omitempty"`
	// RolloverTokens is a token count to roll over at, for a CLI that
	// reports what the session holds but no window (default 0, off).
	RolloverTokens *int `toml:"rollover_tokens,omitempty"`
	// RolloverSummary asks the outgoing session for a summary for the
	// note (default true).
	RolloverSummary *bool `toml:"rollover_summary,omitempty"`
}

// Runs is what AFK keeps about each run ([runs]).
type Runs struct {
	// Titles false keeps only a hash of each task in its run record. On
	// (the default), the record also keeps the task's first line, cut to
	// TitleMax characters, so the lists of runs (the web UI's, afk runs)
	// can say what each was for. It stays on this machine, in the state
	// folder. Served calls never keep one.
	Titles *bool `toml:"titles,omitempty"`
}

// Host is afk host, the AFK that runs in the background ([host]).
type Host struct {
	// Serve true has afk host also answer the model API (afk serve) on
	// serve.listen, so one process does both.
	Serve *bool `toml:"serve,omitempty"`
	// UsageEvery is how often afk host reads the plans' usage (a span
	// such as 10m), or off. It also reads shortly before and after each
	// reset a CLI reported.
	UsageEvery string `toml:"usage_every,omitempty"`
}

// Web is AFK's web UI ([web]), which afk host serves.
type Web struct {
	// Enabled true has afk host open the web UI's listener.
	Enabled *bool `toml:"enabled,omitempty"`
	// Listen is where, as host:port, on this machine only.
	Listen string `toml:"listen,omitempty"`
	// Control is what a signed-in browser may do: look, manage or
	// manage+start-runs.
	Control string `toml:"control,omitempty"`
}

// DefaultWebListen is web.listen unless set.
const DefaultWebListen = "127.0.0.1:8485"

// WebControls are web.control's values.
var WebControls = []string{"look", "manage", "manage+start-runs"}

// WebListenOK reports whether s is a web.listen AFK takes: a port on this
// machine's loopback address. The web UI doesn't listen beyond this
// machine until it has HTTPS and a sign-in that works from elsewhere.
func WebListenOK(s string) bool {
	if !ServeListenOK(s) {
		return false
	}
	host, _, _ := net.SplitHostPort(s)
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DefaultUsageEvery is host.usage_every unless set.
const DefaultUsageEvery = 10 * time.Minute

// MinUsageEvery is the shortest host.usage_every: each reading starts
// every CLI's status command.
const MinUsageEvery = 2 * time.Minute

// UsageEvery reads host.usage_every: off is 0.
func UsageEvery(v string) (time.Duration, error) {
	switch strings.TrimSpace(v) {
	case "":
		return DefaultUsageEvery, nil
	case "off", "0":
		return 0, nil
	}
	d, err := ParseSpan(v)
	if err != nil || d < MinUsageEvery || d > 24*time.Hour {
		return 0, fmt.Errorf("a span from %s to 1d, such as 10m or 1h, or off", FormatSpan(MinUsageEvery))
	}
	return d, nil
}

// Rollover defaults and bounds.
const (
	DefaultRolloverAt = 70
	MaxRolloverAt     = 99
	MaxRolloverTokens = 10_000_000
)

// Terminal is what AFK tells the terminal it runs in.
type Terminal struct {
	// Status is whether AFK reports its state (idle, working, done,
	// error) to the terminal with the Program Status Protocol (OSC 7501):
	// auto (the default) in a terminal known to read it, such as Orca; on
	// in any terminal; off never.
	Status string `toml:"status,omitempty"`
}

// Pilot is the keys that work from anywhere while Pilot runs ([pilot]), such
// as super+shift+escape. Whether one is good is for the caller to say.
type Pilot struct {
	StopKey string `toml:"stop_key,omitempty"` // stops Pilot
	TalkKey string `toml:"talk_key,omitempty"` // turns its microphone on and off
}

// Secrets is where AFK keeps the secrets you give it ([secrets]).
type Secrets struct {
	// Backend is where a new secret goes: auto (the default) picks the
	// OS keychain when one can be reached and AFK's encrypted vault file
	// otherwise; keychain or vault always use that one. A secret already
	// stored stays where it is.
	Backend string `toml:"backend,omitempty"`
	// Vault is how AFK reaches HashiCorp Vault or OpenBao for vault://
	// references.
	Vault SecretsVault `toml:"vault,omitempty"`
	// OnePassword is how op:// references sign in to 1Password.
	OnePassword SecretsOnePassword `toml:"onepassword,omitempty"`
}

// SecretsVault is [secrets.vault]: the Vault or OpenBao server vault://
// references are read from. Empty fields fall back to VAULT_ADDR,
// VAULT_NAMESPACE and VAULT_CACERT, as the vault CLI does.
type SecretsVault struct {
	// Addr is the server: https://vault.example:8200.
	Addr string `toml:"addr,omitempty"`
	// Namespace is the Vault Enterprise or OpenBao namespace, if any.
	Namespace string `toml:"namespace,omitempty"`
	// Auth is how AFK signs in: token (the default), approle or
	// kubernetes.
	Auth string `toml:"auth,omitempty"`
	// Mount is where the auth method is mounted, when not at its usual
	// path (approle, kubernetes).
	Mount string `toml:"mount,omitempty"`
	// Role is the AppRole's role_id, or the Kubernetes auth role.
	Role string `toml:"role,omitempty"`
	// Key is where the token (auth = token) or the AppRole secret_id is:
	// a reference such as afk:vault. A token with no key comes from
	// VAULT_TOKEN, then ~/.vault-token.
	Key string `toml:"key,omitempty"`
	// CACert is a PEM file of the CA that signed the server's
	// certificate, when it isn't in the system's store.
	CACert string `toml:"ca_cert,omitempty"`
}

// SecretsOnePassword is [secrets.onepassword]: how op read signs in.
type SecretsOnePassword struct {
	// Auth is app (the default: the 1Password app or op signin),
	// service-account (OP_SERVICE_ACCOUNT_TOKEN) or connect (a Connect
	// server).
	Auth string `toml:"auth,omitempty"`
	// ConnectHost is the Connect server, for auth = connect.
	ConnectHost string `toml:"connect_host,omitempty"`
	// Key is where the service account's or Connect's token is: a
	// reference such as afk:onepassword, never an op:// one.
	Key string `toml:"key,omitempty"`
}

// Instructions is how AFK looks after a project's instruction files
// (AGENTS.md and what each CLI reads).
type Instructions struct {
	// Warn false stops the route card and one-shot runs saying that the
	// chosen CLI would start without the project's instructions.
	Warn *bool `toml:"warn,omitempty"`
	// Commit true leaves the files AFK writes for a CLI out of
	// .git/info/exclude, so they can be committed.
	Commit *bool `toml:"commit,omitempty"`
}

// Discovery is how AFK learns what each installed CLI has.
type Discovery struct {
	// Auto false stops AFK asking the CLIs again by itself: the last
	// answers are used until afk harness scan (or a new CLI version).
	Auto *bool `toml:"auto,omitempty"`
}

// Route is how a task is routed.
type Route struct {
	// Prefer is balanced (default), cheap or best.
	Prefer string `toml:"prefer,omitempty"`
	// ZeroSpend restricts routing to local engines and verified free models.
	ZeroSpend *bool `toml:"zero_spend,omitempty"`
	// PreferFree sends low-risk work to free and local models first.
	PreferFree *bool `toml:"prefer_free,omitempty"`
	// AllowMetered lets pay-per-token API models be picked.
	AllowMetered *bool `toml:"allow_metered,omitempty"`
	// AllowFreeReviewers lets free models review.
	AllowFreeReviewers *bool `toml:"allow_free_reviewers,omitempty"`
	// SecurityModels are the restricted security models you are entitled
	// to (Mythos, Daybreak Blue).
	SecurityModels []string `toml:"security_models,omitempty"`
	// Failover is where a failed one-shot run may go next: any (default),
	// same-pool or none.
	Failover string `toml:"failover,omitempty"`
	// Learn lets your past runs (ratings and other signals) move route scores (default on).
	Learn *bool `toml:"learn,omitempty"`
	// Pacing leans routing toward plan quota about to reset unused and
	// away from a plan that will run out first (default on).
	Pacing *bool `toml:"pacing,omitempty"`
	// Rules are the rules routing can't break: [[route.rule]].
	Rules []RouteRule `toml:"rule,omitempty"`
}

// Permissions is the default permission mode. Reserved: the modes are
// validated but not applied yet.
type Permissions struct {
	Default string            `toml:"default,omitempty"`
	Task    map[string]string `toml:"task,omitempty"`
}

// Trust lists the directories you trust.
type Trust struct {
	// Repos are projects whose .afk/config.json may still name a gateway
	// through the old router block.
	Repos []string `toml:"repos,omitempty"`
}

// Harness is one agent CLI.
type Harness struct {
	// Enabled false keeps the CLI out of routing.
	Enabled *bool `toml:"enabled,omitempty"`
	// VendorUsage true lets AFK read the login this CLI saved and ask
	// its vendor for plan usage, when the CLI itself reports none.
	// Default off: a vendor's terms may not allow another tool to use
	// its CLI's login. Only config.toml can turn it on, never a
	// repository.
	VendorUsage *bool `toml:"vendor_usage,omitempty"`
}

// Gateway is one model gateway.
type Gateway struct {
	Kind    string   `toml:"kind,omitempty"`
	URL     string   `toml:"url,omitempty"`
	Key     string   `toml:"key,omitempty"` // a secret reference, never a key
	Formats []string `toml:"formats,omitempty"`
	Cost    string   `toml:"cost,omitempty"`
	Default bool     `toml:"default,omitempty"`
	// Engine and Host say what serves the gateway's models and where
	// (for example "vllm" on "factory"). They are labels for the route
	// card only.
	Engine string `toml:"engine,omitempty"`
	Host   string `toml:"host,omitempty"`
	// MCP is the gateway's MCP endpoint, for servers in mcp.toml with
	// via = this gateway (default: /mcp on the gateway's host).
	MCP string `toml:"mcp,omitempty"`
	// Models are your settings per model the gateway lists, by the name
	// it lists: what model it is and what it costs.
	// [gateway.<name>.models."deepseek-v4.1-flash"] is = "...", cost = "free".
	Models map[string]GatewayModel `toml:"models,omitempty"`
}

// GatewayModel is what you say about one model a gateway lists.
type GatewayModel struct {
	// Is is the model behind the name, such as gpt-6-astra or
	// Qwen/Qwen3.6-27B. It decides which benchmark scores the model gets.
	Is string `toml:"is,omitempty"`
	// Cost is free, metered, subscription or unknown; unset leaves it to
	// what the gateway reports.
	Cost string `toml:"cost,omitempty"`
}

// Local is the inference engines on this machine (Ollama, LM Studio,
// llama.cpp, vLLM, SGLang, ...).
type Local struct {
	// Engines is "auto" (default: look on the usual ports) or "off" (only
	// at URLs).
	Engines string `toml:"engines,omitempty"`
	// URLs are more addresses on this machine to look at, for an engine
	// on a port of its own. Only loopback addresses are allowed.
	URLs []string `toml:"urls,omitempty"`
	// GPU names this machine's GPU for the route card, in place of what
	// nvidia-smi reports.
	GPU string `toml:"gpu,omitempty"`
	// Installs "off" turns every engine (and model) install, update and
	// removal off, for a locked-down machine; "on" (default) allows them.
	Installs string `toml:"installs,omitempty"`
	// Sources is where the lists of models to run come from.
	Sources LocalSources `toml:"sources,omitempty"`
	// Idle is how long a model AFK loaded (or a server AFK started) for
	// its runs stays after the last run ends, before AFK unloads it (or
	// stops the server): a duration like "10m" (the default), or "off".
	Idle string `toml:"idle,omitempty"`
	// IdleOthers "on" lets AFK unload, after Idle, a model it ran on that
	// it didn't load itself (you loaded it); "off" (default) leaves it.
	// AFK never stops a server it didn't start.
	IdleOthers string `toml:"idle_others,omitempty"`
	// StartOnRoute "on" (default) lets routing pick a model on a server
	// AFK stopped for being idle, or on an engine AFK installed that isn't
	// running, and AFK starts it first; "off" routes only to running ones.
	StartOnRoute string `toml:"start_on_route,omitempty"`
	// BusyGate "on" (default) reads the GPUs before routing to a local
	// model: one that other programs keep more than 30% busy gets local
	// work only when nothing else can take it, and a cold model that may
	// not fit beside them is passed over, used only as the last local
	// choice. "off" doesn't look.
	BusyGate string `toml:"busy_gate,omitempty"`
	// VLLMSleep "on" starts vLLM recipes (afk local run) in sleep mode:
	// once idle AFK puts the server to sleep (its weights move to system
	// memory, which must have room for them) instead of stopping it, and
	// wakes it in seconds for the next run. "off" (default) stops it.
	VLLMSleep string `toml:"vllm_sleep,omitempty"`
}

// LocalSources is where AFK's lists of local models come from
// ([local.sources]). Nothing is downloaded from a source that is off.
type LocalSources struct {
	// HuggingFace "off" stops AFK listing models from Hugging Face; "on"
	// (default) lists its trending GGUF repos and lets you search it.
	HuggingFace string `toml:"huggingface,omitempty"`
	// HuggingFaceToken is where your Hugging Face token is (afk:hf.token,
	// op://..., env:HF_TOKEN), for gated repos and higher rate limits.
	// HF_TOKEN in the environment wins over it.
	HuggingFaceToken string `toml:"huggingface_token,omitempty"`
	// Installed "off" leaves out the models your engines already hold;
	// "on" is the default.
	Installed string `toml:"installed,omitempty"`
	// LMStudio turns the list of LM Studio's staff picks "on" or "off".
	// Unset, it is on only on a machine that has LM Studio.
	LMStudio string `toml:"lmstudio,omitempty"`
	// Registry turns the Local AI registry's catalog of tested recipes
	// "on" or "off". Unset, it is on only on a machine that downloaded
	// the catalog before sources could be chosen.
	Registry string `toml:"registry,omitempty"`
	// Catalogs are catalogs of your own in the registry's format, by id:
	// [local.sources.catalogs.mine] url = "https://...".
	Catalogs map[string]LocalCatalog `toml:"catalogs,omitempty"`
}

// LocalCatalog is one catalog of recipes in the Local AI registry's
// format, at an address or in a file.
type LocalCatalog struct {
	Name string `toml:"name,omitempty"`
	URL  string `toml:"url,omitempty"`
	File string `toml:"file,omitempty"`
	// Enabled false keeps the entry but turns the catalog off.
	Enabled *bool `toml:"enabled,omitempty"`
}

// MaxLocalCatalogs is how many catalogs of your own config takes.
const MaxLocalCatalogs = 16

// LocalSourceIDs are the built-in sources' ids, which a catalog of your
// own can't take.
var LocalSourceIDs = []string{"huggingface", "installed", "lmstudio", "registry"}

// Bench is the benchmark catalog's sources.
type Bench struct {
	// Autosync false stops the daily background refresh.
	Autosync *bool                  `toml:"autosync,omitempty"`
	Sources  map[string]BenchSource `toml:"sources,omitempty"`
	// Weights is each source's weight per task kind:
	// [bench.weights.coding_complex] swebench = 2.
	Weights  map[string]map[string]float64 `toml:"weights,omitempty"`
	Override map[string]map[string]float64 `toml:"override,omitempty"` // reserved
	// Custom are leaderboards of the user's own: [bench.custom.<id>].
	Custom map[string]BenchCustom `toml:"custom,omitempty"`
}

// BenchCustom is a leaderboard the user added. AFK fetches url (or reads
// file), takes the rows at rows, and reads each row's model and score
// fields; an empty field is detected. tasks are the task kinds its score
// counts for. key, when set, is a reference to an API key (env:NAME only)
// sent in key_header.
type BenchCustom struct {
	Name      string   `toml:"name,omitempty"`
	URL       string   `toml:"url,omitempty"`
	File      string   `toml:"file,omitempty"`
	Format    string   `toml:"format,omitempty"`
	Rows      string   `toml:"rows,omitempty"`
	Model     string   `toml:"model,omitempty"`
	Score     string   `toml:"score,omitempty"`
	Lower     *bool    `toml:"lower,omitempty"`
	Tasks     []string `toml:"tasks,omitempty"`
	Weight    *float64 `toml:"weight,omitempty"`
	Key       string   `toml:"key,omitempty"`
	KeyHeader string   `toml:"key_header,omitempty"`
	Measures  string   `toml:"measures,omitempty"`
	Enabled   *bool    `toml:"enabled,omitempty"`
}

// BenchSource turns one benchmark feed on or off.
type BenchSource struct {
	Enabled *bool `toml:"enabled,omitempty"`
}

// Serve is afk serve: AFK's own model API for gateways and other clients.
type Serve struct {
	// Agent keys can only call this named gateway and its pinned model.
	AgentGateway string `toml:"agent_gateway,omitempty"`
	AgentModel   string `toml:"agent_model,omitempty"`
	// Listen is the address it listens on, host:port (default
	// 127.0.0.1:8484, this machine only).
	Listen string `toml:"listen,omitempty"`
	TLS    *bool  `toml:"tls,omitempty"` // reserved
	// PlanRuns lets a call through an AFK key run a CLI on its own
	// sign-in (your subscriptions). Default off: then only a gateway, a
	// local engine or a free pool answers. Only config.toml can turn it
	// on, never a repository.
	PlanRuns *bool `toml:"plan_runs,omitempty"`
	// Worktrees gives each call through a key whose folder is in a git
	// checkout, and whose mode lets it edit, a worktree of its own
	// (default true): its changes wait on a branch until you apply them.
	Worktrees *bool `toml:"worktrees,omitempty"`
}

// Limits are limits AFK keeps to by itself.
type Limits struct {
	// Plan holds for each plan, for what AFK runs on it unattended: the
	// runs afk bg and afk queue start.
	Plan PlanLimits `toml:"plan"`
}

// PlanLimits are the limits on one plan's unattended runs. 0 turns one
// off.
type PlanLimits struct {
	// Shared extends the start and concurrency limits to all headless attempts.
	Shared *bool `toml:"shared,omitempty"`
	// Concurrent is how many may run on the plan at once (default 1).
	Concurrent *int `toml:"concurrent,omitempty"`
	// PerHour is how many may start on the plan in an hour (default 30).
	PerHour *int `toml:"per_hour,omitempty"`
	// Reserve is the share of each of the plan's windows, in percent,
	// that they leave for you (default 30): none starts while a window's
	// reported figure is past 100 minus this.
	Reserve *int `toml:"reserve,omitempty"`
}

// The plan limit defaults, and the highest value each takes.
const (
	DefaultPlanConcurrent = 1
	DefaultPlanPerHour    = 30
	DefaultPlanReserve    = 30
	MaxPlanConcurrent     = 16
	MaxPlanPerHour        = 600
	MaxPlanReserve        = 99
)

// PlanLimitSettings are the plan limits in effect; 0 is off.
type PlanLimitSettings struct {
	Concurrent, PerHour, Reserve int
}

func (p PlanLimits) settings() PlanLimitSettings {
	s := PlanLimitSettings{Concurrent: DefaultPlanConcurrent, PerHour: DefaultPlanPerHour, Reserve: DefaultPlanReserve}
	if v := p.Concurrent; v != nil && *v >= 0 && *v <= MaxPlanConcurrent {
		s.Concurrent = *v
	}
	if v := p.PerHour; v != nil && *v >= 0 && *v <= MaxPlanPerHour {
		s.PerHour = *v
	}
	if v := p.Reserve; v != nil && *v >= 0 && *v <= MaxPlanReserve {
		s.Reserve = *v
	}
	return s
}

// Alerts is when AFK tells you about a plan's limits. The figures are
// the ones each CLI reported; an alert never comes from an estimate of
// usage.
type Alerts struct {
	// At are the shares of a window used, in percent, at which to alert
	// (default 80 and 95). An empty list turns these off.
	At []int `toml:"at,omitempty"`
	// Pace alerts when a window is projected to run out before it resets
	// (default on).
	Pace *bool `toml:"pace,omitempty"`
	// Unused alerts when a window resets within UnusedWithin with at
	// least this percent projected unused (default 25; 0 turns it off).
	Unused *int `toml:"unused,omitempty"`
	// UnusedWithin is how close to the reset the unused alert may fire:
	// a span such as 6h, 90m or 1d (default 6h).
	UnusedWithin string `toml:"unused_within,omitempty"`
	// Desktop also sends each alert as a desktop notification (default
	// off).
	Desktop *bool `toml:"desktop,omitempty"`
}

// The alert defaults.
var (
	DefaultAlertAt           = []int{80, 95}
	DefaultAlertUnused       = 25
	DefaultAlertUnusedWithin = 6 * time.Hour
)

// AlertSettings are the alert settings in effect.
type AlertSettings struct {
	// At are the percent-used thresholds, lowest first, without repeats.
	At           []int
	Pace         bool
	Unused       int
	UnusedWithin time.Duration
	Desktop      bool
}

// WholeMinutes checks a span someone is setting for alerts.unused_within:
// whole minutes, from one minute to MaxAlertSpan.
func WholeMinutes(span string) error {
	if d, err := ParseSpan(span); err != nil || d < time.Minute || d%time.Minute != 0 || d > MaxAlertSpan {
		return fmt.Errorf("alerts.unused_within is a span of whole minutes from 1m up to 7d, such as 6h, 90m or 1d")
	}
	return nil
}

// MaxAlertSpan is the longest alerts.unused_within: a weekly window.
const MaxAlertSpan = 7 * 24 * time.Hour

// ParseSpan reads a span of time as config writes one: 6h, 90m, 1d, or
// 1d12h. A day is 24 hours.
func ParseSpan(s string) (time.Duration, error) {
	rest := strings.TrimSpace(s)
	var days time.Duration
	if i := strings.IndexByte(rest, 'd'); i > 0 {
		n, err := strconv.Atoi(rest[:i])
		if err != nil || n < 0 || n > 366 {
			return 0, fmt.Errorf("%q is not a span of time such as 6h, 90m or 1d", s)
		}
		days, rest = time.Duration(n)*24*time.Hour, rest[i+1:]
		if rest == "" {
			return days, nil
		}
	}
	d, err := time.ParseDuration(rest)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%q is not a span of time such as 6h, 90m or 1d", s)
	}
	return days + d, nil
}

// FormatSpan writes a span of time the way ParseSpan reads one: 6h, 90m,
// 1d, 1d12h.
func FormatSpan(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	d = d.Round(time.Minute)
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	out := ""
	if days > 0 {
		out = fmt.Sprintf("%dd", days)
	}
	switch h, m := d/time.Hour, (d%time.Hour)/time.Minute; {
	case d == 0:
	case m == 0:
		out += fmt.Sprintf("%dh", h)
	case days == 0 && h < 2:
		out += fmt.Sprintf("%dm", d/time.Minute)
	default:
		out += fmt.Sprintf("%dh%dm", h, m)
	}
	return out
}

// settings works out the alert settings in effect. It is only called on
// a config that passed validate, so a bad value falls back to its default.
func (a Alerts) settings() AlertSettings {
	s := AlertSettings{At: DefaultAlertAt, Pace: true, Unused: DefaultAlertUnused, UnusedWithin: DefaultAlertUnusedWithin}
	if a.At != nil {
		s.At = nil
		for _, n := range a.At {
			if n >= 1 && n <= 100 && !slices.Contains(s.At, n) {
				s.At = append(s.At, n)
			}
		}
		sort.Ints(s.At)
	}
	if a.Pace != nil {
		s.Pace = *a.Pace
	}
	if a.Unused != nil && *a.Unused >= 0 && *a.Unused <= 100 {
		s.Unused = *a.Unused
	}
	if d, err := ParseSpan(a.UnusedWithin); a.UnusedWithin != "" && err == nil && d > 0 && d <= MaxAlertSpan {
		// Whole minutes: a shorter span would be shown as nothing, and
		// no status bar asks more often than that.
		s.UnusedWithin = (d + time.Minute - 1) / time.Minute * time.Minute
	}
	s.Desktop = a.Desktop != nil && *a.Desktop
	return s
}

// DefaultServeListen is where afk serve listens when serve.listen is unset.
const DefaultServeListen = "127.0.0.1:8484"

// ServeListenOK reports whether s is a host:port afk serve can listen on.
func ServeListenOK(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil || port == "" || plain(s) != s {
		return false
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return false
	}
	return host == "" || host == "localhost" || net.ParseIP(host) != nil
}

// Telemetry is one telemetry sink. Reserved.
type Telemetry struct {
	Kind     string `toml:"kind,omitempty"`
	Endpoint string `toml:"endpoint,omitempty"`
	Key      string `toml:"key,omitempty"` // a secret reference
	Content  *bool  `toml:"content,omitempty"`
}

// Source is one work source. Reserved.
type Source struct {
	Kind        string   `toml:"kind,omitempty"`
	Repo        string   `toml:"repo,omitempty"`
	Labels      []string `toml:"labels,omitempty"`
	Task        string   `toml:"task,omitempty"`
	Mode        string   `toml:"mode,omitempty"`
	ApprovePlan *bool    `toml:"approve_plan,omitempty"`
}

// Allowed values.
var (
	Prefers   = []string{"balanced", "cheap", "best"}
	Failovers = []string{"any", "same-pool", "none"}
	// Rollovers are session.rollover's values.
	Rollovers = []string{"auto", "ask", "off"}
	// TerminalStatuses are terminal.status's values.
	TerminalStatuses = []string{"auto", "on", "off"}
	// SecretBackends are secrets.backend's values.
	SecretBackends = []string{"auto", "keychain", "vault"}
	// VaultAuths are secrets.vault.auth's values.
	VaultAuths = []string{"token", "approle", "kubernetes"}
	// OnePasswordAuths are secrets.onepassword.auth's values.
	OnePasswordAuths = []string{"app", "service-account", "connect"}
	Modes            = []string{"read-only", "ask", "edits", "auto", "yolo"}
	Gateways         = []string{"litellm", "openrouter", "portkey", "agentgateway", "envoy", "kong", "cloudflare", "vercel", "openai", "anthropic", "ollama", "lmstudio", "vllm", "llamacpp", "localai"}
	Costs            = []string{"metered", "free"}
	// GatewayModelCosts are what one gateway model can cost.
	GatewayModelCosts = []string{"free", "metered", "subscription", "unknown"}
	LocalModes        = []string{"auto", "off"}
	LocalInstallModes = []string{"on", "off"}
	// OnOff are the values of a setting that is just on or off.
	OnOff     = []string{"on", "off"}
	Engines   = []string{"vllm", "ollama", "llamacpp", "lmstudio", "sglang", "tgi", "localai", "mlx", "koboldcpp", "xinference", "lmdeploy", "tabbyapi", "docker", "lemonade", "strata"}
	Formats   = []string{"openai-chat", "openai-responses", "anthropic-messages"}
	BenchSrcs = []string{"lmarena", "modelsdev", "swebench", "aider", "artificialanalysis", "own"}
	// BenchTasks are the task kinds a benchmark source can score.
	BenchTasks   = []string{"coding_complex", "coding_standard", "coding_review", "architecture", "security", "webdev", "research", "frontier_synthesis"}
	BenchFormats = []string{"json", "yaml", "csv"}
	benchIDRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// benchURLOK is an https:// URL, or http:// on this machine, without
// user info.
func benchURLOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := u.Hostname()
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// ModeRank orders the permission modes from strictest to loosest.
func ModeRank(m string) int {
	for i, x := range Modes {
		if x == m {
			return i
		}
	}
	return -1
}

// Problem is one validation error, or a warning.
type Problem struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Key  string `json:"key"`
	Msg  string `json:"message"`
}

func (p Problem) Error() string { return p.String() }

func (p Problem) String() string {
	loc := p.File
	if p.Line > 0 {
		loc = fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	if p.Key == "" {
		return plain(fmt.Sprintf("%s: %s", loc, p.Msg))
	}
	return plain(fmt.Sprintf("%s: %s: %s", loc, p.Key, p.Msg))
}

// plain replaces control characters. A problem can quote a key or a value
// from a repository's file, and a terminal would act on an escape sequence
// in it (move the cursor, rewrite the line above, set the title).
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}

// validate checks the values. lines maps a dotted key to its line.
func (c *Config) validate(file string, lines map[string]int) []Problem {
	var out []Problem
	bad := func(key, format string, a ...any) {
		out = append(out, Problem{File: file, Line: lineOf(lines, key), Key: key, Msg: fmt.Sprintf(format, a...)})
	}
	oneOf := func(key, v string, allowed []string) {
		if v != "" && !contains(allowed, v) {
			bad(key, "%q is not one of %s", v, strings.Join(allowed, ", "))
		}
	}
	if c.Version != Version {
		bad("version", "this afk reads version %d, not %d", Version, c.Version)
	}
	oneOf("route.prefer", c.Route.Prefer, Prefers)
	oneOf("route.failover", c.Route.Failover, Failovers)
	oneOf("terminal.status", c.Terminal.Status, TerminalStatuses)
	for _, k := range [][2]string{{"pilot.stop_key", c.Pilot.StopKey}, {"pilot.talk_key", c.Pilot.TalkKey}} {
		if len(k[1]) > 64 || strings.ContainsFunc(k[1], func(r rune) bool { return r < ' ' || r > '~' }) {
			bad(k[0], "a key such as super+shift+escape, in at most 64 plain characters")
		}
	}
	oneOf("session.rollover", c.Session.Rollover, Rollovers)
	if _, err := UsageEvery(c.Host.UsageEvery); err != nil {
		bad("host.usage_every", "%s", err)
	}
	if c.Web.Listen != "" && !WebListenOK(c.Web.Listen) {
		bad("web.listen", "a port on this machine only, such as 127.0.0.1:8485: the web UI doesn't listen beyond it yet")
	}
	oneOf("web.control", c.Web.Control, WebControls)
	if v := c.Session.RolloverAt; v != nil && (*v < 0 || *v > MaxRolloverAt) {
		bad("session.rollover_at", "a percent from 0 to %d (0 turns it off)", MaxRolloverAt)
	}
	if v := c.Session.RolloverTokens; v != nil && (*v < 0 || *v > MaxRolloverTokens) {
		bad("session.rollover_tokens", "a token count from 0 to %d (0 turns it off)", MaxRolloverTokens)
	}
	oneOf("secrets.backend", c.Secrets.Backend, SecretBackends)
	oneOf("secrets.vault.auth", c.Secrets.Vault.Auth, VaultAuths)
	oneOf("secrets.onepassword.auth", c.Secrets.OnePassword.Auth, OnePasswordAuths)
	for k, v := range map[string]string{"secrets.vault.addr": c.Secrets.Vault.Addr, "secrets.onepassword.connect_host": c.Secrets.OnePassword.ConnectHost} {
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad(k, "not an http(s) URL")
		} else if u.User != nil {
			bad(k, "the URL carries user info (a credential); put it in the key setting instead")
		}
	}
	for k, v := range map[string]string{"secrets.vault.key": c.Secrets.Vault.Key, "secrets.onepassword.key": c.Secrets.OnePassword.Key} {
		if v == "" {
			continue
		}
		ref, err := ParseSecretRef(v)
		switch {
		case err != nil:
			bad(k, "%s", err)
		case ref.Kind == "vault" || ref.Kind == "op":
			// Either one read through the other could loop forever
			// (vault.key = op://, onepassword.key = vault://), and one
			// read through itself can't sign in.
			bad(k, "can't be read from Vault or 1Password, which it signs in to; keep it in AFK (afk secret set %s)", strings.TrimPrefix(strings.TrimSuffix(k, ".key"), "secrets."))
		}
	}
	if len(c.Route.Rules) > MaxRules {
		bad("route.rule", "at most %d rules", MaxRules)
	}
	ruleNames := map[string]bool{}
	for i, ru := range c.Route.Rules {
		// Each problem points at its own rule.
		at := func(format string, a ...any) {
			out = append(out, Problem{File: file, Line: ruleLine(lines, i), Key: "route.rule", Msg: fmt.Sprintf(format, a...)})
		}
		if field, msg := ru.problem(false); msg != "" {
			at("%s: %s", field, msg)
			continue
		}
		if ruleNames[ru.Name] {
			at("two rules are called %q", ru.Name)
		}
		ruleNames[ru.Name] = true
	}
	if len(c.Hooks) > MaxHooks {
		bad("hook", "at most %d hooks", MaxHooks)
	}
	oneOf("permissions.default", c.Permissions.Default, Modes)
	for _, t := range sortedKeys(c.Permissions.Task) {
		oneOf("permissions.task."+t, c.Permissions.Task[t], Modes)
	}
	oneOf("local.engines", c.Local.Engines, LocalModes)
	oneOf("local.installs", c.Local.Installs, LocalInstallModes)
	if _, err := ParseIdle(c.Local.Idle); err != nil {
		bad("local.idle", "%v", err)
	}
	oneOf("local.idle_others", c.Local.IdleOthers, OnOff)
	oneOf("local.start_on_route", c.Local.StartOnRoute, OnOff)
	oneOf("local.busy_gate", c.Local.BusyGate, OnOff)
	oneOf("local.vllm_sleep", c.Local.VLLMSleep, OnOff)
	for _, u := range c.Local.URLs {
		if !loopback(u) {
			// Not quoted: it may carry user info.
			bad("local.urls", "each must be an http address on this machine (localhost, 127.0.0.1 or ::1), without user info; an engine on another machine is a [gateway]")
			break
		}
	}
	if len(c.Local.GPU) > 40 || plain(c.Local.GPU) != c.Local.GPU {
		bad("local.gpu", "a short label, without control characters")
	}
	ls := c.Local.Sources
	oneOf("local.sources.huggingface", ls.HuggingFace, OnOff)
	oneOf("local.sources.installed", ls.Installed, OnOff)
	oneOf("local.sources.lmstudio", ls.LMStudio, OnOff)
	oneOf("local.sources.registry", ls.Registry, OnOff)
	if ls.HuggingFaceToken != "" {
		if _, err := ParseSecretRef(ls.HuggingFaceToken); err != nil {
			bad("local.sources.huggingface_token", "%s", err)
		}
	}
	if len(ls.Catalogs) > MaxLocalCatalogs {
		bad("local.sources.catalogs", "at most %d catalogs", MaxLocalCatalogs)
	}
	for _, id := range sortedKeys(ls.Catalogs) {
		b, k := ls.Catalogs[id], "local.sources.catalogs."+id
		switch {
		case !benchIDRE.MatchString(id):
			bad(k, "a catalog id is lower-case letters, digits and dashes")
		case contains(LocalSourceIDs, id):
			bad(k, "%s is a built-in source's id; pick another", id)
		}
		switch {
		case b.URL == "" && b.File == "":
			bad(k, "needs a url or a file")
		case b.URL != "" && b.File != "":
			bad(k, "takes a url or a file, not both")
		case b.URL != "" && !benchURLOK(b.URL):
			bad(k+".url", "must be https:// (or http:// on this machine), with no user name or password")
		case b.File != "" && !strings.HasPrefix(b.File, "/") && !strings.HasPrefix(b.File, "~/") && !filepath.IsAbs(b.File):
			bad(k+".file", "must be an absolute path or a path under ~")
		}
		if len(b.Name) > 40 || plain(b.Name) != b.Name {
			bad(k+".name", "a short label, without control characters")
		}
	}
	defaults := 0
	for _, n := range sortedKeys(c.Gateway) {
		g := c.Gateway[n]
		p := "gateway." + n
		oneOf(p+".kind", g.Kind, Gateways)
		oneOf(p+".cost", g.Cost, Costs)
		oneOf(p+".engine", g.Engine, Engines)
		for _, m := range sortedKeys(g.Models) {
			gm, mp := g.Models[m], p+".models."+quoteKey(m)
			oneOf(mp+".cost", gm.Cost, GatewayModelCosts)
			if m == "" || len(m) > 200 || plain(m) != m {
				bad(p+".models", "a model name as the gateway lists it, without control characters")
			}
			if len(gm.Is) > 200 || plain(gm.Is) != gm.Is {
				bad(mp+".is", "a model name, without control characters")
			}
		}
		if len(n) > 40 || plain(n) != n {
			bad("gateway", "a gateway name is a short label, without control characters")
		}
		if len(g.Host) > 40 || plain(g.Host) != g.Host {
			bad(p+".host", "a short label, without control characters")
		}
		for _, f := range g.Formats {
			oneOf(p+".formats", f, Formats)
		}
		if g.URL == "" {
			bad(p+".url", "a gateway needs a url")
		} else if u, err := url.Parse(g.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad(p+".url", "not an http(s) URL")
		} else if u.User != nil {
			// Never echo it: user info in a URL is a credential.
			bad(p+".url", "the URL carries user info (a credential); put the key in key = \"env:NAME\" instead")
		}
		if g.MCP != "" {
			if u, err := url.Parse(g.MCP); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				bad(p+".mcp", "not an http(s) URL")
			} else if u.User != nil {
				bad(p+".mcp", "the URL carries user info (a credential); use bearer = \"env:NAME\" in mcp.toml instead")
			}
		}
		if g.Key != "" {
			if _, err := ParseSecretRef(g.Key); err != nil {
				bad(p+".key", "%s", err)
			}
		}
		if g.Default {
			defaults++
		}
	}
	if defaults > 1 {
		bad("gateway", "more than one gateway has default = true")
	}
	if c.Serve.Listen != "" && !ServeListenOK(c.Serve.Listen) {
		bad("serve.listen", "an address and port to listen on, such as 127.0.0.1:8484 (this machine only) or 0.0.0.0:8484 (every network interface)")
	}
	if v := c.Limits.Plan.Concurrent; v != nil && (*v < 0 || *v > MaxPlanConcurrent) {
		bad("limits.plan.concurrent", "a number of runs from 0 to %d (0 turns the limit off)", MaxPlanConcurrent)
	}
	if v := c.Limits.Plan.PerHour; v != nil && (*v < 0 || *v > MaxPlanPerHour) {
		bad("limits.plan.per_hour", "a number of runs from 0 to %d (0 turns the limit off)", MaxPlanPerHour)
	}
	if v := c.Limits.Plan.Reserve; v != nil && (*v < 0 || *v > MaxPlanReserve) {
		bad("limits.plan.reserve", "a percent from 0 to %d (0 turns the reserve off)", MaxPlanReserve)
	}
	if len(c.Alerts.At) > 5 {
		bad("alerts.at", "at most 5 thresholds")
	}
	for _, n := range c.Alerts.At {
		if n < 1 || n > 100 {
			bad("alerts.at", "%d is not a percent from 1 to 100", n)
			break
		}
	}
	if u := c.Alerts.Unused; u != nil && (*u < 0 || *u > 100) {
		bad("alerts.unused", "a percent from 0 to 100 (0 turns it off)")
	}
	if w := c.Alerts.UnusedWithin; w != "" {
		// A span that isn't whole minutes is read as the next whole
		// minute (AlertSettings), so a file that held "90s" before whole
		// minutes were asked for still loads. afk config set takes only
		// whole minutes (WholeMinutes).
		if d, err := ParseSpan(w); err != nil || d <= 0 || d > MaxAlertSpan {
			bad("alerts.unused_within", "a span of time from 1m up to 7d, such as 6h, 90m or 1d")
		}
	}
	for _, n := range sortedKeys(c.Telemetry) {
		t := c.Telemetry[n]
		if t.Key != "" {
			if _, err := ParseSecretRef(t.Key); err != nil {
				bad("telemetry."+n+".key", "%s", err)
			}
		}
	}
	for _, n := range sortedKeys(c.Source) {
		oneOf("source."+n+".mode", c.Source[n].Mode, Modes)
	}
	for _, n := range sortedKeys(c.Bench.Sources) {
		// A pack's leaderboard is turned on and off here too, by its id;
		// Resolve warns about an id that is neither built in nor a pack's.
		if !contains(BenchSrcs, n) && !benchIDRE.MatchString(n) {
			bad("bench.sources."+n, "unknown source; known: %s, or a pack's leaderboard", strings.Join(BenchSrcs, ", "))
		}
	}
	for _, id := range sortedKeys(c.Bench.Custom) {
		b, k := c.Bench.Custom[id], "bench.custom."+id
		switch {
		case !benchIDRE.MatchString(id):
			bad(k, "a source id is lower-case letters, digits and dashes")
		case contains(BenchSrcs, id):
			bad(k, "%s is a built-in source's id; pick another", id)
		}
		switch {
		case b.URL == "" && b.File == "":
			bad(k, "needs a url or a file")
		case b.URL != "" && b.File != "":
			bad(k, "takes a url or a file, not both")
		case b.URL != "" && !benchURLOK(b.URL):
			bad(k+".url", "must be https:// (or http:// on this machine), with no user name or password")
		case b.File != "" && !strings.HasPrefix(b.File, "/") && !strings.HasPrefix(b.File, "~/"):
			bad(k+".file", "must be an absolute path or a path under ~")
		}
		if b.Format != "" {
			oneOf(k+".format", b.Format, BenchFormats)
		}
		for _, t := range b.Tasks {
			if !contains(BenchTasks, t) {
				bad(k+".tasks", "unknown task kind %q; known: %s", t, strings.Join(BenchTasks, ", "))
			}
		}
		if b.Weight != nil && (*b.Weight < 0 || math.IsNaN(*b.Weight) || math.IsInf(*b.Weight, 0)) {
			bad(k+".weight", "a weight is a number of 0 or more")
		}
		if b.Key != "" {
			if _, err := ParseSecretRef(b.Key); err != nil {
				bad(k+".key", "%s", err)
			} else if b.KeyHeader == "" {
				bad(k+".key_header", "a key needs the header to send it in")
			}
		}
	}
	for _, kind := range sortedKeys(c.Bench.Weights) {
		if !contains(BenchTasks, kind) {
			bad("bench.weights."+kind, "unknown task kind; known: %s", strings.Join(BenchTasks, ", "))
		}
		for _, src := range sortedKeys(c.Bench.Weights[kind]) {
			if w := c.Bench.Weights[kind][src]; w < 0 || math.IsNaN(w) || math.IsInf(w, 0) {
				bad("bench.weights."+kind+"."+src, "a weight is a number of 0 or more")
			}
		}
	}
	for _, sl := range []struct {
		key, v string
		plan   bool
	}{{"assist.fast", c.Assist.Fast, false}, {"assist.reasoning", c.Assist.Reasoning, true}} {
		if err := AssistSource(sl.v, sl.plan); err != nil {
			bad(sl.key, "%s", err)
		} else if kind, name, _ := strings.Cut(sl.v, ":"); kind == "gateway" {
			if _, ok := c.Gateway[name]; !ok {
				bad(sl.key, "there is no [gateway.%s]", plain(name))
			}
		} else if kind == "plan" {
			if m, ok := harness.ManifestFor(name); !ok {
				bad(sl.key, "%q is not a CLI AFK knows", plain(name))
			} else if !m.CanAnswer(true) {
				bad(sl.key, "%s has no answer mode (no tools, no files), so AFK doesn't send it assist jobs", name)
			}
		}
	}
	for _, k := range []struct{ key, v string }{{"assist.fast_model", c.Assist.FastModel}, {"assist.reasoning_model", c.Assist.ReasoningModel}} {
		if len(k.v) > 200 || plain(k.v) != k.v || strings.ContainsAny(k.v, " \t") {
			bad(k.key, "a model name, without spaces or control characters")
		}
	}
	if c.Assist.MonthlyTokens < 0 {
		bad("assist.monthly_tokens", "a number of tokens, 0 or more")
	}
	// A relative trust entry would resolve against wherever afk runs.
	for _, t := range c.Trust.Repos {
		if t != "~" && !strings.HasPrefix(t, "~/") && !filepath.IsAbs(t) {
			bad("trust.repos", "%q is not an absolute path or a path under ~", t)
		}
	}
	return out
}

// lineOf finds the line of a key, or of the nearest table above it.
func lineOf(lines map[string]int, key string) int {
	for k := key; k != ""; {
		if l, ok := lines[k]; ok {
			return l
		}
		i := strings.LastIndex(k, ".")
		if i < 0 {
			break
		}
		k = k[:i]
	}
	return 0
}

// KeyType is the kind of value a key holds: string, bool, int, float,
// strings or ints (a list), table (a section), or "" for a key that isn't
// in the schema.
func KeyType(key string) string {
	t := reflect.TypeOf(Config{})
	parts := strings.Split(key, ".")
	for i := 0; i < len(parts); i++ {
		switch t.Kind() {
		case reflect.Struct:
			f, ok := fieldByTag(t, parts[i])
			if !ok {
				return ""
			}
			t = f.Type
		case reflect.Map:
			// A map key is a name the user chose.
			t = t.Elem()
		default:
			return ""
		}
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "bool"
	case reflect.Int:
		return "int"
	case reflect.Float64:
		return "float"
	case reflect.Slice:
		switch t.Elem().Kind() {
		case reflect.String:
			return "strings"
		case reflect.Int:
			return "ints"
		}
	case reflect.Struct, reflect.Map:
		return "table"
	}
	return ""
}

func fieldByTag(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if tag, _, _ := strings.Cut(f.Tag.Get("toml"), ","); tag == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// loopback reports whether u is an http(s) URL on this machine.
func loopback(u string) bool {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.User != nil || p.Host == "" {
		return false
	}
	h := p.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// DefaultIdle is how long an idle model AFK loaded stays, unless
// local.idle says otherwise.
const DefaultIdle = 10 * time.Minute

// ParseIdle reads local.idle: "" is DefaultIdle, "off" is 0 (never
// unload), and a duration from one minute to a day is itself.
func ParseIdle(v string) (time.Duration, error) {
	switch v {
	case "":
		return DefaultIdle, nil
	case "off":
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute || d > 24*time.Hour {
		return 0, fmt.Errorf("a duration from 1m to 24h (like 10m), or off")
	}
	return d, nil
}
