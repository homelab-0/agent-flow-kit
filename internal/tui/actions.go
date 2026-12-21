package tui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The slash menu searches prefixes. The ordinary prompt only suggests
// exact phrases, and only Tab accepts a suggestion.
var actions = []struct {
	name, value, description string
	terms                    []string
}{
	{"help", "", "Try an example", []string{"getting started", "first task", "show examples", "how do i get started"}},
	{"why", "", "Explain the last agent choice", []string{"why this agent", "why this model", "why did afk pick this agent", "which agent answered"}},
	{"new", "", "Start over without the previous messages", []string{"start over", "new conversation", "clear conversation", "fresh start"}},
	{"evidence", "", "Inspect the last answer’s supporting activity", []string{"show evidence", "what did it do", "what did you do", "did it run tests", "show proof"}},
	{"continue", "", "Pick up where you left off", []string{"where was i", "continue work", "pick up", "what changed"}},
	{"memory", "", "Return to a project", []string{"project memory", "next steps", "remember decision"}},
	{"project", "", "Explore the project and its tests", []string{"project setup", "find tests", "show tests", "test now", "what can i run"}},
	{"verify", "", "Run tests after the next answer", []string{"run tests", "test my changes", "check my changes"}},
	{"recheck", "", "Draft a follow-up to check the last answer", []string{"double check", "verify answer", "check again"}},
	{"context", "", "Check how much context is left", []string{"how much context is left", "context usage", "memory left", "context window"}},
	{"checkpoint", "", "Save this native plan turn", []string{"save my progress", "save progress", "save conversation"}},
	{"sessions", "", "Find previous sessions", []string{"previous chats", "find my sessions", "recent conversations", "chat history"}},
	{"second", "", "Share the latest task, answer and changes with another vendor for review", []string{"second opinion", "check the answer", "another opinion"}},
	{"mode", "read-only", "Request read-only access for this session", []string{"read only", "no changes", "no edits", "do not edit", "don't edit"}},
	{"mode", "ask", "Ask before acting, where supported", []string{"ask before editing", "ask before changes", "ask first"}},
	{"prefer", "cheap", "Prefer lower cost. Paid routes may still qualify.", []string{"save money", "spend less", "lower cost", "cheaper models"}},
	{"prefer", "best", "Prefer quality", []string{"best quality", "best model"}},
	{"clear", "", "Remove agent, model and effort preferences", []string{"automatic routing", "reset model", "let afk choose", "remove pins"}},
	{"harnesses", "", "See installed agents and sign-in status", []string{"show agents", "installed agents", "sign in", "manage agents"}},
	{"bench", "", "Compare models", []string{"compare models", "model scores", "model rankings"}},
	{"usage", "", "View past runs and usage", []string{"show my usage", "plan usage", "run history"}},
	{"config", "", "Open settings", []string{"change settings", "settings", "preferences"}},
}

func (m *Model) actionMatches(query string) []menuItem {
	query = strings.ToLower(strings.Join(strings.Fields(query), " "))
	if query == "" {
		return nil
	}
	var items []menuItem
	commands := slashCmds()
	for _, a := range actions {
		if cv := m.conversation(); a.name == "checkpoint" && cv != nil && (cv.Route.IsLocal() || cv.Route.IsGateway()) {
			continue
		}
		for _, term := range a.terms {
			if !strings.HasPrefix(term, query) {
				continue
			}
			for _, cmd := range commands {
				if cmd.name == a.name && (!cmd.panel || m.opt.Panel != nil) {
					cmd.desc = a.description
					items = append(items, menuItem{cmd: cmd, value: a.value, suggestion: true})
					break
				}
			}
			break
		}
	}
	return items
}

