package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
)

// Plain afk shows the prompt as Esc walks in. Enter runs here, while
// Ctrl+O opens the route card for a native CLI session.

// Startup animation timings (mascot spec).
const (
	introWalk     = 1300 * time.Millisecond // Esc walks in from the left
	introYawn     = 1750 * time.Millisecond
	introHop      = 1950 * time.Millisecond // then in the hammock, z starts
	introDone     = 2150 * time.Millisecond // the input bar appears
	introStepEach = 72 * time.Millisecond   // one column per step
	escStep       = 240 * time.Millisecond  // walk frame
	napZEvery     = 650 * time.Millisecond
	swayEvery     = 900 * time.Millisecond
	composeTick   = 130 * time.Millisecond
)

// taskKinds are what tab steps through in the composer.
var taskKinds = []string{"auto", "coding", "quick", "complex", "review", "architecture", "webdev", "research", "security"}

// exitHint is shown after one ctrl+c on an empty input.
const exitHint = "press ctrl+c again to exit"

const composePlaceholder = "Describe a task. AFK will choose an agent."

// followPlaceholder is the input's hint while a conversation is open.
const followPlaceholder = "Follow up, or /new for a fresh conversation."

type (
	// previewMsg is the preview for the pins f, and gen its number
	// among the previews asked for.
	previewMsg struct {
		ex  *engine.Explain
		f   engine.RouteFlags
		gen int
	}
	escMsg struct{}
)

func (m *Model) escTick(every time.Duration) tea.Cmd {
	return tea.Tick(every, func(time.Time) tea.Msg { return escMsg{} })
}

// composeInit starts the composer: the intro (with motion and room for
// the header) and a background route for the status line.
func (m *Model) composeInit() tea.Cmd {
	m.cin = textinput.New()
	m.cin.Prompt = ""
	m.cin.CharLimit = 4000
	m.introStart = m.opt.Now()
	m.st = sCompose
	if m.opt.Draft != "" {
		m.cin.SetValue(m.opt.Draft)
		m.cin.CursorEnd()
	}
	m.notice = m.opt.Notice
	if m.opt.RunHere && m.opt.Project != nil && m.conversation() == nil && m.opt.Handoff == nil {
		m.project.info = m.opt.Project(false)
		m.refreshMemoryHint()
	}
	cmds := []tea.Cmd{m.previewCmd(), m.poolsCmd(), tea.RequestBackgroundColor, m.cin.Focus()}
	if m.opt.Motion && !m.opt.Resumed && m.opt.Header != nil && m.opt.Header.Art && !m.compact() {
		m.st = sIntro
		cmds = append(cmds, m.escTick(time.Second/time.Duration(m.opt.FPS)))
	} else if m.opt.Motion {
		cmds = append(cmds, m.escTick(composeTick))
	}
	return tea.Batch(cmds...)
}

func (m *Model) compact() bool { return m.width > 0 && m.width < compactBelow }

// previewCmd routes an empty task in the background, for the status
// line's routes and headroom. A failure just leaves the line without them.
func (m *Model) previewCmd() tea.Cmd {
	m.previewFailed = false
	m.previewGen++
	be, f, parent, gen := m.be, m.previewFlags(), m.ctx, m.previewGen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, explainTimeout)
		defer cancel()
		ex, err := be.Explain(ctx, f, "")
		if err != nil {
			return previewMsg{nil, f, gen}
		}
		return previewMsg{ex, f, gen}
	}
}

// conversation is the conversation the next task run here carries on, nil
// for none.
func (m *Model) conversation() *Conversation {
	if !m.opt.RunHere || m.followOff {
		return nil
	}
	return m.opt.Conversation
}

// previewFlags are the pins the preview is routed with: the ones in hand,
// and, for a model pinned with no CLI while a conversation is open, the
// conversation's CLI as the one that keeps it when it serves that model
// (as the follow-up itself is routed).
func (m *Model) previewFlags() engine.RouteFlags {
	f := m.opt.Flags
	if cv := m.conversation(); cv != nil && !cv.Reroute && f.Model != "" && f.Harness == "" {
		f.Stay = cv.Harness
	}
	return f
}

// onEscTick advances the intro and keeps Esc swaying in the composer.
func (m *Model) onEscTick() tea.Cmd {
	switch m.st {
	case sIntro:
		if m.opt.Now().Sub(m.introStart) >= introDone {
			m.st = sCompose
			return m.escTick(composeTick)
		}
		return m.escTick(time.Second / time.Duration(m.opt.FPS))
	case sCompose:
		if m.opt.Motion {
			return m.escTick(composeTick)
		}
	}
	return nil
}

