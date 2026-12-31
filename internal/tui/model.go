package tui

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/harmonica"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// Backend is the engine as the card sees it.
type Backend interface {
	Explain(ctx context.Context, f engine.RouteFlags, prompt string) (*engine.Explain, error)
	LaunchPlan(ctx context.Context, r engine.Route, mode string, perm string, pass []string, prompt string) (*engine.LaunchPlan, error)
	Pools(ctx context.Context) (*engine.Pools, error)
}

// Options configure the card.
type Options struct {
	ChatMode func(context.Context, string, string, []string) engine.ModeInfo
	// Project inspects local markers. Only look up executables on request.
	Project      func(checkTools bool) project.Info
	ProjectCheck func(context.Context, project.Suite) string
	Memory       func() *project.Memory
	Flags        engine.RouteFlags
	Prompt       string
	Pass         []string
	Yolo         bool // --yolo was given
	// YoloBlock, when set, is why yolo can't be turned on here (this
	// directory isn't trusted); y shows it instead.
	YoloBlock string
	// YoloCheck, when set, is asked at each y instead of YoloBlock, so
	// trusting the directory elsewhere takes effect without a restart.
	YoloCheck func() string
	Yes       bool // --yes: launch the router's choice without the card
	Width     int
	Motion    bool
	FPS       int
	Dark      bool
	// Environ is the environment the launch is checked against (os.Environ
	// when nil).
	Environ []string
	Now     func() time.Time
	Loc     *time.Location
	// Header, when set, draws the header card with Esc above the card.
	Header *Header
	// Logos are the route logos sent to the terminal (nil: text tags).
	Logos Logos
	// Compose opens with the startup animation and the composer instead
	// of routing Prompt at once (plain `afk`).
	Compose bool
	// Resumed opens the composer straight away, without the startup
	// animation: AFK is coming back from a session, not starting.
	Resumed bool
	// Draft is put in the composer's input (a prompt whose card was
	// cancelled), and Notice under it.
	Draft  string
	Notice string
	// RunHere makes enter in the composer run the task inside AFK (the
	// decision says RunHere); ctrl+o opens the route card instead.
	RunHere   bool
	CanVerify func() bool
	// Local activity counts, optional check result, and an editable prompt.
	// Never include tool arguments or a previous answer.
	LastWhy, LastEvidence, RecheckDraft string
	CheckAgain                          bool
	// Rate, when set, rates the last run for /rate and returns a notice.
	Rate func(outcome string) string
	// CanOpen says whether the last run here left a session its CLI can
	// reopen: "" when it can, else why not. Nil: nothing ran yet.
	CanOpen    func() string
	Checkpoint func() string
	// CanSecond says whether there is an answer here that /second can
	// send for review ("" when there is; otherwise why not).
	CanSecond func() string
	// Conversation, when set, is the conversation the next task run here
	// carries on.
	Conversation *Conversation
	// Handoff, when set, is a handoff note waiting for the next task: it
	// goes to the CLI named, in a new conversation, after the note.
	Handoff *Handoff
	// Follows, when set, is asked when the composer comes back from the
	// tabs whether a task run here still carries a conversation on:
	// session.follow can be switched there.
	Follows func() bool
	// ContextPolicy describes the current follow and rollover settings on demand.
	ContextPolicy func(warnOnly bool) string
	// Alerts, when set, is asked for the limit alerts to show each time
	// pool usage is read: the ones not shown here before. shown, when
	// not nil, is called with the lines that were on a screen that draws
	// them, once they were (more than once when a window too short for
	// all of them shows the rest later), and never for a line that
	// wasn't (with --yes nothing is drawn), so an alert nobody saw is
	// still new the next time.
	Alerts func(*engine.Pools) (lines []string, shown func(drawn []string))
	// Panel is the control panel's data; nil leaves the tabs out.
	Panel PanelSource
	// Version is shown at the right of the tab bar.
	Version string
}

// Conversation is a conversation AFK is holding with one CLI, as the
// composer shows it.
type Conversation struct {
	// Harness is the CLI it is with; Label is its route in a few words.
	Harness, Label string
	// Route is the route it is on: a task carries it on only on a route
	// launched the same way.
	Route engine.Route
	// Turn is the number the next turn gets: 2 after the first answer.
	Turn int
	// Reroute: /route was asked and no task has run since.
	Reroute bool
	// Context is how full the session's window was after the last turn,
	// as the CLI reported it (nil when it reported nothing), and
	// Compactions how often the CLI said it compacted the session.
	Context     *session.Context
	Compactions int
}

