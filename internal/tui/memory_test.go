package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/project"
)

func TestMemoryDraft(t *testing.T) {
	m := projectComposer(t)
	dir := t.TempDir()
	m.opt.Memory = &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	typeText(m, "/memory")
	press(m, "enter")
	if !m.memory.open {
		t.Fatal(m.Render())
	}
	typeText(m, "dKeep parser pure")
	press(m, "enter")
	typeText(m, "n")
	m.Update(tea.PasteMsg{Content: "/exit after testing"})
	press(m, "enter", "esc")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Next step saved") || strings.Contains(s, "parser") {
		t.Fatal(s)
	}
	typeText(m, "unsent task")
	m.Update(ctrlT)
	typeText(m, "mc")
	if m.cin.Value() != "unsent task" || !m.memory.open || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	press(m, "esc", "esc")
	typeText(m, "/memory")
	press(m, "enter")
	typeText(m, "c")
	draft := m.cin.Value()
	if m.memory.open || !strings.HasPrefix(draft, "Review") || !strings.Contains(draft, "/exit after testing") || !strings.Contains(draft, "Keep parser pure") || m.Decision().RunHere {
		t.Fatal(draft, m.Render())
	}
	press(m, "esc")
	if m.cin.Value() != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestMemorySmallScreenAndErase(t *testing.T) {
	m := projectComposer(t)
	dir := t.TempDir()
	m.opt.Memory = &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 7})
	m.openMemory()
	typeText(m, "n"+strings.Repeat("wide words ", 20))
	press(m, "enter")
	if s := ansi.Strip(m.Render()); strings.Count(s, "\n") >= 7 || !strings.Contains(s, "↑↓") {
		t.Fatal(s)
	}
	press(m, "down")
	if m.memory.scroll != 1 {
		t.Fatal(m.Render())
	}
	typeText(m, "x")
	m.Update(tea.PasteMsg{Content: "y"})
	typeText(m, "y")
	if m.memory.view.Next == "" {
		t.Fatal("paste confirmed erase")
	}
	typeText(m, "xy")
	if !m.memory.view.Off || m.memory.view.Next != "" {
		t.Fatal(m.Render())
	}
	typeText(m, "e")
	if m.memory.view.Off || m.memory.view.Next != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}