// composeKey handles a key in the intro or the composer. Any key ends the
// intro, and the key itself still goes to the input.
func (m *Model) composeKey(k tea.KeyPressMsg) tea.Cmd {
	if m.st == sIntro {
		m.st = sCompose
	}
	key := k.String()
	m.notice = ""
	armed := m.exitArmed
	m.exitArmed = false
	if m.memory.open {
		return m.memoryKey(k)
	}
	if m.project.open {
		return m.projectKey(key)
	}
	if key == "ctrl+r" && m.opt.RunHere && m.cin.Value() == "" {
		return m.openContinuation()
	}
	if key == "ctrl+t" && m.opt.RunHere && m.opt.Project != nil {
		m.openProject()
		return nil
	}
	if m.help && m.opt.RunHere && m.cin.Value() == "" {
		choices := m.guideChoices()
		switch key {
		case "up", "down":
			step := 1
			if key == "up" {
				step = -1
			}
			m.example = (m.example + len(choices) + step) % len(choices)
			return nil
		case "enter", "tab":
			choice := choices[min(m.example, len(choices)-1)]
			if choice.action.open {
				return m.chooseAction(choice.action)
			}
			m.cin.SetValue(choice.label)
			m.cin.CursorEnd()
			m.help = false
			return nil
		case "esc", "?":
			m.help = false
			return nil
		}
		m.help = false
	}
	if m.menuKey(key) {
		return nil
	}
	switch key {
	case "ctrl+c":
		// Like a shell: first clear what is typed, then ask once more
		// before leaving, so a stray ctrl+c never drops out of AFK.
		if m.cin.Value() != "" {
			m.cin.SetValue("")
			return nil
		}
		if armed {
			return m.finish(Decision{Cancelled: true, Exit: true})
		}
		m.exitArmed = true
		m.notice = exitHint
		return nil
	case "ctrl+d":
		if m.cin.Value() == "" {
			return m.finish(Decision{Cancelled: true, Exit: true})
		}
	case "enter":
		return m.submit(m.opt.RunHere)
	case "ctrl+g":
		return m.openPanel(TabHarnesses)
	case "ctrl+o":
		// The route card: pick the CLI, model and effort, and open the
		// CLI's own screen.
		if m.opt.RunHere {
			return m.submit(false)
		}
	case "tab":
		if a, ok := m.suggest(m.cin.Value()); ok {
			return m.chooseAction(a)
		}
		m.taskIdx = (m.taskIdx + 1) % len(taskKinds)
		return nil
	case "shift+tab":
		m.taskIdx = (m.taskIdx - 1 + len(taskKinds)) % len(taskKinds)
		return nil
	case "esc":
		if m.help {
			m.help = false
			return nil
		}
		if m.cin.Value() != "" {
			m.cin.SetValue("")
			return nil
		}
		// esc cancels things; it doesn't close AFK.
		m.notice = "ctrl+c twice, or ctrl+d, to exit"
		return nil
	case "?":
		if m.cin.Value() == "" {
			m.example = 0
			m.help = !m.help
			return nil
		}
	case "ctrl+p":
		// The same list the tabs' palette has: every command.
		if m.cin.Value() == "" {
			m.cin.SetValue("/")
			m.cin.CursorEnd()
			m.menuSel, m.menuOff = 0, false
			return nil
		}
	case "2", "3", "4", "5", "6", "7", "8", "9":
		if m.opt.Panel != nil && !m.opt.RunHere && m.cin.Value() == "" {
			m.cin.SetValue("")
			return m.openPanel(Tab(key[0] - '1'))
		}
	}
	m.help = false
	before := m.cin.Value()
	var cmd tea.Cmd
	m.cin, cmd = m.cin.Update(k)
	if m.cin.Value() != before {
		m.menuSel, m.menuOff = 0, false // the menu follows what is typed
	}
	return cmd
}

