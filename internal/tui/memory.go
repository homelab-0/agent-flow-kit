package tui

import (
	"fmt"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/project"
)

type memoryPanel struct {
	continuing                     bool
	route                          string
	store                          project.Memory
	open, confirm, loading, failed bool
	generation                     uint64
	hint, edit, message            string
	scroll, limit                  int
	view                           project.Recall
	input                          textinput.Model
}

func (m *Model) refreshMemoryHint() {
	m.memory.hint = ""
	if store := m.memoryStore(); store != nil {
		m.memory.hint = store.Hint()
	}
}

func (m *Model) memoryStore() *project.Memory {
	if !m.opt.RunHere || m.opt.Memory == nil {
		return nil
	}
	return m.opt.Memory()
}

// A git init in a subfolder can change the checkout without changing cwd.
func (m *Model) sameMemory() bool {
	now := m.memoryStore()
	old := m.memory.store
	if now != nil && now.Dir == old.Dir && now.Root == old.Root && now.State == old.State {
		return true
	}
	m.memory = memoryPanel{generation: m.memory.generation}
	m.notice = "Project changed. Reopen /memory."
	return false
}

type memoryResult struct {
	generation uint64
	view       project.Recall
	hint       string
	err        error
}

func (m *Model) openMemory() tea.Cmd {
	m.help = false
	current := m.memoryStore()
	if current == nil {
		m.notice = "Use /memory in chat inside a Git project."
		return nil
	}
	store := *current
	store.Trusted = m.opt.CanVerify != nil && m.opt.CanVerify()
	generation := m.memory.generation + 1
	m.memory = memoryPanel{store: store, open: true, loading: true, generation: generation, hint: m.memory.hint}
	return func() tea.Msg {
		view, err := store.Recall()
		return memoryResult{generation: generation, view: view, err: err, hint: view.Hint}
	}
}

func (p memoryPanel) note() string {
	if p.edit == "decision" {
		return p.view.Decision
	}
	return p.view.Next
}

func (m *Model) changeMemory(field, old, value string) tea.Cmd {
	if !m.sameMemory() {
		return nil
	}
	if err := m.memory.store.Edit(field, old, value); err != nil {
		m.memory.message = "Could not save. Check the note or reopen /memory."
		return nil
	}
	return m.openMemory()
}

func (m *Model) memoryKey(k tea.KeyPressMsg) tea.Cmd {
	p := &m.memory
	key := k.String()
	p.message = ""
	switch {
	case p.confirm:
		p.confirm = false
		if key == "y" && m.projectRoom() {
			return m.changeMemory("forget", "", "")
		}
	case p.edit != "":
		switch key {
		case "esc", "ctrl+c":
			p.edit = ""
		case "enter":
			if m.projectRoom() {
				return m.changeMemory(p.edit, p.note(), p.input.Value())
			}
		default:
			// Only direct edits and bracketed pastes enter this private input.
			// A delayed clipboard command could outlive the editor.
			p.input, _ = p.input.Update(k)
		}
	case key == "esc" || key == "ctrl+c":
		p.open = false
	case !m.projectRoom() || p.loading:
		return nil
	case p.failed:
		if key == "x" {
			p.confirm = true
		}
	case p.continuing && (key == "enter" || key == "c"):
		if !p.view.Off && p.hint != "" {
			m.draftMemory()
		}
	case p.continuing && key == "t" && m.opt.Project != nil && !p.view.Off && p.hint != "":
		if !m.sameMemory() {
			return nil
		}
		p.open = false
		m.openProject()
		for i, suite := range m.project.info.Suites {
			if suite.Preset == p.view.CheckPreset && suite.Blocked == "" {
				m.project.selected = i
				break
			}
		}
		return nil
	case p.continuing && key == "ctrl+g" && m.opt.Panel != nil:
		p.open = false
		return m.openPanel(TabHarnesses)
	case p.continuing && key == "m":
		return m.openMemory()
	case p.continuing && key != "up" && key != "down":
		return nil
	case p.view.Off:
		if key == "e" {
			return m.changeMemory("enable", "", "")
		}
	default:
		switch key {
		case "down":
			p.scroll = min(p.limit, p.scroll+1)
		case "up":
			p.scroll = max(0, p.scroll-1)
		case "x":
			p.confirm = true
		case "n", "d":
			p.edit = "next"
			if key == "d" {
				p.edit = "decision"
			}
			p.input = textinput.New()
			p.input.CharLimit = project.NoteLimit
			p.input.SetValue(p.note())
			p.input.CursorEnd()
			p.input.Focus()
		case "c":
			m.draftMemory()
		}
	}
	return nil
}

