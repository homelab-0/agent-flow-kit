package tui

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// RunModel is a turn running inside AFK: the notes so far (a failover, a
// stricter permission mode), what the CLI is doing (its last steps and the
// end of the answer as it is written), and a line saying which route is
// working and for how long. esc or ctrl+c stops the turn, never AFK. Its
// last frame is empty: the caller prints what the turn left behind.
type RunModel struct {
	theme  Theme
	motion bool
	now    func() time.Time
	work   func(ctx context.Context, ev func(RunEvent))

	ctx     context.Context
	cancel  context.CancelFunc
	events  chan RunEvent
	started time.Time
	spin    int
	label   string
	phase   string
	notes   []string
	// said are the notes the turn gave, kept as they are given: the
	// transcript gets every one of them, whatever the frame had time for.
	mu   sync.Mutex
	said []string
	// begun is set by whoever takes the turn's work first: the program,
	// to run it, or a caller whose program ended without running it.
	begun atomic.Bool
	// log is what the CLI has done in this attempt.
	log    session.Log
	width  int
	height int
	done   bool
	// Stopped: the person stopped the turn.
	Stopped bool
	// Status, when set, is what to write to the terminal when the turn
	// moves to a route ("" for nothing): AFK's state for a terminal that
	// shows it (progstat). It goes out through the program, which owns
	// the screen while the turn runs.
	Status func(label string) string
}

// RunEvent is news from a running turn: a note for the person, the route
// now at work, or something the CLI did.
type RunEvent struct {
	Note  string
	Label string
	// Reset: another attempt is starting, so what the last one showed is
	// dropped.
	Reset bool
	// Event is something the CLI did in the turn.
	Event *session.Event
}

// What a running turn shows of the CLI's work: its latest steps, and the
// last lines of the answer so far.
const (
	liveSteps = 5
	liveLines = 8
	// liveTail is how much of the end of the answer is looked at for
	// those lines.
	liveTail = 4096
)

type (
	runEventMsg struct {
		ev RunEvent
		ok bool
	}
	runDoneMsg struct{}
)

// NewRun builds the program for one turn. work runs the turn and reports
// through ev; it must return soon after ctx is cancelled.
func NewRun(dark, motion bool, work func(ctx context.Context, ev func(RunEvent))) *RunModel {
	ctx, cancel := context.WithCancel(context.Background())
	return &RunModel{theme: NewTheme(dark), motion: motion, now: time.Now, work: work,
		ctx: ctx, cancel: cancel, events: make(chan RunEvent, 256)}
}

// Cancel stops the turn's work, for a caller whose program ended early.
func (m *RunModel) Cancel() { m.cancel() }

// Abandon keeps the turn's work from starting, for a caller whose program
// has ended. It reports whether the work had not started, and so never
// will: a program that could not start (no terminal to open) never ran it.
func (m *RunModel) Abandon() bool { return m.begun.CompareAndSwap(false, true) }

// Notes are the notes the turn gave, in order.
func (m *RunModel) Notes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.said...)
}

// report takes news from the turn's work for the frame. What the CLI did
// is dropped when the frame is behind (a CLI can print faster than a
// terminal draws, and the turn is never held up for the frame). AFK's own
// news is not: a note is kept for the transcript at once, and a note or a
// new attempt waits for room, unless the turn is being stopped.
func (m *RunModel) report(e RunEvent) {
	if n := strings.TrimSpace(e.Note); n != "" {
		m.mu.Lock()
		m.said = append(m.said, n)
		m.mu.Unlock()
	}
	if e.Event != nil && e.Note == "" && !e.Reset && e.Label == "" {
		select {
		case m.events <- e:
		default:
		}
		return
	}
	select {
	case m.events <- e:
	case <-m.ctx.Done():
		select {
		case m.events <- e:
		default:
		}
	}
}

func (m *RunModel) Init() tea.Cmd {
	m.started = m.now()
	work, ctx, ch := m.work, m.ctx, m.events
	run := func() tea.Msg {
		if m.begun.CompareAndSwap(false, true) {
			work(ctx, m.report)
		}
		close(ch)
		return nil
	}
	return tea.Batch(run, m.listen(), tea.RequestBackgroundColor, m.tick())
}

// Silent CLIs still need an elapsed clock with animation disabled.
func (m *RunModel) tick() tea.Cmd {
	if m.motion {
		return spinTick()
	}
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return spinMsg{} })
}

func (m *RunModel) listen() tea.Cmd {
	ch := m.events
	return func() tea.Msg {
		e, ok := <-ch
		if !ok {
			return runDoneMsg{}
		}
		return runEventMsg{e, true}
	}
}

