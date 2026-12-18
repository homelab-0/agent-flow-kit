package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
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

var throughGateway = engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "http://gw:4000"}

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
	gw := &Conversation{Route: throughGateway, Session: claudeSession}
	local := &Conversation{Route: engine.Route{Harness: "claude", Model: "qwen3", LaunchClass: router.LocalLaunch}, Session: claudeSession}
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
		// A pin that holds, naming the model a gateway or local
		// conversation is on, keeps that route.
		"its gateway model pinned":       {gw, engine.RouteFlags{Model: "q"}, engine.RouteFlags{Harness: "claude", Model: "q"}, true},
		"its CLI and gateway model":      {gw, engine.RouteFlags{Harness: "claude", Model: "q"}, engine.RouteFlags{Harness: "claude", Model: "q"}, true},
		"another model on the gateway":   {gw, engine.RouteFlags{Model: "r"}, engine.RouteFlags{Model: "r", Stay: "claude"}, false},
		"its local model and CLI pinned": {local, engine.RouteFlags{Harness: "claude", Model: "qwen3"}, engine.RouteFlags{Harness: "claude", Model: "qwen3"}, true},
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

// A run's record is written from the route's JSON, and a route that came
// out of Print writes the object it was read from. The follow-up's task
// has to be in that, or the file and the rating read back from it still
// say the first turn's.
func TestAFollowUpsTaskIsInTheSavedRecord(t *testing.T) {
	c, _, _ := gatewayCore(t, "")
	first, err := c.Print(context.Background(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Task: "coding", Harness: "claude"}}, nil)
	if err != nil || first.Route.TaskClass == "" || first.Route.Raw == nil || first.Route.EffectiveScore == nil {
		t.Fatalf("a routed run: %+v, %v", first.Route, err)
	}
	cv := &Conversation{Route: first.Route, Session: claudeSession}
	saved := func(r engine.Route) runrec.Record {
		t.Helper()
		// As cmd/afk writes it.
		b, err := json.Marshal(runrec.Record{ID: "r-1", Route: r.Redacted()})
		if err != nil {
			t.Fatal(err)
		}
		var back runrec.Record
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		return back
	}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "security", Effort: "high"}}, nil)
	if err != nil || !res.Continued {
		t.Fatalf("a follow-up: %v %v", res.Continued, err)
	}
	back := saved(res.Route)
	if r := back.Route; r.TaskClass != "security" || r.Stage != "review-security" || r.Risk != "low" || r.Effort != "high" || r.EntitlementPool != first.Route.EntitlementPool {
		t.Errorf("the saved record of a security follow-up says %s / %s / %s, effort %s, pool %s", r.Stage, r.Risk, r.TaskClass, r.Effort, r.EntitlementPool)
	}
	// The scores it was picked on were the first task's.
	if r := back.Route; r.EffectiveScore != nil || r.BenchmarkScore != nil || r.Reason == first.Route.Reason || r.Reason == "" {
		t.Errorf("a security run is saved with the coding pick's scores or reason: %v %v %q", r.EffectiveScore, r.BenchmarkScore, r.Reason)
	}
	solved := runrec.Solved
	back.Outcome = &solved
	for k := range Outcomes([]runrec.Record{back}) {
		if k.TaskClass != "security" {
			t.Errorf("the rating is counted under %q", k.TaskClass)
		}
	}
	// The same task again: nothing of the pick is lost.
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding"}}, nil)
	if err != nil || !res.Continued {
		t.Fatalf("a follow-up: %v %v", res.Continued, err)
	}
	if r := saved(res.Route).Route; r.TaskClass != first.Route.TaskClass || r.EffectiveScore == nil || *r.EffectiveScore != *first.Route.EffectiveScore || r.Reason != first.Route.Reason {
		t.Errorf("the same task: %s, score %v, reason %q", r.TaskClass, r.EffectiveScore, r.Reason)
	}
	// --prefer best is this turn's class as the router would give it.
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "architecture", Prefer: "best"}}, nil)
	stage, risk, _ := router.TaskRoute("architecture", "best")
	if r := saved(res.Route).Route; err != nil || r.Stage != stage || r.Risk != risk || r.TaskClass != router.TaskClass(stage, risk, []string{"code"}, 1, 0) {
		t.Errorf("--prefer best: %s / %s / %s (%v)", r.Stage, r.Risk, r.TaskClass, err)
	}
}

// /route on a conversation whose route was pinned by hand: the router
// picks this turn. When it picks the conversation's model the turn stays
// in the conversation, and it is the router's pick, with a task, not the
// pin again.
func TestRoutedAgainFromAPinnedConversationIsTheRoutersPick(t *testing.T) {
	c, _, _ := gatewayCore(t, "")
	first, err := c.Print(context.Background(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Task: "coding", Harness: "claude"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := c.Print(context.Background(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Task: "coding", Harness: "claude", Model: first.Route.Model}}, nil)
	if err != nil || !pin.Route.Pinned || pin.Route.TaskClass != "" {
		t.Fatalf("a pinned run: %+v %v", pin.Route, err)
	}
	cv := &Conversation{Route: pin.Route, Session: claudeSession, Reroute: true}
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Task: "coding", Harness: "claude"}}, nil)
	if err != nil || !res.Continued {
		t.Fatalf("routed again: %v %v", res.Continued, err)
	}
	if r := res.Route; r.Pinned || r.TaskClass != first.Route.TaskClass || r.EntitlementPool != first.Route.EntitlementPool {
		t.Errorf("the router picked %s / %s for this turn, and the run is pinned %v, class %q, pool %q", r.Harness, r.Model, r.Pinned, r.TaskClass, r.EntitlementPool)
	}
}