// submit runs a slash command, or routes the task.
// here is whether a task runs inside AFK; otherwise it goes to the card.
func (m *Model) submit(here bool) tea.Cmd {
	text := strings.TrimSpace(m.cin.Value())
	// Wait for Enter, just like a pasted command. Otherwise the
	// Enter following /7 could change the first setting in Config.
	if m.opt.RunHere && m.opt.Panel != nil && len(text) == 2 && text[0] == '/' && text[1] >= '2' && text[1] <= '9' {
		m.cin.SetValue("")
		return m.openPanel(Tab(text[1] - '1'))
	}
	// /harness (one) pins a CLI; /harnesses opens its tab.
	if tab, ok := TabFor(text); ok && tab != TabRoute && strings.HasPrefix(text, "/") && text != "/harness" && m.opt.Panel != nil {
		m.cin.SetValue("")
		return m.openPanel(tab)
	}
	if name, arg, _ := strings.Cut(text, " "); name == "/update" && m.opt.Panel != nil {
		m.cin.SetValue("")
		return m.runUpdate(strings.TrimSpace(arg))
	}
	if name, arg, _ := strings.Cut(text, " "); name == "/verify" {
		m.cin.SetValue("")
		m.verify, m.discovered = evidence.Verification{}, nil
		preset, fix := strings.CutPrefix(arg, "fix ")
		v := evidence.Verification{Preset: preset, Fix: fix}
		switch {
		case !m.opt.RunHere:
			m.notice = "Use /verify in chat (plain afk)."
		case arg == "off":
			m.notice = "Verification off."
		case v.Command() == "":
			m.notice = "Choose /verify go, python, rust or npm. Add fix before the suite for one repair turn."
		case m.opt.CanVerify != nil && !m.opt.CanVerify():
			m.notice = "Verification needs a trusted Git project. Review Trusted folders in /config before using /verify."
		default:
			m.verify = v
			m.notice = "Only run trusted code. Tests run as you in a copy. Type the task or /verify off."
			if fix {
				m.notice = "One extra agent turn allowed on repeated failure in edits mode. Tests run as you. /verify off cancels."
			}
		}
		return nil
	}
	if text == "/continue" {
		m.cin.SetValue("")
		return m.openContinuation()
	}
	if text == "/memory" {
		m.cin.SetValue("")
		return m.openMemory()
	}
	if text == "/project" {
		m.cin.SetValue("")
		if m.opt.RunHere && m.opt.Project != nil {
			m.openProject()
		} else {
			m.notice = "Open /project in chat (plain afk)."
		}
		return nil
	}
	if text == "/recheck" {
		m.cin.SetValue("")
		if !m.canRecheck() {
			m.notice = "Recheck needs a previous answer on this route. /clear removes pins."
			return nil
		}
		m.cin.SetValue(m.opt.RecheckDraft)
		m.cin.CursorEnd()
		m.notice = "Draft only · edit it, Enter to send or Esc to clear. Current permissions still apply."
		return nil
	}
	if text == "/help" {
		m.cin.SetValue("")
		m.help, m.example = true, 0
		return nil
	}
	if text == "/exit" || text == "/quit" {
		return m.finish(Decision{Cancelled: true, Exit: true})
	}
	if strings.HasPrefix(text, "/") {
		m.notice = m.command(text)
		m.cin.SetValue("")
		if text == "/why" || text == "/evidence" || text == "/context" {
			return nil
		}
		if m.openLast {
			m.openLast = false
			m.cin.Blur()
			which := m.openWhich
			m.openWhich = ""
			return m.finish(Decision{Open: true, OpenWhich: which})
		}
		if m.listSessions {
			m.listSessions = false
			m.cin.Blur()
			return m.finish(Decision{Cancelled: true, Sessions: true})
		}
		if m.switchTo != "" || m.rollover {
			m.cin.Blur()
			return m.finish(Decision{Cancelled: true})
		}
		if m.second {
			m.second = false
			m.cin.Blur()
			return m.finish(Decision{Cancelled: true, Second: true, SecondTo: m.secondTo})
		}
		// The command may have changed a pin or the conversation: route
		// the preview again, so the lines under the input say where the
		// next task goes now.
		return m.previewCmd()
	}
	if m.opt.Handoff != nil && (!here || text == "") {
		// The route card opens a CLI without the note: the note goes
		// only with a task run here.
		m.notice = "a handoff note to " + m.opt.Handoff.To + " waits: type the task and press ↵ to send it with the note, or /new to drop it"
		if m.opt.Handoff.Rollover {
			m.notice = "a note for a fresh " + m.opt.Handoff.To + " session waits: type the task and press ↵ to start it, or /new to drop it"
		}
		return nil
	}
	if m.verify.Preset != "" && (!here || text == "") {
		m.notice = "Type the task and press Enter, or /verify off to cancel."
		return nil
	}
	if k := taskKinds[m.taskIdx]; k != "auto" {
		m.opt.Flags.Task = k
	}
	m.cin.Blur()
	m.card.Prompt = text
	if here && text != "" {
		return m.finish(Decision{RunHere: true, Verify: m.verify, Discovered: m.discovered})
	}
	return m.reroute()
}

// dropNote drops the waiting handoff note and puts back the pins /switch
// moved, so a pin typed after this is the one that holds.
func (m *Model) dropNote() {
	if h := m.opt.Handoff; h != nil {
		m.opt.Flags.Harness, m.opt.Flags.Model = h.PinHarness, h.PinModel
	}
	m.opt.Handoff = nil
}

// switchCmd is /switch [--summary] <cli>: move the open conversation to
// another CLI with a handoff note. The composer ends, AFK writes and shows
// the note, and the next task goes there after it.
func (m *Model) switchCmd(arg string) string {
	summary := false
	var cli string
	for _, w := range strings.Fields(arg) {
		switch {
		case w == "--summary":
			summary = true
		case strings.HasPrefix(w, "-"):
			return "/switch [--summary] <cli>: --summary is the only flag"
		case cli == "":
			cli = w
		default:
			return "/switch takes one CLI: /switch <cli>"
		}
	}
	cv := m.opt.Conversation
	switch {
	case !m.opt.RunHere:
		return "/switch moves a conversation run here, and none is"
	case cv == nil:
		return "no conversation to move: /harness <cli> sends the next task there"
	case cli == "":
		return "switch to which CLI? /switch <cli>, with --summary to ask " + cv.Harness + " for a summary first"
	case cli == cv.Harness && m.opt.Handoff != nil:
		m.dropHandoff = true
		m.dropNote()
		return "handoff dropped: the conversation stays with " + cli
	case cli == cv.Harness:
		return "the conversation is already with " + cli
	}
	m.switchTo, m.switchSummary = cli, summary
	return ""
}