func (m *Model) memoryLines(w int) []line {
	p, t := &m.memory, m.theme
	title := "  Project memory"
	if p.continuing {
		title = "  Continue work"
	}
	out := []line{fitLine(line{sg(t.Bold, title), sg(t.Dim, " · local")}, w)}
	var body, keys []line
	add := func(s string) {
		for _, part := range wrapAll(s, max(1, w-2)) {
			body = append(body, fitLine(line{sg(t.Plain, "  "+part)}, w))
		}
	}
	key := func(s string) { keys = append(keys, fitLine(line{sg(t.Key, "  "+s)}, w)) }
	switch {
	case !m.projectRoom():
		key("Enlarge terminal · Esc back")
	case p.confirm:
		add("Erase notes and history here and turn memory off? Runs and checkpoints stay.")
		key("y erase and disable · Esc cancel")
	case p.edit != "":
		add(fmt.Sprintf("Edit %s · %d/%d", p.edit, len([]rune(p.input.Value())), project.NoteLimit))
		body = append(body, m.editBar(w, p.input, "Blank clears this note"))
		add("Avoid secrets. Saved locally.")
		key("Enter save · Esc cancel")
	case p.loading:
		add("Loading project history…")
		key("Esc back")
	case p.failed:
		add("Memory unreadable or conflicting. Recording paused.")
		key("x erase & disable · Esc back")
	case p.continuing:
		switch {
		case p.view.Off:
			add("Memory is off for this checkout.")
		case p.hint == "":
			add("No activity here yet. Save a next step in project memory or start a task.")
		default:
			add(p.route)
			for _, s := range p.view.Recap {
				add(s)
			}
			if command := m.verify.Command(); command != "" {
				label := "Queued check"
				if m.verify.Fix {
					label += " + one repair"
				}
				add(label + " · " + command)
			}
			add("Draft · " + p.view.Draft())
			if m.opt.Project != nil {
				key("Enter edit draft · t tests · ↑↓")
			} else {
				key("Enter edit draft · ↑↓ scroll")
			}
		}
		key("m project memory · Esc back")
	case p.view.Off:
		add("Memory is off for this checkout.")
		key("e enable · Esc back")
	default:
		if p.view.Next != "" {
			add("Next · " + p.view.Next)
		}
		if p.view.Decision != "" {
			add("Decision · " + p.view.Decision)
		}
		if p.view.Suggestion != "" {
			add("Suggested · " + p.view.Suggestion)
		}
		for _, s := range p.view.Lines {
			add(s)
		}
		if len(p.view.Lines) == 0 {
			add("Save a decision or next step. AFK remembers recent chat turns and checks here.")
		}
		key("n next step · d decision · c draft")
		key("x forget & disable · Esc back")
	}
	if p.message != "" {
		keys = append([]line{fitLine(line{sg(t.Warn, "  "+p.message)}, w)}, keys...)
	}
	rows := len(body)
	if m.height > 0 {
		rows = min(rows, max(0, m.height-1-len(keys)))
	}
	start := 0
	if p.edit == "" && !p.confirm {
		p.limit = len(body) - rows
		start = min(p.scroll, p.limit)
		if p.limit > 0 {
			out[0] = fitLine(append(out[0], sg(t.Key, fmt.Sprintf(" · ↑↓ %d/%d", start+1, p.limit+1))), w)
		}
	}
	out = append(out, body[start:start+rows]...)
	return append(out, keys...)
}
