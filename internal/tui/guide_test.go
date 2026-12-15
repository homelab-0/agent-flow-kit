package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestFirstPromptAndExamples(t *testing.T) {
	for _, width := range []int{40, 64, 80, 120} {
		m, _ := composeModel(t, width, width >= 70)
		m.opt.RunHere = true
		m.opt.Panel = &fakePanel{}
		if s := ansi.Strip(m.Render()); !strings.Contains(s, "Describe a task") || !strings.Contains(s, "examples") {
			t.Fatal(s)
		}
		m.Update(key("?"))
		m.Update(key("down"))
		s := ansi.Strip(m.Render())
		if !strings.Contains(s, "Review my changes") || !strings.Contains(s, "/context") {
			t.Fatal(s)
		}
		for _, l := range strings.Split(s, "\n") {
			if ansi.StringWidth(l) > width {
				t.Fatalf("width %d: %q", width, l)
			}
		}
		m.Update(key("enter"))
		if m.cin.Value() != m.examples()[1] || m.Decision().RunHere || m.help || m.st != sCompose {
			t.Fatal("did not load an editable draft")
		}
		m.Update(key("esc"))
		typeText(m, "/help")
		m.Update(key("enter"))
		if !m.help || m.Decision().RunHere || m.cin.Value() != "" {
			t.Fatal("help ran a turn")
		}
		m.Update(tea.PasteMsg{Content: "check the docs"})
		if m.help || m.Decision().RunHere {
			t.Fatal("guide swallowed a paste or launched a task")
		}
	}
}

func TestFollowUpGuideAndUnavailablePreview(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.RunHere = true
	m.opt.Panel = &fakePanel{}
	m.Update(previewMsg{nil, m.previewFlags(), m.previewGen})
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "press /2") || strings.Contains(s, "checking routes") {
		t.Fatal(s)
	}
	m.opt.Conversation = &Conversation{Harness: "claude", Label: "claude / example", Turn: 2}
	m.opt.ContextPolicy = func(bool) string { return "continuation at 65%" }
	m.Update(key("/"))
	if items := m.menuItems(); len(items) == 0 || items[0].cmd.name != "context" {
		t.Fatal("context not discoverable")
	}
	m.Update(key("enter"))
	if !strings.Contains(m.notice, "continuation at 65%") || !strings.Contains(m.notice, "reported no context figures") || m.Decision().RunHere {
		t.Fatal(m.notice)
	}
	m.Update(key("?"))
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "/checkpoint") || !strings.Contains(s, "Summarize") {
		t.Fatal(s)
	}
}

func TestGuideInShortWindow(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 40, Height: 12}, {Width: 80, Height: 12}, {Width: 40, Height: 6}} {
		m, _ := composeModel(t, size.Width, false)
		m.opt.RunHere = true
		m.opt.Panel = &fakePanel{}
		m.Update(size)
		m.Update(key("?"))
		for _, example := range m.examples() {
			s := ansi.Strip(m.Render())
			if strings.Count(s, "\n")+1 > size.Height || !strings.Contains(s, "› "+strings.Fields(example)[0]) || !strings.Contains(s, "Describe a task") {
				t.Fatalf("%+v: %s", size, s)
			}
			m.Update(key("down"))
		}
	}
	m, _ := composeModel(t, 80, false)
	m.opt.RunHere = true
	m.Update(key("?"))
	if !strings.Contains(ansi.Strip(m.Render()), "Insert the selected example") {
		t.Fatal(m.Render())
	}
	m.Update(key("tab"))
	if m.cin.Value() != m.examples()[0] || m.Decision().RunHere {
		t.Fatal("tab did not load the example")
	}
}

func TestGuideForWarnOnlyRoutes(t *testing.T) {
	for _, launch := range []string{"claude-local", "claude-gateway"} {
		cv := &Conversation{Harness: "claude", Turn: 2}
		cv.Route.LaunchClass = launch
		m, _ := pinnedCompose(t, cv, nil)
		m.opt.ContextPolicy = func(warnOnly bool) string {
			if !warnOnly {
				t.Fatal("route incorrectly supports rollover")
			}
			return "warn only"
		}
		if !strings.Contains(m.contextCmd(), "warn only") {
			t.Fatal("missing policy")
		}
		m.Update(key("/"))
		for _, item := range m.menuItems()[:3] {
			if item.cmd.name == "checkpoint" {
				t.Fatal("promoted unsupported checkpoint")
			}
		}
		m.Update(key("esc"))
		m.cin.SetValue("")
		m.Update(key("?"))
		if s := ansi.Strip(m.Render()); strings.Contains(s, "/checkpoint") || !strings.Contains(s, "summary before") {
			t.Fatal(s)
		}
	}
}
