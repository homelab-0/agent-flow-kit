package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// switchNow runs /switch to name for conv and returns the handoff, the
// notice and what was printed.
func (h *here) switchNow(t *testing.T, name string, conv *conversation) (*tui.Handoff, string, string) {
	t.Helper()
	var hd *tui.Handoff
	var notice string
	_, out := printed(t, func() { hd, notice = h.switchTo(tui.Decision{Switch: name}, conv) })
	return hd, notice, out
}

// A conversation that began on Claude Code moves to Codex: the note holds
// the prompts, the answers and the change made, it is shown first, and
// the next task goes to Codex after it as a new conversation.
func TestSwitchCarriesTheConversationToAnotherCLI(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	stubs.answer = func(name string, _ []string) (string, int) {
		if name == "claude" {
			// The CLI changes a file while it works.
			_ = os.WriteFile("report.go", []byte("package report\n\nfunc Total() int { return 42 }\n"), 0o644)
		}
		return said(name, "answer from "+name), 0
	}
	conv := h.began(t, "claude")
	_, conv, _, _ = h.send(t, "now add a test", engine.RouteFlags{}, conv)
	if conv == nil || len(conv.log) != 2 || conv.log[1].Prompt != "now add a test" || conv.log[1].Answer != "answer from claude" {
		t.Fatalf("turns kept: %+v", conv)
	}
	hd, notice, out := h.switchNow(t, "codex", conv)
	if hd == nil || hd.To != "codex" {
		t.Fatalf("no handoff: %q\n%s", notice, out)
	}
	if !strings.HasPrefix(hd.Path, filepath.Join(home, ".config", "afk", "state", "handoff")+string(filepath.Separator)) {
		t.Errorf("note at %s", hd.Path)
	}
	if fi, err := os.Stat(hd.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("note file: %v %v", fi, err)
	}
	for _, want := range []string{"# Handoff from claude", "add a flag", "now add a test", "answer from claude", "- report.go", "+func Total() int { return 42 }"} {
		if !strings.Contains(out, want) {
			t.Errorf("the note shown lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(notice, "the next task goes to codex after this note") {
		t.Errorf("notice %q", notice)
	}
	// You edit the note before the next task: the edit is what is sent.
	b, _ := os.ReadFile(hd.Path)
	if err := os.WriteFile(hd.Path, append(b, []byte("\nMy own line for codex.\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	h.handoff = hd
	ran, next, draft, out := h.send(t, "finish it", engine.RouteFlags{}, nil)
	if ran == nil || next == nil || next.route.Harness != "codex" || draft != "" {
		t.Fatalf("handoff turn: %+v %+v %q\n%s", ran, next, draft, out)
	}
	argv := strings.Join(stubs.last(), "\x00")
	if filepath.Base(stubs.last()[0]) != "codex" || strings.Contains(argv, "resume") {
		t.Errorf("ran %q", stubs.last())
	}
	for _, want := range []string{"# Handoff from claude", "My own line for codex.", "## The task now\n\nfinish it"} {
		if !strings.Contains(argv, want) {
			t.Errorf("codex was not sent %q: %q", want, stubs.last())
		}
	}
	if h.handoff != nil || ran.rec.Handoff != hd.Path {
		t.Errorf("handoff left %+v, record %q", h.handoff, ran.rec.Handoff)
	}
	if len(next.log) != 1 || next.log[0].Prompt != "finish it" {
		t.Errorf("the new conversation's turns: %+v", next.log)
	}
}

// A turn that can't read the note sends nothing, and keeps the task.
func TestAHandoffNoteThatIsGoneSendsNothing(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	hd, _, _ := h.switchNow(t, "codex", conv)
	if err := os.WriteFile(hd.Path, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.handoff = hd
	n := len(stubs.ran)
	ran, _, draft, out := h.send(t, "finish it", engine.RouteFlags{}, nil)
	if ran != nil || len(stubs.ran) != n || draft != "finish it" || h.handoff == nil || !strings.Contains(out, "is empty") {
		t.Errorf("ran %v, draft %q, handoff %+v\n%s", ran, draft, h.handoff, out)
	}
}

func TestSwitchRefusals(t *testing.T) {
	h, _, _ := hereWith(t, "")
	if hd, notice, _ := h.switchNow(t, "codex", nil); hd != nil || !strings.Contains(notice, "no conversation to move") {
		t.Errorf("no conversation: %q", notice)
	}
	conv := h.began(t, "claude")
	if hd, notice, _ := h.switchNow(t, "agy", conv); hd != nil || !strings.Contains(notice, "agy is not installed here") {
		t.Errorf("not installed: %q", notice)
	}
}

// A follow-up that fails on a limit offers /switch, unless
// route.failover keeps conversations where they are.
func TestALimitInAFollowUpOffersTheSwitch(t *testing.T) {
	for _, tc := range []struct {
		config string
		offer  bool
	}{{"", true}, {"[route]\nfailover = \"none\"\n", false}} {
		h, stubs, _ := hereWith(t, tc.config)
		conv := h.began(t, "claude")
		stubs.answer = func(name string, _ []string) (string, int) {
			return `{"type":"result","is_error":true,"result":"Claude AI usage limit reached","session_id":"` + stubClaudeSession + `"}` + "\n", 1
		}
		_, _, draft, out := h.send(t, "and then", engine.RouteFlags{}, conv)
		got := strings.Contains(out, "claude hit a limit. /switch codex carries this conversation on there")
		if got != tc.offer || draft != "and then" {
			t.Errorf("config %q: offer %v, draft %q\n%s", tc.config, got, draft, out)
		}
		if slices.Contains(stubs.names(), "codex") {
			t.Errorf("the follow-up moved by itself: %v", stubs.names())
		}
	}
}

func TestSwitchMovesThePins(t *testing.T) {
	f := engine.RouteFlags{Harness: "claude", Model: "opus", Effort: "high"}
	if n := switchPins(&f, "codex"); f.Harness != "codex" || f.Model != "" || f.Effort != "high" || !strings.Contains(n, "moves to codex") {
		t.Errorf("%+v %q", f, n)
	}
	f = engine.RouteFlags{Model: "opus"}
	if n := switchPins(&f, "codex"); f.Model != "" || !strings.Contains(n, "lifted") {
		t.Errorf("%+v %q", f, n)
	}
	f = engine.RouteFlags{Harness: "codex", Model: "gpt-6.1-sol"}
	if n := switchPins(&f, "codex"); f.Model != "gpt-6.1-sol" || n != "" {
		t.Errorf("%+v %q", f, n)
	}
}

// The turn after a handoff carries on the new conversation, and a second
// /switch hands over all of it, the first CLI's turns included.
func TestASecondSwitchHandsOverEverything(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.installed["grok"] = true
	conv := h.began(t, "claude")
	hd, _, _ := h.switchNow(t, "codex", conv)
	h.handoff = hd
	_, next, _, out := h.send(t, "finish it", engine.RouteFlags{}, conv)
	if next == nil || next.route.Harness != "codex" || len(next.log) != 2 {
		t.Fatalf("handoff turn: %+v\n%s", next, out)
	}
	_, next2, _, out := h.send(t, "and the tests", engine.RouteFlags{}, next)
	if filepath.Base(stubs.last()[0]) != "codex" || next2 == nil || next2.first != next.first {
		t.Fatalf("the turn after: %+v\n%s", next2, out)
	}
	_, _, out = h.switchNow(t, "grok", next2)
	for _, want := range []string{"add a flag", "finish it", "and the tests"} {
		if !strings.Contains(out, want) {
			t.Errorf("the second note lacks %q:\n%s", want, out)
		}
	}
}

// A handoff turn that fails, or that can't be routed, keeps the note, the
// conversation it came from, and the task.
func TestAFailedHandoffTurnKeepsEverything(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	hd, _, _ := h.switchNow(t, "codex", conv)
	h.handoff = hd
	stubs.answer = func(string, []string) (string, int) { return "", 1 }
	_, next, draft, out := h.send(t, "finish it", engine.RouteFlags{}, conv)
	if next != conv || h.handoff == nil || draft != "finish it" {
		t.Errorf("failed: conv %+v, handoff %+v, draft %q\n%s", next, h.handoff, draft, out)
	}
	// Codex is gone: nothing can be routed there.
	delete(stubs.installed, "codex")
	_, next, draft, out = h.send(t, "finish it", engine.RouteFlags{}, conv)
	if next != conv || h.handoff == nil || draft != "finish it" || !strings.Contains(out, "the handoff note is kept") {
		t.Errorf("unroutable: conv %+v, handoff %+v, draft %q\n%s", next, h.handoff, draft, out)
	}
}

// A stopped turn is part of the conversation, so it is in the note too.
func TestAStoppedTurnIsInTheNote(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	conv := h.began(t, "claude")
	stubs.stop = func(string, []string) bool { return true }
	_, next, _, out := h.send(t, "the long part", engine.RouteFlags{}, conv)
	if next == nil || len(next.log) != 2 || next.log[1].Prompt != "the long part" || !strings.Contains(next.log[1].Answer, "(stopped before it finished)") {
		t.Fatalf("%+v\n%s", next, out)
	}
}
