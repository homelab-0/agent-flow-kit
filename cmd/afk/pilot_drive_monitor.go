package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/computer"
)

// pilotWhichMonitor gives the monitor that --monitor named, or else asks for one if there
// are several. The only one is named too, so that the session can't move to another.
func pilotWhichMonitor(ctx context.Context, named string, find func(context.Context) ([]computer.Monitor, error),
	ask func(context.Context, []computer.Monitor, ...tea.ProgramOption) (string, error)) (string, error) {
	if named != "" {
		return named, nil
	}
	all, err := find(ctx)
	if err == nil && len(all) == 1 {
		return all[0].Name, nil
	}
	if err != nil || len(all) < 2 {
		return "", err
	}
	return ask(ctx, all, tea.WithoutSignalHandler())
}

// askMonitor has the person choose. Esc and Ctrl+C are tea.ErrInterrupted.
func askMonitor(ctx context.Context, all []computer.Monitor, opts ...tea.ProgramOption) (string, error) {
	m, err := tea.NewProgram(monitorQuestion{all: all, width: 80}, append(opts, tea.WithContext(ctx))...).Run()
	if err != nil {
		return "", err
	}
	return m.(monitorQuestion).chosen, nil
}

type monitorQuestion struct {
	all                  []computer.Monitor
	typed, wrong, chosen string
	width                int
}

func (m monitorQuestion) Init() tea.Cmd { return nil }

func (m monitorQuestion) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(msg.Width, 2)
	case tea.KeyPressMsg:
		if msg.Mod.Contains(tea.ModCtrl) && msg.Code > '~' && msg.BaseCode == 'c' {
			return m, tea.Interrupt // Ctrl+C, where that key has a letter of another alphabet
		}
		switch msg.Keystroke() {
		case "esc", "ctrl+c", "ctrl+d":
			return m, tea.Interrupt
		case "enter":
			for i, one := range m.all { // no other way to write a number
				if m.typed == strconv.Itoa(i+1) {
					m.chosen = one.Name
					return m, tea.Quit
				}
			}
			if m.wrong = ""; m.typed != "" {
				m.wrong = fmt.Sprintf("There is no monitor %q in this list.", m.typed)
			}
			m.typed = ""
		case "backspace":
			m.typed = m.typed[:max(0, len(m.typed)-1)]
		default:
			if s := msg.Text; len(m.typed) < 9 && len(s) == 1 && s > " " {
				m.typed += s
			}
		}
	}
	return m, nil
}

func (m monitorQuestion) View() tea.View {
	rows := []string{"Which monitor may AFK use? It sees and uses only this one. After your yes on the next screen, pictures of it go to a model.", ""}
	if !slices.ContainsFunc(m.all[1:], func(one computer.Monitor) bool { return one.Left <= m.all[0].Left }) {
		rows[1] = "From left to right:"
	}
	for i, one := range m.all {
		row := fmt.Sprintf("  %d  %s, %dx%d", i+1, one.Name, one.Width, one.Height)
		if one.Maker != "" {
			row += ", " + one.Maker
		}
		rows = append(rows, pilotPlain(row))
	}
	if rows = append(rows, ""); m.wrong != "" {
		rows = append(rows, m.wrong)
	}
	rows = append(rows, "Type its number and press Enter, or press Esc to end › "+m.typed+"_")
	v := tea.NewView(ansi.Wrap(strings.Join(rows, "\n"), m.width-1, ""))
	v.AltScreen = true
	return v
}
