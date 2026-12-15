package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// afterTurnNow runs what follows a turn, with the settings in config.toml,
// and returns what it returned and what it printed.
func (h *here) afterTurnNow(t *testing.T, conv *conversation, draft string) (pend *tui.Handoff, notice string, r *ranHere, next *conversation, back string, rolled bool, out string) {
	t.Helper()
	s := sessionSettings(h.c, "")
	_, out = printed(t, func() {
		pend, notice, r, next, back, rolled = h.afterTurn(tui.Decision{RunHere: true, Prompt: draft}, conv, draft, nil, s)
	})
	return
}

func TestRolloverDue(t *testing.T) {
	s := config.Settings{Rollover: "auto", RolloverAt: 70}
	cv := &conversation{route: engine.Route{Harness: "claude"}}
	for _, tc := range []struct {
		ctx    *session.Context
		tokens int
		due    bool
	}{
		{nil, 0, false},
		{&session.Context{Used: 690_000, Window: 1_000_000}, 0, false},
		{&session.Context{Used: 700_000, Window: 1_000_000}, 0, true},
		// No window: only the token count can say.
		{&session.Context{Used: 900_000}, 0, false},
		{&session.Context{Used: 300_000}, 250_000, true},
		{&session.Context{Used: 200_000, Window: 1_000_000}, 250_000, false},
		{&session.Context{Used: 260_000, Window: 1_000_000}, 250_000, true},
	} {
		s.RolloverTokens = tc.tokens
		cv.ctx = tc.ctx
		if got := rolloverDue(s, cv) != ""; got != tc.due {
			t.Errorf("%+v with tokens %d: due %v, want %v", tc.ctx, tc.tokens, got, tc.due)
		}
	}
	s.Rollover = "off"
	cv.ctx = &session.Context{Used: 999_000, Window: 1_000_000}
	if rolloverDue(s, cv) != "" {
		t.Error("off still rolls over")
	}
}

// Past session.rollover_at, AFK asks the session for a summary, writes the
// note, and the next task starts a fresh session of the same CLI and
// model after it. The run records say where it came from.
func TestAConversationRollsOverAtTheThreshold(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_at = 10\n")
	summaryAsked := false
	stubs.answer = func(name string, argv []string) (string, int) {
		if slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, "close to its context limit") }) {
			summaryAsked = true
			return saidWithContext("We are adding a --since flag; tests left.", 160000, false), 0
		}
		return saidWithContext("done", 150000, false), 0
	}
	conv := h.began(t, "claude")
	conv.route.Model, conv.route.Effort = "sonnet", "high"
	pend, notice, _, next, _, rolled, out := h.afterTurnNow(t, conv, "")
	if !rolled || pend == nil || !pend.Rollover || pend.To != "claude" || pend.Model != "sonnet" || pend.Effort != "high" || pend.Link != 2 || pend.FromRun != conv.last || conv.last == "" {
		t.Fatalf("no rollover: %+v %q\n%s", pend, notice, out)
	}
	if next != conv || !summaryAsked || !strings.Contains(pend.Reason, "past session.rollover_at (10%)") || strings.Contains(out, pend.Path) || !pend.Automatic || notice != "" {
		t.Errorf("summary %v\n%s", summaryAsked, out)
	}
	b, _ := os.ReadFile(pend.Path)
	for _, want := range []string{"# Handoff from claude", "We are adding a --since flag", "add a flag"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the note lacks %q:\n%s", want, b)
		}
	}
	h.handoff = pend
	ran, fresh, draft, out := h.send(t, "write the tests", engine.RouteFlags{}, conv)
	if ran == nil || fresh == nil || fresh == conv || draft != "" {
		t.Fatalf("the fresh session's first turn: %+v\n%s", fresh, out)
	}
	argv := stubs.last()
	if filepath.Base(argv[0]) != "claude" || slices.Contains(argv, "--resume") || !slices.Contains(argv, "sonnet") || !slices.Contains(argv, "high") {
		t.Errorf("ran %q", argv)
	}
	if !strings.Contains(strings.Join(argv, "\x00"), "We are adding a --since flag") {
		t.Error("the note was not sent")
	}
	if ran.rec.Task != conv.first || ran.rec.Previous != conv.last {
		t.Fatal("rollover lost the task")
	}
	if ran.rec.Link != 2 || ran.rec.RolledFrom != conv.last || ran.rec.Handoff != pend.Path || fresh.link != 2 {
		t.Errorf("record: link %d from %q handoff %q", ran.rec.Link, ran.rec.RolledFrom, ran.rec.Handoff)
	}
	// Its next turn keeps the link, and says nothing of where it came from.
	ran, fresh, _, _ = h.send(t, "go on", engine.RouteFlags{}, fresh)
	if ran.rec.Link != 2 || ran.rec.RolledFrom != "" || fresh.link != 2 {
		t.Errorf("second turn: %d %q", ran.rec.Link, ran.rec.RolledFrom)
	}
}

