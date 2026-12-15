package tui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"strings"
	"testing"
)

func TestPendingEndpointNoteKeepsSelection(t *testing.T) {
	m, _ := composeModel(t, 100, false)
	m.opt.RunHere = true
	m.opt.Conversation = &Conversation{Harness: "claude", Turn: 2}
	m.opt.Handoff = &Handoff{To: "claude", Model: "local-test", Automatic: true, Rollover: true, Endpoint: &engine.Route{Harness: "claude", Model: "local-test"}}
	for _, command := range []string{"/route", "/model other", "/harness codex"} {
		if got := m.command(command); !strings.Contains(got, "/new") || m.opt.Conversation.Reroute || m.opt.Flags.Harness != "" || m.opt.Flags.Model != "" {
			t.Fatalf("%s: %s", command, got)
		}
	}
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "Continuing with claude / local-test") {
		t.Fatal(s)
	}
	m.command("/new")
	if m.opt.Handoff != nil {
		t.Fatal("note retained")
	}
}
