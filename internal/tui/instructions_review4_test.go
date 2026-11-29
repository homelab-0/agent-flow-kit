package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// questionOnFrame reports whether every word of the question is on the frame, in
// order, within the rows and the columns the window has.
func questionOnFrame(p *Panel, confirm string, w, h int) bool {
	lines := p.Lines()
	if h > 0 && len(lines) > h {
		lines = lines[:h]
	}
	var rows []string
	for _, l := range lines {
		if l.width() > w {
			// a row wider than the window is cut by the terminal
			rows = append(rows, "\x00")
			continue
		}
		rows = append(rows, l.plain())
	}
	return strings.Contains(strings.Join(strings.Fields(strings.Join(rows, " ")), " "), strings.Join(strings.Fields(confirm), " "))
}

// Every window size, several questions, with and without a notice that
// came in while the question was up: a yes is taken only for a frame that
// had all of the question.
func TestAYesOnlyForAQuestionShownWholeAtEverySize(t *testing.T) {
	questions := []string{
		askConfirm,
		"You wrote CLAUDE.md, so AFK asks first. CLAUDE.md gets the line @AGENTS.md at its top; the rest of it stays as it is.",
		"You wrote 设计/说明文档指南.md, so AFK asks first. 设计/说明文档指南说明文档指南说明文档指南.md becomes a pointer to AGENTS.md 🙂🙂🙂🙂🙂🙂🙂🙂🙂🙂.",
		"short?",
	}
	taken, refusedWhole := 0, 0
	for qi, q := range questions {
		for w := 1; w <= 130; w += 3 {
			for h := 1; h <= 40; h++ {
				for _, notice := range []string{"", "nothing was written: " + strings.Repeat("the project's files changed since. ", 6)} {
					src := &fakePanel{}
					p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
					p.Update(tea.WindowSizeMsg{Width: w, Height: h})
					p.Update(p.Init()())
					p.raw.config = askView(q)
					p.data.config = p.raw.config
					p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
					if p.cfgAskKey == "" {
						t.Fatal("setup: no question")
					}
					p.Lines()
					if notice != "" {
						// another tab's work comes back while the question is up
						p.Update(mcpDoneMsg{text: notice})
					}
					whole := questionOnFrame(p, q, w, h) // the frame the person sees
					p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
					yes := p.cfgAskKey == ""
					switch {
					case yes && !whole:
						if taken++; taken <= 5 {
							p2 := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
							p2.Update(tea.WindowSizeMsg{Width: w, Height: h})
							p2.Update(p2.Init()())
							p2.raw.config = askView(q)
							p2.data.config = p2.raw.config
							p2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
							if notice != "" {
								p2.Update(mcpDoneMsg{text: notice})
							}
							t.Errorf("question %d at %dx%d (notice %v): a yes was taken and the frame didn't have all of it (%d rows):\n%s", qi, w, h, notice != "", len(p2.Lines()), panelText(p2))
						}
					case !yes && whole:
						refusedWhole++
					}
				}
			}
		}
	}
	t.Logf("yes taken for a cut question: %d; yes refused for a whole question: %d", taken, refusedWhole)
}
