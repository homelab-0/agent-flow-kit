package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/benchtrial"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
)

// The control panel: full-screen management tabs across the top (Route,
// Harnesses, Benchmarks, Skills, MCP, Runs, Config, API, Local). 1–9 switch tabs; Route
// goes back to the composer.

// Tab is one of the panel's tabs.
type Tab int

// The tabs, in the order the tab bar shows them.
const (
	TabRoute Tab = iota
	TabHarnesses
	TabBench
	TabSkills
	TabMCP
	TabRuns
	TabConfig
	TabAPI
	TabLocal
)

// TabRuns is shown as Usage: what is left on each plan, gateways and local models, and
// what ran.
var tabNames = []string{"Route", "Harnesses", "Benchmarks", "Skills", "MCP", "Usage", "Config", "API", "Local"}

// TabFor is the tab a slash command or `afk <command>` names.
func TabFor(name string) (Tab, bool) {
	switch strings.ToLower(strings.TrimPrefix(name, "/")) {
	case "route":
		return TabRoute, true
	case "harness", "harnesses":
		return TabHarnesses, true
	case "bench", "benchmarks":
		return TabBench, true
	case "skills":
		return TabSkills, true
	case "mcp":
		return TabMCP, true
	case "usage", "runs", "status":
		return TabRuns, true
	case "config":
		return TabConfig, true
	case "api", "keys", "serve":
		return TabAPI, true
	case "local", "hw", "hardware", "machine":
		return TabLocal, true
	}
	return 0, false
}

// PanelSource is where the tabs' data comes from. Each call may be slow
// (CLIs are asked for their versions, pools are probed); the panel shows
// "loading" meanwhile.
type PanelSource interface {
	Harnesses(ctx context.Context) (*HarnessesView, error)
	Benchmarks(ctx context.Context, task string) (*BenchView, error)
	Status(ctx context.Context) (*StatusView, error)
	Config(ctx context.Context) (*ConfigView, error)
	// ConfigSet writes one setting to the user's config file and returns
	// what to tell the user.
	ConfigSet(ctx context.Context, key, value string) (string, error)
	// ConfigRemove takes a section (such as gateway.work) out of the
	// config file.
	ConfigRemove(ctx context.Context, section string) (string, error)
	Skills(ctx context.Context) (*SkillsView, error)
	// SkillsDo runs a quick skills action in place (sync, keep, restore,
	// enable, disable) and returns what to tell the user.
	SkillsDo(ctx context.Context, op string, args ...string) (string, error)
	MCP(ctx context.Context) (*MCPView, error)
	// MCPDo runs an MCP action in place (sync, test, keep, restore,
	// enable, disable) and returns what to tell the user.
	MCPDo(ctx context.Context, op string, args ...string) (string, error)
	// MCPTools connects to a server, lists its tools and records the
	// result as a test.
	MCPTools(ctx context.Context, server string) ([]MCPTool, error)
	// BenchDo changes a benchmark source in place (add, rm, weight) and
	// returns what to tell the user.
	BenchDo(ctx context.Context, op string, args ...string) (string, error)
	// ClearMarks removes every failed-run mark that set a plan aside and
	// returns what to tell the user.
	ClearMarks(ctx context.Context) (string, error)
	// API is AFK's own keys and the server that answers them.
	API(ctx context.Context) (*APIView, error)
	// APIDo runs a key or server action in place (add, rotate, revoke,
	// rm, set, serve-start, serve-stop) and returns what it said.
	APIDo(ctx context.Context, op string, args ...string) (*APIResult, error)
	// HarnessFiles is one CLI's own files and declared settings.
	HarnessFiles(ctx context.Context, harness string) (*FilesView, error)
	// HarnessFilesDo changes one in place (set, unset, adopt, forget;
	// the CLI first) and returns what to tell the user.
	HarnessFilesDo(ctx context.Context, op string, args ...string) (string, error)
	// Local is this machine's hardware, for running models on it, and
	// which models the kept catalog says can run here.
	Local(ctx context.Context) (*LocalView, error)
	// LocalCatalogUpdate reads again what the model sources that are on
	// list (Hugging Face's list, each catalog), and says what it did.
	LocalCatalogUpdate(ctx context.Context) (string, error)
	// LocalSearch searches Hugging Face for GGUF models (words), or reads
	// one repo's quantizations and how each fits here (owner/name).
	LocalSearch(ctx context.Context, query string) (*localsearch.Report, error)
	// Command is the argv that runs an afk subcommand (an update, a
	// login, a sync) in the terminal, for the tabs' action keys.
	Command(args ...string) []string
}

// HarnessesView is the Harnesses tab.
type HarnessesView struct {
	Rows []HarnessRow
	// AutoDiscover is discovery.auto: AFK asks each CLI again when its
	// last answer is five minutes old.
	AutoDiscover bool
}

// HarnessRow is one CLI.
type HarnessRow struct {
	Name, Display, Version string
	Installed              bool
	SignIn                 string // "Claude Ultra", "signed out", "unknown"
	Routes                 string // plan, pay-per-token, gateway, plan+gw, local, —
	Update                 string // the command that updates it ("" none)
	// Install is how a CLI that isn't here would be installed on this
	// machine, as its vendor says to ("" when AFK has no way here).
	Install      string
	Path, Method string
	Models       []string
	Usage        string // "5h 71% left · week 64% left"
	Note         string // the sign-in note, a problem
	// Login is the command that signs in to it ("" when it has none AFK
	// can run); LoginNote says how to sign in otherwise.
	Login, LoginNote string
	// Remote says afk host can run its sign-in for someone elsewhere
	// (afk harness login --remote).
	Remote bool
}

// BenchView is the Benchmarks tab for one task kind.
type BenchView struct {
	Task     string
	Source   string // "LMArena Code · synced 2026-11-27"
	Rows     []BenchRow
	Routes   []engine.Route // the best route on each CLI, for "Effective today"
	Problems string
	Sources  []BenchSource
	// Mine is what your own run records say about each CLI and model on
	// this kind of task (the Your runs view); Learn is route.learn.
	Mine  []MineRow
	Learn bool
}

// MineRow is one CLI and model on your own runs of one kind of task.
type MineRow struct {
	Harness, Model string
	Runs           int
	// Effect is what the signals add to the route's score ("+2.3", "0"
	// when none has enough runs, "off" with route.learn off).
	Effect  string
	Signals []MineSignal
}

// MineSignal is one signal as a cell: its column, the cell ("72% of 9",
// "too few runs" or "—"), what was counted, and its points.
type MineSignal struct {
	Head, Cell, Label string
	Counted           bool
	Points            float64
	Min               int
}

// BenchRow is one model.
type BenchRow struct {
	TrialBlocked  bool               `json:"trial_blocked,omitempty"`
	Trial         *benchtrial.Report `json:"trial,omitempty"`
	Seen          int                `json:"runs,omitempty"`
	Adjustment    *float64           `json:"learned_adjustment,omitempty"`
	PersonalScore *float64           `json:"personal_score,omitempty"`
	Confidence    string             `json:"evidence_type,omitempty"`
	Endpoint      string             `json:"endpoint,omitempty"`
	Model         string             `json:"model"`
	Harness       string             `json:"harness"`
	Via           []engine.Route     `json:"-"`
	Cost          string             `json:"cost"`
	Source        string             `json:"inventory"`
	Note          string             `json:"note,omitempty"`
	Price         string             `json:"price_source,omitempty"`
	Score         *float64           `json:"score"`
	Basis         string             `json:"basis"`
	Evidence      string             `json:"evidence,omitempty"`
	Raw           any                `json:"raw_value,omitempty"`
	Listed        int                `json:"listed,omitempty"`
	Rank          *float64           `json:"rank,omitempty"`
	Synced        string             `json:"synced,omitempty"`
	Parts         []engine.BenchPart `json:"parts,omitempty"`
	Measured      []string           `json:"measured_tasks,omitempty"`
	Solved        int                `json:"solved"`
	Partly        int                `json:"partly"`
	Wrong         int                `json:"wrong_pick"`
}

// StatusView is the Usage tab (and `afk status`).
type StatusView struct {
	Updated time.Time
	Plans   []PlanRow
	Gateway *GatewayRow
	Engines []EngineRow
	Runs    []RunRow
	// SignedOut are the installed CLIs that say they are signed out: they
	// get no plan card, only a line under the cards.
	SignedOut []string
}

// LimitRow is one limit a plan card shows beyond the plan's 5-hour and
// weekly windows: a limit on some models alone (Claude's Fable weekly),
// or one group's window (Antigravity's groups).
type LimitRow struct {
	// Label names the models ("Fable", "Gemini Models"), or the limit
	// when Plan is set ("Monthly credit limit").
	Label string
	// Window is "5h", "weekly", "monthly", "other" for another length,
	// or "" when the CLI gave no length.
	Window string
	// Left is the headroom %; nil when the figure no longer holds (its
	// window reset since the reading).
	Left   *float64
	Resets time.Time
	// Avoided says routing keeps off these models until the limit
	// resets.
	Avoided bool
	// Plan marks a limit over the whole plan that the vendor names
	// itself (Label is its name, such as "Monthly credit limit"), not
	// one on some models. Window is then "monthly" when it resets every
	// month.
	Plan bool `json:",omitempty"`
	// Detail is what was used of the limit, as the vendor reported it
	// ("120.50 of 1000 credits").
	Detail string `json:",omitempty"`
}

