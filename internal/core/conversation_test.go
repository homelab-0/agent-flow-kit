package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

const (
	claudeSession = "3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44"
	codexSession  = "0199a213-81c0-7800-8aa1-bbab2a035a53"
)

// A CLI that answers in its own stream format and names its session.
func talks(argv []string) ([]byte, []byte, int) {
	if filepath.Base(argv[0]) == "codex" {
		return []byte(`{"type":"thread.started","thread_id":"` + codexSession + `"}
{"type":"item.started","item":{"id":"i1","type":"command_execution","command":"ls"}}
{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"ls","exit_code":0}}
{"type":"item.completed","item":{"id":"i2","type":"agent_message","text":"from codex"}}
{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}
`), nil, 0
	}
	return []byte(`{"type":"system","subtype":"init","session_id":"` + claudeSession + `"}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"a.go"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"from claude"}]}}
{"type":"result","is_error":false,"result":"from claude","session_id":"` + claudeSession + `"}
`), nil, 0
}

// first runs a first turn pinned to a CLI and returns its conversation.
func first(t *testing.T, c *Core, name string) *Conversation {
	t.Helper()
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "add a flag", Flags: engine.RouteFlags{Harness: name}}, nil)
	if err != nil || !res.OK || res.Continued || !session.ValidID(res.Session) {
		t.Fatalf("first turn on %s: %+v %v", name, res, err)
	}
	return &Conversation{Route: res.Route, Session: res.Session}
}

func TestAFollowUpCarriesOnTheSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	for name, sess := range map[string]string{"claude": claudeSession, "codex": codexSession} {
		c, ran, _ := printCore(t, talks)
		cv := first(t, c, name)
		if cv.Session != sess {
			t.Fatalf("%s session %q", name, cv.Session)
		}
		var steps []string
		res, err := c.Print(context.Background(), PrintRequest{Prompt: "now add a test", Continue: cv,
			Events: func(_ engine.Route, ev session.Event) {
				if ev.Kind == session.Tool && ev.Step.Status == session.StepDone {
					steps = append(steps, ev.Step.Line())
				}
			}}, nil)
		if err != nil || !res.OK || !res.Continued || res.Route.Harness != name || res.Route.Model != cv.Route.Model {
			t.Fatalf("%s follow-up: %+v %v", name, res, err)
		}
		argv := (*ran)[len(*ran)-1]
		at := slices.Index(argv, sess)
		prompt := slices.Index(argv, "now add a test")
		if at < 0 || prompt != len(argv)-1 || at > prompt {
			t.Fatalf("%s argv %q", name, argv)
		}
		switch name {
		case "claude":
			// claude -p ... --resume <id> -- prompt
			if argv[at-1] != "--resume" || !slices.Contains(argv, "-p") {
				t.Errorf("claude argv %q", argv)
			}
		case "codex":
			// codex exec <the run's flags> resume <id> -- prompt
			if argv[1] != "exec" || argv[at-1] != "resume" || slices.Index(argv, "--json") > at || slices.Index(argv, "--sandbox") > at {
				t.Errorf("codex argv %q", argv)
			}
		}
		if len(steps) != 1 {
			t.Errorf("%s steps %q", name, steps)
		}
		// The first turn's command has no session in it.
		if slices.Contains((*ran)[0], sess) {
			t.Errorf("%s first argv %q", name, (*ran)[0])
		}
	}
}

// A follow-up that fails is reported: the conversation is on that CLI, so
// no other route takes the prompt.
func TestAFollowUpIsNeverMovedToAnotherRoute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	fail := false
	c, ran, _ := printCore(t, func(argv []string) ([]byte, []byte, int) {
		if fail {
			return []byte(`{"type":"result","is_error":true,"result":"429 rate limit exceeded"}`), nil, 1
		}
		return talks(argv)
	})
	cv := first(t, c, "claude")
	fail = true
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, func(s string) { notes = append(notes, s) })
	if err != nil || res.OK || !res.Continued || res.Attempts != 1 || len(*ran) != 2 {
		t.Fatalf("%+v %v, ran %d", res, err, len(*ran))
	}
	for _, n := range notes {
		if strings.Contains(n, "trying") {
			t.Errorf("a follow-up was moved: %q", n)
		}
	}
}

// A pinned model or effort goes with the follow-up; the CLI stays.
func TestAFollowUpTakesAPinnedModel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, talks)
	cv := first(t, c, "claude")
	other := "sonnet"
	if cv.Route.Model == other {
		other = "opus"
	}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Model: other, Effort: "low"}}, nil)
	if err != nil || !res.OK || !res.Continued || res.Route.Harness != "claude" {
		t.Fatalf("%+v %v", res, err)
	}
	argv := (*ran)[1]
	if res.Route.Model != other || !slices.Contains(argv, other) || slices.Contains(argv, cv.Route.Model) {
		t.Errorf("the pinned model %s was not the one run: route %s, argv %q", other, res.Route.Model, argv)
	}
	if !slices.Contains(argv, claudeSession) || !slices.Contains(argv, "low") {
		t.Errorf("argv %q", argv)
	}
}

