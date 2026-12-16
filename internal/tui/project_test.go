package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/project"
)

var ctrlT = tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}

func projectComposer(t *testing.T) *Model {
	t.Helper()
	m, _ := composeModel(t, 80, false)
	t.Cleanup(m.Close)
	m.opt.RunHere = true
	m.opt.Project = func(tools bool) project.Info {
		return project.Info{Git: true, Suites: []project.Suite{
			{Name: "Go", Marker: "go.mod", Preset: "go"},
			{Name: "Python", Marker: "pytest.ini", Preset: "python"},
		}}
	}
	m.opt.CanVerify = func() bool { return true }
	m.composeInit()
	return m
}

func TestProjectWithDraft(t *testing.T) {
	m := projectComposer(t)
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "ctrl+t") || !strings.Contains(s, "Go + Python") {
		t.Fatal(s)
	}
	typeText(m, "fix parser")
	m.Update(ctrlT)
	press(m, "down")
	if !strings.Contains(ansi.Strip(m.Render()), "pytest.ini") {
		t.Fatal(m.Render())
	}
	press(m, "enter")
	if m.project.open || m.cin.Value() != "fix parser" || m.verify.Preset != "python" || m.verify.Fix || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	m.Update(ctrlT)
	press(m, "x")
	if m.verify.Preset != "" || m.cin.Value() != "fix parser" {
		t.Fatal(m.Render())
	}
	m.Update(ctrlT)
	press(m, "enter", "enter")
	if d := m.Decision(); !d.RunHere || d.Prompt != "fix parser" || d.Verify.Preset != "go" || d.Verify.Fix {
		t.Fatal(d)
	}
}

func TestProjectCheckStaysLocal(t *testing.T) {
	m := projectComposer(t)
	calls := 0
	m.opt.ProjectCheck = func(ctx context.Context, s project.Suite) string {
		calls++
		if s.Preset != "go" {
			t.Fatal(s)
		}
		if ctx.Err() != nil {
			return "cancelled"
		}
		return "passed"
	}
	typeText(m, "/project")
	press(m, "enter", "r")
	if !m.project.confirm || m.Decision().RunHere || calls != 0 {
		t.Fatal(m.Render())
	}
	m.Update(tea.PasteMsg{Content: "y"})
	press(m, "y")
	if m.project.confirm || m.project.cancel != nil || calls != 0 {
		t.Fatal("paste confirmed")
	}
	press(m, "r", "esc", "esc")
	typeText(m, "draft")
	m.Update(ctrlT)
	for _, cancel := range []bool{false, true} {
		press(m, "r")
		_, run := m.Update(key("y"))
		if run == nil || m.project.cancel == nil {
			t.Fatal("no check")
		}
		press(m, "enter", "r", "y")
		want := "passed"
		if cancel {
			press(m, "esc")
			want = "cancelled"
		}
		m.Update(run())
		if m.project.cancel != nil || !strings.Contains(m.Render(), want) || m.Decision().RunHere || m.verify.Preset != "" || m.cin.Value() != "draft" {
			t.Fatal(m.Render())
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestProjectTrustAndSize(t *testing.T) {
	m := projectComposer(t)
	m.opt.ProjectCheck = func(context.Context, project.Suite) string { t.Fatal("ran tests"); return "" }
	m.Update(ctrlT)
	press(m, "r")
	m.opt.CanVerify = func() bool { return false }
	press(m, "y", "enter")
	if m.verify.Preset != "" || m.project.cancel != nil || !strings.Contains(m.Render(), "Trusted folders") {
		t.Fatal(m.Render())
	}
	press(m, "esc")
	m.opt.CanVerify = func() bool { return true }
	typeText(m, "draft")
	m.Update(ctrlT)
	press(m, "down")
	for _, height := range []int{5, 7, 12} {
		m.Update(tea.WindowSizeMsg{Width: 40, Height: height})
		press(m, "r")
		text := ansi.Strip(m.Render())
		if strings.Count(text, "\n")+1 > height || !strings.Contains(text, "draft") || (height >= 7) != strings.Contains(text, "y run now") {
			t.Fatal(text)
		}
		for _, l := range strings.Split(text, "\n") {
			if ansi.StringWidth(l) > 40 {
				t.Fatal(l)
			}
		}
		if m.project.confirm {
			press(m, "esc")
		}
	}
}

func TestProjectRefreshAndExamples(t *testing.T) {
	m := projectComposer(t)
	m.opt.Project = func(bool) project.Info {
		return project.Info{Git: true, Suites: []project.Suite{{Name: "Node", Marker: "package.json", Blocked: "No test script"}}}
	}
	m.Update(ctrlT)
	press(m, "r", "y", "enter")
	if !strings.Contains(m.Render(), "No test script") || m.verify.Preset != "" || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	press(m, "esc", "?", "enter")
	if !strings.Contains(m.cin.Value(), "Node project") || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestReviewTrustKeepsDraft(t *testing.T) {
	m := projectComposer(t)
	f := &fakePanel{}
	m.opt.Panel = f
	m.opt.CanVerify = func() bool { return false }
	typeText(m, "keep my task")
	m.Update(ctrlT)
	press(m, "c")
	if m.panel == nil || m.panel.tab != TabConfig || m.panel.filter[TabConfig] != "trust.repos" || m.panel.cfgKey != "" || m.project.open || len(f.ran) != 0 {
		t.Fatal("did not open filtered settings safely")
	}
	press(m, "esc", "esc")
	if m.panel != nil || m.cin.Value() != "keep my task" || len(f.ran) != 0 || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
}

func TestProjectKeepsHiddenAlertsNew(t *testing.T) {
	m := projectComposer(t)
	shown := 0
	update := poolsMsg{alerts: []string{narrowAlert}, shown: func([]string) { shown++ }}
	m.Update(update)
	if m.ackWait == nil {
		t.Fatal("no acknowledgement scheduled")
	}
	stale := alertsDrawnMsg{m.ackGen}
	m.Update(ctrlT)
	if m.ackWait != nil {
		t.Fatal("still waiting to mark a hidden alert")
	}
	m.Update(stale)
	settle(m)
	if shown != 0 {
		t.Fatal("acknowledged while hidden")
	}
	press(m, "esc")
	settle(m)
	if shown != 1 {
		t.Fatal("lost visible alert")
	}
}

func TestProjectNarrowResultKeepsControls(t *testing.T) {
	m := projectComposer(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 7})
	m.opt.ProjectCheck = func(context.Context, project.Suite) string { return "failed (exit 12)" }
	typeText(m, "keep this draft")
	m.Update(ctrlT)
	press(m, "down", "enter")
	m.Update(ctrlT)
	press(m, "down", "r")
	_, run := m.Update(key("y"))
	m.Update(run())
	text := ansi.Strip(m.Render())
	for _, want := range []string{"keep this draft", "pytest", "no:cacheprovider", "failed (exit 12)", "Enter check", "r test now", "x remove", "Esc back"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Count(text, "\n") >= 7 {
		t.Fatal(text)
	}
}