// PlanRow is one plan pool.
type PlanRow struct {
	Harness, Plan string
	FiveHour      *float64 // headroom %
	Week          *float64
	// NoFiveHour and NoWeek say the plan's CLI listed its limits and this
	// one isn't among them: the plan has no such limit, which is not the
	// same as a figure AFK doesn't know.
	NoFiveHour, NoWeek bool
	SignIn             string
	Note               string
	// SetAside says a failed run set this plan aside (Note says why and
	// for how long); c on the tab clears it.
	SetAside bool
	// Resets is when the window the reading is for (ResetsWindow: "5h"
	// or "weekly") resets, as the CLI reported it; zero when it didn't.
	Resets       time.Time
	ResetsWindow string
	// Pace is where the window is heading at the rate so far ("" when
	// AFK has no measured pace); Leans says route.pacing favours it.
	Pace  string
	Leans bool
	// RunsToday is how many recorded runs used this plan today.
	RunsToday int
	// Limits are the plan's other limits, as its CLI or vendor reported
	// them.
	Limits []LimitRow
}

// GatewayRow is the model gateway.
type GatewayRow struct {
	Name, Kind, State, Detail string
	Engine, EngineHost        string
}

// EngineRow is a local engine.
type EngineRow struct {
	Engine, State, Where string
	Models               []string
	// NoAPI marks an engine without the Anthropic Messages API: Claude
	// Code can't run on it, so AFK only shows it.
	NoAPI bool
	// Embedding are its embedding models, which afk serve passes
	// embeddings calls on to. EmbedOnly marks an engine with no chat
	// models: only embeddings go there.
	Embedding []string
	EmbedOnly bool
}

// RunRow is one recorded session.
type RunRow struct {
	ID, Where, CLI, Model, Outcome string
	Task, Previous                 string
	Checkpoint                     bool
	Effort                         string
	Exit                           int
	Started                        time.Time
	Duration                       time.Duration
	// The plan's headroom % before and after, and what the run changed in
	// the repository; nil when not recorded.
	PoolBefore, PoolAfter *int
	Files, Commits        *int
	// Worktree is the branch the run's changes wait on, when it ran in a
	// worktree of its own and they haven't been applied or discarded.
	Worktree string
}

// ConfigView is the Config tab: the effective settings and where they
// come from.
type ConfigView struct {
	Path     string
	Exists   bool
	Rows     [][2]string // key, value
	Warnings []string
	// Edit says how a row is changed from the tab, by its key. A row
	// without an entry is shown only.
	Edit map[string]ConfigEdit
}

// ConfigEdit is how the Config tab changes one setting.
type ConfigEdit struct {
	// Choices are the values enter steps through; nil means the value is
	// typed.
	Choices []string
	// Value is what the input starts with when the value is typed, and
	// Hint what is said beside it. On a row with Choices, a Value is the
	// choice in effect when the row's text doesn't start with one (a
	// gateway model's cost reads "unknown" while "as reported" is chosen).
	Value, Hint string
	// Remove, when set, is the section x takes out of the file (the
	// gateway this row belongs to).
	Remove string
	// Confirm, when set, is asked before a switch is turned on: what it
	// does and what it risks. Enter then turns it on; turning it off
	// asks nothing.
	Confirm string
	// Action, when set, makes the row something to do, not a value: enter
	// shows Confirm and asks, and a yes saves "yes" under the row's key.
	// It is the verb for the key hint ("write it").
	Action string
	// Token, when set, is saved in place of "yes": it names what Confirm
	// described, so the source can tell a yes to this question from a yes
	// to what the row would say now.
	Token string
	// Secret, when set, is a row that takes a key: what is typed or
	// pasted is drawn as dots until it reads as a reference (op://...,
	// afk:...), and a refused key is never put back in the input.
	Secret bool
	// MaskAfterAddress draws what follows the address on a line as dots
	// unless it reads as a reference: the add-a-gateway row, where a key
	// can be pasted after the address.
	MaskAfterAddress bool
	Record           *KeyRecord // a row for a key that is pressed, not typed
}

type panelData struct {
	harn    *HarnessesView
	bench   *BenchView
	status  *StatusView
	config  *ConfigView
	skills  *SkillsView
	mcp     *MCPView
	api     *APIView
	local   *hw.Machine
	models  *LocalModels
	engines []LocalEngineRow
	err     map[Tab]string
}

type panelMsg struct {
	panel int // the opening it belongs to
	tab   Tab
	gen   int
	v     any
	err   error
	task  string
}

type panelExecMsg struct {
	panel int
	cmd   string // "afk harness login claude"
	err   error
}

// panelResult is a message one of the panel's own commands sends back:
// a load, or what an action said. The composer hands every one of them
// to the panel it opened, so a tab works the same opened from there as
// it does from afk status. A new message type the panel answers must
// have this method, or its result is lost when the panel runs inside
// the composer.
type panelResult interface{ panelResult() }

func (panelMsg) panelResult()        {}
func (panelExecMsg) panelResult()    {}
func (mcpToolsMsg) panelResult()     {}
func (catalogDoneMsg) panelResult()  {}
func (mcpDoneMsg) panelResult()      {}
func (filesMsg) panelResult()        {}
func (filesDoneMsg) panelResult()    {}
func (skillsDoneMsg) panelResult()   {}
func (benchDoneMsg) panelResult()    {}
func (marksClearedMsg) panelResult() {}
func (configSavedMsg) panelResult()  {}
func (apiDoneMsg) panelResult()      {}

// panelIDs numbers each opening of the panel, so a load started by one
// that was closed never reaches the next.
var panelIDs int

// Panel is the full-screen tabs. It runs on its own (`afk status`) or
// inside the card's Model (from the composer).
type Panel struct {
	src           PanelSource
	theme         Theme
	tab           Tab
	width         int
	height        int
	sel           map[Tab]int
	view          map[Tab]int // the open view of a tab with views ([ and ])
	taskIdx       int
	benchPersonal bool
	benchCompare  string
	// skillCol is the selected CLI column on the Skills tab.
	skillCol int
	mcpCol   int
	askScope string    // the project skill or server whose scope is being asked
	xArmed   string    // what a first x asked to remove ("mcp:<server>", "skill:<name>")
	data     panelData // what the tabs show: raw, narrowed by the filter
	raw      panelData // what was loaded
	filter   map[Tab]string
	typing   bool       // the filter is being typed
	tools    *toolsView // a server's tools, open over the MCP tab
	// search is a Hugging Face search open over the Local tab's Models
	// view; searchGen the latest one asked for.
	search    *searchView
	searchGen int
	toolsGen  int        // the latest tools listing
	files     *filesView // a CLI's own files, open over the Harnesses tab
	filesGen  int        // the latest files listing
	// A setting's value being typed on the Config tab.
	cfgKey, cfgText, cfgHint string
	// cfgNext is the row to open once the Config tab reloads.
	cfgNext   string
	cfgRemove string       // the section x was pressed on once
	rec       *keyRecorder // a key being recorded, for the row recKey
	recKey    string
	lateStop  context.CancelFunc // ends the last configLate
	// A switch waiting for its yes: the key, and what is asked.
	cfgAskKey, cfgAsk string
	// cfgAskDo is the verb when the question is about an action row, and
	// cfgAskYes what a yes to it saves.
	cfgAskDo, cfgAskYes string
	// askRows is how many rows the question takes. askDrawn is whether
	// the frame being built has every word of it (set where it is drawn,
	// taken back when something else takes the body's place), and askShown
	// whether the last frame showed all of it inside the window. Only then
	// is a yes an answer to it.
	askRows  int
	askDrawn bool
	askShown bool
	ask      *panelAsk
	pal      *palette // the command palette, when open
	api      apiState // what is open over the API tab
	id       int
	gens     map[Tab]int // the latest load of each tab
	loading  map[Tab]bool
	notice   string
	ctx      context.Context
	stop     context.CancelFunc
	now      func() time.Time
	version  string
	// standalone: Route quits rather than going back to a composer.
	standalone bool
	quit       bool
	back       bool
}

