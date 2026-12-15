package tui

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func TestContextText(t *testing.T) {
	for _, tc := range []struct {
		c    *session.Context
		want string
	}{
		{nil, "context unknown"},
		{&session.Context{Used: 412_300, Window: 1_000_000}, "context 412k of 1M (41%)"},
		{&session.Context{Used: 21_177, Window: 475_000}, "context 21k of 475k (4%)"},
		{&session.Context{Used: 38_000}, "context 38k · window unknown"},
		{&session.Context{Used: 950, Window: 200_000}, "context 950 of 200k (0%)"},
		{&session.Context{Used: 1_250_000, Window: 1_000_000}, "context 1.2M of 1M (100%)"},
	} {
		if got := ContextText(tc.c); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.c, got, tc.want)
		}
	}
}

// The line above the input says how full the conversation's session is,
// by its CLI's own figures, and /context says where they came from.
func TestConversationContextLineAndCommand(t *testing.T) {
	cv := &Conversation{Harness: "claude", Label: "claude / sonnet", Route: engine.Route{Harness: "claude", Model: "sonnet"}, Turn: 3,
		Context: &session.Context{Used: 450_000, Window: 1_000_000, Source: session.SourceClaudeStream}, Compactions: 2}
	m, _ := pinnedCompose(t, cv, nil)
	if got := convLineOf(m); got != "↳ claude / sonnet · same conversation · turn 3 · 45% of 1M · compacted 2×" {
		t.Errorf("line: %q", got)
	}
	run(m, "/context")
	if !strings.Contains(m.notice, "context 450k of 1M (45%), from the claude stream") || !strings.Contains(m.notice, "compacted it 2 times") {
		t.Errorf("/context: %q", m.notice)
	}

	cv = &Conversation{Harness: "codex", Label: "codex / gpt-5", Route: engine.Route{Harness: "codex", Model: "gpt-5"}, Turn: 2}
	m, _ = pinnedCompose(t, cv, nil)
	run(m, "/context")
	if !strings.Contains(m.notice, "codex reported no context figures") {
		t.Errorf("/context with nothing reported: %q", m.notice)
	}

	m, _ = pinnedCompose(t, nil, nil)
	run(m, "/context")
	if !strings.Contains(m.notice, "no conversation open") {
		t.Errorf("/context with no conversation: %q", m.notice)
	}
}

// /rollover ends the composer asking for a fresh session; it needs a
// conversation and no note already waiting. A waiting rollover note says
// so above the input.
func TestRolloverCommand(t *testing.T) {
	cv := &Conversation{Harness: "claude", Label: "claude / sonnet", Route: engine.Route{Harness: "claude", Model: "sonnet"}, Turn: 3}
	m, _ := pinnedCompose(t, cv, nil)
	typeText(m, "/rollover")
	m.Update(key("enter"))
	if d := m.Decision(); !d.Rollover {
		t.Errorf("decision %+v", d)
	}
	m, _ = pinnedCompose(t, nil, nil)
	run(m, "/rollover")
	if !strings.Contains(m.notice, "no conversation to roll over") {
		t.Errorf("no conversation: %q", m.notice)
	}
	m, _ = pinnedCompose(t, cv, nil)
	m.opt.Handoff = &Handoff{To: "claude", Path: "/tmp/n.md", Rollover: true}
	if got := convLineOf(m); !strings.HasPrefix(got, "↳ fresh claude session · the next task starts it after the note") {
		t.Errorf("line: %q", got)
	}
	run(m, "/rollover")
	if !strings.Contains(m.notice, "already waiting") {
		t.Errorf("a note waits: %q", m.notice)
	}
}

// /sessions ends the composer asking for the list; /open <#> for one of it.
func TestSessionsAndOpenCommands(t *testing.T) {
	m, _ := pinnedCompose(t, nil, nil)
	typeText(m, "/sessions")
	m.Update(key("enter"))
	if d := m.Decision(); !d.Sessions || !d.Cancelled {
		t.Errorf("/sessions: %+v", d)
	}
	m, _ = pinnedCompose(t, nil, nil)
	typeText(m, "/open 3")
	m.Update(key("enter"))
	if d := m.Decision(); !d.Open || d.OpenWhich != "3" {
		t.Errorf("/open 3: %+v", d)
	}
}

func TestAutomaticContinuationIsQuietUntilRequested(t *testing.T) {
	cv := &Conversation{Harness: "claude", Label: "claude", Turn: 6}
	m, _ := pinnedCompose(t, cv, nil)
	line := convLineOf(m)
	m.opt.Handoff = &Handoff{To: "claude", Rollover: true, Automatic: true, Link: 2, Reason: "window full", Path: "private.md"}
	if got := convLineOf(m); got != line {
		t.Fatal(got)
	}
	m.width = 48
	m.notice = m.contextCmd()
	if !strings.Contains(m.Render(), "private.md") {
		t.Fatal("editable path clipped at terminal width")
	}
	if got := m.contextCmd(); !strings.Contains(got, "window full") || !strings.Contains(got, "private.md") {
		t.Fatal(got)
	}
}

func TestContextMissingOllamaWindow(t *testing.T) {
	cv := &Conversation{Harness: "claude", Turn: 2, Route: engine.Route{LaunchClass: "claude-local", Engine: "ollama"},
		Context: &session.Context{Used: 12000, Source: session.SourceClaudeStream}}
	m, _ := pinnedCompose(t, cv, nil)
	if s := m.contextCmd(); !strings.Contains(s, "Ollama did not confirm") || strings.Contains(s, "claude reports no") {
		t.Fatal(s)
	}
}