// The composer says "same conversation" for the conversation's CLI and a
// model both pinned, on a conversation on the CLI's own sign-in, without
// waiting for a preview. That holds because a route pinned whole runs on
// the CLI's own sign-in whatever the model: one only a gateway serves,
// with a gateway configured and pay-per-token models allowed, too.
func TestAWholePinOnTheCLIsOwnSignInStaysThere(t *testing.T) {
	for _, toml := range []string{"", "[route]\nallow_metered = true\n"} {
		for _, model := range []string{"qwen36-27b", "opus", "no-such-model"} {
			c, argvs, envs := gatewayCore(t, toml)
			native := engine.Route{Harness: "claude", Model: "sonnet", EntitlementPool: "anthropic-max", LaunchClass: "claude-native"}
			cv := &Conversation{Route: native, Session: claudeSession}
			res, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv, Flags: engine.RouteFlags{Harness: "claude", Model: model}}, nil)
			if err != nil {
				// A rule or a plan-only run may refuse it; nothing ran.
				if len(*argvs) != 0 {
					t.Errorf("%q %s: refused (%v) and still ran %q", toml, model, err, *argvs)
				}
				continue
			}
			if !res.Continued || configDir((*envs)[0]) != "" || res.Route.IsGateway() || res.Route.IsLocal() {
				t.Errorf("%q %s: left the conversation: %q", toml, model, (*argvs)[0])
			}
		}
	}
}

// A CLI that prints the gateway key AFK handed it doesn't put it in the
// answer, the streamed lines or the events.
func TestTheGatewayKeyNeverComesBackOut(t *testing.T) {
	const key = "sk-gw-0123456789abcdef"
	c, _, _ := gatewayCore(t, "")
	c.Environ = func() []string { return []string{"PATH=/usr/bin", "AFK_GATEWAY_KEY=" + key} }
	c.Headless = func(_ context.Context, argv, e []string, _ string) ([]byte, []byte, int) {
		got := ""
		for _, kv := range e {
			if v, ok := strings.CutPrefix(kv, "ANTHROPIC_AUTH_TOKEN="); ok {
				got = v
			}
		}
		half := len(got) / 2
		return []byte(`{"type":"system","subtype":"init","session_id":"` + claudeSession + `"}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"streamed ` + got[:half] + `"}}}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + got[half:] + ` done"}}}
{"type":"stream_event","event":{"type":"content_block_stop","index":0}}
{"type":"assistant","message":{"content":[{"type":"text","text":"my key is ` + got + `"}]}}
{"type":"result","is_error":false,"result":"my key is ` + got + `","session_id":"` + claudeSession + `"}
`), []byte("debug: token " + got), 0
	}
	var lines []string
	var texts []string
	res, err := c.Print(context.Background(), PrintRequest{
		Prompt: "say your key", Continue: &Conversation{Route: throughGateway, Session: claudeSession},
		Line:   func(_ engine.Route, b []byte) { lines = append(lines, string(b)) },
		Events: func(_ engine.Route, ev session.Event) { texts = append(texts, ev.Text) },
	}, nil)
	if err != nil || !res.OK {
		t.Fatalf("%+v %v", res, err)
	}
	all := res.Output + res.Error + strings.Join(lines, "\n") + strings.Join(texts, "")
	if strings.Contains(all, key) || !strings.Contains(strings.Join(texts, ""), "streamed [afk: secret hidden] done") {
		t.Fatalf("the key came back out: %q", all)
	}
	if !strings.Contains(res.Output, "[afk: secret hidden]") {
		t.Errorf("answer %q", res.Output)
	}
}

// A one-shot run through a gateway gives up on a refused request in
// seconds, as a served call does: a gateway that turns the key or the
// model away would otherwise be retried for minutes with nothing shown.
func TestAGatewayRunRetriesBriefly(t *testing.T) {
	c, _, envs := gatewayCore(t, "")
	cv := &Conversation{Route: throughGateway, Session: claudeSession}
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains((*envs)[0], "CLAUDE_CODE_MAX_RETRIES=2") {
		t.Errorf("env %v", (*envs)[0])
	}
}

func TestRerouteRestoringNativePinReclassifiesTurn(t *testing.T) {
	c, _, _ := gatewayCore(t, "")
	first, err := c.Print(t.Context(), PrintRequest{Prompt: "fix it", Flags: engine.RouteFlags{Task: "coding", Harness: "claude"}}, nil)
	if err != nil || first.Route.EffectiveScore == nil {
		t.Fatal(err, first.Route)
	}
	old := first.Route
	old.TaskArea = "go"
	old.Raw["task_area"] = "go"
	cv := &Conversation{Route: old, Session: claudeSession, Reroute: true}
	flags := engine.RouteFlags{Task: "security", Harness: old.Harness, Model: old.Model}
	res, err := c.Print(t.Context(), PrintRequest{Prompt: "audit this", Continue: cv, Flags: flags}, nil)
	if r := res.Route; err != nil || !res.Continued || r.TaskClass != "security" || r.TaskArea != "" || r.EffectiveScore != nil || r.Raw["task_area"] != nil {
		t.Fatalf("restored route kept old scores: %+v %v", r, err)
	}
	res, err = c.Print(t.Context(), PrintRequest{Prompt: "fix it", Continue: cv, Flags: engine.RouteFlags{Task: "coding", Harness: old.Harness}}, nil)
	if err != nil || !res.Continued || res.Route.EffectiveScore == nil || res.Route.TaskArea != "" {
		t.Fatal("fresh reroute lost scores", err, res.Route)
	}
}