// NewPanel opens the panel on a tab.
func NewPanel(ctx context.Context, src PanelSource, theme Theme, tab Tab, version string, now func() time.Time) *Panel {
	if now == nil {
		now = time.Now
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := context.WithCancel(ctx)
	panelIDs++
	return &Panel{id: panelIDs, gens: map[Tab]int{}, src: src, theme: theme, tab: tab, sel: map[Tab]int{}, view: map[Tab]int{}, loading: map[Tab]bool{},
		data: panelData{err: map[Tab]string{}}, filter: map[Tab]string{}, ctx: ctx, stop: stop, lateStop: func() {}, now: now, version: version}
}

// Close stops the loads still running.
func (p *Panel) Close() { p.stop() }

// Standalone makes Route (1) and q end the program: `afk status`.
func (p *Panel) Standalone() *Panel { p.standalone = true; return p }

// benchTasks are the task kinds the Benchmarks tab steps through.
var benchTasks = []string{"coding", "quick", "complex", "review", "architecture", "webdev", "research", "security"}

func (p *Panel) Init() tea.Cmd { return p.load(p.tab) }

// load fetches a tab's data in the background.
func (p *Panel) load(tab Tab) tea.Cmd {
	if p.src == nil {
		return nil
	}
	p.gens[tab]++
	gen, id, src, ctx := p.gens[tab], p.id, p.src, p.ctx
	p.loading[tab] = true
	task := benchTasks[p.taskIdx%len(benchTasks)]
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var v any
		var err error
		switch tab {
		case TabHarnesses:
			v, err = src.Harnesses(ctx)
		case TabBench:
			v, err = src.Benchmarks(ctx, task)
		case TabRuns:
			v, err = src.Status(ctx)
		case TabConfig:
			v, err = src.Config(ctx)
		case TabSkills:
			v, err = src.Skills(ctx)
		case TabMCP:
			v, err = src.MCP(ctx)
		case TabAPI:
			v, err = src.API(ctx)
		case TabLocal:
			v, err = src.Local(ctx)
		default:
			return panelMsg{panel: id, tab: tab, gen: gen}
		}
		return panelMsg{panel: id, tab: tab, gen: gen, v: v, err: err, task: task}
	}
}

// Update handles a message. It returns whether the panel is done (back
// to the composer, or quit).
func (p *Panel) Update(msg tea.Msg) tea.Cmd {
	if p.rec != nil {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.PasteMsg, tea.KeyboardEnhancementsMsg, keyRecordMsg:
			return p.recording(msg)
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = msg.Width, msg.Height
	case panelMsg:
		if msg.panel != p.id || msg.gen != p.gens[msg.tab] {
			return nil // a newer load of this tab is on its way
		}
		p.loading[msg.tab] = false
		if msg.err != nil {
			p.data.err[msg.tab] = msg.err.Error()
			return nil
		}
		delete(p.data.err, msg.tab)
		switch v := msg.v.(type) {
		case *HarnessesView:
			p.raw.harn = v
		case *BenchView:
			if msg.task == benchTasks[p.taskIdx%len(benchTasks)] {
				p.raw.bench = v
			}
		case *StatusView:
			p.raw.status = v
		case *ConfigView:
			sortConfig(v)
			p.raw.config = v
		case *SkillsView:
			p.raw.skills = v
			if len(v.Cols) > 0 {
				p.skillCol = min(p.skillCol, len(v.Cols)-1)
			}
		case *MCPView:
			p.raw.mcp = v
			if len(v.Cols) > 0 {
				p.mcpCol = min(p.mcpCol, len(v.Cols)-1)
			}
		case *LocalView:
			p.data.local = v.Machine
			p.data.models = &v.Models
			p.data.engines = v.Engines
			if p.data.engines == nil {
				p.data.engines = []LocalEngineRow{}
			}
			p.clampTab(TabLocal)
		case *APIView:
			p.raw.api, p.data.api = v, v
			if p.sel[TabAPI] >= len(v.Keys) {
				p.sel[TabAPI] = max(len(v.Keys)-1, 0)
			}
		}
		p.refilter(msg.tab)
		if msg.tab == TabConfig {
			if p.cfgNext != "" {
				p.openNext()
			}
			return p.configLate(msg.gen)
		}
	case configLateMsg:
		if msg.panel != p.id || msg.gen != p.gens[TabConfig] {
			return nil // a newer load asks again
		}
		for i, row := range p.raw.config.Rows {
			if v, ok := msg.values[row[0]]; ok {
				p.raw.config.Rows[i][1] = v
			}
		}
		p.refilter(TabConfig)
	case mcpToolsMsg:
		if msg.panel != p.id || msg.gen != p.toolsGen {
			return nil // a newer listing replaced this one
		}
		if msg.err != nil {
			p.notice = msg.err.Error()
		} else {
			p.notice = ""
			p.tools = &toolsView{server: msg.server, tools: msg.tools}
		}
		return p.load(TabMCP) // the test updated its tool count and status
	case filesMsg:
		if msg.panel != p.id || msg.gen != p.filesGen || p.files == nil && p.tab != TabHarnesses {
			return nil // closed meanwhile, or the tab was left before it opened (and maybe come back to)
		}
		if msg.err != nil {
			p.notice = msg.err.Error()
			return nil
		}
		if p.files != nil && p.files.v.Harness == msg.v.Harness {
			// A reload after a change keeps the change's notice.
			p.files.v = msg.v
			p.files.sel = min(p.files.sel, max(p.files.rows()-1, 0))
		} else {
			p.notice = ""
			p.files = &filesView{v: msg.v}
		}
	case filesDoneMsg:
		if msg.panel != p.id {
			return nil
		}
		p.notice = msg.text
		if msg.err != nil {
			p.notice = msg.err.Error()
		}
		if p.files != nil && p.files.v.Harness == msg.harness {
			return p.filesLoad(msg.harness)
		}
	case mcpDoneMsg:
		p.notice = msg.text
		if msg.err != nil {
			p.notice = msg.err.Error()
		}
		return p.load(TabMCP)
	case configSavedMsg:
		p.notice = msg.text
		if msg.err != nil {
			p.notice = "not saved: " + msg.err.Error()
			// Only while that row is still the selected one, so the input
			// and the row it belongs to are shown together.
			if k, _, _, _ := p.configRow(); msg.key != "" && k == msg.key && p.tab == TabConfig && p.cfgKey == "" {
				p.cfgKey, p.cfgText, p.cfgHint = msg.key, msg.value, "not saved: "+msg.err.Error()
			}
		}
		p.cfgNext = msg.next
		if p.tab != TabConfig {
			return tea.Batch(p.load(TabConfig), p.load(p.tab))
		}
		if msg.err == nil && strings.HasPrefix(msg.set, "local.sources.") {
			// The Local tab lists what the sources say: read again.
			return tea.Batch(p.load(TabConfig), p.load(TabLocal))
		}
		return p.load(TabConfig)
	case apiDoneMsg:
		if msg.panel != p.id {
			return nil
		}
		switch {
		case msg.err != nil:
			p.notice = msg.err.Error()
		case msg.res != nil && msg.res.Secret != "":
			p.api.secret = msg.res // shown once, until it is dismissed
		case msg.res != nil:
			p.notice = msg.res.Text
		}
		return p.load(TabAPI)
	case searchMsg:
		p.searchDone(msg)
	case catalogDoneMsg:
		if msg.panel != p.id {
			return nil
		}
		p.notice = msg.text
		if msg.err != nil {
			p.notice = "sources not read: " + msg.err.Error()
		}
		return p.load(TabLocal)
	case marksClearedMsg:
		p.notice = msg.text
		if msg.err != nil {
			p.notice = msg.err.Error()
		}
		return p.load(TabRuns)
	case benchDoneMsg:
		p.notice = msg.text
		if msg.err != nil {
			p.notice = msg.err.Error()
		}
		return p.load(TabBench)
	case skillsDoneMsg:
		p.notice = msg.text
		if msg.err != nil {
			p.notice = msg.err.Error()
		}
		return p.load(TabSkills)
	case panelExecMsg:
		if msg.panel != p.id {
			return nil
		}
		if msg.err != nil {
			p.notice = msg.err.Error()
			if msg.cmd != "" {
				p.notice = msg.cmd + " failed (" + p.notice + ")"
			}
		}
		// What the command changed (a stored token, say) may be kept in
		// this process too.
		if r, ok := p.src.(interface{ Ran(cmd string) }); ok {
			r.Ran(msg.cmd)
		}
		if p.files != nil && p.tab == TabHarnesses {
			return tea.Batch(p.filesLoad(p.files.v.Harness), p.load(p.tab))
		}
		// A palette command can install or remove a CLI from any tab,
		// so the Harnesses tab is read again too.
		if p.tab != TabHarnesses {
			return tea.Batch(p.load(p.tab), p.load(TabHarnesses))
		}
		return p.load(p.tab)
	case tea.KeyPressMsg:
		return p.key(msg.String())
	case tea.PasteMsg:
		return p.paste(msg.Content)
	}
	return nil
}

// paste types pasted text into whatever is being typed: a setting, the
// filter, the command palette, a question or a file path. Terminals send
// a paste as one message, not as keys, so without this a pasted address
// never reached the field. Line breaks become spaces, other control
// characters are dropped, and a paste with nothing being typed does
// nothing, so it can never fire the tab's keys.
func (p *Panel) paste(text string) tea.Cmd {
	typing := p.pal != nil || p.cfgKey != "" || p.typing || p.ask != nil ||
		(p.files != nil && p.files.typing != "" && p.tab == TabHarnesses)
	if !typing {
		return nil
	}
	text = strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(text))
	var cmd tea.Cmd
	for _, r := range text {
		switch {
		case r == ' ':
			cmd = p.key("space")
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r):
			continue
		default:
			cmd = p.key(string(r))
		}
	}
	return cmd
}