// /model with a model only another CLI serves, typed in a conversation.
// Outside one, a model pinned alone goes to the CLI that serves it, and so
// it does here: the conversation's CLI is never run with a model it does
// not have, and its refusal never sets the other CLI's model aside.
func TestAModelOfAnotherCLIStartsAConversationThere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, signals := printCore(t, func(argv []string) ([]byte, []byte, int) {
		if filepath.Base(argv[0]) == "claude" && slices.Contains(argv, "gpt-6.1-sol") {
			return []byte(`{"type":"result","is_error":true,"result":"model_not_found: gpt-6.1-sol"}`), nil, 1
		}
		return talks(argv)
	})
	cv := first(t, c, "claude")
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Model: "gpt-6.1-sol"}}, nil)
	if err != nil || !res.OK || res.Continued || res.Route.Harness != "codex" || res.Route.Model != "gpt-6.1-sol" || res.Session != codexSession {
		t.Fatalf("%+v %v", res, err)
	}
	last := (*ran)[len(*ran)-1]
	if len(*ran) != 2 || filepath.Base(last[0]) != "codex" || slices.Contains(last, claudeSession) {
		t.Errorf("ran %q", *ran)
	}
	if b, _ := os.ReadFile(signals); strings.Contains(string(b), "gpt-6.1-sol") {
		t.Errorf("the model was set aside:\n%s", b)
	}
	// Pinned with its CLI, the same: a new conversation there.
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Harness: "codex"}}, nil)
	if err != nil || !res.OK || res.Continued || res.Route.Harness != "codex" {
		t.Fatalf("pinned to codex: %+v %v", res, err)
	}
	if last := (*ran)[len(*ran)-1]; filepath.Base(last[0]) != "codex" || slices.Contains(last, claudeSession) || slices.Contains(last, "resume") {
		t.Errorf("pinned to codex: %q", last)
	}
}

// A model more than one CLI serves stays with the conversation's CLI when
// it is one of them; outside a conversation AFK asks which.
func TestAModelTheConversationsCLIServesStaysInIt(t *testing.T) {
	installed := []string{"claude", "codex", "opencode", "pi"}
	both := map[string]string{"codex": "gpt-6.1-sol", "opencode": "openai/gpt-6.1-sol"}
	for _, c := range []struct {
		served     map[string]string
		stay       string
		harness, m string
		problem    string
	}{
		{both, "opencode", "opencode", "openai/gpt-6.1-sol", ""},
		{both, "codex", "codex", "gpt-6.1-sol", ""},
		{both, "claude", "", "", "served by codex and opencode; choose one with --harness"},
		{both, "", "", "", "served by codex and opencode; choose one with --harness"},
		{map[string]string{"codex": "gpt-6.1-sol"}, "claude", "codex", "gpt-6.1-sol", ""},
		{map[string]string{"codex": "gpt-6.1-sol"}, "", "codex", "gpt-6.1-sol", ""},
		{nil, "claude", "", "", "no installed CLI is known to serve gpt-6.1-sol"},
	} {
		h, m, err := servingCLI("gpt-6.1-sol", c.served, c.stay, installed)
		if c.problem != "" {
			if err == nil || !strings.Contains(err.Error(), c.problem) {
				t.Errorf("stay %q among %v: %v", c.stay, c.served, err)
			}
			continue
		}
		if err != nil || h != c.harness || m != c.m {
			t.Errorf("stay %q among %v: %s / %s %v", c.stay, c.served, h, m, err)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	// As the decision takes it: the conversation's CLI doesn't serve the
	// model, so the one that does; a CLI pinned by hand is not moved.
	c, _, _ := printCore(t, talks)
	d, err := c.decide(context.Background(), engine.RouteFlags{Model: "gpt-6.1-sol", Stay: "claude"}, "x")
	if err != nil || d.pinH != "codex" || d.pinM != "gpt-6.1-sol" {
		t.Fatalf("%+v %v", d, err)
	}
	d, err = c.decide(context.Background(), engine.RouteFlags{Harness: "claude", Stay: "codex"}, "x")
	if err != nil || d.pinH != "claude" {
		t.Fatalf("%+v %v", d, err)
	}
}

// Continued says a CLI carried the conversation on. A follow-up whose
// launch is refused runs nothing, so it is not that.
func TestContinuedNeedsARun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, talks)
	cv := first(t, c, "claude")
	before := len(*ran)
	// A --pass flag AFK doesn't take: the plan is refused.
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Pass: []string{"--permission-mode", "plan"}}, nil)
	if err != nil || res.OK || res.Attempts != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if len(*ran) != before {
		t.Fatalf("the CLI ran: %q", (*ran)[len(*ran)-1])
	}
	if res.Continued {
		t.Errorf("no CLI was run (%q), and the result says the conversation was carried on", res.Error)
	}
}