func (m *RunModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.theme = NewTheme(msg.IsDark())
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case spinMsg:
		m.spin++
		if !m.done {
			return m, m.tick()
		}
	case runEventMsg:
		if n := strings.TrimSpace(msg.ev.Note); n != "" {
			m.notes = append(m.notes, n)
		}
		var raw tea.Cmd
		if msg.ev.Label != "" {
			m.label = msg.ev.Label
			if m.Status != nil {
				if seq := m.Status(msg.ev.Label); seq != "" {
					raw = tea.Raw(seq)
				}
			}
		}
		if msg.ev.Reset {
			m.log.Reset()
			m.phase = ""
		}
		if msg.ev.Event != nil {
			m.log.Add(*msg.ev.Event)
			m.observe(*msg.ev.Event)
		}
		if raw != nil {
			return m, tea.Batch(m.listen(), raw)
		}
		return m, m.listen()
	case runDoneMsg:
		m.done = true
		m.cancel()
		return m, tea.Quit
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc", "ctrl+c":
			// Stop the turn; the program ends when the work returns.
			m.Stopped = true
			m.cancel()
		}
	}
	return m, nil
}

func (m *RunModel) View() tea.View { return tea.NewView(m.Render()) }

// Only advance on reported activity. Usage and context updates do
// not tell us what the agent is doing.
func (m *RunModel) observe(e session.Event) {
	switch e.Kind {
	case session.Text:
		m.phase = "Answering"
	case session.Done:
		m.phase = "Finishing"
	case session.Tool, session.File, session.Failed:
		m.phase = ""
		if s := e.Step; s != nil && s.Status == session.StepStarted {
			switch {
			case s.FileRead():
				m.phase = "Reading"
			case s.Command() != "":
				m.phase = "Running command"
			case s.Op != "":
				m.phase = "Editing"
			default:
				m.phase = "Using tool"
			}
		}
	}
}

// Render is the running frame; empty once the turn is over.
func (m *RunModel) Render() string {
	if m.done {
		return ""
	}
	t := m.theme
	var out []line
	w := m.width
	if w <= 0 {
		w = 80
	}
	for _, n := range m.notes {
		for _, s := range wrapAll(n, max(12, w-3)) {
			out = append(out, line{sg(t.Dim, "  "+s)})
		}
	}
	out = append(out, t.stepLines(m.log, liveSteps, w)...)
	if tail := answerTail(m.log.Text(), liveLines, w-3); len(tail) > 0 {
		out = append(out, nil)
		for _, l := range tail {
			out = append(out, line{sg(t.Plain, "  "+l)})
		}
		out = append(out, nil)
	}
	glyph := "·"
	if m.motion {
		glyph = spinFrames[m.spin%len(spinFrames)]
	}
	what, detail := "Routing", ""
	if m.label != "" {
		what, detail = "Running", m.label
		if m.phase != "" {
			what = m.phase
		}
		if n := len(m.log.Steps) + m.log.More; n > 0 {
			detail += " · " + plural(n, "step", "steps")
		}
	}
	if m.Stopped {
		what = "Stopping"
	}
	l := line{sg(t.Accent, " "+glyph+" "), sg(t.Bold, what)}
	tail := line{sg(t.Dim, " · "+duration(m.now().Sub(m.started)))}
	if !m.Stopped {
		tail = append(tail, sg(t.Dim, "   "), sg(t.Key, "esc"), sg(t.Dim, " stop"))
	}
	// Shrink the route before the activity. Keep the stop key visible.
	if what == "Running" && l.width()+2+lenCells(detail)+tail.width() >= w {
		l = line{sg(t.Accent, " "+glyph)}
	}
	if !m.Stopped && l.width()+tail.width() >= w {
		tail = line{sg(t.Key, " esc stop")}
		if l.width()+tail.width() >= w {
			l = fitLine(l, max(0, w-1-tail.width()))
		}
	}
	if room := w - 1 - l.width() - tail.width() - 2; detail != "" && room > 0 {
		l = append(l, sg(t.Dim, "  "+truncate(detail, room)))
	}
	l = append(l, tail...)
	// The live turn owns the animation. Keep the answer and the stop
	// key visible even on short terminals and when output grows.
	if m.motion && w >= compactBelow && m.height >= max(14, len(out)+8) {
		pose, caption := m.workingPose()
		scene := t.escLines(Sprite(pose))
		status := line{sg(t.Accent, glyph+" "), sg(t.Bold, what), sg(t.Dim, " · "+duration(m.now().Sub(m.started)))}
		if !m.Stopped {
			status = append(status, sg(t.Key, "   esc"), sg(t.Dim, " stop"))
		}
		for i, row := range scene {
			row = append(row, sg(t.Dim, "   "))
			switch i {
			case 1:
				row = append(row, status...)
			case 2:
				row = append(row, sg(t.Plain, detail))
			case 4:
				row = append(row, sg(t.Dim, caption))
			}
			out = append(out, fitLine(row, w-1))
		}
		return join(out)
	}
	if m.height > 0 && len(out) >= m.height {
		out = out[len(out)-m.height+1:]
	}
	for i, row := range out {
		out[i] = fitLine(row, w-1)
	}
	return join(append(out, fitLine(l, w-1)))
}