func (p *Panel) key(k string) tea.Cmd {
	p.notice = ""
	if p.pal != nil {
		return p.palKey(k)
	}
	if p.askScope != "" && p.tab == TabSkills {
		return p.skillsKey(k) // the scope question takes the next key
	}
	if p.askScope != "" && p.tab == TabMCP {
		return p.mcpKey(k)
	}
	if p.cfgKey != "" {
		return p.configTyping(k)
	}
	if p.files != nil && p.files.typing != "" && p.tab == TabHarnesses {
		return p.filesKey(k) // ":" and "/" are part of the value
	}
	if p.cfgAskKey != "" {
		if !p.askShown && (k == "enter" || k == "y") {
			// The last frame didn't show the whole question, so this
			// isn't an answer to it.
			return nil
		}
		key, do, yes := p.cfgAskKey, p.cfgAskDo, p.cfgAskYes
		p.cfgAskKey, p.cfgAsk, p.cfgAskDo, p.cfgAskYes = "", "", "", ""
		if do != "" {
			if k == "enter" || k == "y" {
				switch key {
				case PilotInspectKey:
					return p.run("pilot", "inspect")
				case PilotStopTestKey:
					return p.run("pilot", "stop-test")
				case PilotTalkKey:
					return p.run("pilot", "talk")
				case PilotVoiceKey:
					return p.run("pilot", "voice")
				case PilotWriterKey:
					return p.run("pilot", "writer")
				case PilotComposeKey:
					return p.run("pilot", "writer", "--compose")
				}
				return p.configSave(key, yes)
			}
			p.notice = "nothing was changed"
			return nil
		}
		if k == "enter" || k == "y" {
			return p.configSave(key, "on")
		}
		p.notice = key + " left off"
		return nil
	}
	if p.ask != nil {
		return p.askKey(k)
	}
	if p.search != nil && p.tab == TabLocal && p.viewOf(TabLocal) == localModelsView {
		switch k {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "tab", "shift+tab", "[", "]", "ctrl+p", ":":
			// the tab, view and palette keys still work; the search
			// stays open
		default:
			return p.searchKey(k)
		}
	}
	if p.tab == TabAPI && p.apiModal() {
		return p.apiModalKey(k)
	}
	armed := p.cfgRemove
	p.cfgRemove = ""
	if k != "x" {
		p.xArmed = "" // any other key between two x's cancels
	}
	if p.filterKey(k) {
		return nil
	}
	if k == "ctrl+p" || k == ":" {
		p.pal = &palette{}
		p.tools = nil
		return nil
	}
	if p.tools != nil && p.tab == TabMCP {
		switch k {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "tab", "shift+tab":
			p.tools = nil // the tab keys still change tabs
		default:
			return p.toolsKey(k)
		}
	}
	if p.files != nil && p.tab == TabHarnesses {
		switch k {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "tab", "shift+tab":
			if p.files.typing == "" {
				p.closeFiles() // the tab keys still change tabs
				break
			}
			return p.filesKey(k)
		default:
			return p.filesKey(k)
		}
	}
	if p.api.edit != "" && p.tab == TabAPI {
		switch k {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "tab", "shift+tab":
			p.api.edit = ""
		default:
			return p.apiEditKey(k)
		}
	}
	switch k {
	case "/":
		if filterable(p.tab) {
			p.typing = true
			return nil
		}
	case "esc":
		if p.filter[p.tab] != "" { // esc clears a filter before it leaves
			p.setFilter("")
			return nil
		}
	}
	switch k {
	case "q", "ctrl+c":
		p.quit = true
		return nil
	case "esc":
		if p.standalone {
			p.quit = true
		} else {
			p.back = true
		}
		return nil
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return p.switchTo(Tab(k[0] - '1'))
	case "tab", "shift+tab":
		step := 1
		if k == "shift+tab" {
			step = len(tabNames) - 1
		}
		next := Tab((int(p.tab) + step) % len(tabNames))
		// On its own (afk status) Route quits: cycling through the tabs
		// steps over it, and only 1, esc or q leaves.
		if next == TabRoute && p.standalone {
			next = Tab((int(next) + step) % len(tabNames))
		}
		return p.switchTo(next)
	case "k":
		if p.tab == TabSkills {
			return p.skillsKey(k) // k keeps a CLI's copy there
		}
		if p.tab == TabMCP {
			return p.mcpKey(k)
		}
		fallthrough
	case "up":
		// A list that shrank (a row removed, a reload) can leave the
		// cursor past its end, where it's drawn on the last row; start
		// from there so one press moves it.
		p.clampSel()
		if p.sel[p.tab] > 0 {
			p.sel[p.tab]--
		}
		return nil
	case "down", "j":
		p.clampSel()
		if p.sel[p.tab] < p.rows()-1 {
			p.sel[p.tab]++
		}
		return nil
	case "r":
		return p.load(p.tab)
	case "[", "]":
		if p.stepView(map[string]int{"[": -1, "]": 1}[k]) {
			return nil
		}
	case "left", "h", "right", "l":
		// On the plan cards, left and right move between plans.
		if p.tab == TabRuns && p.viewOf(TabRuns) == usagePlans {
			if (k == "left" || k == "h") && p.sel[p.tab] > 0 {
				p.sel[p.tab]--
			} else if (k == "right" || k == "l") && p.sel[p.tab] < p.rows()-1 {
				p.sel[p.tab]++
			}
			return nil
		}
	}
	if p.tab == TabSkills {
		return p.skillsKey(k)
	}
	if p.tab == TabMCP {
		return p.mcpKey(k)
	}
	if p.tab == TabLocal {
		return p.localKey(k)
	}
	switch p.tab {
	case TabHarnesses:
		if p.data.harn == nil || len(p.data.harn.Rows) == 0 {
			return nil
		}
		h := p.data.harn.Rows[min(p.sel[p.tab], len(p.data.harn.Rows)-1)]
		switch k {
		case "D":
			return p.run("harness", "scan")
		case "o":
			return p.run("harness", "adopt")
		case "f":
			if !h.Installed {
				p.notice = h.Name + " isn't installed"
				return nil
			}
			p.notice = "Reading " + h.Name + "'s files…"
			return p.filesLoad(h.Name)
		case "A":
			return p.configSave("discovery.auto", map[bool]string{true: "off", false: "on"}[p.data.harn.AutoDiscover])
		case "i":
			switch {
			case h.Installed:
				p.notice = h.Name + " is already installed"
				return nil
			case h.Install == "":
				p.notice = "AFK has no way to install " + h.Name + " on this machine; see its vendor's documentation"
				return nil
			}
			// afk harness add shows the command, and a vendor's script
			// for reading, and asks before anything runs.
			return p.run("harness", "add", h.Name)
		case "u":
			if h.Update == "" {
				p.notice = h.Name + " has no update command AFK knows"
				return nil
			}
			return p.run("harness", "update", h.Name)
		case "U":
			return p.run("harness", "update", "--all")
		case "l":
			if h.Login == "" {
				// Nothing to hand the terminal to.
				note := h.LoginNote
				if note == "" {
					note = "see its own documentation"
				}
				p.notice = h.Name + " has no sign-in command AFK can run; " + note
				return nil
			}
			return p.run("harness", "login", h.Name)
		case "L":
			if !h.Remote {
				p.notice = h.Name + " has no sign-in afk host can run; press l to sign in here"
				return nil
			}
			return p.run("harness", "login", "--remote", h.Name)
		case "d":
			return p.run("harness", "doctor", h.Name)
		}
	case TabBench:
		if p.viewOf(TabBench) == benchBoard {
			switch k {
			case "f", "L", "m", "t", "p", "b", "space", " ":
				return p.benchBoardKey(k)
			}
		}
		switch k {
		case "left", "h":
			p.taskIdx = (p.taskIdx + len(benchTasks) - 1) % len(benchTasks)
			p.sel[p.tab] = 0
			return p.load(TabBench)
		case "right", "l":
			p.taskIdx = (p.taskIdx + 1) % len(benchTasks)
			p.sel[p.tab] = 0
			return p.load(TabBench)
		case "s":
			return p.run("bench", "sync")
		case "space", " ", "a", "w", "t", "x":
			if p.viewOf(TabBench) == benchSources {
				return p.benchSourceKey(k, armed)
			}
		}
	case TabConfig:
		switch k {
		case "e":
			return p.run("config", "edit")
		case "enter", "space", "right", "l":
			return p.configChange(1)
		case "left", "h":
			return p.configChange(-1)
		case "x":
			_, _, e, _ := p.configRow()
			switch {
			case e.Remove == "":
			case armed == e.Remove:
				src, ctx, section := p.src, p.ctx, e.Remove
				return func() tea.Msg {
					text, err := src.ConfigRemove(ctx, section)
					return configSavedMsg{text: text, err: err}
				}
			default:
				p.cfgRemove = e.Remove
				p.notice = "press x again to remove " + e.Remove + " from config.toml"
				if e.Record != nil {
					p.notice = "press x again to clear this key"
				}
				if name, ok := strings.CutPrefix(e.Remove, "pack."); ok {
					p.notice = "press x again to remove the pack " + name + " (its folder and its line in afk.lock)"
				}
			}
			return nil
		}
	case TabAPI:
		return p.apiKey(k)
	case TabRuns:
		if k == "P" {
			return p.run("autopilot")
		}
		if k == "i" {
			return p.run("race", "inbox")
		}
		if r, ok := p.selectedUsageRun(); ok && r.Task != "" {
			if k == "C" && r.Checkpoint {
				return p.run("resume", r.ID)
			}
			if k == "F" {
				return p.run("runs", "flight", r.ID)
			}
			if k == "D" && r.Where == "race" && r.Previous != "" && r.Worktree != "" {
				return p.run("runs", "flight", r.ID, "--diff")
			}
		}
		if r, ok := p.runWithWorktree(); ok {
			switch k {
			case "R":
				if r.Where == "bg" {
					return p.run("runs", "recover", r.ID)
				}
			case "v":
				return p.run("runs", "prove", r.ID)
			case "V":
				return p.run("runs", "prove", r.ID, "--apply")
			case "d":
				return p.run("runs", "diff", r.ID)
			case "a":
				return p.run("runs", "apply", r.ID, "--discard")
			case "x":
				if armed == "run:"+r.ID {
					return p.run("runs", "discard", r.ID)
				}
				p.cfgRemove = "run:" + r.ID
				p.notice = "press x again to discard " + r.ID + "'s changes and remove " + r.Worktree
				return nil
			}
		}
		if k == "c" && p.anySetAside() {
			src, ctx := p.src, p.ctx
			return func() tea.Msg {
				text, err := src.ClearMarks(ctx)
				return marksClearedMsg{text, err}
			}
		}
	}
	return nil
}