// ask only says so; off says nothing; the summary is skipped when it is
// switched off.
func TestRolloverAskOffAndNoSummary(t *testing.T) {
	h, stubs, home := hereWith(t, "[session]\nrollover = \"ask\"\nrollover_at = 10\n")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("done", 150000, false), 0 }
	conv := h.began(t, "claude")
	pend, notice, _, _, _, rolled, _ := h.afterTurnNow(t, conv, "")
	if rolled || pend != nil || !strings.Contains(notice, "/rollover carries the conversation on") {
		t.Errorf("ask: %v %+v %q", rolled, pend, notice)
	}
	setConfig(t, home, "[session]\nrollover = \"off\"\nrollover_at = 10\n")
	if _, notice, _, _, _, rolled, _ := h.afterTurnNow(t, conv, ""); rolled || notice != "" {
		t.Errorf("off: %v %q", rolled, notice)
	}
	setConfig(t, home, "[session]\nrollover_at = 10\nrollover_summary = false\n")
	n := len(stubs.ran)
	if pend, _, _, _, _, rolled, out := h.afterTurnNow(t, conv, ""); !rolled || pend == nil || len(stubs.ran) != n {
		t.Errorf("no summary: rolled %v, ran %q\n%s", rolled, stubs.ran[n:], out)
	}
}

// A follow-up refused because the session is full rolls over at once: no
// summary (the session can't take one), and the refused prompt goes to the
// fresh session after the note.
func TestAFullSessionRollsOverAndTheTaskIsSentAgain(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("done", 45000, false), 0 }
	conv := h.began(t, "claude")
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n" +
			`{"type":"result","is_error":true,"result":"Prompt is too long"}` + "\n", 1
	}
	_, next, draft, _ := h.send(t, "add the tests", engine.RouteFlags{}, conv)
	if next != conv || draft != "add the tests" || !h.overflow {
		t.Fatalf("the full session's turn: draft %q overflow %v", draft, h.overflow)
	}
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("tests added", 30000, false), 0 }
	n := len(stubs.ran)
	pend, _, r, fresh, back, rolled, out := h.afterTurnNow(t, conv, draft)
	if !rolled || pend != nil || r == nil || fresh == nil || fresh == conv || back != "" {
		t.Fatalf("rolled %v pend %+v fresh %+v back %q\n%s", rolled, pend, fresh, back, out)
	}
	if len(stubs.ran) != n+1 || slices.Contains(stubs.last(), "--resume") {
		t.Errorf("ran %q (no summary, one fresh turn)", stubs.ran[n:])
	}
	if a := strings.Join(stubs.last(), "\x00"); !strings.Contains(a, "# Handoff from claude") || !strings.Contains(a, "add the tests") {
		t.Errorf("the fresh session was sent %q", stubs.last())
	}
	if !strings.Contains(out, "claude's session is full") || r.rec.Link != 2 || fresh.link != 2 {
		t.Errorf("record link %d\n%s", r.rec.Link, out)
	}
}

