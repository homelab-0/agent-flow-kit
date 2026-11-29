package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// gatewayCore is printCore with a gateway configured, the given
// config.toml, and the command and environment of each run kept.
func gatewayCore(t *testing.T, toml string) (*Core, *[][]string, *[][]string) {
	t.Helper()
	c, _, signals := printCore(t, talks)
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": signals, "AFK_SKIP_BENCHMARK_AUTOSYNC": "1", "AFK_GATEWAY_KEY": "k", "AFK_LITELLM_BASE_URL": "http://gw:4000"}
	c.Getenv = func(k string) string { return env[k] }
	c.Environ = func() []string { return []string{"PATH=/usr/bin", "AFK_GATEWAY_KEY=k"} }
	if toml != "" {
		cfg := config.PathsFor(c.Home, c.Getenv).Config
		if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg, []byte("version = 1\n\n"+toml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var argvs, envs [][]string
	c.Headless = func(_ context.Context, argv, e []string, _ string) ([]byte, []byte, int) {
		argvs = append(argvs, argv)
		envs = append(envs, e)
		return talks(argv)
	}
	return c, &argvs, &envs
}

// configDir is the folder a run's Claude Code keeps its sessions in ("" for
// its own).
func configDir(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "CLAUDE_CONFIG_DIR="); ok {
			return v
		}
	}
	return ""
}

var throughGateway = engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", LitellmBaseURL: "http://gw:4000"}

// A conversation on a gateway route keeps its session in the folder a
// gateway launch has of its own. A follow-up stays there; a model pinned
// that Claude Code serves on its own sign-in is run there, where that
// session is not, so it starts a new conversation.
func TestAGatewayConversationIsNotCarriedOnByThePlanSignIn(t *testing.T) {
	c, argvs, envs := gatewayCore(t, "")
	cv := &Conversation{Route: throughGateway, Session: claudeSession}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, nil)
	if err != nil || !res.OK || !res.Continued {
		t.Fatalf("a follow-up: %+v %v", res, err)
	}
	if d := configDir((*envs)[0]); !strings.Contains(d, "gateway-claude") || !slices.Contains((*argvs)[0], claudeSession) || !res.Route.IsGateway() {
		t.Fatalf("the follow-up left the gateway: folder %q, route %+v, ran %q", d, res.Route, (*argvs)[0])
	}
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Model: "sonnet"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, env := (*argvs)[1], (*envs)[1]
	if res.Continued || slices.Contains(argv, claudeSession) || configDir(env) != "" || res.Route.IsGateway() {
		t.Errorf("a model of the plan sign-in, pinned in a gateway conversation: continued %v, folder %q, route %s / %s (%s), ran %q", res.Continued, configDir(env), res.Route.Harness, res.Route.Model, res.Route.LaunchClass, argv)
	}
}

// Routed again, a gateway conversation is carried on only by a pick that
// is launched as it is.
func TestAGatewayConversationRoutedAgainStaysOnlyOnTheGateway(t *testing.T) {
	c, argvs, envs := gatewayCore(t, "")
	cv := &Conversation{Route: throughGateway, Session: claudeSession, Reroute: true}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Harness: "claude"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, env := (*argvs)[0], (*envs)[0]
	same := res.Route.SameLaunch(throughGateway)
	if res.Continued != same || slices.Contains(argv, claudeSession) != same || strings.Contains(configDir(env), "gateway-claude") != same {
		t.Errorf("routed again onto %s / %s (%s): continued %v, folder %q, ran %q", res.Route.Harness, res.Route.Model, res.Route.LaunchClass, res.Continued, configDir(env), argv)
	}
}

