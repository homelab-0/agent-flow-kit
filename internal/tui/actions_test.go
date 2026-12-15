package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestEverydayPromptKeepsNumbers(t *testing.T) {
	for _, text := range []string{"3 tests are failing", "9000 was the previous value", "start over", "save my progress", "read only"} {
		m, _ := composeModel(t, 80, true)
		m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
		if s := ansi.Strip(m.Render()); strings.Contains(s, "2 Harnesses") {
			t.Fatal(s)
		}
		typeText(m, text)
		m.Update(key("enter"))
		if d := m.Decision(); m.panel != nil || !d.RunHere || d.Prompt != text {
			t.Fatalf("%q: %+v", text, d)
		}
	}
	m, _ := composeModel(t, 80, false)
	m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
	typeText(m, "/3")
	if m.panel == nil || m.panel.tab != TabBench || m.cin.Value() != "" {
		t.Fatal("missing /3 shortcut")
	}
}

func TestSearchByAction(t *testing.T) {
	for query, command := range map[string]string{
		"start over": "/new", "save my progress": "/checkpoint", "read only": "/mode read-only", "how much context is left": "/context",
		"ask first": "/mode ask", "save money": "/prefer cheap", "compare models": "/bench", "second opinion": "/second",
	} {
		t.Run(query, func(t *testing.T) {
			m, _ := composeModel(t, 80, false)
			m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
			m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
			typeText(m, "/"+query)
			if s := ansi.Strip(m.Render()); !strings.Contains(s, "put command in prompt") || !strings.Contains(s, strings.TrimSpace(command)) {
				t.Fatal(s)
			}
			m.Update(key("enter"))
			if m.cin.Value() != command || m.opt.Flags.Perm != "" || m.opt.Flags.Prefer != "" || m.panel != nil || m.conversation() == nil || m.st != sCompose || m.Decision().RunHere {
				t.Fatalf("draft %q, expected %q", m.cin.Value(), command)
			}
			if query == "read only" {
				m.Update(key("enter"))
				if m.opt.Flags.Perm != "read-only" || !strings.Contains(ansi.Strip(m.Render()), "read-only") {
					t.Fatal("mode not applied")
				}
			}
		})
	}
}
func TestSmallActionMenuAndCancel(t *testing.T) {
	m, _ := composeModel(t, 40, false)
	m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 6})
	typeText(m, "/")
	for range 12 {
		s := ansi.Strip(m.Render())
		if strings.Count(s, "\n")+1 > 6 || !strings.Contains(s, "▌") {
			t.Fatal(s)
		}
		for _, l := range strings.Split(s, "\n") {
			if ansi.StringWidth(l) > 40 {
				t.Fatal(s)
			}
		}
		m.Update(key("down"))
	}
	typeText(m, "new conversation")
	m.Update(key("esc"))
	if m.cin.Value() != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestTabAfterDismissingMenu(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
	typeText(m, "/")
	m.Update(key("esc"))
	typeText(m, "2")
	m.Update(key("enter"))
	if m.panel == nil || m.panel.tab != TabHarnesses || m.cin.Value() != "" {
		t.Fatal("lost /2 after Esc")
	}
}
func TestDescriptionMatchesAreEditable(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
	typeText(m, "/balanced")
	m.Update(key("enter"))
	if m.cin.Value() != "/prefer " || m.Decision().RunHere {
		t.Fatal(m.cin.Value())
	}
}
