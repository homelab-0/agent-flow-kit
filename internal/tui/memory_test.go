package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/project"
)

func memoryPress(t *testing.T, m *Model, k string) {
	t.Helper()
	_, cmd := m.Update(key(k))
	if cmd == nil {
		t.Fatal("expected memory refresh", k, m.Render())
	}
	m.Update(cmd())
}

func TestMemoryDraft(t *testing.T) {
	m := projectComposer(t)
	dir := t.TempDir()
	store := &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	m.opt.Memory = func() *project.Memory { return store }
	typeText(m, "/memory")
	memoryPress(t, m, "enter")
	if !m.memory.open {
		t.Fatal(m.Render())
	}
	typeText(m, "dKeep parser pure")
	memoryPress(t, m, "enter")
	typeText(m, "n")
	m.Update(tea.PasteMsg{Content: "/exit after testing"})
	memoryPress(t, m, "enter")
	press(m, "esc")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Next step saved") || strings.Contains(s, "parser") {
		t.Fatal(s)
	}
	typeText(m, "unsent task")
	m.Update(ctrlT)
	memoryPress(t, m, "m")
	typeText(m, "c")
	if m.cin.Value() != "unsent task" || !m.memory.open || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	press(m, "esc", "esc")
	typeText(m, "/memory")
	memoryPress(t, m, "enter")
	typeText(m, "c")
	draft := m.cin.Value()
	if m.memory.open || !strings.HasPrefix(draft, "Continue") || !strings.Contains(draft, "/exit after testing") || !strings.Contains(draft, "Keep parser pure") || m.Decision().RunHere {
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
	store := &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	m.opt.Memory = func() *project.Memory { return store }
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 7})
	m.Update(m.openMemory()())
	typeText(m, "n"+strings.Repeat("wide words ", 20))
	memoryPress(t, m, "enter")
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
	typeText(m, "x")
	memoryPress(t, m, "y")
	if !m.memory.view.Off || m.memory.view.Next != "" {
		t.Fatal(m.Render())
	}
	memoryPress(t, m, "e")
	if m.memory.view.Off || m.memory.view.Next != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestMemoryLateResultAndRecovery(t *testing.T) {
	m := projectComposer(t)
	dir := t.TempDir()
	store := &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	m.opt.Memory = func() *project.Memory { return store }
	first := m.openMemory()
	if !m.memory.loading {
		t.Fatal("opened synchronously")
	}
	press(m, "esc")
	latest := m.openMemory()
	m.Update(first())
	if !m.memory.loading {
		t.Fatal("applied old load")
	}
	m.Update(latest())
	if !m.memory.open || m.memory.loading {
		t.Fatal(m.Render())
	}
	m.memory.failed = true
	typeText(m, "x")
	memoryPress(t, m, "y")
	if !m.memory.view.Off {
		t.Fatal(m.Render())
	}
}

func TestMemoryPanelCheckoutChange(t *testing.T) {
	m := projectComposer(t)
	dir := t.TempDir()
	parent := &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	nested := &project.Memory{State: parent.State, Dir: dir, Root: t.TempDir()}
	if err := parent.Edit("next", "", "private"); err != nil {
		t.Fatal(err)
	}
	current := parent
	m.opt.Memory = func() *project.Memory { return current }
	load := m.openMemory()
	current = nested
	m.Update(load())
	if m.memory.open || strings.Contains(m.Render(), "private") {
		t.Fatal("loaded obsolete notes")
	}
	for _, key := range []string{"c", "xy"} {
		current = parent
		m.Update(m.openMemory()())
		current = nested
		typeText(m, key)
		if m.memory.open || m.cin.Value() != "" || parent.Hint() == "" {
			t.Fatal("used stale checkout")
		}
	}
	m.Update(m.openMemory()())
	if !m.memory.open || m.memory.view.Next != "" {
		t.Fatal(m.Render())
	}
}
