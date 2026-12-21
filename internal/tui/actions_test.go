package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/session"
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
	m.Update(key("enter"))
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

func TestActionDoesNotOverrideCommandArguments(t *testing.T) {
	for query, want := range map[string]string{"/model s": "sonnet", "/second op": "opencode", "/model scores": "bench", "/second opinion": "second", "/model sonnet": ""} {
		m, _ := composeModel(t, 80, false)
		m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
		m.preview = &engine.Explain{Choice: engine.Route{Harness: "opencode", Model: "sonnet"}}
		typeText(m, query)
		items := m.menuItems()
		if want == "" && len(items) == 0 {
			continue
		}
		if len(items) == 0 || (items[0].value != want && !(items[0].suggestion && items[0].cmd.name == want)) {
			t.Fatalf("%s: %+v", query, items)
		}
	}
}
func TestOpenConfigRequiresEnter(t *testing.T) {
	for _, paste := range []bool{true, false} {
		m, _ := composeModel(t, 80, false)
		panel := &fakePanel{}
		m.opt.Panel, m.opt.RunHere = panel, true
		if paste {
			m.cin.SetValue("/7")
		} else {
			typeText(m, "/7")
		}
		if m.panel != nil {
			t.Fatal("opened before Enter")
		}
		m.Update(key("enter"))
		if m.panel == nil || m.panel.tab != TabConfig || len(panel.ran) > 0 {
			t.Fatal("expected only Config to open")
		}
	}
}
func TestCheckAgentsKeepsDraft(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.Panel, m.opt.RunHere = &fakePanel{}, true
	typeText(m, "draft")
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if m.panel == nil || m.panel.tab != TabHarnesses {
		t.Fatal("no installed agents tab")
	}
	m.Update(key("esc"))
	if m.panel != nil || m.cin.Value() != "draft" {
		t.Fatal("lost draft")
	}
}

func TestChatActionIsOptional(t *testing.T) {
	for _, text := range []string{"Why   THIS agent?", "start over!", "show tests", "read only", "second opinion"} {
		for _, paste := range []bool{false, true} {
			m, _ := composeModel(t, 40, false)
			m.opt.RunHere = true
			m.opt.Project = func(bool) project.Info { return project.Info{} }
			if paste {
				m.Update(tea.PasteMsg{Content: text})
			} else {
				typeText(m, text)
			}
			if s := ansi.Strip(m.Render()); !strings.Contains(s, "↵ send") {
				t.Fatal(s)
			}
			press(m, "enter")
			if d := m.Decision(); !d.RunHere || d.Prompt != text || d.Second || d.Fresh || m.project.open {
				t.Fatalf("%q: %+v", text, d)
			}
		}
	}
}

func TestChatActionOnlyStagesChanges(t *testing.T) {
	for text, want := range map[string]string{"start over": "/new", "read only": "/mode read-only", "save money": "/prefer cheap", "second opinion": "/second", "save progress": "/checkpoint", "let afk choose": "/clear"} {
		m, _ := composeModel(t, 80, false)
		m.opt.RunHere = true
		m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
		m.opt.Checkpoint = func() string { t.Fatal("saved"); return "" }
		typeText(m, text)
		press(m, "tab")
		if m.cin.Value() != want || m.conversation() == nil || m.opt.Flags.Perm != "" || m.opt.Flags.Prefer != "" || m.st != sCompose || !strings.Contains(m.notice, "confirm") {
			t.Fatal(m.Render())
		}
		if want == "/second" && !strings.Contains(m.notice, "latest task, any answer and changes with another vendor") {
			t.Fatal(m.notice)
		}
		press(m, "esc")
		if m.cin.Value() != "" || m.conversation() == nil {
			t.Fatal(m.Render())
		}
	}
}

func TestChatActionBoundaries(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	typeText(m, "start over")
	press(m, "tab")
	if m.taskIdx != 1 {
		t.Fatal("changed task selector outside chat")
	}
	m.opt.RunHere = true
	for _, text := range []string{"why this", "start over with the docs", "show tests", "compare models", "start\nover", "check again", "/new", "save progress"} {
		if _, ok := m.suggest(text); ok {
			t.Fatalf("unexpected match %q", text)
		}
	}
	m.opt.Project = func(bool) project.Info { return project.Info{} }
	press(m, "esc")
	if a, ok := m.suggest("What can I run?"); !ok || a.command != "/project" || len(m.actionMatches("what can I run")) != 1 {
		t.Fatal("missing test discovery")
	}
	typeText(m, "run tests")
	press(m, "tab")
	if !m.project.open || m.project.confirm || m.verify.Preset != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestGuideAndPromptUseCompletedTurn(t *testing.T) {
	m, _ := composeModel(t, 40, false)
	m.opt.RunHere = true
	m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
	m.opt.LastWhy = "Last answer from claude"
	gen := m.previewGen
	for _, text := range []string{"Why this agent?", "/why", "?"} {
		typeText(m, text)
		switch text {
		case "?":
			press(m, "down", "down", "down")
			if s := ansi.Strip(m.Render()); !strings.Contains(s, "AFK · Why this agent?") {
				t.Fatal(s)
			}
			press(m, "enter")
		case "/why":
			press(m, "enter")
		default:
			press(m, "tab")
		}
		if m.notice != m.opt.LastWhy || m.cin.Value() != "" || m.help || m.previewGen != gen || m.Decision().RunHere {
			t.Fatal(m.Render())
		}
	}
	m.opt.CheckAgain = true
	m.opt.RecheckDraft = "Inspect parser.go"
	if m.nextHint() != "check again" {
		t.Fatal(m.nextHint())
	}
	typeText(m, "check again")
	press(m, "tab")
	if m.cin.Value() != m.opt.RecheckDraft || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	m.opt.Conversation.Context = &session.Context{Used: 81, Window: 100}
	if m.nextHint() != "how much context is left?" {
		t.Fatal(m.nextHint())
	}
}