// run hands the terminal to an afk subcommand, then reloads the tab.
func (p *Panel) run(args ...string) tea.Cmd {
	if p.src == nil {
		return nil
	}
	argv := p.src.Command(args...)
	if len(argv) == 0 {
		return nil
	}
	id := p.id
	// config, mcp, skills or harness files edit: the editor was the point
	editor := len(args) > 1 && args[1] == "edit" || len(args) > 2 && args[1] == "files" && args[2] == "edit"
	cmd := "afk " + strings.Join(args, " ")
	inbox := len(args) == 2 && args[0] == "race" && args[1] == "inbox"
	return tea.Exec(p.paused(argv, editor || inbox), func(err error) tea.Msg { return panelExecMsg{panel: id, cmd: cmd, err: err} })
}

// paused is how run hands the terminal over: on a clear screen when the
// composer opened this panel.
func (p *Panel) paused(argv []string, editor bool) *pausedCmd {
	return newPaused(argv, editor, !p.standalone)
}

func (p *Panel) switchTo(t Tab) tea.Cmd {
	if int(t) < 0 || int(t) >= len(tabNames) {
		return nil
	}
	if t == TabRoute {
		if p.standalone {
			p.quit = true
		} else {
			p.back = true
		}
		return nil
	}
	if t != p.tab {
		p.filesGen++ // a files listing on its way was for the tab left
	}
	p.tab = t
	if p.loaded(t) {
		return nil
	}
	return p.load(t)
}

func (p *Panel) loaded(t Tab) bool {
	switch t {
	case TabHarnesses:
		return p.data.harn != nil
	case TabBench:
		// Only the selected task's scores: another task's would show
		// under the wrong label while the new one loads.
		return p.data.bench != nil && p.data.bench.Task == benchTasks[p.taskIdx%len(benchTasks)]
	case TabRuns:
		return p.data.status != nil
	case TabConfig:
		return p.data.config != nil
	case TabSkills:
		return p.data.skills != nil
	case TabMCP:
		return p.data.mcp != nil
	case TabAPI:
		return p.data.api != nil
	case TabLocal:
		return p.data.local != nil
	}
	return true
}

// rows is how many selectable rows the tab has.
func (p *Panel) rows() int { return p.rowsOf(p.tab) }

// clampTab keeps a tab's cursor on a row that exists.
func (p *Panel) clampTab(t Tab) {
	if n := p.rowsOf(t); p.sel[t] > n-1 {
		p.sel[t] = max(n-1, 0)
	}
}

// clampSel keeps the current tab's cursor on a row that exists.
func (p *Panel) clampSel() {
	if n := p.rows(); p.sel[p.tab] > n-1 {
		p.sel[p.tab] = max(n-1, 0)
	}
}

func (p *Panel) rowsOf(t Tab) int {
	switch t {
	case TabHarnesses:
		if p.data.harn != nil {
			return len(p.data.harn.Rows)
		}
	case TabBench:
		if v := p.data.bench; v != nil {
			switch p.viewOf(TabBench) {
			case benchSources:
				return len(v.Sources)
			case benchWhy:
				return len(v.Routes)
			case benchMine:
				return len(v.Mine)
			}
			return len(v.Rows)
		}
	case TabRuns:
		if v := p.data.status; v != nil {
			switch p.viewOf(TabRuns) {
			case usagePlans:
				return len(v.Plans)
			case usageEngines:
				return len(v.Engines)
			}
			return len(v.Runs)
		}
	case TabConfig:
		if p.data.config != nil {
			return len(p.data.config.Rows)
		}
	case TabSkills:
		if p.data.skills != nil {
			return len(p.data.skills.Rows)
		}
	case TabMCP:
		if p.data.mcp != nil {
			return len(p.data.mcp.Rows)
		}
	case TabAPI:
		if p.data.api != nil {
			return len(p.data.api.Keys)
		}
	case TabLocal:
		if p.viewOf(TabLocal) == localEnginesView {
			return len(p.data.engines)
		}
		if p.viewOf(TabLocal) == localModelsView {
			if p.data.models != nil {
				return len(p.data.models.rows())
			}
			return 0
		}
		if p.viewOf(TabLocal) == localSourcesView {
			return len(p.sources())
		}
		if p.data.local != nil {
			return len(localItems(p.data.local))
		}
	}
	return 0
}