// /route: the router picks again. Its pick decides whether the turn stays
// in the conversation.
func TestARoutedAgainFollowUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, talks)
	// What the router picks for this prompt with nothing pinned.
	free, err := c.Print(context.Background(), PrintRequest{Prompt: "next"}, nil)
	if err != nil || !free.OK {
		t.Fatalf("%+v %v", free, err)
	}
	picked := free.Route.Harness
	otherName := "codex"
	if picked == "codex" {
		otherName = "claude"
	}
	// A conversation with the CLI the router picks: the turn stays in it.
	same := first(t, c, picked)
	same.Reroute = true
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: same}, nil)
	if err != nil || !res.OK || !res.Continued || !slices.Contains((*ran)[len(*ran)-1], same.Session) {
		t.Fatalf("same CLI: %+v %v", res, err)
	}
	// A conversation with another CLI: the turn goes where the router
	// says, as a new conversation, and the old session is not sent there.
	other := first(t, c, otherName)
	other.Reroute = true
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: other}, nil)
	if err != nil || !res.OK || res.Continued || res.Route.Harness != picked {
		t.Fatalf("other CLI: %+v %v", res, err)
	}
	if argv := (*ran)[len(*ran)-1]; slices.Contains(argv, other.Session) || slices.Contains(argv, "resume") || slices.Contains(argv, "--resume") {
		t.Errorf("the old session went to another CLI: %q", argv)
	}
}

func TestAFollowUpNeedsAConversationTheCLICanCarryOn(t *testing.T) {
	c, ran, _ := printCore(t, talks)
	for _, cv := range []*Conversation{
		{Route: engine.Route{Harness: "claude"}, Session: ""},
		{Route: engine.Route{Harness: "claude"}, Session: "--dangerously-skip-permissions"},
		{Route: engine.Route{Harness: ""}, Session: claudeSession},
		{Route: engine.Route{Harness: "opencode", Model: "x"}, Session: "ses_01HZX"},
	} {
		if _, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, nil); ExitCode(err) != 2 {
			t.Errorf("%+v: %v", cv, err)
		}
	}
	if len(*ran) != 0 {
		t.Errorf("something ran: %q", *ran)
	}
	if !CanContinue("claude") || !CanContinue("codex") || CanContinue("opencode") || CanContinue("nope") {
		t.Error("CanContinue")
	}
	// Neither command has been run against an install yet; when one has,
	// its manifest says so and this changes with it.
	if ContinueChecked("claude") || ContinueChecked("codex") || ContinueChecked("opencode") {
		t.Error("a continue command is marked checked")
	}
}

// ContinuePlan is the plan of a follow-up; LaunchPlan never carries a
// session.
func TestContinuePlan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _, _ := printCore(t, talks)
	cv := first(t, c, "codex")
	plan, err := c.ContinuePlan(context.Background(), cv.Route, "auto", nil, "next", cv.Session)
	if err != nil || !slices.Contains(plan.Argv, cv.Session) {
		t.Fatalf("%+v %v", plan, err)
	}
	if _, err := c.ContinuePlan(context.Background(), cv.Route, "auto", nil, "next", "-x"); err == nil {
		t.Error("a session id that reads as an option was planned")
	}
	r := cv.Route
	r.Harness, r.Model = "opencode", "x"
	if _, err := c.ContinuePlan(context.Background(), r, "auto", nil, "next", "ses_01HZX"); err == nil {
		t.Error("a CLI with no continue command was planned")
	}
}

func TestRequiredContinuationRejectsNewSessionAndModeChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, talks)
	cv := first(t, c, "claude")
	for _, req := range []PrintRequest{
		{Prompt: "fix", Flags: engine.RouteFlags{Harness: "claude", Perm: "edits"}},
		{Prompt: "fix", Continue: cv, Flags: engine.RouteFlags{Perm: "read-only"}},
		{Prompt: "fix", Continue: cv, Flags: engine.RouteFlags{Harness: "codex", Perm: "edits"}},
	} {
		req.RequireContinuationMode = "edits"
		res, err := c.Print(t.Context(), req, nil)
		if err != nil || !res.AdmissionDenied || res.Launched || len(*ran) != 1 {
			t.Fatalf("unexpected repair: %+v %v", res, err)
		}
	}
}

func TestContinuationLastGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, talks)
	cv := first(t, c, "claude")
	req := PrintRequest{Prompt: "fix", Continue: cv, Flags: engine.RouteFlags{Perm: "edits"}, RequireContinuationMode: "edits", BeforeStart: func(context.Context) error { return os.ErrInvalid }}
	res, err := c.Print(t.Context(), req, nil)
	if err != nil || !res.AdmissionDenied || res.Launched || len(*ran) != 1 || !strings.Contains(res.Error, os.ErrInvalid.Error()) {
		t.Fatalf("unexpected launch: %+v %v", res, err)
	}
}
