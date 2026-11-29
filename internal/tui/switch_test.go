package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSwitchEndsTheComposerWithTheCLI(t *testing.T) {
	m := followModel(t, &Conversation{Harness: "claude", Label: "claude / opus", Turn: 3})
	send(m, "/switch --summary codex")
	if d := m.Decision(); d.Switch != "codex" || !d.SwitchSummary || d.RunHere {
		t.Fatalf("%+v", d)
	}
	for _, tc := range []struct{ cmd, want string }{
		{"/switch claude", "already with claude"},
		{"/switch", "switch to which CLI?"},
		{"/switch codex grok", "takes one CLI"},
		{"/switch --fast codex", "--summary"},
	} {
		m := followModel(t, &Conversation{Harness: "claude", Label: "claude / opus", Turn: 3})
		send(m, tc.cmd)
		if d := m.Decision(); d.Switch != "" {
			t.Errorf("%s: %+v", tc.cmd, d)
		}
		if s := ansi.Strip(m.Render()); !strings.Contains(s, tc.want) {
			t.Errorf("%s:\n%s", tc.cmd, s)
		}
	}
	m = followModel(t, nil)
	send(m, "/switch codex")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "no conversation to move") || m.Decision().Switch != "" {
		t.Errorf("no conversation:\n%s", s)
	}
}

func TestAWaitingHandoffIsShownAndNewDropsIt(t *testing.T) {
	m := followModel(t, nil)
	m.opt.Handoff = &Handoff{To: "codex", Path: "/tmp/note.md"}
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "handoff to codex") {
		t.Errorf("handoff line:\n%s", s)
	}
	send(m, "/new")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "handoff to codex dropped") || m.opt.Handoff != nil {
		t.Errorf("after /new:\n%s", s)
	}
	send(m, "x")
	if d := m.Decision(); !d.Fresh {
		t.Errorf("%+v", d)
	}
}

// /switch back to the conversation's own CLI drops a waiting note.
func TestSwitchBackDropsTheNote(t *testing.T) {
	m := followModel(t, &Conversation{Harness: "claude", Label: "claude / opus", Turn: 3})
	m.opt.Handoff = &Handoff{To: "codex", Path: "/tmp/note.md"}
	send(m, "/switch claude")
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "handoff dropped: the conversation stays with claude") || m.opt.Handoff != nil {
		t.Errorf("%s", s)
	}
	send(m, "go on")
	if d := m.Decision(); !d.DropHandoff || d.Switch != "" || !d.RunHere {
		t.Errorf("%+v", d)
	}
}

// While a note waits, the route card doesn't open: it would start a CLI
// without the note.
func TestTheRouteCardWaitsBehindANote(t *testing.T) {
	m := followModel(t, &Conversation{Harness: "claude", Label: "claude / opus", Turn: 2})
	m.opt.Handoff = &Handoff{To: "codex", Path: "/tmp/note.md"}
	typeText(m, "a task")
	m.Update(key("ctrl+o"))
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "a handoff note to codex waits") || m.Decision().Launch {
		t.Errorf("%s", s)
	}
}

// Dropping a note puts back the pins /switch moved, and a pin typed after
// that holds.
func TestDroppingANotePutsThePinsBack(t *testing.T) {
	for _, drop := range []string{"/new", "/switch claude"} {
		m := followModel(t, &Conversation{Harness: "claude", Label: "claude / opus", Turn: 2})
		m.opt.Flags.Harness = "codex" // moved by /switch
		m.opt.Handoff = &Handoff{To: "codex", Path: "/tmp/note.md", PinHarness: "claude", PinModel: "opus"}
		send(m, drop)
		if f := m.opt.Flags; f.Harness != "claude" || f.Model != "opus" {
			t.Errorf("%s: %+v", drop, f)
		}
		send(m, "/harness grok")
		send(m, "go on")
		if d := m.Decision(); d.Flags.Harness != "grok" {
			t.Errorf("%s: a later pin: %+v", drop, d.Flags)
		}
	}
}
