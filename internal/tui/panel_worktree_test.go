package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestUsageOpensRaceInbox(t *testing.T) {
	p := panelAt(t, TabRuns)
	if cmd := p.Update(key("i")); cmd == nil {
		t.Fatal("missing inbox action")
	}
	src := p.src.(*fakePanel)
	if len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "race inbox" {
		t.Fatal(src.cmds)
	}
}

func TestUsageOpensAutopilot(t *testing.T) {
	p := panelAt(t, TabRuns)
	if cmd := p.Update(key("P")); cmd == nil {
		t.Fatal("missing autopilot action")
	}
	src := p.src.(*fakePanel)
	if len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "autopilot" {
		t.Fatal(src.cmds)
	}
}

// A run whose changes wait in a worktree shows the branch, and d, a and x
// hand the terminal to afk runs diff, apply and discard; x asks twice.
func TestRunHistoryWorktreeKeys(t *testing.T) {
	src := &fakePanel{}
	now := func() time.Time { return time.Date(2026, 11, 27, 3, 31, 0, 0, time.UTC) }
	p := NewPanel(context.Background(), src, NewTheme(true), TabRuns, "", now)
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	p.Update(p.Init()())
	p.view[TabRuns] = usageRuns
	key := func(r rune) tea.Cmd { return p.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) }
	if key('a') != nil || len(src.cmds) != 0 {
		t.Fatalf("a ran %v for a run with no worktree", src.cmds)
	}
	p.data.status.Runs[0].Worktree = "afk/r-7f3c"
	s := panelText(p)
	if !strings.Contains(s, "afk/r-7f3c") || !strings.Contains(s, "d diff") || !strings.Contains(s, "x discard") {
		t.Fatalf("no worktree line or keys:\n%s", s)
	}
	key('d')
	key('a')
	if len(src.cmds) != 2 || strings.Join(src.cmds[0], " ") != "runs diff r-7f3c" || strings.Join(src.cmds[1], " ") != "runs apply r-7f3c --discard" {
		t.Fatalf("cmds = %v", src.cmds)
	}
	key('x')
	if len(src.cmds) != 2 || !strings.Contains(p.notice, "press x again") {
		t.Fatalf("the first x discarded: %v %q", src.cmds, p.notice)
	}
	key('x')
	if len(src.cmds) != 3 || strings.Join(src.cmds[2], " ") != "runs discard r-7f3c" {
		t.Fatalf("cmds = %v", src.cmds)
	}
	key('v')
	key('V')
	if len(src.cmds) != 5 || strings.Join(src.cmds[3], " ") != "runs prove r-7f3c" || strings.Join(src.cmds[4], " ") != "runs prove r-7f3c --apply" {
		t.Fatalf("proof commands = %v", src.cmds)
	}
	key('R')
	if len(src.cmds) != 5 {
		t.Fatal("offered recovery outside a background run")
	}
	p.data.status.Runs[0].Where = "bg"
	if !strings.Contains(panelText(p), "R recover") {
		t.Fatal("missing recovery key")
	}
	key('R')
	if len(src.cmds) != 6 || strings.Join(src.cmds[5], " ") != "runs recover r-7f3c" {
		t.Fatal(src.cmds)
	}
}

func TestUsageFlightRecorder(t *testing.T) {
	p := panelAt(t, TabRuns)
	p.view[TabRuns] = usageRuns
	r := &p.data.status.Runs[0]
	r.Task = r.ID
	if !strings.Contains(panelText(p), "Flight Recorder") || p.Update(key("F")) == nil {
		t.Fatal(panelText(p))
	}
	src := p.src.(*fakePanel)
	if len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "runs flight "+r.ID {
		t.Fatal(src.cmds)
	}
	r.Where, r.Previous, r.Worktree = "race", "r-a", "afk/"+r.ID
	if p.Update(key("D")) == nil || len(src.cmds) != 2 || strings.Join(src.cmds[1], " ") != "runs flight "+r.ID+" --diff" {
		t.Fatal(src.cmds)
	}
}

func TestUsageResumeFromHere(t *testing.T) {
	p := panelAt(t, TabRuns)
	p.view[TabRuns] = usageRuns
	r := &p.data.status.Runs[0]
	r.Task = r.ID
	src := p.src.(*fakePanel)
	p.Update(key("C"))
	if len(src.cmds) != 0 {
		t.Fatal("offered a missing checkpoint")
	}
	r.Checkpoint = true
	if !strings.Contains(panelText(p), "Resume from here") || p.Update(key("C")) == nil {
		t.Fatal(panelText(p))
	}
	if len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "resume "+r.ID {
		t.Fatal(src.cmds)
	}
}

func TestCheckpointCommand(t *testing.T) {
	cv := &Conversation{Harness: "claude", Label: "claude", Turn: 2}
	m, _ := pinnedCompose(t, cv, nil)
	count := 0
	m.opt.Checkpoint = func() string { count++; return "Saved checkpoint" }
	run(m, "/checkpoint")
	if count != 1 || m.notice != "Saved checkpoint" {
		t.Fatalf("calls %d: %s", count, m.notice)
	}
}