// Handoff is a handoff note written by /switch and not yet sent.
type Handoff struct {
	// To is the CLI it goes to; Path is the note, which you can edit
	// until the next task sends it.
	To, Path string
	// Rollover is set for a note that starts a fresh session of the same
	// CLI (session.rollover, /rollover): the task goes to Model at Effort,
	// as the conversation did, and the conversation that begins is link
	// Link of the chain, rolled from the run FromRun.
	// Endpoint is present only on a same-endpoint session rollover.
	// This restriction travels with the note even if the pins change.
	Endpoint      *engine.Route
	Resume        bool // a verified checkpoint waiting for a fresh task
	Rollover      bool
	Automatic     bool   // quiet continuation, visible on /context
	Original      string // detect edits before carrying forward the original goal
	Reason        string
	Model, Effort string
	Link          int
	FromRun, Task string
	// PinHarness and PinModel are the pins as they were before /switch
	// moved them, put back when the note is dropped.
	PinHarness, PinModel string
}

// Decision is how the card ended.
type Decision struct {
	Discovered *project.Suite
	Verify     evidence.Verification
	Launch     bool
	Route      engine.Route
	Plan       *engine.LaunchPlan
	Yolo       bool
	Prompt     string
	Pools      *engine.Pools // pool usage when the card opened (nil if unknown)
	Cancelled  bool
	// RunHere: run Prompt inside AFK, with Flags, and come back.
	RunHere bool
	// Open: reopen the last run's session in its CLI's own screen, and
	// come back.
	Open bool
	// Fresh: /new was asked, so the conversation is over and the next
	// task starts another.
	Fresh bool
	// Reroute: /route was asked, so the next task is routed again and
	// stays in the conversation only if its CLI is picked.
	Reroute bool
	// Switch: /switch was asked. The conversation moves to this CLI with
	// a handoff note; SwitchSummary asks the outgoing CLI for a summary
	// first.
	Switch        string
	SwitchSummary bool
	// OpenWhich is the session /open <session> named: a number in the
	// list /sessions showed, or an id ("" for the last run's).
	OpenWhich string
	// Sessions: /sessions was asked, for the list of sessions AFK started.
	Sessions bool
	// Rollover: /rollover was asked. The conversation goes on in a fresh
	// session of the same CLI and model, from a note.
	Rollover bool
	// Second: /second was asked. The last answer, and its changes, go to a
	// CLI from another vendor for a read-only review; SecondTo is the CLI
	// named ("" lets AFK pick).
	Second   bool
	SecondTo string
	// DropHandoff: a waiting handoff note was dropped (/switch back to
	// the conversation's own CLI).
	DropHandoff bool
	// Exit is set with Cancelled when the person asked to leave AFK (from
	// the composer or a tab), not just to drop one prompt's card.
	Exit bool
	// Flags are the route flags as the composer's slash commands left them.
	Flags engine.RouteFlags
	Err   error // the engine failed; nothing to launch
	// Pick is set for a Launch you chose on the route card: "afk" for
	// AFK's own pick, "yours" for another row, with PassedOver the row
	// AFK had picked. A launch with no card (--yes), or after AFK's pick
	// failed to start, leaves it empty.
	Pick       string
	PassedOver *engine.Route
}

type state int

const (
	sRouting state = iota
	sCard
	sWhy
	sEdit
	sLaunching
	sError
	sDone
	sIntro   // Esc's startup animation
	sCompose // the input bar, before routing
)

// Meter fill: a critically damped spring that settles in about 650ms.
const (
	fillDuration = 650 * time.Millisecond
	springFreq   = 11.0
	routingDelay = 150 * time.Millisecond

	// Engine calls are bounded; a hung engine is stopped.
	explainTimeout = 60 * time.Second
	planTimeout    = 20 * time.Second
	poolsTimeout   = 30 * time.Second
)

type (
	explainMsg struct {
		ex  *engine.Explain
		err error
	}
	poolsMsg struct {
		p      *engine.Pools
		alerts []string
		shown  func(drawn []string)
	}
	planMsg struct {
		plan *engine.LaunchPlan
		err  error
	}
	animMsg struct{ gen int }
)

