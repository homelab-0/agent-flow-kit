package tui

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
	return []string{
		"Explain this project and show me where to start.",
		"Review my changes and flag likely bugs.",
		"Find the test command and explain what it checks.",
	}
}

func (m *Model) guide(w int) []line {
	t := m.theme
	var out []line
	add := func(key, desc string) {
		for i, s := range wrapAll(desc, max(12, w-lenCells(key)-4)) {
			lead := "  " + key
			if i > 0 {
				lead = col("", lenCells(key)+2)
			}
			out = append(out, line{sg(t.Key, lead), sg(t.Dim, "  "+s)})
		}
	}
	out = append(out, nil, line{sg(t.Bold, "  Try a prompt"), sg(t.Dim, "   ↑↓ choose · ↵ edit")})
	for i, s := range m.examples() {
		label := line{sg(t.Plain, "    "+s)}
		if m.example == i {
			label = line{sg(t.Accent, "  › "), sg(t.Bold, s)}
		}
		if i == m.example && label.width() > w {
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
	out = append(out, nil)
	if m.conversation() == nil {
		add("Start", "Describe a task. AFK picks an agent.")
		add("Ctrl+O", "Review the choice and open the agent’s own CLI.")
		add("/mode", "Choose permissions before sending a task.")
	} else {
		add("Continue", "Type a follow-up to stay in this conversation.")
		add("/new", "Start over without the previous messages.")
		add("/checkpoint", "Save a note to resume later.")
	}
	add("/context", "Check context usage and rollover settings.")
	add("/", "Search commands by what they do.")
	if w >= 60 {
		add("Tab", "Change the task type. Use /model to pin a choice.")
		add("2–9", "Open a tab while the prompt is empty.")
	}
	add("Esc", "Close help. Ctrl+D exits on an empty prompt.")
	return out
}