func (m *Model) canRecheck() bool {
	cv := m.conversation()
	f := m.opt.Flags
	if cv == nil || cv.Reroute || m.fresh || m.opt.RecheckDraft == "" || (f.Harness != "" && f.Harness != cv.Harness) {
		return false
	}
	if f.Model == "" {
		return true
	}
	if m.pinned != nil && m.previewFor == m.previewFlags() && m.pinned.Choice.Harness != "" {
		on := cv.Route
		on.Harness = cv.Harness
		return m.pinned.Choice.SameLaunch(on)
	}
	return f.Model == cv.Route.Model
}

// command applies a slash command and returns a notice for an unknown one.
func (m *Model) command(text string) string {
	name, arg, _ := strings.Cut(strings.TrimPrefix(text, "/"), " ")
	arg = strings.TrimSpace(arg)
	f := &m.opt.Flags
	if h := m.opt.Handoff; h != nil && h.Endpoint != nil {
		if name == "route" || (name == "harness" && arg != "" && arg != h.To) || (name == "model" && arg != "" && arg != h.PinModel && arg != h.Model) {
			return "Your next message stays with " + h.To + " / " + h.Model + ". Use /new to drop the note before changing agents or models."
		}
	}
	var dst *string
	switch name {
	case "harness":
		dst = &f.Harness
	case "model":
		dst = &f.Model
	case "effort":
		dst = &f.Effort
	case "prefer":
		if arg != "" && arg != "balanced" && arg != "cheap" && arg != "best" {
			return "prefer is balanced, cheap or best"
		}
		dst = &f.Prefer
	case "mode":
		// The permission mode for turns run here and CLIs opened from
		// here. yolo stays a deliberate y y on the route card.
		switch arg {
		case "":
			f.Perm = ""
			return "mode: back to your configured default"
		case "read-only", "ask", "edits", "auto":
			f.Perm = arg
			return "mode: " + arg + " for the rest of this AFK session"
		}
		return "mode is read-only, ask, edits or auto (yolo: y y on the route card)"
	case "rate":
		if m.opt.Rate == nil {
			return "nothing to rate yet"
		}
		o, ok := Ratings[arg]
		if !ok {
			for _, v := range Ratings {
				if v == arg {
					o, ok = v, true
				}
			}
		}
		if !ok {
			return "rate the last run: /rate 1 (solved), 2 (partly) or 3 (wrong pick)"
		}
		return m.opt.Rate(o)
	case "sessions":
		if !m.opt.RunHere {
			return "afk sessions lists them"
		}
		m.listSessions = true
		return ""
	case "open":
		if arg != "" {
			if !m.opt.RunHere {
				return "afk attach " + arg + " opens it"
			}
			m.openWhich, m.openLast = arg, true
			return ""
		}
		if m.opt.CanOpen == nil {
			return "nothing to open yet: run a task first"
		}
		if why := m.opt.CanOpen(); why != "" {
			return why
		}
		m.openLast = true
		return ""
	case "switch":
		return m.switchCmd(arg)
	case "checkpoint":
		if arg != "" {
			return "use /checkpoint without arguments"
		}
		if m.opt.Checkpoint == nil || m.conversation() == nil {
			return "start a conversation before saving a checkpoint"
		}
		return m.opt.Checkpoint()
	case "why":
		if !m.opt.RunHere || m.opt.LastWhy == "" {
			return "No answer to explain yet. Send a task here first."
		}
		return m.opt.LastWhy
	case "evidence":
		if !m.opt.RunHere || m.opt.LastEvidence == "" {
			return "No answer to inspect yet. Send a task here first."
		}
		if m.canRecheck() {
			return m.opt.LastEvidence + " · /recheck drafts a follow-up"
		}
		return m.opt.LastEvidence
	case "context":
		return m.contextCmd()
	case "rollover":
		cv := m.conversation()
		switch {
		case cv == nil:
			return "no conversation to roll over: a task run here starts one"
		case m.opt.Handoff != nil:
			return "a handoff note is already waiting for the next task: /new drops it"
		}
		m.rollover = true
		return ""
	case "second":
		switch {
		case !m.opt.RunHere || m.opt.CanSecond == nil:
			return "/second reviews an answer given here, and there is none yet"
		case len(strings.Fields(arg)) > 1:
			return "/second takes at most one CLI: /second [cli]"
		}
		if why := m.opt.CanSecond(); why != "" {
			return why
		}
		m.second, m.secondTo = true, strings.TrimSpace(arg)
		return ""
	case "new":
		if m.opt.RunHere && m.opt.Project != nil {
			m.project.info = m.opt.Project(false)
			m.refreshMemoryHint()
		}
		m.verify, m.discovered = evidence.Verification{}, nil
		if m.opt.Handoff != nil {
			to := m.opt.Handoff.To
			m.dropNote()
			m.opt.Conversation, m.fresh = nil, true
			return "handoff to " + to + " dropped: the next task is routed afresh"
		}
		if m.opt.Conversation == nil {
			return "no conversation to leave: the next task starts one"
		}
		m.opt.Conversation, m.fresh = nil, true
		return "new conversation: the next task is routed afresh"
	case "route":
		cv := m.opt.Conversation
		if cv == nil {
			return "no conversation to stay in: the next task is routed as always"
		}
		next := *cv
		next.Reroute = true
		m.opt.Conversation = &next
		return "the next task is routed again (it stays here only if " + cv.Harness + " is picked)"
	case "clear":
		m.verify, m.discovered = evidence.Verification{}, nil
		f.Harness, f.Model, f.Effort, f.Prefer = "", "", "", ""
		return ""
	default:
		return "unknown command /" + name + ": type / to see them all"
	}
	*dst = arg // an empty argument unpins it
	return ""
}