// Model is the route card program.
type Model struct {
	discovered *project.Suite
	project    projectPanel
	memory     memoryPanel
	verify     evidence.Verification
	// openLast is set by /open: the composer ends with Decision.Open.
	openLast bool
	// second is set by /second, with the CLI named, if any.
	second   bool
	secondTo string
	// switchTo is set by /switch: the composer ends with Decision.Switch.
	switchTo      string
	switchSummary bool
	// rollover is set by /rollover, listSessions by /sessions, and
	// openWhich by /open <session>.
	rollover     bool
	listSessions bool
	openWhich    string
	dropHandoff  bool
	// fresh is set by /new: the conversation the composer opened with is
	// over.
	fresh  bool
	opt    Options
	be     Backend
	theme  Theme
	width  int
	height int
	// panel is the open control panel (nil: the card or composer).
	panel *Panel
	st    state
	card  Card

	started  time.Time
	spin     int
	spring   harmonica.Spring
	pos, vel float64
	frames   int
	animGen  int

	yoloArmed bool
	notice    string
	// alerts are the limit alerts to show under the composer and the
	// route card: they stay until the next prompt is sent.
	alerts []string
	// unshown are the looks at pool usage whose alerts haven't been on
	// screen long enough to count as shown. ackWait is the alerts a wait
	// is under way for (nil for none), and ackGen tells that wait's
	// message from an older one's.
	unshown  []alertBatch
	ackWait  []string
	ackGen   int
	errText  string
	nextBest int
	input    textinput.Model
	yoloSet  bool // y has set the yolo toggle
	pick     int  // the router's choice among the rows
	// planFailed: a row failed to start on this card, so the row
	// launched in the end says nothing about AFK's pick.
	planFailed bool

	// The composer.
	cin           textinput.Model
	introStart    time.Time
	taskIdx       int
	help          bool
	example       int
	previewFailed bool
	menuSel       int  // the selected row of the command menu
	menuOff       bool // esc closed the menu until the input changes
	exitArmed     bool // ctrl+c was pressed once on an empty input
	// preview is an empty task routed for the status line and the
	// menus: every CLI's route and what is left of its plan. It is the
	// last one routed with no CLI or model pinned, since a pinned one
	// has the pinned route only.
	preview *engine.Explain
	// pinned is the preview for the pins in hand (nil when it failed or
	// isn't back yet) and previewFor the pins it was routed with: where
	// the next task goes. previewGen numbers the previews asked for, so
	// one that comes back late is told from the one now wanted.
	pinned     *engine.Explain
	previewFor engine.RouteFlags
	previewGen int
	// followOff: session.follow was switched off on the Config tab of
	// this composer.
	followOff bool

	// The live routing screen.
	prog    routingProgress
	progGen int

	dec Decision

	ctx    context.Context // cancelled when the card ends
	cancel context.CancelFunc
}

// New builds the card model.
func New(be Backend, opt Options) *Model {
	if opt.FPS <= 0 {
		opt.FPS = 30
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	m := &Model{opt: opt, be: be, theme: NewTheme(opt.Dark).WithLogos(opt.Logos), width: opt.Width}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.spring = harmonica.NewSpring(harmonica.FPS(opt.FPS), springFreq, 1.0)
	m.card = Card{Prompt: opt.Prompt, Yolo: opt.Yolo, Efforts: map[int]string{}, Loc: opt.Loc}
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 4000
	m.input = in
	return m
}

// Close stops any engine call still running.
func (m *Model) Close() { m.cancel() }

// Decision is the outcome once the program has finished.
func (m *Model) Decision() Decision { return m.dec }

func (m *Model) Init() tea.Cmd {
	m.started = m.opt.Now()
	if m.opt.Compose {
		return m.composeInit()
	}
	cmds := []tea.Cmd{m.explainCmd(), m.poolsCmd(), tea.RequestBackgroundColor}
	if m.opt.Motion {
		cmds = append(cmds, spinTick())
	}
	return tea.Batch(cmds...)
}

func (m *Model) explainCmd() tea.Cmd {
	be, f, p, parent := m.be, m.opt.Flags, m.card.Prompt, m.ctx
	m.prog = routingProgress{}
	m.progGen++
	ch := make(chan engine.Progress, 64)
	run := func() tea.Msg {
		defer close(ch)
		ctx, cancel := context.WithTimeout(parent, explainTimeout)
		defer cancel()
		ctx = engine.WithProgress(ctx, func(p engine.Progress) {
			select {
			case ch <- p:
			default: // the screen is behind; the card is what matters
			}
		})
		ex, err := be.Explain(ctx, f, p)
		return explainMsg{ex, err}
	}
	return tea.Batch(run, listenProgress(ch, m.progGen))
}

func (m *Model) poolsCmd() tea.Cmd {
	be, parent, alerts := m.be, m.ctx, m.opt.Alerts
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, poolsTimeout)
		defer cancel()
		p, err := be.Pools(ctx)
		if err != nil {
			return poolsMsg{}
		}
		msg := poolsMsg{p: p}
		if alerts != nil {
			msg.alerts, msg.shown = alerts(p)
		}
		return msg
	}
}