// A threshold below what a fresh session starts with doesn't roll over on
// every turn: the fresh session's first turn is kept, and AFK says why.
func TestAThresholdTooLowRollsOverOnce(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_at = 3\nrollover_summary = false\n")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 44000, false), 0 }
	conv := h.began(t, "claude")
	pend, _, _, _, _, rolled, _ := h.afterTurnNow(t, conv, "")
	if !rolled || pend == nil {
		t.Fatal("no first rollover")
	}
	h.handoff = pend
	_, fresh, _, out := h.send(t, "go on", engine.RouteFlags{}, conv)
	if fresh == nil || fresh.link != 2 || !strings.Contains(out, "same conversation · turn 2") {
		t.Fatalf("fresh: %+v\n%s", fresh, out)
	}
	pend, notice, _, _, _, rolled, _ := h.afterTurnNow(t, fresh, "")
	if rolled || pend != nil || !strings.Contains(notice, "below what a fresh session starts with") {
		t.Errorf("rolled again: %v %q", rolled, notice)
	}
}

func TestAThresholdTooLowStaysQuietLater(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_at = 3\nrollover_summary = false\n")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 44000, false), 0 }
	conv := h.began(t, "claude")
	pend, _, _, _, _, _, _ := h.afterTurnNow(t, conv, "")
	h.handoff = pend
	_, fresh, _, _ := h.send(t, "go on", engine.RouteFlags{}, conv)
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 46000, false), 0 }
	_, fresh, _, _ = h.send(t, "and on", engine.RouteFlags{}, fresh)
	if pend, _, _, _, _, rolled, _ := h.afterTurnNow(t, fresh, ""); rolled || pend != nil {
		t.Errorf("rolled again on turn %d", fresh.turns)
	}
}

// Review cases: a full session under ask waits for /rollover; a stopped
// turn never rolls over; an effort past high isn't pinned; a gateway
// conversation isn't rolled over yet; the overflow test reads the CLI's
// error, never its answer.
func TestRolloverGuards(t *testing.T) {
	h, stubs, home := hereWith(t, "[session]\nrollover = \"ask\"\n")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("done", 45000, false), 0 }
	conv := h.began(t, "claude")
	h.overflow, h.answered = true, false
	if pend, notice, r, _, back, rolled, _ := h.afterTurnNow(t, conv, "add tests"); rolled || pend != nil || r != nil || back != "add tests" || !strings.Contains(notice, "session is full: /rollover") {
		t.Errorf("ask on a full session: %v %q %q", rolled, back, notice)
	}

	setConfig(t, home, "[session]\nrollover_at = 3\nrollover_summary = false\n")
	h.overflow, h.answered = false, false
	if _, _, _, _, _, rolled, _ := h.afterTurnNow(t, conv, ""); rolled {
		t.Error("rolled over after a turn that didn't answer")
	}
	h.answered = true
	conv.route.Effort = "max"
	pend, _, _, _, _, rolled, _ := h.afterTurnNow(t, conv, "")
	if !rolled || pend.Effort != "" {
		t.Errorf("effort max went with the note: %+v", pend)
	}

	gw := *conv
	gw.route.LaunchClass, gw.route.GatewayURL = "claude-gateway", "http://gw:4000"
	if pend, notice, _, _, _, rolled, _ := h.afterTurnNow(t, &gw, ""); rolled || pend != nil || !strings.Contains(notice, "gateway or local") {
		t.Errorf("gateway: %v %q", rolled, notice)
	}

	// An answer that talks about a context limit, from a CLI that then
	// exits 1, is no overflow.
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"system","subtype":"init","session_id":"` + stubClaudeSession + `"}` + "\n" +
			`{"type":"result","is_error":false,"result":"Raise the context limit reached by the parser.","session_id":"` + stubClaudeSession + `"}` + "\n", 1
	}
	h.send(t, "go on", engine.RouteFlags{}, conv)
	if h.overflow {
		t.Error("an answer was read as an overflow")
	}
}

func TestPredictiveContinuationAndRearm(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_summary = false\n")
	used := 100000
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("latest", used, false), 0 }
	cv := h.began(t, "claude")
	used = 590000
	_, cv, _, _ = h.send(t, "continue", engine.RouteFlags{}, cv)
	for i := 0; i < 4; i++ {
		pend, notice, _, _, _, rolled, out := h.afterTurnNow(t, cv, "")
		if !rolled || pend == nil || !pend.Automatic || notice != "" || strings.Contains(out, "the note is") {
			t.Fatalf("step %d: %v %s %q", i, pend, out, notice)
		}
		if i == 0 && !strings.Contains(pend.Reason, "could fill") {
			t.Fatal(pend.Reason)
		}
		if !strings.Contains(pend.Original, "add a flag") || !strings.Contains(pend.Original, "latest") {
			t.Fatal("lost goal or answer")
		}
		used = 710000
		h.handoff = pend
		_, next, _, out := h.send(t, "follow up", engine.RouteFlags{}, cv)
		if next == nil || next.info(false).Turn != cv.info(false).Turn+1 || strings.Contains(out, "fresh session") || slices.Contains(stubs.last(), "--resume") {
			t.Fatalf("handoff %d: %s", i, out)
		}
		if _, _, _, _, _, rolled, _ := h.afterTurnNow(t, next, ""); rolled {
			t.Fatal("startup loop")
		}
		used = 750000
		_, cv, _, _ = h.send(t, "more", engine.RouteFlags{}, next)
	}
}
func TestAutomaticNoteRespectsEditsAndSkipsHotSummary(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("latest", 910000, false), 0 }
	cv := h.began(t, "claude")
	n := len(stubs.ran)
	pend, _, _, _, _, _, _ := h.afterTurnNow(t, cv, "")
	if pend == nil || len(stubs.ran) != n {
		t.Fatal("asked a near-full session for a summary")
	}
	if err := os.WriteFile(pend.Path, []byte("redacted"), 0600); err != nil {
		t.Fatal(err)
	}
	h.handoff = pend
	_, next, _, _ := h.send(t, "continue", engine.RouteFlags{}, cv)
	if next == nil || next.goal != "continue" || next.earlier != "redacted" {
		t.Fatal("edit ignored")
	}
}
func TestOverflowAfterToolActivityNeverReplays(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	cv := h.began(t, "claude")
	stubs.answer = func(string, []string) (string, int) {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Bash","input":{"command":"echo test"}}]}}
{"type":"result","is_error":true,"result":"Prompt is too long"}
`, 1
	}
	_, next, draft, out := h.send(t, "do once", engine.RouteFlags{}, cv)
	if h.overflow || draft != "do once" || next != cv || !strings.Contains(out, "after tool activity") {
		t.Fatalf("draft %q overflow %v: %s", draft, h.overflow, out)
	}
}

