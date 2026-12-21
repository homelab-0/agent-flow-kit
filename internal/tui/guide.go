package tui

import "math"

// Examples are editable drafts. Opening the guide and selecting an
// example must never authorize an agent start.
func (m *Model) examples() []string {
	if m.conversation() != nil {
		return []string{
			"Summarize what we decided and what remains.",
			"What could go wrong with this approach?",
			"How can I verify the result?",
		}
	}
	if suites := m.project.info.Suites; len(suites) == 1 {
		s := suites[0]
		return []string{
			"Explain this " + s.Name + " project and show where to start. Cite files.",
			"Review my changes and flag likely bugs.",
			"Inspect the " + s.Name + " tests and suggest one missing case. No edits.",
		}
	}
	return []string{
		"Explain this project and show me where to start.",
		"Review my changes and flag likely bugs.",
		"Find the test command and explain what it checks.",
	}
}

type guideChoice struct {
	label  string
	action suggestion
}

func (m *Model) guideChoices() []guideChoice {
	var choices []guideChoice
	for _, text := range m.examples() {
		choices = append(choices, guideChoice{label: text})
	}
	add := func(text string) {
		if a, ok := m.suggest(text); ok && a.open {
			choices = append(choices, guideChoice{"AFK · " + text, a})
		}
	}
	if m.opt.LastWhy != "" {
		add("Why this agent?")
	}
	if m.opt.LastEvidence != "" {
		add("Show evidence")
	}
	if m.conversation() != nil {
		add("How much context is left?")
	} else {
		add("Where was I?")
	}
	add("Show tests")
	return choices
}

func (m *Model) guide(w, used int) []line {
	t := m.theme
	var out []line
	room := math.MaxInt
	if m.height > 0 {
		room = max(1, m.height-used)
	}
	add := func(key, desc string) {
		lines := wrapAll(desc, max(12, w-lenCells(key)-4))
		if len(lines)+len(out) > room {
			return
		}
		for i, s := range lines {
			lead := "  " + key
			if i > 0 {
				lead = col("", lenCells(key)+2)
			}
			out = append(out, line{sg(t.Key, lead), sg(t.Dim, "  "+s)})
		}
	}
	choices := m.guideChoices()
	idx := min(m.example, len(choices)-1)
	verb := "edit"
	if choices[idx].action.open {
		verb = "open"
	}
	if room < len(choices)+4 || w < 30 {
		head := line{sg(t.Key, "  ↑↓ choose · ↵ "+verb+" · Esc close")}
		selected := line{sg(t.Accent, "  › "), sg(t.Bold, choices[idx].label)}
		if room == 1 {
			return []line{fitLine(selected, w)}
		}
		return []line{fitLine(head, w), fitLine(selected, w)}
	}
	out = append(out, fitLine(line{sg(t.Bold, "  Try a prompt"), sg(t.Dim, "   ↑↓ choose · ↵ "+verb)}, w))
	for i, choice := range choices {
		s := choice.label
		label := line{sg(t.Plain, "    "+s)}
		if idx == i {
			label = line{sg(t.Accent, "  › "), sg(t.Bold, s)}
		}
		if i == idx && label.width() > w {
			for j, part := range wrapAll(s, w-4) {
				prefix := "  › "
				if j > 0 {
					prefix = "    "
				}
				out = append(out, line{sg(t.Accent, prefix), sg(t.Bold, part)})
			}
		} else {
			out = append(out, fitLine(label, w))
		}
	}
	if len(out) >= room {
		return out[:room]
	}
	out = append(out, nil)
	if room < 13 {
		add("Esc", "Close help.")
		add("/", "Browse commands.")
		return out
	}
	if m.conversation() == nil {
		add("Start", "Describe a task. AFK picks an agent.")
		add("Ctrl+O", "Review the choice and open the agent’s own CLI.")
		add("/mode", "Choose permissions before sending a task.")
	} else {
		add("/evidence", "See reads, edits and test commands for the last answer.")
		add("Continue", "Type a follow-up to stay in this conversation.")
		add("/new", "Start over without the previous messages.")
		if m.conversation().endpoint() {
			if m.conversation().warnOnly() {
				add("Tip", "Ask for a summary before starting over.")
			} else {
				add("/rollover", "Continue in a fresh session on the same endpoint.")
			}
		} else {
			add("/checkpoint", "Save a native plan turn to resume later.")
		}
	}
	if m.opt.Project != nil {
		add("Ctrl+T", "Find tests without losing your draft.")
	}
	if m.opt.Memory != nil {
		add("Ctrl+R", "Recap recent work and preview the next task.")
		add("/memory", "Review checks, decisions and what to do next.")
	}
	add("/context", "Check context usage and rollover settings.")
	add("/", "Search by action. Try /start over or /read only.")
	if w >= 60 {
		add("Tab", "Insert the selected example or open an AFK view.")
		add("/2–9", "Open a tab. Ctrl+G checks agents while editing.")
	}
	add("Esc", "Close help. Ctrl+D exits on an empty prompt.")
	return out
}