func (m *Model) planCmd() tea.Cmd {
	perm := m.card.LaunchMode()
	be, r, pass, p, parent := m.be, m.card.Route(m.card.Sel), m.opt.Pass, m.card.Prompt, m.ctx
	// Turning yolo off with y also drops the CLI's own skip-permissions
	// flag from --pass, which would turn it back on.
	if m.yoloSet && !m.card.Yolo {
		if man, ok := harness.ManifestFor(r.Harness); ok {
			pass = man.StripYolo(pass)
		}
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, planTimeout)
		defer cancel()
		plan, err := be.LaunchPlan(ctx, r, "interactive", perm, pass, p)
		return planMsg{plan, err}
	}
}

func (m *Model) animTick() tea.Cmd {
	gen := m.animGen
	return tea.Tick(time.Second/time.Duration(m.opt.FPS), func(time.Time) tea.Msg { return animMsg{gen} })
}

// startFill begins the meter fill (or shows it full without motion).
func (m *Model) startFill() tea.Cmd {
	m.animGen++
	if !m.opt.Motion {
		m.card.Prog = 1
		return nil
	}
	m.pos, m.vel, m.frames = 0, 0, 0
	m.card.Prog = 0
	return m.animTick()
}

// stepFill advances the spring one frame; it reports false once settled.
func (m *Model) stepFill() bool {
	m.frames++
	m.pos, m.vel = m.spring.Update(m.pos, m.vel, 1)
	elapsed := time.Duration(m.frames) * time.Second / time.Duration(m.opt.FPS)
	if elapsed >= fillDuration {
		m.card.Prog = 1
		return false
	}
	m.card.Prog = min(max(m.pos, 0), 1)
	return true
}

func (m *Model) finish(d Decision) tea.Cmd {
	d.Pools = m.card.Pools
	d.Prompt = m.card.Prompt
	d.Flags = m.opt.Flags
	d.Fresh = m.fresh
	if d.Switch == "" {
		d.Switch, d.SwitchSummary = m.switchTo, m.switchSummary
	}
	d.Rollover = d.Rollover || m.rollover
	d.DropHandoff = m.dropHandoff
	d.Reroute = m.opt.Conversation != nil && m.opt.Conversation.Reroute
	m.dec = d
	m.st = sDone
	m.cancel()
	return tea.Quit
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	mod, cmd := m.update(msg)
	if ack := m.ackAlerts(); ack != nil {
		return mod, tea.Batch(cmd, ack)
	}
	return mod, cmd
}

// alertBatch is the alerts one look at pool usage brought that haven't
// been reported as shown, and what to call with the ones that were.
type alertBatch struct {
	lines []string
	shown func(drawn []string)
}

// ackAfter is how long alerts have to stay on a screen that draws them
// before they count as shown. The terminal is drawn on a timer, many
// times a second, and a frame that another replaces before the timer
// fires is never drawn at all: a key pressed right as the alerts arrive
// (? for the shortcuts) does that.
var ackAfter = 250 * time.Millisecond

// alertsDrawnMsg says the wait that began with gen is over.
type alertsDrawnMsg struct{ gen int }

// Where the alert rows begin under the composer and under the route card.
const (
	composeAlertIndent = "  "
	cardAlertIndent    = " "
)

// alertsOnScreen is the alerts the screen that follows this update draws
// whole: the composer and the route card draw them, as many as the
// window has rows for.
func (m *Model) alertsOnScreen() []string {
	if m.panel != nil || (m.st != sCompose && m.st != sCard) {
		return nil
	}
	indent := cardAlertIndent
	if m.st == sCompose {
		// The composer leaves the alert lines out while its shortcuts
		// or the command menu are open.
		if m.help || m.memory.open || m.project.open || len(m.menuItems()) > 0 {
			return nil
		}
		indent = composeAlertIndent
	}
	_, n := m.alertLines(indent)
	return m.alerts[:n]
}

// split is a batch's alerts that are among those drawn, and the rest.
func (b alertBatch) split(drawn []string) (on, rest []string) {
	for _, l := range b.lines {
		if slices.Contains(drawn, l) {
			on = append(on, l)
		} else {
			rest = append(rest, l)
		}
	}
	return on, rest
}

// ackAlerts keeps the wait after which the alerts on screen count as
// shown. It starts one when an alert nobody reported is drawn, starts it
// over when what is drawn changes, and drops it when the alerts leave
// the screen. With --yes nothing is drawn and nothing is ever reported.
func (m *Model) ackAlerts() tea.Cmd {
	on := m.alertsOnScreen()
	due := false
	for _, b := range m.unshown {
		drawn, _ := b.split(on)
		due = due || len(drawn) > 0
	}
	if !due {
		if m.ackWait != nil {
			m.ackWait = nil
			m.ackGen++
		}
		return nil
	}
	if m.ackWait != nil && slices.Equal(m.ackWait, on) {
		return nil
	}
	m.ackGen++
	m.ackWait = slices.Clone(on)
	gen := m.ackGen
	return tea.Tick(ackAfter, func(time.Time) tea.Msg { return alertsDrawnMsg{gen} })
}