// The rules are read again for every turn, and a follow-up's route is the
// one its conversation is on: a gateway route is a gateway route to a rule,
// not Claude Code on its own sign-in.
func TestTheRulesHoldForTheRouteAConversationIsOn(t *testing.T) {
	cv := &Conversation{Route: throughGateway, Session: claudeSession}
	for name, tc := range map[string]struct {
		rule string
		runs bool
	}{
		"plans only":                {"use = [\"plan\"]", false},
		"never a gateway":           {"never = [\"gateway\"]", false},
		"never this gateway's pool": {"never = [\"litellm-local\"]", false},
		"gateways only":             {"use = [\"gateway\"]", true},
		"never a plan":              {"never = [\"plan\"]", true},
		"never Claude Code itself":  {"never = [\"claude\"]", true},
		"another kind of task":      {"task = [\"security\"]\nnever = [\"gateway\"]", true},
	} {
		c, argvs, _ := gatewayCore(t, "[[route.rule]]\nname = \"the rule\"\n"+tc.rule+"\n")
		res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding"}}, nil)
		var nr *NoRouteError
		switch {
		case tc.runs && (err != nil || !res.Continued || !res.Route.IsGateway()):
			t.Errorf("%s: the follow-up should have run on the gateway: %+v, %v", name, res.Route, err)
		case !tc.runs && (!errors.As(err, &nr) || len(*argvs) != 0):
			t.Errorf("%s: the follow-up ran through the gateway against the rule: ran %q, %v", name, *argvs, err)
		case !tc.runs && !(strings.Contains(nr.Msg, `"the rule"`) && strings.Contains(nr.Msg, "through a gateway") && strings.Contains(nr.Msg, "this conversation")):
			t.Errorf("%s: the refusal doesn't say what was stopped: %s", name, nr.Msg)
		}
	}
	// On its own sign-in the pin is checked as before.
	c, argvs, _ := gatewayCore(t, "[[route.rule]]\nname = \"the rule\"\nnever = [\"claude\"]\n")
	plan := &Conversation{Route: engine.Route{Harness: "claude", Model: "sonnet"}, Session: claudeSession}
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: plan}, nil); err == nil || len(*argvs) != 0 {
		t.Errorf("a rule against Claude Code let a follow-up on its sign-in through: ran %q, %v", *argvs, err)
	}
}

// What a follow-up is decided with: the conversation's route when nothing
// is pinned, the conversation's CLI as the one a pinned model stays with,
// and the flags as they came when the router picks or another CLI is pinned.
func TestFollowFlags(t *testing.T) {
	cv := &Conversation{Route: engine.Route{Harness: "codex", Model: "gpt-6-astra"}, Session: codexSession}
	again := &Conversation{Route: cv.Route, Session: codexSession, Reroute: true}
	for name, tc := range map[string]struct {
		cv   *Conversation
		in   engine.RouteFlags
		want engine.RouteFlags
		held bool
	}{
		"nothing pinned":           {cv, engine.RouteFlags{Effort: "high"}, engine.RouteFlags{Harness: "codex", Model: "gpt-6-astra", Effort: "high"}, true},
		"its own CLI pinned":       {cv, engine.RouteFlags{Harness: "codex"}, engine.RouteFlags{Harness: "codex", Model: "gpt-6-astra"}, true},
		"a model pinned":           {cv, engine.RouteFlags{Model: "gpt-6.1-sol"}, engine.RouteFlags{Model: "gpt-6.1-sol", Stay: "codex"}, false},
		"its CLI and a model":      {cv, engine.RouteFlags{Harness: "codex", Model: "gpt-6.1-sol"}, engine.RouteFlags{Harness: "codex", Model: "gpt-6.1-sol"}, false},
		"another CLI pinned":       {cv, engine.RouteFlags{Harness: "claude"}, engine.RouteFlags{Harness: "claude"}, false},
		"another CLI and a model":  {cv, engine.RouteFlags{Harness: "claude", Model: "opus"}, engine.RouteFlags{Harness: "claude", Model: "opus"}, false},
		"routed again":             {again, engine.RouteFlags{}, engine.RouteFlags{}, false},
		"routed again with a pin":  {again, engine.RouteFlags{Model: "gpt-6.1-sol"}, engine.RouteFlags{Model: "gpt-6.1-sol"}, false},
		"routed again, CLI pinned": {again, engine.RouteFlags{Harness: "codex"}, engine.RouteFlags{Harness: "codex"}, false},
	} {
		got, held := followFlags(tc.in, tc.cv)
		if got != tc.want || (held != nil) != tc.held || (held != nil && held != &tc.cv.Route) {
			t.Errorf("%s: %+v, held %v; want %+v, held %v", name, got, held != nil, tc.want, tc.held)
		}
	}
}

