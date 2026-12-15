package tui

import (
	"strings"
	"testing"
)

func TestEvidenceAndRecheckStayLocal(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.RunHere = true
	m.opt.LastEvidence = "Reads 1"
	m.opt.RecheckDraft = "Check the source"
	m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
	typeText(m, "/show proof")
	press(m, "enter")
	if m.cin.Value() != "/evidence" {
		t.Fatal(m.cin.Value())
	}
	press(m, "enter")
	if !strings.Contains(m.notice, "Reads 1") || !strings.Contains(m.notice, "/recheck") || m.Decision().RunHere {
		t.Fatal(m.notice)
	}
	typeText(m, "/recheck")
	press(m, "enter")
	if m.cin.Value() != "Check the source" || m.Decision().RunHere || m.st != sCompose {
		t.Fatal(m.Render())
	}
	press(m, "esc")
	if m.cin.Value() != "" {
		t.Fatal("could not discard draft")
	}
	typeText(m, "/new")
	press(m, "enter")
	typeText(m, "/recheck")
	press(m, "enter")
	if m.cin.Value() != "" || m.Decision().RunHere || !strings.Contains(m.notice, "previous answer") {
		t.Fatal(m.Render())
	}
}

func TestEvidenceLeavesPromptVisible(t *testing.T) {
	m, _ := composeModel(t, 40, false)
	m.height = 6
	m.opt.RunHere = true
	m.opt.LastEvidence = "Last answer r-17e8 · Reads 0 · file edits 0 · test commands 0 completed, 0 failed · Git changes unknown · Check again · no matching read observed"
	m.opt.RecheckDraft = "Use the Read tool. Quote the exact lines and correct errors. No edits."
	m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
	for _, cmd := range []string{"/evidence", "/recheck"} {
		typeText(m, cmd)
		press(m, "enter")
		rows := m.composeLines()
		if len(rows) > 6 || !strings.Contains(m.Render(), "▏") {
			t.Fatalf("%s filled %d lines\n%s", cmd, len(rows), m.Render())
		}
	}
}

func TestRecheckFollowsHarnessSelection(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.RunHere = true
	m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
	m.opt.LastEvidence = "Reads 0"
	m.opt.RecheckDraft = "Read the file"
	m.command("/harness codex")
	if strings.Contains(m.command("/evidence"), "/recheck") {
		t.Fatal("offered recheck on a new agent")
	}
	typeText(m, "/recheck")
	press(m, "enter")
	if m.cin.Value() != "" || m.Decision().RunHere {
		t.Fatal("drafted on a new agent")
	}
	m.command("/harness claude")
	typeText(m, "/recheck")
	press(m, "enter")
	if m.cin.Value() != m.opt.RecheckDraft || m.Decision().RunHere {
		t.Fatal("missing draft on original agent")
	}
}