// Lines is the panel as lines: the tab bar, the tab, the key hints.
func (p *Panel) Lines() []line {
	t := p.theme
	w := p.width
	if w <= 0 {
		w = 80
	}
	out := p.theme.navLines(p.tab, w, p.versionLabel())
	out = append(out, p.subtitle(w), nil)
	var body []line
	var hint line
	p.askDrawn, p.askRows = false, 0
	switch {
	case p.rec != nil:
		body, hint = p.rec.lines(t, w)
	case p.data.err[p.tab] != "":
		body = []line{{sg(t.Warn, " ! "+p.data.err[p.tab])}, nil, {sg(t.Dim, " r to try again")}}
	case !p.loaded(p.tab):
		body = []line{{sg(t.Dim, " loading…")}}
	}
	if body == nil {
		switch p.tab {
		case TabHarnesses:
			if p.files != nil {
				body, hint = p.filesLines(w)
			} else {
				body, hint = p.harnessLines(w)
			}
		case TabBench:
			body, hint = p.benchLines(w)
		case TabSkills:
			body, hint = p.skillsLines(w)
		case TabMCP:
			if p.tools != nil {
				body, hint = p.toolsLines(w)
			} else {
				body, hint = p.mcpLines(w)
			}
		case TabRuns:
			body, hint = p.usageLines(w)
		case TabConfig:
			body, hint = p.configLines(w)
		case TabAPI:
			body, hint = p.apiLines(w)
		case TabLocal:
			switch p.viewOf(TabLocal) {
			case localModelsView:
				if p.search != nil {
					body, hint = p.searchLines(w)
				} else {
					body, hint = p.modelsLines(w)
				}
			case localEnginesView:
				body, hint = p.enginesLines(w)
			case localSourcesView:
				body, hint = p.sourcesLines(w)
			default:
				body, hint = p.localLines(w)
			}
		}
	}
	if p.pal != nil {
		body, hint = p.palLines(w), line{sg(t.Key, "↑↓"), sg(t.Dim, " pick  "), sg(t.Key, "↵"), sg(t.Dim, " run  "), sg(t.Key, "esc"), sg(t.Dim, " close  ")}
		p.askDrawn = false
	}
	var askIn []line
	if a := p.ask; a != nil && a.tab == p.tab && p.loaded(p.tab) && p.data.err[p.tab] == "" {
		// The input sits above the rows and outside their scrolling, so
		// it never scrolls out of view.
		askIn = []line{{sg(t.Key, " "+a.label+" "), sg(t.Plain, a.text), sg(t.Accent, "▏")}}
		for _, l := range wrap(a.hint, max(w-4, 20)) {
			askIn = append(askIn, line{sg(t.Dim, "  "+l)})
		}
		askIn = append(askIn, nil)
		verb := a.verb
		if verb == "" {
			verb = "save"
		}
		hint = line{sg(t.Key, "↵"), sg(t.Dim, " "+verb+"  "), sg(t.Key, "esc"), sg(t.Dim, " cancel  ")}
	}
	if f := p.filter[p.tab]; f != "" && p.loaded(p.tab) && p.rows() == 0 && p.data.err[p.tab] == "" {
		body = []line{{sg(t.Dim, " Nothing matches “"+f+"”. "), sg(t.Key, "esc"), sg(t.Dim, " clears the filter.")}}
		if p.tab == TabBench && p.viewOf(TabBench) == benchBoard && f == "tested" {
			body = []line{{sg(t.Dim, " No completed trials. Press f or L to find a model, then b to evaluate.")}}
		}
		p.askDrawn = false
	}
	// A question is waiting for its yes. The frame shows all of it or none
	// of it: when the tab drew something else in its place, or a row of it
	// would be cut at the side, the body says so instead.
	asking := p.tab == TabConfig && p.cfgAskKey != "" && p.pal == nil
	tooSmall := []line{{sg(t.Warn, " The window is too small to show this question.")}, {sg(t.Dim, " Make it larger to answer, or press "), sg(t.Key, "esc"), sg(t.Dim, ".")}}
	p.askShown = asking && p.askDrawn
	if asking && p.askRows > 0 && !p.askDrawn {
		body = tooSmall
	}
	// The tab's own keys on the left, the panel's at the right; the
	// tab's on a second row when both don't fit.
	filter := filterable(p.tab) && !(p.tab == TabMCP && p.tools != nil) && !(p.tab == TabHarnesses && p.files != nil)
	typingValue := p.rec != nil || p.tab == TabConfig && p.cfgKey != "" || p.tab == TabHarnesses && p.files != nil && p.files.typing != "" || p.ask != nil && p.ask.tab == p.tab || p.pal != nil || p.tab == TabAPI && p.apiModal()
	hints := hintPairs(hint)
	var right [][2]string
	if !typingValue {
		if filter {
			hints = append(hints, [2]string{"/", "filter"})
		}
		refresh := "refresh"
		// The Local tab's time of the read sits in the keys line, which
		// never scrolls away, so r visibly reads again on any terminal.
		// It gets shorter, not dropped, when the line is narrow.
		if p.tab == TabLocal && p.data.local != nil && !p.data.local.ReadAt.IsZero() {
			at := p.data.local.ReadAt.Local().Format("15:04:05")
			used := 1
			for _, h := range hints {
				used += p.theme.keyHint(h[0], h[1]).width()
			}
			refresh = at
			for _, c := range []string{"refresh · read " + at, "read " + at} {
				if used+p.theme.keyHint("r", c).width() <= w {
					refresh = c
					break
				}
			}
		}
		hints = append(hints, [2]string{"r", refresh})
		right = [][2]string{{"ctrl+p", "commands"}, {"esc", p.escLabel()}, {"q", "quit"}}
	}
	footer := p.theme.keyBars(hints, right, w)
	fl := p.filterLine()
	if p.height > 0 {
		// The tab bar and its gap, the notice and the hints keep their
		// rows; the body scrolls to keep the selected row in view.
		room := p.height - len(out) - len(footer)
		if fl != nil {
			room--
		}
		if p.notice != "" {
			room -= 1 + len(wrap(p.notice, max(w-2, 20)))
		}
		real := room
		room = max(room, 1)
		if asking {
			// The question is the top of the body. When even that doesn't
			// fit the rows the window really has, nothing of it is shown
			// and no yes is taken.
			if p.askShown && p.askRows > real {
				p.askShown = false
				body = tooSmall
			}
			body = append(askIn, body...)
			body = body[:min(len(body), room)]
		} else if askIn != nil {
			body = append(askIn, scrollTo(body, max(room-len(askIn), 1))...)
		} else {
			body = scrollTo(body, room)
		}
	} else if askIn != nil {
		body = append(askIn, body...)
	}
	for _, l := range body {
		out = append(out, fitLine(l, w))
	}
	if p.notice != "" {
		// Wrapped, not cut: a refusal's reason is the part that matters.
		out = append(out, nil)
		for _, l := range wrap(p.notice, max(w-2, 20)) {
			out = append(out, line{sg(t.Warn, " "+l)})
		}
	}
	// The hints sit on the last row when the height is known, with the
	// filter just above them.
	end := p.height - len(footer)
	if fl != nil {
		end--
	}
	if p.height > 0 {
		for len(out) < end {
			out = append(out, nil)
		}
	} else {
		out = append(out, nil)
	}
	if fl != nil {
		out = append(out, fitLine(fl, w))
	}
	return append(out, footer...)
}

// versionLabel is what sits at the right of the strip.
func (p *Panel) versionLabel() string {
	if p.version == "" {
		return ""
	}
	return "afk " + p.version
}

// escLabel is what esc does here.
func (p *Panel) escLabel() string {
	if p.filter[p.tab] != "" {
		return "clear filter"
	}
	if p.tab == TabAPI && p.api.edit != "" {
		return "back to keys"
	}
	if p.standalone {
		return "quit"
	}
	return "back"
}

// subtitle is the line under the strip: what this tab is for.
func (p *Panel) subtitle(w int) line {
	t := p.theme
	l := line{sg(t.Bold, " "+tabNames[p.tab]), sg(t.Dim, "  "+tabBlurbs[p.tab])}
	if p.loading[p.tab] {
		l = append(l, sg(t.Accent, "  "+spinFrames[0]), sg(t.Dim, " loading"))
	}
	return fitLine(l, w)
}

// View is the panel full screen.
func (p *Panel) View() tea.View {
	v := tea.NewView(join(p.Lines()))
	v.AltScreen = true
	if p.rec != nil {
		p.rec.ask(&v)
	}
	return v
}

// scrollTo cuts body to n lines, moving the window down far enough to
// show the selected row (the one selRow marks with ▌). A selection that
// spans rows (a plan card) marks its first and last rows with a
// scrollAnchor instead: the window shows as much of it as fits, never
// cutting off its first row.
func scrollTo(body []line, n int) []line {
	if len(body) <= n {
		return body
	}
	sel, top := -1, -1
	for i, l := range body {
		if l.anchored() {
			if top < 0 {
				top = i
			}
			sel = i
		} else if top < 0 && len(l) > 0 && l[0].s == "▌" {
			sel = i
		}
	}
	start := 0
	if sel >= n {
		start = min(sel-n+2, len(body)-n) // one row of what follows, when there is one
	}
	if top >= 0 {
		// Up to two rows of what comes before stay in view with it (the
		// heading above the first row of cards).
		start = max(0, min(start, top-2))
		if sel >= start+n && start > 0 {
			// Those rows above would cut its foot: give them up first
			// (but not the view's own heading, at the very top).
			start = max(start, min(top, sel-n+1))
		}
	}
	return body[start : start+n]
}

// selRow highlights the selected row the way the route table does.
func (p *Panel) selRow(l line, i, w int) line { return p.hiRow(l, i == p.sel[p.tab], w) }

// hiRow highlights l when on.
func (p *Panel) hiRow(l line, on bool, w int) line {
	t := p.theme
	if on {
		return append(line{sg(t.Accent, "▌")}, l.pad(w-1, t.Plain).on(t.SelBG)...)
	}
	return append(line{sg(t.Plain, " ")}, l...)
}

func harnessLogo(t Theme, name string) seg { return t.logo(engine.Route{Harness: name}) }

// logoCaption is a CLI's 2-letter code to print under its logo, so a
// column of small marks can still be read; "" when the logo is already
// that code as text.
func logoCaption(t Theme, name string) string {
	r := engine.Route{Harness: name}
	if _, ok := t.drawLogo(t.logoName(r)); !ok {
		return ""
	}
	return badge(r)
}