// enterHelp is the shortcut line for enter.
func (m *Model) enterHelp() line {
	t := m.theme
	if m.opt.RunHere {
		return line{sg(t.Key, "  ↵"), sg(t.Dim, " route the task and run it here  "), sg(t.Key, "ctrl+o"), sg(t.Dim, " route card: pick the route, open the CLI  "), sg(t.Key, "/rate"), sg(t.Dim, " the last run  "), sg(t.Key, "/open"), sg(t.Dim, " its session in the CLI")}
	}
	return line{sg(t.Key, "  ↵"), sg(t.Dim, " route the task (empty: open the CLI without one)")}
}

// composeLines is the composer under the header: the input bar, the
// status line and the hint line (or the shortcuts).
func (m *Model) composeLines() []line {
	t, w := m.theme, boxW(m.width)
	if m.memory.open {
		return m.memoryLines(w)
	}
	if m.project.open {
		return m.projectLines(w)
	}
	out := []line{nil}
	if !m.opt.RunHere && m.opt.Panel != nil && m.width >= compactBelow {
		// Keep the tab strip on the route picker.
		out = append(t.navLines(TabRoute, w, ""), nil)
	}
	out = append(out, m.inputBar(w))
	if menu := m.menuLines(w); menu != nil {
		// The menu takes the place of the status and hint lines.
		out = append(out, menu...)
		return append(out, m.commandHint(w))
	}
	if m.help && m.opt.RunHere && m.height > 0 && m.height < 16 {
		return append([]line{m.inputBar(w)}, m.guide(w, 1)...)
	}
	out = append(out, m.statusLine(w))
	if command := m.verify.Command(); command != "" {
		label := "Check only"
		if m.verify.Fix {
			label = "Check + 1 repair"
		}
		out = append(out, fitLine(line{sg(t.Key, "  "+label), sg(t.Dim, " · "+command+" · /verify off")}, w))
	}
	if m.opt.RunHere && !m.help && m.verify.Preset == "" && m.notice == "" && m.conversation() == nil && m.opt.Handoff == nil && len(m.project.info.Suites) > 0 && (m.height == 0 || m.height >= 6) {
		out = append(out, m.projectHint(w))
	}
	if m.memory.hint != "" && !m.help && m.verify.Preset == "" && m.notice == "" && m.conversation() == nil && m.opt.Handoff == nil && m.cin.Value() == "" && (m.height == 0 || m.height >= 8) {
		out = append(out, fitLine(line{sg(t.Key, "  ctrl+r"), sg(t.Dim, " continue · "+m.memory.hint), sg(t.Key, " · /memory")}, w))
	}
	if cl := m.convLine(); cl != nil {
		out = append(out, fitLine(cl, w))
	}
	if m.help && m.opt.RunHere {
		return append(out, m.guide(w, len(out))...)
	}
	if m.help {
		for _, l := range []line{
			m.enterHelp(),
			{sg(t.Key, "  tab"), sg(t.Dim, " task kind: "+strings.Join(taskKinds, ", "))},
			{sg(t.Key, "  /"), sg(t.Dim, " or "), sg(t.Key, "ctrl+p"), sg(t.Dim, " every command, with what it does  "), sg(t.Key, "/update"), sg(t.Dim, " the agent CLIs")},
			{sg(t.Key, "  /harness /model /effort /prefer"), sg(t.Dim, " pin a choice  "), sg(t.Key, "/clear"), sg(t.Dim, " unpin")},
			{sg(t.Key, "  /new"), sg(t.Dim, " a fresh conversation  "), sg(t.Key, "/route"), sg(t.Dim, " route the next task again  "), sg(t.Key, "/switch <cli>"), sg(t.Dim, " carry it on elsewhere")},
			{sg(t.Key, "  2-9"), sg(t.Dim, " open a tab (on an empty input)")},
			{sg(t.Key, "  esc"), sg(t.Dim, " clear the input  "), sg(t.Key, "ctrl+c"), sg(t.Dim, " twice, or "), sg(t.Key, "ctrl+d"), sg(t.Dim, ", exit")},
		} {
			out = append(out, fitLine(l, w))
		}
		return out
	}
	if m.opt.RunHere {
		keys := line{sg(t.Key, "  ↵"), sg(t.Dim, " run · "), sg(t.Key, "ctrl+o"), sg(t.Dim, " pick agent · ")}
		if w < 65 {
			keys = line{sg(t.Key, "  ↵"), sg(t.Dim, " run · ")}
		}
		a, ok := m.suggest(m.cin.Value())
		switch {
		case ok:
			keys = m.actionHint(a, w)
		case m.cin.Value() != "":
			keys = append(keys, sg(t.Key, "tab"), sg(t.Dim, " task · "), sg(t.Key, "esc"), sg(t.Dim, " clear"))
		case m.conversation() != nil:
			keys = append(keys, sg(t.Key, "/context"), sg(t.Dim, " · "), sg(t.Key, "/new"), sg(t.Dim, " · "), sg(t.Key, "?"), sg(t.Dim, " help"))
		default:
			keys = append(keys, sg(t.Key, "?"), sg(t.Dim, " examples & help · "), sg(t.Key, "/"), sg(t.Dim, " search"))
		}
		out = append(out, fitLine(keys, w))
		if m.cin.Value() == "" && m.notice == "" && m.verify.Preset == "" && m.opt.Handoff == nil && len(m.alerts) == 0 && (m.height == 0 || len(out) < m.height-1) {
			if hint := m.nextHint(); hint != "" && lenCells("  Try “"+hint+"” + Tab") <= w {
				out = append(out, line{sg(t.Dim, "  Try “"+hint+"” + "), sg(t.Key, "Tab")})
			}
		}
	} else {
		hint := line{sg(t.Dim, "  ")}
		hint = append(hint, sg(t.Key, "tab"), sg(t.Dim, " task · "), sg(t.Key, "/"), sg(t.Dim, " commands · "))
		if m.opt.Panel != nil {
			hint = append(hint, sg(t.Key, "2-9"), sg(t.Dim, " tabs · "))
		}
		hint = append(hint, sg(t.Key, "?"), sg(t.Dim, " shortcuts"))
		out = append(out, fitLine(hint, w))
	}
	rows, _ := m.alertLines(composeAlertIndent)
	out = append(out, rows...)
	if m.notice != "" {
		notice := m.cardNotice()
		// Long inspection results can push the input right off a
		// short terminal. Trade the usual hints for the prompt and
		// result, keeping permissions visible while editing a draft.
		if m.opt.RunHere && m.height > 0 && len(out)+len(notice) > m.height && len(rows) == 0 {
			out = []line{m.inputBar(w)}
			if m.cin.Value() != "" && m.height >= 3 {
				out = append(out, m.statusLine(w))
			}
			if room := m.height - len(out); room < len(notice) && room > 0 {
				notice = notice[:room]
				notice[room-1] = fitLine(append(notice[room-1], sg(t.Dim, "…")), w)
			} else if room <= 0 {
				return out
			}
		}
		out = append(out, notice...)
	}
	return out
}

