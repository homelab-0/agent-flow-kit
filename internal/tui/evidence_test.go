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