func (p *Panel) harnessLines(w int) ([]line, line) {
	t := p.theme
	v := p.data.harn
	hint := line{sg(t.Key, "↑↓"), sg(t.Dim, " pick  "), sg(t.Key, "D"), sg(t.Dim, " discover now  "), sg(t.Key, "u"), sg(t.Dim, " update  "), sg(t.Key, "U"), sg(t.Dim, " update all  "), sg(t.Key, "l"), sg(t.Dim, " sign in  "), sg(t.Key, "d"), sg(t.Dim, " doctor  "), sg(t.Key, "f"), sg(t.Dim, " files  "), sg(t.Key, "o"), sg(t.Dim, " adopt  ")}
	// A CLI that isn't here can be installed, and nothing else; one AFK
	// has no way to install here isn't offered the key.
	if n := len(v.Rows); n > 0 && !v.Rows[min(p.sel[TabHarnesses], n-1)].Installed {
		hint = line{sg(t.Key, "↑↓"), sg(t.Dim, " pick  "), sg(t.Key, "D"), sg(t.Dim, " discover now  ")}
		if v.Rows[min(p.sel[TabHarnesses], n-1)].Install != "" {
			hint = append(hint, sg(t.Key, "i"), sg(t.Dim, " install  "))
		}
		hint = append(hint, sg(t.Key, "U"), sg(t.Dim, " update all  "))
	}
	if len(v.Rows) == 0 {
		return []line{{sg(t.Dim, " No agent CLI found on this machine. Install claude, codex, grok, opencode, agy or pi, then press "), sg(t.Key, "D"), sg(t.Dim, ".")}}, hint
	}
	// The key that flips it is on this line, so the footer stays short.
	auto := line{sg(t.Dim, " auto discovery  ")}
	if v.AutoDiscover {
		auto = append(auto, t.dot("ok"), sg(t.Plain, " on   "), sg(t.Key, "A"), sg(t.Dim, " turn off"))
	} else {
		auto = append(auto, t.dot(""), sg(t.Plain, " off  "), sg(t.Key, "A"), sg(t.Dim, " turn on · AFK keeps the last answer until you press D"))
	}
	head := []line{auto}
	sel := min(p.sel[TabHarnesses], len(v.Rows)-1)
	if w < twoPaneMin {
		list := p.harnessList(w)
		return append(append(append(head, list...), nil), p.harnessDetail(v.Rows[sel], w-2)...), hint
	}
	lw := 50
	head = append(head, nil)
	return append(head, t.twoPane(p.harnessList(lw), lw, p.harnessDetail(v.Rows[sel], w-lw-3), w)...), hint
}

// harnessList is the CLIs, installed ones first, each group headed.
func (p *Panel) harnessList(w int) []line {
	t := p.theme
	v := p.data.harn
	installed := 0
	for _, h := range v.Rows {
		if h.Installed {
			installed++
		}
	}
	var out []line
	for i, h := range v.Rows {
		switch {
		case i == 0 && h.Installed:
			// The column names line up with the rows: logo, space, name.
			out = append(out, append(t.groupHead("Installed", installed).pad(2+1+14, t.Plain), sg(t.Dim, col("version", 10)+"sign-in")))
		case !h.Installed && (i == 0 || v.Rows[i-1].Installed):
			if i > 0 {
				out = append(out, nil)
			}
			out = append(out, t.groupHead("Not installed", len(v.Rows)-installed))
		}
		name := h.Display
		if name == "" {
			name = h.Name
		}
		st := t.Plain
		if i == p.sel[TabHarnesses] {
			st = t.Bold
		}
		row := line{harnessLogo(t, h.Name), sg(st, " "+gapCol(name, 14))}
		if !h.Installed {
			row = line{harnessLogo(t, h.Name), sg(t.Dim, " "+name)}
		} else {
			ver := h.Version
			if ver == "" {
				ver = unknownText
			}
			state, text := signInState(h)
			textSt := t.Plain
			if state != "ok" {
				textSt = t.Dim
			}
			if state == "bad" {
				textSt = t.Warn
			}
			row = append(row, sg(t.Plain, gapCol(ver, 10)), t.dot(state), sg(textSt, " "+text))
		}
		out = append(out, p.selRow(row, i, w))
	}
	return out
}

// signInState is a CLI's sign-in as a dot state and the words beside it.
func signInState(h HarnessRow) (string, string) {
	s := h.SignIn
	switch {
	case s == "" || s == "unknown":
		return "", "not reported"
	case strings.Contains(s, "signed out") || strings.Contains(s, "expired"):
		return "bad", s
	case s == "login on disk" || s == "no login on disk" || s == "token in env":
		// A login file or token is or isn't there, but the CLI hasn't
		// said whether it works.
		return "partly", s
	}
	return "ok", s
}

// harnessDetail is the selected CLI in full.
func (p *Panel) harnessDetail(h HarnessRow, w int) []line {
	t := p.theme
	name := h.Display
	if name == "" {
		name = h.Name
	}
	head := line{harnessLogo(t, h.Name), sg(t.Bold, " "+name)}
	if name != h.Name {
		head = append(head, sg(t.Dim, "   "+h.Name))
	}
	out := []line{
		head,
		{sg(t.Border, strings.Repeat("─", max(min(w, 60), 10)))},
	}
	if !h.Installed {
		out = append(out, line{sg(t.Dim, "Not installed on this machine.")})
		if h.Install != "" {
			out = append(out, t.wrapField("Install", h.Install, w)...)
			out = append(out, line{sg(t.Dim, strings.Repeat(" ", 10)), sg(t.Key, "i"), sg(t.Dim, " shows the command and asks before it runs")})
		}
		if h.Note != "" {
			for _, l := range wrap(h.Note, max(w, 20)) {
				out = append(out, line{sg(t.Dim, l)})
			}
		}
		return out
	}
	ver := h.Version
	if ver == "" {
		ver = unknownText
	}
	out = append(out, t.field("Version", sg(t.Plain, ver)))
	inst := line{}
	if h.Method != "" {
		inst = append(inst, sg(t.Plain, h.Method))
	}
	if h.Path != "" {
		if len(inst) > 0 {
			inst = append(inst, sg(t.Dim, " · "))
		}
		inst = append(inst, sg(t.Dim, h.Path))
	}
	if len(inst) > 0 {
		out = append(out, t.field("Installed", inst...))
	}
	state, text := signInState(h)
	out = append(out, t.field("Sign-in", t.dot(state), sg(t.Plain, " "+text)))
	// The note says more about the sign-in, so it sits under it.
	if h.Note != "" {
		for _, l := range wrap(h.Note, max(w-10, 20)) {
			out = append(out, line{sg(t.Dim, strings.Repeat(" ", 10)+l)})
		}
	}
	if h.Remote && h.Installed {
		// The vendor's page can be opened on another computer.
		for i, l := range wrap("L signs in through afk host: you get the vendor's link and code, to open on any computer", max(w-10, 20)) {
			if i == 0 {
				out = append(out, line{sg(t.Dim, strings.Repeat(" ", 10)), sg(t.Key, "L"), sg(t.Dim, strings.TrimPrefix(l, "L"))})
				continue
			}
			out = append(out, line{sg(t.Dim, strings.Repeat(" ", 10)+l)})
		}
	}
	if h.Routes != "" {
		out = append(out, t.field("Routes", sg(t.Plain, h.Routes)))
	}
	out = append(out, nil)
	usage := strings.TrimPrefix(h.Usage, "usage ")
	if usage == "" || usage == "unknown" {
		usage = "not reported by " + h.Name
	}
	out = append(out, t.wrapField("Usage", usage, w)...)
	if len(h.Models) > 0 {
		out = append(out, t.wrapField("Models", strings.Join(h.Models, ", "), w)...)
	}
	if h.Update != "" {
		out = append(out, t.wrapField("Updates", h.Update, w)...)
	}
	return out
}

// marksClearedMsg is what clearing the failed-run marks said.
type marksClearedMsg struct {
	text string
	err  error
}

// anySetAside reports a plan a failed run set aside.
func (p *Panel) anySetAside() bool {
	if p.data.status == nil || p.src == nil {
		return false
	}
	for _, pl := range p.data.status.Plans {
		if pl.SetAside {
			return true
		}
	}
	return false
}

// ago is a rough age: 5m, 3h, 2d.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func (p *Panel) configLines(w int) ([]line, line) {
	t := p.theme
	v := p.data.config
	head := line{sg(t.Dim, " file "), sg(t.Plain, v.Path)}
	if !v.Exists {
		head = append(head, sg(t.Dim, " (not created yet: defaults apply; "), sg(t.Key, "e"), sg(t.Dim, " creates it)"))
	}
	out := []line{head, nil}
	list := p.configList(w)
	focus := p.cfgKey != "" || p.cfgAskKey != ""
	switch {
	case focus:
		out = append(out, list...)
	case w >= 96:
		// The list on the left, what the selected setting does on the right.
		lw := 46
		list = p.configList(lw)
		detail := p.configDetail(w - lw - 4)
		for i := 0; i < max(len(list), len(detail)); i++ {
			var l line
			if i < len(list) {
				l = list[i]
			}
			if i < len(detail) {
				l = append(l.pad(lw, t.Plain), sg(t.Border, " │  "))
				l = append(l, detail[i]...)
			}
			out = append(out, l)
		}
	default:
		out = append(out, list...)
		out = append(out, nil)
		for _, l := range p.configDetail(w - 4) {
			out = append(out, append(line{sg(t.Plain, "  ")}, l...))
		}
	}
	for _, wn := range v.Warnings {
		out = append(out, fitLine(line{sg(t.Warn, " ! "+wn)}, w))
	}
	if p.cfgAskKey != "" {
		// The question goes above the rows, all of it: a yes is a yes to
		// what is on screen, so none of it may scroll out of view.
		var q []line
		qw := max(w-4, 20)
		// Every word of it, or it isn't the question: a row wider than the
		// window is cut at the side, and so is a word wider than a row.
		whole := qw+2 <= w
		for _, word := range strings.Fields(p.cfgAsk) {
			whole = whole && lenCells(word) <= qw
		}
		for _, l := range wrap(p.cfgAsk, qw) {
			q = append(q, line{sg(t.Plain, "  "+l)})
		}
		p.askRows, p.askDrawn = len(q), whole
		out = append(append(q, nil), out...)
		if p.cfgAskDo != "" {
			return out, line{sg(t.Key, "↵"), sg(t.Dim, " "+p.cfgAskDo+"  "), sg(t.Key, "esc"), sg(t.Dim, " cancel  ")}
		}
		return out, line{sg(t.Key, "↵"), sg(t.Dim, " turn on  "), sg(t.Key, "esc"), sg(t.Dim, " leave off  ")}
	}
	if p.cfgKey != "" {
		// What to type goes under the table, wrapped: it can be long.
		if p.cfgHint != "" {
			out = append(out, nil)
			for _, l := range wrap(p.cfgHint, max(w-4, 20)) {
				out = append(out, line{sg(t.Dim, "  "+l)})
			}
		}
		return out, line{sg(t.Key, "↵"), sg(t.Dim, " save  "), sg(t.Key, "esc"), sg(t.Dim, " cancel  ")}
	}
	hint := line{sg(t.Key, "↵"), sg(t.Dim, " change  ")}
	if _, _, e, _ := p.configRow(); e.Remove != "" {
		what := "remove " + e.Remove
		if e.Record != nil {
			what = "clear this key"
		}
		hint = append(hint, sg(t.Key, "x"), sg(t.Dim, " "+what+"  "))
	}
	hint = append(hint, sg(t.Key, "e"), sg(t.Dim, " edit config.toml  "))
	return out, hint
}

