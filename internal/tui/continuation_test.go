package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

type continuationBackend struct {
	err error
	Backend
	flags  engine.RouteFlags
	prompt string
}

func (b *continuationBackend) Explain(_ context.Context, f engine.RouteFlags, prompt string) (*engine.Explain, error) {
	b.flags, b.prompt = f, prompt
	if b.err != nil {
		return nil, b.err
	}
	return &engine.Explain{Task: "coding", Mode: "ask", Choice: engine.Route{Harness: "claude", Model: "alpha", CostClass: "subscription"}}, nil
}

var resumeKey = tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl}

func continuationFixture(t *testing.T) (*Model, *project.Memory, *continuationBackend) {
	t.Helper()
	m := projectComposer(t)
	dir := t.TempDir()
	store := &project.Memory{State: t.TempDir(), Dir: dir, Root: dir}
	m.opt.Memory = func() *project.Memory { return store }
	be := &continuationBackend{Backend: m.be}
	m.be = be
	return m, store, be
}

func TestContinuationPreview(t *testing.T) {
	m, store, be := continuationFixture(t)
	if err := store.Edit("next", "", "Add parser tests"); err != nil {
		t.Fatal(err)
	}
	m.opt.Flags.Harness = "claude"
	m.opt.Flags.Prefer = "cheap"
	m.verify = evidence.Verification{Preset: "go", Fix: true}
	_, read := m.Update(resumeKey)
	_, route := m.Update(read())
	if route == nil {
		t.Fatal(m.Render())
	}
	m.Update(route())
	s := ansi.Strip(m.Render())
	for _, want := range []string{"Preview", "plan", "alpha", "one repair", "Add parser tests"} {
		if !strings.Contains(s, want) {
			t.Fatal(want, s)
		}
	}
	press(m, "enter")
	if m.memory.open || m.cin.Value() != be.prompt || be.flags != m.opt.Flags || m.Decision().RunHere {
		t.Fatal(m.Render())
	}
	if !m.verify.Fix {
		t.Fatal("lost queued repair")
	}
	press(m, "esc")
	if m.cin.Value() != "" || m.Decision().RunHere {
		t.Fatal("sent draft")
	}
}

func TestContinuationStaleAndDeferred(t *testing.T) {
	m, store, be := continuationFixture(t)
	if err := store.Edit("next", "", "private"); err != nil {
		t.Fatal(err)
	}
	typeText(m, "/continue")
	_, load := m.Update(key("enter"))
	_, preview := m.Update(load())
	if preview == nil {
		t.Fatal(m.Render())
	}
	press(m, "esc")
	_, load = m.Update(resumeKey)
	m.Update(preview())
	if m.memory.route != "" {
		t.Fatal("stale preview accepted")
	}
	m.Update(load())
	if err := store.Edit("forget", "", ""); err != nil {
		t.Fatal(err)
	}
	press(m, "enter")
	if m.cin.Value() != "" || m.memory.open || m.Decision().RunHere {
		t.Fatal("revived erased notes")
	}
	be.prompt = ""
	_, load = m.Update(resumeKey)
	if _, cmd := m.Update(load()); cmd != nil || be.prompt != "" {
		t.Fatal("previewed disabled memory")
	}
	press(m, "esc")
	m.opt.Handoff = &Handoff{To: "claude"}
	if _, cmd := m.Update(resumeKey); cmd != nil || m.memory.open {
		t.Fatal("opened over handoff")
	}
}

func TestContinuationJumpToCheck(t *testing.T) {
	m, store, _ := continuationFixture(t)
	if err := store.Begin().Record(runrec.Record{Evidence: &evidence.Report{Preset: "python", Verdict: "fail"}}); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 7})
	_, cmd := m.Update(resumeKey)
	m.Update(cmd())
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "t tests") || strings.Count(s, "\n") >= 7 {
		t.Fatal(s)
	}
	typeText(m, "t")
	if m.memory.open || !m.project.open || m.project.choice().Preset != "python" || m.project.confirm || m.project.cancel != nil || m.verify.Preset != "" {
		t.Fatal(m.Render())
	}
}

func TestContinuationUsesChatMode(t *testing.T) {
	ex := &engine.Explain{Choice: engine.Route{Harness: "codex"}, Mode: "ask", ModeByHarness: map[string]engine.ModeInfo{"codex": {Mode: "ask"}}}
	if label := continuationRoute(ex, engine.ModeInfo{}); !strings.Contains(label, "permissions unknown") || strings.Contains(label, "ask") {
		t.Fatal(label)
	}
	if label := continuationRoute(ex, engine.ModeInfo{Mode: "read-only", Note: "MCP reviewer"}); !strings.Contains(label, "read-only") || !strings.Contains(label, "MCP reviewer") || strings.Contains(label, "ask") {
		t.Fatal(label)
	}
}

func TestContinuationUnavailableRoute(t *testing.T) {
	m, store, be := continuationFixture(t)
	if err := store.Edit("next", "", "Fix parser"); err != nil {
		t.Fatal(err)
	}
	be.err = context.DeadlineExceeded
	m.opt.Panel = &fakePanel{}
	_, load := m.Update(resumeKey)
	_, preview := m.Update(load())
	m.Update(preview())
	if !strings.Contains(ansi.Strip(m.Render()), "Ctrl+G checks agents") {
		t.Fatal(m.Render())
	}
	m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if m.memory.open || m.panel == nil || m.panel.tab != TabHarnesses || m.Decision().RunHere {
		t.Fatal("could not check agents")
	}
}

func TestProjectPreview(t *testing.T) {
	r := engine.Route{Harness: "codex", ProjectRating: &engine.ProjectRating{Tasks: 4, Solved: 3, Partly: 1, Points: 1.25}, ProjectPick: "Without checkout weighting, claude / sonnet would lead\n\x1b[31m"}
	label := continuationRoute(&engine.Explain{Choice: r}, engine.ModeInfo{})
	if !strings.Contains(label, "3/4 solved here, 1 partly (+1.25)") || !strings.Contains(label, "sonnet") || strings.ContainsAny(label, "\n\x1b") {
		t.Fatal(label)
	}
}
