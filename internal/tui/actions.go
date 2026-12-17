package tui

import "strings"

// Search only inside the command menu. A phrase suggests an editable
// command. It cannot run a turn, clear a session or grant permissions.
var actions = []struct {
	name, value, description string
	terms                    []string
}{
	{"help", "", "Try an example", []string{"getting started", "first task", "show examples"}},
	{"new", "", "Start over without the previous messages", []string{"start over", "new conversation", "clear conversation", "fresh start"}},
	{"evidence", "", "Inspect the last answer’s supporting activity", []string{"show evidence", "what did it do", "did it run tests", "show proof"}},
	{"continue", "", "Pick up where you left off", []string{"where was I", "continue work", "pick up", "what changed"}},
	{"memory", "", "Return to a project", []string{"project memory", "next steps", "remember decision"}},
	{"project", "", "Explore the project and its tests", []string{"project setup", "find tests", "test now", "what can I run"}},
	{"verify", "", "Run tests after the next answer", []string{"run tests", "test my changes", "check my changes"}},
	{"recheck", "", "Draft a follow-up to check the last answer", []string{"double check", "verify answer", "check again"}},
	{"context", "", "Check how much context is left", []string{"how much context is left", "context usage", "memory left", "context window"}},
	{"checkpoint", "", "Save this native plan turn", []string{"save my progress", "save progress", "save conversation"}},
	{"sessions", "", "Find previous sessions", []string{"previous chats", "find my sessions", "recent conversations", "chat history"}},
	{"second", "", "Ask another agent to check the answer", []string{"second opinion", "check the answer", "another opinion"}},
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