// panelAsk is a line being typed for an action on a tab (a new server, a
// new skill). done gets the text on enter.
type panelAsk struct {
	tab               Tab
	label, text, hint string
	verb              string // what enter does ("" save)
	done              func(text string) tea.Cmd
}

// askKey takes a key while a panelAsk is open.
func (p *Panel) askKey(k string) tea.Cmd {
	a := p.ask
	switch k {
	case "enter":
		p.ask = nil
		if text := strings.TrimSpace(a.text); text != "" {
			return a.done(text)
		}
	case "esc":
		p.ask = nil
	case "backspace":
		if a.text != "" {
			_, n := utf8.DecodeLastRuneInString(a.text)
			a.text = a.text[:len(a.text)-n]
		}
	case "space":
		a.text += " "
	case "ctrl+u":
		a.text = ""
	default:
		if utf8.RuneCountInString(k) == 1 {
			a.text += k
		}
	}
	return nil
}

// configSavedMsg is what saving a setting said. A typed value that was
// refused comes back in the input to be fixed (key and value); next is the
// row to fill in after this one (a new gateway's key).
type configSavedMsg struct {
	// set is the setting the save was for (key is only filled to put a
	// typed value that failed back on its row).
	set  string
	text string
	err  error

	key, value, next string
}

// ErrClearInput marks a refused value that may hold a secret: the input
// opens again empty instead of showing it.
var ErrClearInput = errors.New("not shown again")

// ConfigFollowUp is a PanelSource whose save can name the row to fill in
// next, such as a gateway added without its key.
type ConfigFollowUp interface {
	ConfigSetNext(ctx context.Context, key, value string) (text, next string, err error)
}

// configRow is the selected row's key, value and how it is edited.
func (p *Panel) configRow() (key, value string, e ConfigEdit, ok bool) {
	v := p.data.config
	i := p.sel[TabConfig]
	if v == nil || i < 0 || i >= len(v.Rows) {
		return "", "", ConfigEdit{}, false
	}
	e, ok = v.Edit[v.Rows[i][0]]
	return v.Rows[i][0], v.Rows[i][1], e, ok
}

// configChange changes the selected setting: the next (or previous)
// choice is saved at once; a typed value opens the input.
func (p *Panel) configChange(step int) tea.Cmd {
	key, value, e, ok := p.configRow()
	if key == "" {
		return nil
	}
	if !ok {
		p.notice = key + " can't be changed here yet; e opens config.toml"
		return nil
	}
	if e.Record != nil {
		var cmd tea.Cmd
		p.recKey = key
		p.rec, cmd = newKeyRecorder(p.ctx, *e.Record, p.now)
		return cmd
	}
	if key == PilotStartKey {
		return p.run("pilot", "drive") // its own first screen asks
	}
	if key == PilotVoiceSetupKey {
		return p.run("pilot", "voice", "setup") // it asks before each thing it gets
	}
	if e.Action != "" {
		p.cfgAskKey, p.cfgAsk, p.cfgAskDo, p.cfgAskYes = key, e.Confirm, e.Action, "yes"
		if e.Token != "" {
			p.cfgAskYes = e.Token
		}
		return nil
	}
	if len(e.Choices) == 0 {
		p.cfgKey, p.cfgText, p.cfgHint = key, e.Value, e.Hint
		return nil
	}
	at := 0
	value = e.current(value)
	for i, c := range e.Choices {
		// A value may say where it came from after the choice
		// ("metered (gateway)").
		if c == value || strings.HasPrefix(value, c+" ") {
			at = i
		}
	}
	n := len(e.Choices)
	next := e.Choices[((at+step)%n+n)%n]
	if e.Confirm != "" && next == "on" {
		p.cfgAskKey, p.cfgAsk = key, e.Confirm
		return nil
	}
	return p.configSave(key, next)
}

func (p *Panel) configSave(key, value string) tea.Cmd {
	return p.configSaveTyped(key, value, false)
}

// configSaveTyped saves a value; a typed one that is refused opens again
// with what was typed, so it can be fixed instead of typed over.
func (p *Panel) configSaveTyped(key, value string, typed bool) tea.Cmd {
	if p.src == nil {
		return nil
	}
	src, ctx := p.src, p.ctx
	secret := false
	if v := p.data.config; v != nil {
		secret = v.Edit[key].Secret
	}
	return func() tea.Msg {
		var text, next string
		var err error
		if f, ok := src.(ConfigFollowUp); ok {
			text, next, err = f.ConfigSetNext(ctx, key, value)
		} else {
			text, err = src.ConfigSet(ctx, key, value)
		}
		m := configSavedMsg{text: text, err: err, next: next, set: key}
		if typed && err != nil {
			m.key, m.value = key, value
			// A pasted key itself is not put back on the screen.
			if errors.Is(err, ErrClearInput) || strings.Contains(err.Error(), config.ErrNotReference.Error()) ||
				(secret && !config.HasRefPrefix(value)) {
				m.value = ""
			}
		}
		return m
	}
}

// configTyping takes a key while a setting's value is being typed.
func (p *Panel) configTyping(k string) tea.Cmd {
	switch k {
	case "enter":
		key, text := p.cfgKey, strings.TrimSpace(p.cfgText)
		p.cfgKey, p.cfgText, p.cfgHint = "", "", ""
		return p.configSaveTyped(key, text, true)
	case "esc":
		p.cfgKey, p.cfgText, p.cfgHint = "", "", ""
	case "backspace":
		if p.cfgText != "" {
			_, n := utf8.DecodeLastRuneInString(p.cfgText)
			p.cfgText = p.cfgText[:len(p.cfgText)-n]
		}
	case "space":
		p.cfgText += " "
	case "ctrl+u":
		p.cfgText = ""
	default:
		if utf8.RuneCountInString(k) == 1 {
			p.cfgText += k
		}
	}
	return nil
}

// PanelModel runs a Panel as a program of its own (`afk status`).
type PanelModel struct{ P *Panel }

func (m PanelModel) Init() tea.Cmd { return m.P.Init() }

func (m PanelModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.P.Update(msg)
	if m.P.quit || m.P.back {
		return m, tea.Quit
	}
	return m, cmd
}

func (m PanelModel) View() tea.View { return m.P.View() }

// openNext selects the row a save named (cfgNext) and opens its input.
func (p *Panel) openNext() {
	key := p.cfgNext
	p.cfgNext = ""
	if p.data.config == nil || p.tab != TabConfig || p.cfgKey != "" {
		return
	}
	// A filter that hides the row is cleared, so the row is in sight.
	if !slices.ContainsFunc(p.data.config.Rows, func(r [2]string) bool { return r[0] == key }) && p.filter[TabConfig] != "" {
		p.filter[TabConfig] = ""
		p.refilter(TabConfig)
	}
	v := p.data.config
	for i, r := range v.Rows {
		if r[0] == key {
			p.sel[TabConfig] = i
			if e, ok := v.Edit[key]; ok && len(e.Choices) == 0 && e.Action == "" {
				p.cfgKey, p.cfgText, p.cfgHint = key, e.Value, e.Hint
			}
			return
		}
	}
}

// current is the choice a row's text stands for: Value when set, else the
// text itself.
func (e ConfigEdit) current(text string) string {
	if len(e.Choices) > 0 && e.Value != "" {
		return e.Value
	}
	return text
}