// alertsDrawn reports the alerts that were on screen for the whole wait.
// The rest stay new: a window too short for all of a look's alerts
// reports the ones it drew.
func (m *Model) alertsDrawn(msg alertsDrawnMsg) tea.Cmd {
	if msg.gen != m.ackGen || m.ackWait == nil {
		return nil
	}
	on := m.ackWait
	m.ackWait = nil
	var fns []func()
	var rest []alertBatch
	for _, b := range m.unshown {
		drawn, left := b.split(on)
		if len(drawn) > 0 {
			shown := b.shown
			fns = append(fns, func() { shown(drawn) })
		}
		if len(left) > 0 {
			rest = append(rest, alertBatch{lines: left, shown: b.shown})
		}
	}
	m.unshown = rest
	if len(fns) == 0 {
		return nil
	}
	return func() tea.Msg {
		for _, f := range fns {
			f()
		}
		return nil
	}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if drawn, ok := msg.(alertsDrawnMsg); ok {
		return m, m.alertsDrawn(drawn)
	}
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.height = ws.Height
		if m.panel != nil {
			m.panel.Update(ws)
		}
	}
	if m.panel != nil {
		_, own := msg.(panelResult)
		switch msg.(type) {
		case tea.KeyPressMsg, tea.PasteMsg, tea.KeyReleaseMsg, tea.KeyboardEnhancementsMsg:
			own = true
		}
		// Keys, and everything the panel's own commands send back, so an
		// action's result (and the reload after it) arrives here as it
		// does when the panel runs on its own.
		if own {
			cmd := m.panel.Update(msg)
			switch {
			case m.panel.quit:
				m.panel.Close()
				m.panel = nil
				return m, m.finish(Decision{Cancelled: true, Exit: true})
			case m.panel.back:
				m.panel.Close()
				m.panel = nil
				if was := m.followOff; m.opt.Follows != nil && m.opt.Conversation != nil {
					// The tabs can switch conversations off or on.
					if m.followOff = !m.opt.Follows(); m.followOff != was {
						return m, tea.Batch(m.cin.Focus(), m.previewCmd())
					}
				}
				return m, m.cin.Focus()
			}
			return m, cmd
		}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.input.SetWidth(max(m.width-4, 10))
		return m, nil
	case tea.BackgroundColorMsg:
		m.theme = NewTheme(msg.IsDark()).WithLogos(m.opt.Logos)
		return m, nil
	case spinMsg:
		m.spin++
		if m.st == sRouting || m.st == sLaunching {
			return m, spinTick()
		}
		return m, nil
	case poolsMsg:
		if msg.p != nil {
			m.card.Pools = msg.p
		}
		for _, a := range msg.alerts {
			if !slices.Contains(m.alerts, a) {
				m.alerts = append(m.alerts, a)
			}
		}
		if msg.shown != nil && len(msg.alerts) > 0 {
			m.unshown = append(m.unshown, alertBatch{lines: msg.alerts, shown: msg.shown})
		}
		return m, nil
	case explainMsg:
		return m, m.onExplain(msg)
	case planMsg:
		return m, m.onPlan(msg)
	case animMsg:
		if msg.gen != m.animGen || m.st == sDone {
			return m, nil
		}
		if m.stepFill() {
			return m, m.animTick()
		}
		return m, nil
	case progressMsg:
		if msg.gen != m.progGen || msg.done {
			return m, nil
		}
		m.prog.add(msg.p)
		return m, listenProgress(msg.ch, msg.gen)
	case previewMsg:
		// A preview asked for before the one now wanted is out of date:
		// every change of the pins asks for a new one.
		if msg.gen != m.previewGen {
			return m, nil
		}
		m.previewFailed = msg.ex == nil
		m.pinned, m.previewFor = msg.ex, msg.f
		// The status line and the menus keep the routes of every CLI:
		// a preview that failed (a mistyped model) or has the pinned
		// route only doesn't take them away.
		if msg.ex != nil && (m.preview == nil || (msg.f.Harness == "" && msg.f.Model == "")) {
			m.preview = msg.ex
		}
		return m, nil
	case continuationResult:
		p := &m.memory
		if p.open && p.continuing && p.generation == msg.generation && m.sameMemory() {
			p.route = msg.label
		}
		return m, nil
	case memoryResult:
		p := &m.memory
		if p.open && p.loading && p.generation == msg.generation && m.sameMemory() {
			if msg.err == nil && !msg.view.Off && !p.store.Current(msg.view) {
				p.open = false
				m.refreshMemoryHint()
				m.notice = "Memory changed. Reopen /memory."
				return m, nil
			}
			p.loading = false
			p.failed = msg.err != nil
			p.view, p.hint = msg.view, msg.hint
			return m, m.previewContinuation()
		}
		return m, nil
	case projectResult:
		if m.project.cancel != nil {
			m.project.cancel = nil
			m.project.message = string(msg)
			m.refreshMemoryHint()
		}
		return m, nil
	case tea.PasteMsg:
		if m.memory.open {
			m.memory.confirm = false
			if m.memory.edit != "" {
				m.memory.input, _ = m.memory.input.Update(msg)
			}
			return m, nil
		}
		if m.project.open {
			m.project.confirm = false
			return m, nil
		}
		if m.st == sIntro || m.st == sCompose {
			m.help = false
			m.notice = ""
			m.st = sCompose
			m.menuOff, m.menuSel = false, 0
		}
	case updateDoneMsg:
		m.notice = "back from the update"
		if msg.err != nil {
			m.notice = "the update didn't finish: " + msg.err.Error()
		}
		return m, tea.Batch(m.previewCmd(), m.cin.Focus())
	case escMsg:
		return m, m.onEscTick()
	case tea.KeyPressMsg:
		return m, m.onKey(msg)
	}
	if m.st == sIntro || m.st == sCompose {
		var cmd tea.Cmd
		m.cin, cmd = m.cin.Update(msg)
		return m, cmd
	}
	if m.st == sEdit {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) onExplain(msg explainMsg) tea.Cmd {
	if msg.err != nil {
		return m.finish(Decision{Err: msg.err})
	}
	rows, sel := msg.ex.Rows()
	m.card.Mode = msg.ex.Mode
	m.card.ModeNotes = map[string]string{}
	for h, mi := range msg.ex.ModeByHarness {
		m.card.ModeNotes[h] = mi.Note
	}
	// The toggle follows the routed mode (on for yolo, off for anything
	// stricter) until you set it with y; after that a reroute never
	// changes it.
	if !m.yoloSet {
		m.card.Yolo = msg.ex.Mode == "yolo"
	}
	m.card.Task, m.card.Guessed, m.card.Prefer = msg.ex.Task, msg.ex.TaskGuessed, msg.ex.Prefer
	m.card.Rules = msg.ex.Applied()
	m.card.MCPNote = msg.ex.MCPNote
	m.card.NoInstructions = map[string]string{}
	if in := msg.ex.Instructions; in != nil && in.Warn {
		for _, r := range in.Harnesses {
			if r.Warning != "" {
				m.card.NoInstructions[r.Harness] = r.Warning
			}
		}
	}
	m.card.Rows, m.card.Sel, m.card.Efforts = rows, sel, map[int]string{}
	m.pick, m.planFailed = sel, false
	if m.opt.Yes {
		m.st = sLaunching
		return m.planCmd()
	}
	m.st = sCard
	return m.startFill()
}