func (m *Model) inputBar(w int) line {
	ph := composePlaceholder
	if m.conversation() != nil && m.opt.RunHere {
		ph = followPlaceholder
	}
	return m.editBar(w, m.cin, ph)
}

func (m *Model) editBar(w int, input textinput.Model, ph string) line {
	t := m.theme
	bar := lipgloss.NewStyle().Background(t.inbar)
	val := input.Value()
	l := line{sg(t.Accent, " › ")}
	if val == "" {
		l = append(l, sg(t.Accent, "▏"), sg(t.Dim, ph))
	} else {
		pos := min(input.Position(), len([]rune(val)))
		r := []rune(val)
		before, after := string(r[:pos]), string(r[pos:])
		// Keep the cursor in view: show the end of a long line.
		room := w - 5
		if lenCells(before)+1 > room {
			rb := []rune(before)
			for len(rb) > 0 && lenCells(string(rb))+2 > room {
				rb = rb[1:]
			}
			before = "…" + string(rb)
		}
		l = append(l, sg(t.Plain, before), sg(t.Accent, "▏"), sg(t.Plain, after))
	}
	return fitLine(l, w).pad(w, t.Plain).on(bar)
}

// convLine says where the next task run here goes when a conversation is
// open: on with it, or to a new one. Nil when there is none.
func (m *Model) convLine() line {
	t := m.theme
	if h := m.opt.Handoff; h != nil && h.Resume && m.opt.RunHere {
		return line{sg(t.Plain, "  ↳ Resume "+h.FromRun+" · "+h.To+" / "+h.Model), sg(t.Dim, " · type the next step · /new to cancel")}
	}
	if h := m.opt.Handoff; h != nil && m.opt.RunHere && h.Endpoint != nil && h.Automatic {
		label := h.To + " / " + h.Model
		if cv := m.conversation(); cv != nil && cv.Label != "" {
			label = cv.Label
		}
		return line{sg(t.Plain, "  ↳ Continuing with "+label), sg(t.Dim, " · /context for details")}
	}
	if h := m.opt.Handoff; h != nil && m.opt.RunHere && h.Rollover && !h.Automatic {
		return line{sg(t.Dim, "  ↳ "), sg(t.Plain, "fresh "+h.To+" session"), sg(t.Dim, " · the next task starts it after the note (edit it at "+h.Path+"; /new drops it)")}
	}
	if h := m.opt.Handoff; h != nil && m.opt.RunHere && !h.Automatic {
		return line{sg(t.Dim, "  ↳ "), sg(t.Plain, "handoff to "+h.To), sg(t.Dim, " · the next task goes there after the note (edit it at "+h.Path+"; /new drops it)")}
	}
	cv := m.conversation()
	if cv == nil {
		return nil
	}
	f := m.opt.Flags
	fresh := func(why string) line {
		return line{sg(t.Dim, "  ↳ "), sg(t.Plain, "new conversation"), sg(t.Dim, " · "+why)}
	}
	switch pin := f.Harness; {
	case pin != "" && pin != cv.Harness:
		return fresh("the next task goes to " + pin + ", as pinned")
	case cv.Reroute:
		return line{sg(t.Dim, "  ↳ routed again · stays with "+cv.Harness+" only if it is picked")}
	case f.Model != "":
		// A pinned model stays here when the route it runs on is
		// launched as the conversation's is: this CLI, on the same
		// sign-in, gateway or local engine. Otherwise it starts a
		// conversation where it runs. The preview routed with these
		// pins knows which.
		on := cv.Route
		on.Harness = cv.Harness
		native := !on.IsGateway() && !on.IsLocal()
		var to *engine.Route
		if m.pinned != nil && m.previewFor == m.previewFlags() && m.pinned.Choice.Harness != "" {
			to = &m.pinned.Choice
		}
		switch {
		case to == nil && pin == "":
			return line{sg(t.Dim, "  ↳ same conversation if "+cv.Harness+" serves "+f.Model+", else a new one")}
		case to == nil && !native:
			return line{sg(t.Dim, "  ↳ same conversation if "+f.Model+" runs "+on.HowLaunched()+", else a new one")}
		case to == nil:
			// The conversation's CLI and a model, both pinned, on a
			// conversation on the CLI's own sign-in: a route pinned
			// whole always runs there, so no preview is needed to say
			// it stays.
		case to.Harness != cv.Harness:
			return fresh(f.Model + " runs on " + to.Harness)
		case !to.SameLaunch(on):
			// Where it runs, and where the conversation is.
			return fresh(f.Model + " runs " + to.HowLaunched() + ", not " + on.HowLaunched())
		}
	}
	l := line{sg(t.Dim, "  ↳ "), sg(t.Plain, cv.Label), sg(t.Dim, " · same conversation · turn "+strconv.Itoa(cv.Turn))}
	l = append(l, sg(t.Dim, " · "+shortContextText(cv.Context)))
	if cv.Compactions > 0 {
		l = append(l, sg(t.Warn, fmt.Sprintf(" · compacted %d×", cv.Compactions)))
	}
	return l
}