// stepLines are the last n steps of a turn, one a line, with a count of
// the ones before them.
func (t Theme) stepLines(log session.Log, n, w int) []line {
	steps := log.Steps
	var out []line
	if earlier := len(steps) - n + log.More; len(steps) > n {
		steps = steps[len(steps)-n:]
		out = append(out, line{sg(t.Dim, "  …"+plural(earlier, "earlier step", "earlier steps"))})
	}
	for _, s := range steps {
		st := t.Dim
		if s.Status == session.StepFailed {
			st = t.Warn
		}
		// One cell short of the edge: a line that fills the last column
		// wraps its end onto a line of its own in some terminals.
		out = append(out, line{sg(st, "  "+truncate(stepText(s), max(w-3, 8)))})
	}
	return out
}

// stepText is a step on one line, safe to draw: what it names comes from
// the model, so no control characters, and none of the characters that
// change the direction text is drawn in (a command must read as it runs).
func stepText(s session.Step) string { return safeLine(s.Line()) }

func safeLine(text string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u061c', '\u200e', '\u200f', '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', '\u2066', '\u2067', '\u2068', '\u2069':
			return -1
		}
		return r
	}, oneLine(CleanOutput(text)))
}

// StepsText is what a finished turn did, for the transcript: every step
// up to most, one a line, then a count of the rest. "" when it did nothing
// AFK was told about.
func (t Theme) StepsText(log session.Log, most, width int) string {
	steps := log.Steps
	rest := log.More
	if len(steps) > most {
		rest += len(steps) - most
		steps = steps[:most]
	}
	if width <= 0 {
		width = 80
	}
	var out []line
	for _, s := range steps {
		// A step the turn ended on never finished.
		if s.Status == session.StepStarted {
			s.Status = ""
		}
		st := t.Dim
		if s.Status == session.StepFailed {
			st = t.Warn
		}
		for _, l := range wrapStep(stepText(s), width) {
			out = append(out, line{sg(st, l)})
		}
	}
	if rest > 0 {
		out = append(out, line{sg(t.Dim, "  …and "+plural(rest, "more step", "more steps"))})
	}
	if len(out) == 0 {
		return ""
	}
	return join(out)
}

// stepWrapLines is how many lines a long step (a shell command, say) may
// take in the transcript before it is cut.
const stepWrapLines = 6

// wrapStep lays a step out for the transcript: in full where it fits in
// stepWrapLines, wrapped at spaces where it can and indented under its
// first line, and never in the terminal's last column.
func wrapStep(text string, width int) []string {
	w := max(width-3, 8)
	if ansi.StringWidth(text) <= w {
		return []string{"  " + text}
	}
	// Continuation lines sit two cells further in.
	wrapped := strings.Split(ansi.Wrap(text, w-2, ""), "\n")
	if first := wrapped[0]; ansi.StringWidth(first) > w-2 {
		wrapped[0] = truncate(first, w-2)
	}
	cut := len(wrapped) > stepWrapLines
	if cut {
		wrapped = wrapped[:stepWrapLines]
	}
	out := make([]string, len(wrapped))
	for i, l := range wrapped {
		l = strings.TrimRight(l, " ")
		if cut && i == len(wrapped)-1 {
			l = truncate(l+" …", w-2)
		}
		if i == 0 {
			out[i] = "  " + l
		} else {
			out[i] = "    " + l
		}
	}
	return out
}

// answerTail is the last n lines of an answer still being written, each
// cut to fit w cells.
func answerTail(text string, n, w int) []string {
	if len(text) > liveTail {
		text = text[len(text)-liveTail:]
		// Start at a line, or at least at a whole character.
		if i := strings.IndexByte(text, '\n'); i >= 0 && i < len(text)-1 {
			text = text[i+1:]
		} else {
			text = strings.ToValidUTF8(text, "")
		}
	}
	text = strings.TrimRight(CleanOutput(text), "\n ")
	if text == "" || w < 8 {
		return nil
	}
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.ReplaceAll(l, "\t", "    ")
		out = append(out, strings.Split(ansi.Hardwrap(l, w, true), "\n")...)
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// PromptText is a sent prompt as the transcript shows it.
func (t Theme) PromptText(prompt string, width int) string {
	return t.promptLine(prompt, width).render()
}

// NoteText is a dim line in the transcript.
func (t Theme) NoteText(s string) string { return line{sg(t.Dim, "  "+s)}.render() }

// WarnText is a warning line in the transcript.
func (t Theme) WarnText(s string) string { return line{sg(t.Warn, "  "+s)}.render() }

// ReceiptText is the receipt line of a turn.
func (t Theme) ReceiptText(r Receipt) string { return t.ReceiptLine(r).render() }

// RouteLabel is a route in a few words: "codex / gpt-6.1-sol · medium".
func RouteLabel(r engine.Route) string {
	s := routeName(r)
	if r.Model != "" {
		s += " / " + r.Model
	}
	if r.Effort != "" {
		s += " · " + r.Effort
	}
	return s
}

// CleanOutput makes a CLI's answer safe to print: control characters other
// than newline and tab are dropped, so an answer can't drive the terminal.
func CleanOutput(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}