func (m *Model) onPlan(msg planMsg) tea.Cmd {
	if msg.err == nil {
		// Check the environment now, so a refusal shows here and not after
		// the card is gone. The values themselves are dropped.
		base := m.opt.Environ
		if base == nil {
			base = os.Environ()
		}
		if _, err := launch.BuildEnv(base, msg.plan.EnvSet, msg.plan.EnvFrom, msg.plan.EnvUnset); err != nil {
			msg.err = err
		}
	}
	if msg.err != nil {
		var pe *engine.PlanError
		var ee *launch.EnvError
		if !errors.As(msg.err, &pe) && !errors.As(msg.err, &ee) && m.opt.Yes {
			return m.finish(Decision{Err: msg.err})
		}
		m.errText = sentence(msg.err.Error())
		m.planFailed = true
		m.nextBest = m.nextRow()
		m.st = sError
		return nil
	}
	d := Decision{Launch: true, Route: m.card.Route(m.card.Sel), Plan: msg.plan, Yolo: m.card.Yolo}
	// A row you pinned (or a card with one row) says nothing about AFK's
	// pick, and neither does AFK's row at another effort.
	pinned := m.opt.Flags.Harness != "" || m.opt.Flags.Model != ""
	if !m.opt.Yes && !m.planFailed && !pinned && len(m.card.Rows) > 1 && m.pick >= 0 && m.pick < len(m.card.Rows) && !m.card.Rows[m.pick].Pinned {
		if e, ok := m.card.Efforts[m.pick]; m.card.Sel == m.pick && ok && e != m.card.Rows[m.pick].Effort {
			// AFK's CLI and model, at an effort you chose.
		} else if m.card.Sel == m.pick {
			d.Pick = "afk"
		} else {
			afk := m.card.Rows[m.pick]
			d.Pick, d.PassedOver = "yours", &afk
		}
	}
	return m.finish(d)
}