// statusLine is the prefer mode, the task kind, any pinned choices, and
// every route's logo with what is left of its plan, as its CLI reported
// it ("usage unknown" when it hasn't).
func (m *Model) statusLine(w int) line {
	t := m.theme
	f := m.opt.Flags
	prefer := f.Prefer
	if prefer == "" && m.preview != nil {
		prefer = m.preview.Prefer
	}
	if prefer == "" {
		prefer = "balanced"
	}
	l := line{sg(t.Dim, "  "+prefer+" · "), sg(t.Plain, taskKinds[m.taskIdx])}
	if m.opt.RunHere && taskKinds[m.taskIdx] == "auto" && prefer == "balanced" {
		l = line{sg(t.Dim, "  Agents")}
	}
	if m.opt.RunHere && f.Perm != "" {
		l = append(l, sg(t.Key, " · "+f.Perm))
	}
	for _, p := range [][2]string{{"harness", f.Harness}, {"model", f.Model}, {"effort", f.Effort}} {
		if p[1] != "" {
			l = append(l, sg(t.Dim, " · "+p[0]+" "), sg(t.Accent, p[1]))
		}
	}
	l = append(l, sg(t.Plain, " "))
	if m.previewFailed {
		hint := " No preview · ctrl+g to check agents"
		if f.Model != "" || f.Harness != "" {
			hint = " Can't preview this choice · /clear to unpin"
		}
		return fitLine(line{sg(t.Warn, hint)}, w)
	}
	if m.preview == nil {
		return fitLine(append(l, sg(t.Dim, " checking routes…")), w)
	}
	rows, _ := m.preview.Rows()
	for _, r := range rows {
		l = append(l, sg(t.Plain, " "), t.logo(r))
		switch {
		case r.PoolHeadroomPct != nil:
			l = append(l, sg(t.style(t.headroom(r.PoolHeadroomPct)), " "+poolLeft(r)))
		case r.CostClass == "local":
			l = append(l, sg(t.OK, " local"))
		case r.CostClass == "free":
			l = append(l, sg(t.OK, " free"))
		default:
			l = append(l, sg(t.Dim, " "+poolLeft(r)))
		}
		l = append(l, sg(t.Plain, " "))
	}
	return fitLine(l, w)
}