func TestAutomaticContinuationDoesNotOverrideANewHarness(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_summary=false\n")
	stubs.answer = func(name string, _ []string) (string, int) {
		if name == "claude" {
			return saidWithContext("private goal", 730000, false), 0
		}
		return said(name, "done"), 0
	}
	cv := h.began(t, "claude")
	pend, _, _, _, _, _, _ := h.afterTurnNow(t, cv, "")
	if pend == nil {
		t.Fatal("missing pending automatic note")
	}
	h.handoff = pend
	_, next, _, out := h.send(t, "new work", engine.RouteFlags{Harness: "codex"}, cv)
	if next == nil || next.route.Harness != "codex" || next.task == cv.task || strings.Contains(strings.Join(stubs.last(), " "), "private goal") {
		t.Fatalf("unexpected continuity after changing harness: %s", out)
	}
}

func TestPredictiveRolloverNeedsComparableReadings(t *testing.T) {
	s := config.Settings{Rollover: "auto", RolloverAt: 70}
	cv := &conversation{ctx: &session.Context{Used: 600000, Window: 1000000}, growth: 410000}
	if !strings.Contains(rolloverDue(s, cv), "could fill") {
		t.Fatal("missed growth")
	}
	s.RolloverAt = 0
	if rolloverDue(s, cv) != "" {
		t.Fatal("disabled threshold forecast a rollover")
	}
	s.RolloverAt = 70
	cv.ctx.Window = 0
	if rolloverDue(s, cv) != "" {
		t.Fatal("forecast without a window")
	}
	cv.ctx.Window = 1000000
	s.Rollover = "off"
	if rolloverDue(s, cv) != "" {
		t.Fatal("off forecast a rollover")
	}
}