// commandHint is also shown on narrow terminals where the descriptions
// beside each command may not fit.
func (m *Model) commandHint(w int) line {
	t := m.theme
	items := m.menuItems()
	hint := "↑↓ pick · tab complete · ↵ run · esc close"
	if w < 48 {
		hint = "↑↓ pick · ↵ select · esc close"
	}
	if len(items) > 0 && items[min(m.menuSel, len(items)-1)].suggestion {
		hint = "↵ put command in prompt · esc close"
	} else if m.opt.RunHere && m.cin.Value() == "/" {
		hint = "Search by name or action, e.g. /start over · /2–9 tabs · esc close"
		if w < 70 {
			hint = "Try /start over · /2–9 tabs"
		}
	}
	return fitLine(line{sg(t.Key, "  "+hint)}, w)
}

// A suggestion contains only a built-in command, never text from the
// user. Keep anything that could change state or start work editable.
type suggestion struct {
	command string
	open    bool
}

func (m *Model) suggest(text string) (suggestion, bool) {
	if !m.opt.RunHere || text == "" || len(text) > 96 || strings.ContainsAny(text, "/\r\n") {
		return suggestion{}, false
	}
	q := strings.TrimRight(strings.ToLower(strings.Join(strings.Fields(text), " ")), ".!?")
	for _, a := range actions {
		if !slices.Contains(a.terms, q) {
			continue
		}
		cmd := strings.TrimSpace("/" + a.name + " " + a.value)
		switch a.name {
		case "help", "why", "context", "evidence":
			return suggestion{cmd, true}, true
		case "harnesses", "bench", "usage", "config":
			return suggestion{cmd, true}, m.opt.Panel != nil
		case "verify", "project":
			// Show the available checks. Never queue a check from a phrase.
			return suggestion{"/project", true}, m.opt.Project != nil
		case "continue", "memory":
			return suggestion{cmd, true}, m.opt.Memory != nil && (a.name != "continue" || m.opt.Handoff == nil)
		case "checkpoint":
			if m.conversation() == nil || m.conversation().endpoint() || m.opt.Checkpoint == nil {
				return suggestion{}, false
			}
		case "recheck":
			return suggestion{cmd, true}, m.canRecheck()
		}
		return suggestion{cmd, false}, true
	}
	return suggestion{}, false
}

func (m *Model) chooseAction(a suggestion) tea.Cmd {
	m.help = false
	m.cin.SetValue(a.command)
	m.cin.CursorEnd()
	m.menuSel, m.menuOff = 0, true
	if a.open {
		return m.submit(true)
	}
	m.notice = "Enter to confirm · Esc to clear"
	switch a.command {
	case "/second":
		m.notice = "Share the latest task, any answer and changes with another vendor for review? " + m.notice
	case "/prefer cheap":
		m.notice = "Paid routes may still qualify. " + m.notice
	case "/new":
		m.notice = "Start fresh and drop any waiting handoff. " + m.notice
	}
	return nil
}

func (m *Model) actionHint(a suggestion, w int) line {
	verb := "draft "
	if a.open {
		verb = "open "
	}
	label := verb + a.command
	if a.command == "/recheck" {
		verb = "draft"
		label = "draft follow-up"
	}
	end := " · ↵ send to agent"
	if lenCells(label+end)+6 > w {
		end = " · ↵ send"
	}
	if lenCells(label+end)+6 > w {
		label = strings.TrimSpace(verb)
	}
	t := m.theme
	return fitLine(line{sg(t.Key, "  tab "), sg(t.Plain, label), sg(t.Dim, end)}, w)
}

func (m *Model) nextHint() string {
	if cv := m.conversation(); cv != nil {
		if pct, ok := cv.Context.Percent(); ok && pct >= 65 {
			return "how much context is left?"
		}
	}
	switch {
	case m.opt.CheckAgain && m.canRecheck():
		return "check again"
	case m.opt.LastWhy != "":
		return "why this agent?"
	case m.memory.hint != "" && m.opt.Memory != nil:
		return "where was I?"
	case len(m.project.info.Suites) > 0 && m.opt.Project != nil:
		return "show tests"
	case m.conversation() == nil:
		return "show examples"
	}
	return ""
}