// A follow-up runs on the conversation's route as it was first chosen: the
// pool it draws on is the conversation's, where a pin alone names none.
// Effort asked for with the follow-up goes with it.
func TestAFollowUpKeepsItsRoutesPool(t *testing.T) {
	c, _, _ := gatewayCore(t, "")
	cv := &Conversation{Route: engine.Route{Harness: "claude", Model: "sonnet", EntitlementPool: "anthropic-max", Effort: "medium"}, Session: claudeSession}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, nil)
	if err != nil || !res.Continued || res.Route.EntitlementPool != "anthropic-max" || res.Route.Effort != "medium" {
		t.Errorf("a follow-up: continued %v on %+v, %v", res.Continued, res.Route, err)
	}
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Effort: "high"}}, nil)
	if err != nil || !res.Continued || res.Route.EntitlementPool != "anthropic-max" || res.Route.Effort != "high" {
		t.Errorf("a follow-up with an effort: continued %v on %+v, %v", res.Continued, res.Route, err)
	}
}

// A follow-up is rated under its own task. The route it carries on keeps
// its pool and how it is launched, and takes this turn's stage, risk and
// benchmark class: a security question asked in a coding conversation is
// not a coding run. A route pinned by hand has no task and gets none.
func TestAFollowUpIsRatedUnderItsOwnTask(t *testing.T) {
	c, _, _ := gatewayCore(t, "")
	routed := engine.Route{Harness: "claude", Model: "sonnet", EntitlementPool: "anthropic-max", Stage: "build", Risk: "low", TaskClass: "coding"}
	cv := &Conversation{Route: routed, Session: claudeSession}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "security"}}, nil)
	if err != nil || !res.Continued || res.Route.EntitlementPool != "anthropic-max" {
		t.Fatalf("a follow-up: continued %v on %+v, %v", res.Continued, res.Route, err)
	}
	if r := res.Route; r.TaskClass != "security" || r.Stage != "review-security" || r.Risk != "low" {
		t.Errorf("a security follow-up to a coding turn is recorded as %s / %s / %s", r.Stage, r.Risk, r.TaskClass)
	}
	// The same task again: as the router classed it the first time.
	first, err := c.Print(context.Background(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Task: "coding", Harness: "claude"}}, nil)
	if err != nil || first.Route.TaskClass == "" {
		t.Fatalf("a routed run: %+v, %v", first.Route, err)
	}
	cv = &Conversation{Route: first.Route, Session: claudeSession}
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding"}}, nil)
	if r := res.Route; err != nil || !res.Continued || r.TaskClass != first.Route.TaskClass || r.Stage != first.Route.Stage || r.Risk != first.Route.Risk {
		t.Errorf("the same task: %s / %s / %s, was %s / %s / %s (%v)", r.Stage, r.Risk, r.TaskClass, first.Route.Stage, first.Route.Risk, first.Route.TaskClass, err)
	}
	// --prefer best is this turn's risk too.
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding", Prefer: "best"}}, nil)
	if err != nil || !res.Continued || res.Route.Risk != "high" {
		t.Errorf("--prefer best: risk %q (%v)", res.Route.Risk, err)
	}
	pinned := &Conversation{Route: engine.Route{Harness: "claude", Model: "sonnet"}, Session: claudeSession}
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: pinned, Flags: engine.RouteFlags{Task: "security"}}, nil)
	if r := res.Route; err != nil || !res.Continued || r.TaskClass != "" || r.Stage != "" || r.Risk != "" {
		t.Errorf("a route pinned by hand got a task: %+v (%v)", r, err)
	}
}