func TestAutomaticHandoffHonorsNewModelAndEffort(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_summary=false\n")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("done", 720000, false), 0 }
	cv := h.began(t, "claude")
	cv.route.Model, cv.route.Effort = "sonnet", "high"
	pend, _, _, _, _, _, _ := h.afterTurnNow(t, cv, "")
	if pend == nil {
		t.Fatal("no automatic handoff")
	}
	for _, model := range []string{"opus", "anthropic/claude-opus-5-5"} {
		h.handoff = pend
		_, next, _, out := h.send(t, "continue", engine.RouteFlags{Model: model, Effort: "low"}, cv)
		argv := stubs.last()
		if next == nil || !slices.Contains(argv, "opus") || !slices.Contains(argv, "low") || slices.Contains(argv, "--resume") {
			t.Fatalf("%q\n%s", argv, out)
		}
	}

}

func TestNoGrowthForecastAcrossFailedModelChange(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 320000, false), 0 }
	cv := h.began(t, "claude")
	cv.route.Model = "sonnet"
	stubs.answer = func(string, []string) (string, int) {
		s := strings.ReplaceAll(saidWithContext("connection lost", 300000, false), "claude-sonnet", "claude-opus")
		return strings.Replace(s, `"is_error":false`, `"is_error":true`, 1), 1
	}
	_, same, _, out := h.send(t, "try opus", engine.RouteFlags{Model: "opus"}, cv)
	if same != cv || cv.ctx == nil || cv.ctx.Used != 300000 || cv.ctxModel != "opus" || cv.route.Model != "sonnet" {
		t.Fatalf("model %s: %s", cv.ctxModel, out)
	}
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("ok", 650000, false), 0 }
	_, next, _, _ := h.send(t, "continue", engine.RouteFlags{Model: "sonnet"}, cv)
	if next == nil || next.growth != 0 || rolloverDue(sessionSettings(h.c, ""), next) != "" {
		t.Fatal("forecast across failed model change")
	}
}

func TestAutomaticNoteStaysOffOtherModelRoutes(t *testing.T) {
	h, stubs, _ := hereWith(t, "[session]\nrollover_summary=false\n")
	stubs.answer = func(name string, _ []string) (string, int) {
		if name == "claude" {
			return saidWithContext("private history", 720000, false), 0
		}
		return said(name, "new task"), 0
	}
	cv := h.began(t, "claude")
	pend, _, _, _, _, _, _ := h.afterTurnNow(t, cv, "")
	if pend == nil {
		t.Fatal("no handoff")
	}
	h.handoff = pend
	_, next, draft, out := h.send(t, "start here", engine.RouteFlags{Model: "gpt-6.1-sol"}, cv)
	if draft != "" || next == nil || next.route.Harness != "codex" || next.task == cv.task || strings.Contains(strings.Join(stubs.last(), " "), "private history") || slices.Contains(stubs.last(), stubClaudeSession) {
		t.Fatal(out)
	}
}

func TestContextPolicyReflectsSettings(t *testing.T) {
	for _, tc := range []struct {
		s    config.Settings
		want string
	}{
		{config.Settings{}, "Follow-ups are off"},
		{config.Settings{SessionFollow: true, Rollover: "off"}, "Automatic rollover is off"},
		{config.Settings{SessionFollow: true, Rollover: "auto"}, "No proactive"},
		{config.Settings{SessionFollow: true, Rollover: "ask", RolloverAt: 65}, "suggests /rollover"},
		{config.Settings{SessionFollow: true, Rollover: "auto", RolloverAt: 70, RolloverTokens: 40000}, "70% of the window or 40k tokens"},
	} {
		if got := contextPolicy(tc.s, false); !strings.Contains(got, tc.want) {
			t.Fatal(got)
		}
	}
}

func TestContextPolicyForWarnOnly(t *testing.T) {
	for _, mode := range []string{"ask", "auto", "off"} {
		got := contextPolicy(config.Settings{SessionFollow: true, Rollover: mode, RolloverAt: 70}, true)
		if strings.Contains(got, "/rollover") || !strings.Contains(got, "before /new") || strings.Contains(got, "warns at 70%") != (mode != "off") {
			t.Fatal(got)
		}
	}
}