// introPose is Esc during the startup animation.
func (m *Model) introPose() (Pose, line) {
	t := m.theme
	el := m.opt.Now().Sub(m.introStart)
	switch {
	case el < introWalk:
		step := (el / escStep) % 2
		p := Pose{Stand: true, X: -12 + int(el/introStepEach), Eyes: "right", Legs: "b", Bob: step == 1}
		if step == 1 {
			p.Legs = "a"
		}
		return p, line{sg(t.Dim, "Esc is heading to the hammock…")}
	case el < introYawn:
		return Pose{Stand: true, X: 6, Eyes: "closed", Mouth: "o"}, line{sg(t.Dim, "*yawn*")}
	case el < introHop:
		return Pose{Stand: true, X: 6, Eyes: "lidded", Hop: true}, line{sg(t.Dim, "*hup*")}
	}
	return Pose{Eyes: "closed", Z: min(3, int((el-introHop)/(250*time.Millisecond)))}, line{sg(t.Dim, "Esc is chilling")}
}

// composePose is Esc in the hammock while you type: asleep and swaying,
// or one eye open once there is text.
func (m *Model) composePose() (Pose, line) {
	t := m.theme
	if m.cin.Value() != "" {
		return Pose{Eyes: "peek"}, line{sg(t.Dim, "Esc opened one eye…")}
	}
	p := Pose{Eyes: "closed", Z: 3}
	if m.opt.Motion {
		now := m.opt.Now().Sub(m.introStart)
		p.Sway = int((now / swayEvery) % 2)
		p.Z = int((now / napZEvery) % 4)
		if now >= introHop && now < introHop+750*time.Millisecond {
			p.Z = min(3, int((now-introHop)/(250*time.Millisecond))) // the intro's z keeps counting up
		}
	}
	return p, line{sg(t.Dim, "Esc is chilling")}
}

type updateDoneMsg struct{ err error }

// runUpdate hands the terminal to `afk harness update` (or `afk update`
// for AFK itself), then comes back and checks the routes again.
func (m *Model) runUpdate(what string) tea.Cmd {
	var args []string
	switch what {
	case "", "all":
		args = []string{"harness", "update", "--all"}
	case "afk":
		args = []string{"update"}
	default:
		args = []string{"harness", "update", what}
	}
	argv := m.opt.Panel.Command(args...)
	if len(argv) == 0 {
		return nil
	}
	return execPaused(argv, false, false, func(err error) tea.Msg { return updateDoneMsg{err} })
}

// alertRows is one alert on as many rows as it needs. An alert is
// recorded as shown once it is drawn, so nothing of it is cut: not at
// the end of a row, and not in the middle of a word wider than one (the
// path of a notifier that failed).
func (t Theme) alertRows(a, indent string, w int) []line {
	var out []line
	lead := indent + "▲ "
	for _, part := range wrapAll(a, w-ansi.StringWidth(lead)) {
		// Never wider than the terminal, however narrow it is.
		out = append(out, fitLine(line{sg(t.Warn, lead+part)}, w))
		lead = indent + "  "
	}
	return out
}

// alertLines is the alerts as the composer or the route card draws them,
// and how many of them that is. A frame taller than the window loses its
// top rows, so only as many alerts are drawn as the window has rows for,
// from the first; a last row says how many are left. Those stay new.
func (m *Model) alertLines(indent string) (rows []line, drawn int) {
	t, w := m.theme, m.width
	// A row needs room for a character two cells wide after the mark, or
	// it is cut and the alert is not there to read.
	if len(m.alerts) == 0 || w < ansi.StringWidth(indent+"▲ ")+2 {
		return nil, 0
	}
	var per [][]line
	total := 0
	for _, a := range m.alerts {
		r := t.alertRows(a, indent, w)
		per, total = append(per, r), total+len(r)
	}
	room := m.height
	if m.notice != "" {
		room -= len(m.cardNotice()) - 1
		room--
	}
	if m.height <= 0 || total <= room {
		for _, r := range per {
			rows = append(rows, r...)
		}
		return rows, len(per)
	}
	// The rows that say how many are left out, which need room too.
	more := func(left int) []line {
		text := fmt.Sprintf("%d more alerts: a taller window shows them", left)
		if left == 1 {
			text = "1 more alert: a taller window shows it"
		}
		return t.alertRows(text, indent, w)
	}
	for drawn < len(per) {
		need := len(rows) + len(per[drawn])
		if left := len(per) - drawn - 1; left > 0 {
			need += len(more(left))
		}
		if need > room {
			break
		}
		rows = append(rows, per[drawn]...)
		drawn++
	}
	if tail := more(len(per) - drawn); len(rows)+len(tail) <= room {
		rows = append(rows, tail...)
	}
	return rows, drawn
}