func sentence(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "afk: "))
	if s == "" {
		return "The engine gave no reason."
	}
	s = strings.ToUpper(s[:1]) + s[1:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// nextRow is the best other row, or -1.
func (m *Model) nextRow() int {
	for i := range m.card.Rows {
		if i != m.card.Sel {
			return i
		}
	}
	return -1
}

func (m *Model) onKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	// In the composer ctrl+c clears the input, and leaves AFK only when
	// pressed twice; anywhere else it drops the prompt in hand.
	if key == "ctrl+c" && m.st != sIntro && m.st != sCompose {
		return m.finish(Decision{Cancelled: true})
	}
	switch m.st {
	case sIntro, sCompose:
		return m.composeKey(k)
	case sRouting, sLaunching:
		if key == "esc" {
			return m.finish(Decision{Cancelled: true})
		}
		return nil
	case sEdit:
		switch key {
		case "enter":
			m.card.Prompt = strings.TrimSpace(m.input.Value())
			m.input.Blur()
			m.notice = ""
			return m.reroute()
		case "esc":
			m.input.Blur()
			m.st = sCard
			return nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		return cmd
	case sError:
		switch key {
		case "r":
			m.st = sLaunching
			return m.launchCmds()
		case "enter":
			if m.nextBest >= 0 {
				m.card.Sel = m.nextBest
				m.st = sLaunching
				return m.launchCmds()
			}
		case "esc":
			return m.finish(Decision{Cancelled: true})
		}
		return nil
	case sWhy:
		switch key {
		case "?":
			m.st = sCard
			return nil
		case "esc":
			return m.finish(Decision{Cancelled: true})
		case "e", "y":
			m.st = sCard
			return m.cardKey(key)
		}
		return nil
	case sCard:
		return m.cardKey(key)
	}
	return nil
}

// reroute asks the engine again (after an edit).
func (m *Model) reroute() tea.Cmd {
	m.st = sRouting
	m.started = m.opt.Now()
	cmds := []tea.Cmd{m.explainCmd()}
	if m.opt.Motion {
		cmds = append(cmds, spinTick())
	}
	return tea.Batch(cmds...)
}

func (m *Model) launchCmds() tea.Cmd {
	m.started = m.opt.Now()
	cmds := []tea.Cmd{m.planCmd()}
	if m.opt.Motion {
		cmds = append(cmds, spinTick())
	}
	return tea.Batch(cmds...)
}

func (m *Model) cardKey(key string) tea.Cmd {
	armed := m.yoloArmed
	m.yoloArmed = false
	m.notice = ""
	r := m.card.Route(m.card.Sel)
	switch key {
	case "up", "k":
		m.card.Sel = (m.card.Sel - 1 + len(m.card.Rows)) % len(m.card.Rows)
	case "down", "j":
		m.card.Sel = (m.card.Sel + 1) % len(m.card.Rows)
	case "tab":
		if len(r.SupportedEfforts) == 0 {
			m.notice = routeName(r) + " takes no effort setting here"
			break
		}
		m.card.Efforts[m.card.Sel] = nextEffort(r.SupportedEfforts, r.Effort)
	case "e":
		m.st = sEdit
		m.input.SetValue(m.card.Prompt)
		m.input.CursorEnd()
		return m.input.Focus()
	case "y":
		switch {
		case m.card.Yolo:
			m.card.Yolo, m.yoloSet = false, true
			m.notice = "yolo is off: the CLI asks before it acts"
		case m.yoloBlock() != "":
			m.notice = m.yoloBlock()
		case armed:
			m.card.Yolo, m.yoloSet = true, true
		default:
			m.yoloArmed = true
			m.notice = "press y again: " + routeName(r) + " will act without asking (its own skip-permissions flag)"
		}
	case "?":
		m.st = sWhy
	case "w":
		m.notice = "where: only this terminal for now; background and remote runs come later"
	case "esc":
		return m.finish(Decision{Cancelled: true})
	case "enter":
		m.st = sLaunching
		return m.launchCmds()
	}
	return nil
}

// View draws the current state inline.
func (m *Model) View() tea.View {
	if m.panel != nil {
		return m.panel.View()
	}
	return tea.NewView(m.Render())
}

func (m *Model) yoloBlock() string {
	if m.opt.YoloCheck != nil {
		return m.opt.YoloCheck()
	}
	return m.opt.YoloBlock
}

// openPanel opens the control panel on a tab, from the composer.
func (m *Model) openPanel(tab Tab) tea.Cmd {
	if m.opt.Panel == nil || tab == TabRoute {
		return nil
	}
	m.panel = NewPanel(m.ctx, m.opt.Panel, m.theme, tab, m.opt.Version, m.opt.Now)
	m.panel.width, m.panel.height = m.width, m.height
	m.cin.Blur()
	return m.panel.Init()
}

// Render is the view as a string (for tests and the final frame).
func (m *Model) Render() string {
	body := m.render()
	if m.opt.Header == nil || (m.width > 0 && m.width < compactBelow) {
		return body
	}
	if m.opt.RunHere && (m.st == sCompose || m.st == sIntro) && (m.help || m.memory.open || m.project.open || (m.height > 0 && m.height < 15) || len(m.menuItems()) > 0) {
		return body
	}
	if m.st == sDone && (body == "" || m.dec.RunHere) {
		return body
	}
	pose, status := m.escState()
	head := join(m.theme.HeaderLines(*m.opt.Header, pose, status, m.width))
	if body == "" {
		return head
	}
	return head + "\n" + body
}

func (m *Model) render() string {
	m.card.Now = m.opt.Now()
	t, w := m.theme, m.width
	compact := w > 0 && w < compactBelow
	switch m.st {
	case sIntro:
		if m.opt.RunHere {
			return join(m.composeLines())
		}
		return ""
	case sCompose:
		return join(m.composeLines())
	case sRouting:
		if m.opt.Now().Sub(m.started) < routingDelay && m.opt.Motion {
			return join([]line{t.promptLine(m.card.Prompt, w)})
		}
		if compact {
			return join([]line{t.promptLine(m.card.Prompt, w), m.busyLine("Routing", m.card.Prefer)})
		}
		return join(append([]line{t.promptLine(m.card.Prompt, w), nil}, m.routingLines()...))
	case sEdit:
		l := line{sg(t.Accent, "› "), sg(t.Plain, m.input.View())}
		lines := []line{l}
		lines = append(lines, m.cardBody(compact, false)[1:]...)
		lines = append(lines, nil, line{sg(t.Key, " ↵"), sg(t.Dim, " route again  "), sg(t.Key, "esc"), sg(t.Dim, " keep the old prompt")})
		return join(lines)
	case sCard:
		lines := m.cardBody(compact, true)
		rows, _ := m.alertLines(cardAlertIndent)
		lines = append(lines, rows...)
		if m.notice != "" {
			lines = append(lines, m.cardNotice()...)
		}
		return join(lines)
	case sWhy:
		return join(t.WhyLines(m.card, w))
	case sLaunching:
		if len(m.card.Rows) == 0 {
			return join([]line{t.promptLine(m.card.Prompt, w), m.busyLine("Routing", m.card.Prefer)})
		}
		r := m.card.Route(m.card.Sel)
		if m.opt.Yes {
			return join([]line{t.promptLine(m.card.Prompt, w), m.busyLine("Starting", routeName(r)+" / "+r.Model)})
		}
		lines := m.cardBody(compact, false)
		return join(append(lines, nil, m.busyLine("Starting", routeName(r)+" / "+r.Model)))
	case sError:
		return join(t.ErrorLines(m.card, w, m.errText, m.nextBest))
	case sDone:
		if m.dec.RunHere {
			// The prompt stays as the first line of the turn.
			// (The line after it is where the next program draws.)
			return join([]line{t.promptLine(m.card.Prompt, w), nil})
		}
		if !m.dec.Launch && !m.dec.Cancelled || m.opt.Yes || len(m.card.Rows) == 0 {
			return ""
		}
		lines := m.cardBody(compact, false)
		if m.dec.Cancelled {
			lines = append(lines, nil, line{sg(t.Dim, " cancelled; nothing was started")})
		}
		return join(lines)
	}
	return ""
}

func (m *Model) cardBody(compact, hints bool) []line {
	if compact {
		return m.theme.CompactLines(m.card, m.width, hints)
	}
	return m.theme.CardLines(m.card, m.width, hints)
}

func (m *Model) busyLine(what, detail string) line {
	t := m.theme
	glyph := "·"
	if m.opt.Motion {
		glyph = spinFrames[m.spin%len(spinFrames)]
	}
	l := line{sg(t.Accent, " "+glyph+" "), sg(t.Bold, what)}
	if detail != "" {
		l = append(l, sg(t.Dim, "  "+detail))
	}
	if m.opt.Motion {
		l = append(l, sg(t.Dim, " · "+duration(m.opt.Now().Sub(m.started))))
	}
	return l
}

// cardNotice wraps notices under both the card and the composer. Keep
// the end of a path or a suggested command visible on narrow terminals.
func (m *Model) cardNotice() []line {
	if m.notice == "" {
		return nil
	}

	bw := boxW(max(m.width, 1))
	var out []line
	for _, part := range wrapAll(m.notice, max(bw-1, 1)) {
		out = append(out, fitLine(line{sg(m.theme.Warn, " "+part)}, bw))
	}
	return out
}
