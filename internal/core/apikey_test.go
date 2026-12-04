package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// keyedCore is printCore with only Claude Code installed, the given
// variables set and the given config.toml.
func keyedCore(t *testing.T, env map[string]string, toml string) (*Core, *[][]string) {
	t.Helper()
	return keyedCoreWith(t, &env, toml, func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":false,"result":"done"}` + "\n"), nil, 0
	}, "claude")
}

// keyedCoreWith is keyedCore with what the CLIs answer, which CLIs are
// installed, and variables a test can change between runs.
func keyedCoreWith(t *testing.T, env *map[string]string, toml string, answer func([]string) ([]byte, []byte, int), installed ...string) (*Core, *[][]string) {
	t.Helper()
	c, ran, _ := printCore(t, answer)
	base := c.Getenv
	c.Getenv = func(k string) string {
		if v, ok := (*env)[k]; ok {
			return v
		}
		return base(k)
	}
	c.Installed = func(h string) bool { return contains(installed, h) }
	if err := os.MkdirAll(filepath.Join(c.Home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n"+toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return c, ran
}

// With ANTHROPIC_API_KEY set, Claude Code bills the key and not the plan.
// AFK doesn't route there while pay-per-token routes are off, and says
// why and the two ways out. Nothing is run.
func TestACLIOnAnAPIKeyIsNotRoutedToWithPayPerTokenOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran := keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "")
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) {
		t.Fatalf("routed anyway: %v", err)
	}
	for _, want := range []string{"claude runs on an API key (ANTHROPIC_API_KEY is set)", "route.allow_metered", "billed per token"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "k)") || len(*ran) != 0 {
		t.Errorf("ran %v, or printed the key: %v", *ran, err)
	}
	// Without the variable the same machine routes to the plan, and
	// says nothing of a key.
	c, ran = keyedCore(t, nil, "")
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.OK || res.Route.CostClass != "subscription" || res.Route.EntitlementPool != "anthropic-max" || len(*ran) != 1 {
		t.Errorf("no key: %+v, %v", res.Route, err)
	}
	if strings.Contains(strings.Join(notes, "\n"), "API key") {
		t.Errorf("no key, and the notes say: %q", notes)
	}
}

// With pay-per-token routes allowed it is routed to, as what it is.
func TestACLIOnAnAPIKeyIsAPayPerTokenRoute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran := keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "[route]\nallow_metered = true\n")
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.OK || len(*ran) != 1 {
		t.Fatalf("not run: %+v, %v", res, err)
	}
	// It says so before the run, since the run costs money.
	if len(notes) == 0 || notes[0] != "afk: claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)" {
		t.Errorf("the notes: %q", notes)
	}
	if r := res.Route; r.Harness != "claude" || r.CostClass != router.MeteredPool || r.EntitlementPool != router.MeteredPool || r.PoolQuotaSource != router.SourceAPIKey || r.PoolHeadroomPct != nil {
		t.Errorf("the route: %+v", r)
	}
	// A run that must keep off every CLI's own sign-in (afk serve
	// without serve.plan_runs) doesn't take it: the CLI is still the one
	// with the plan's sign-in, and a variable is all AFK knows the key by.
	var pe *PlanRunsError
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test", Flags: engine.RouteFlags{NoPlan: true}}, nil); !errors.As(err, &pe) || len(*ran) != 1 {
		t.Errorf("off the sign-ins: %v (ran %d)", err, len(*ran))
	}
}

// A route pinned by hand runs on a CLI that bills a key too, with
// pay-per-token routes off: the pin is the person's choice. The route
// says what it costs, and a rule against pay-per-token still stops it.
func TestAPinOnACLIWithAnAPIKeySaysWhatItCosts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	pin := engine.RouteFlags{Harness: "claude", Model: "sonnet"}
	c, ran := keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "")
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: pin}, nil)
	if err != nil || !res.OK || len(*ran) != 1 {
		t.Fatalf("the pin didn't run: %+v, %v", res, err)
	}
	if r := res.Route; !r.Pinned || r.CostClass != router.MeteredPool || r.EntitlementPool != router.MeteredPool || r.PoolQuotaSource != router.SourceAPIKey || !strings.Contains(r.PoolUsageNote, "ANTHROPIC_API_KEY is set") {
		t.Errorf("the pinned route: %+v", r)
	}
	// Off every CLI's own sign-in the pin is refused, with a key as
	// without one.
	pin.NoPlan = true
	var pe *PlanRunsError
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: pin}, nil); !errors.As(err, &pe) || pe.Harness != "claude" || len(*ran) != 1 {
		t.Errorf("the pin, off the sign-ins: %v (ran %d)", err, len(*ran))
	}
	// On the plan the same pin is a plan run.
	c, _ = keyedCore(t, nil, "")
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil)
	if err != nil || res.Route.CostClass == router.MeteredPool || res.Route.PoolQuotaSource == router.SourceAPIKey {
		t.Errorf("a pin on the plan: %+v, %v", res.Route, err)
	}
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: pin}, nil); !errors.As(err, &pe) {
		t.Errorf("a plan pin, off the sign-ins: %v", err)
	}
	c, ran = keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "[[route.rule]]\nname = \"nothing billed per token\"\nnever = [\"metered\"]\n")
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil); err == nil || !strings.Contains(err.Error(), "nothing billed per token") || len(*ran) != 0 {
		t.Errorf("a rule against pay-per-token and the pin: %v (ran %v)", err, *ran)
	}
}

// The hint about pay-per-token routes being off is only given while they
// are off, and only for a CLI that runs on a key.
func TestTheAPIKeyHintIsOnlyForPayPerTokenOff(t *testing.T) {
	r := &router.Router{Probe: &router.Probe{
		Bindings: map[string][]string{router.MeteredPool: {"claude"}},
		APIKey:   map[string]string{"claude": "ANTHROPIC_API_KEY is set"},
	}}
	list := []string{"claude", "codex"}
	if got := apiKeyHint(r, list, false); !strings.Contains(got, "claude runs on an API key (ANTHROPIC_API_KEY is set)") || strings.Contains(got, "codex") {
		t.Errorf("with them off: %q", got)
	}
	if got := apiKeyHint(r, list, true); got != "" {
		t.Errorf("with them on: %q", got)
	}
	if got := apiKeyHint(r, []string{"codex"}, false); got != "" {
		t.Errorf("for a CLI on its plan: %q", got)
	}
	if got := apiKeyHint(nil, list, false); got != "" {
		t.Errorf("with no router: %q", got)
	}
}

// A model named with no CLI is still AFK's pick of a CLI. It doesn't pick
// one that bills an API key while pay-per-token routes are off, and it
// says why nothing serves the model.
func TestAModelNamedAloneDoesNotPickACLIOnAnAPIKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	model := engine.RouteFlags{Model: "sonnet"}
	c, ran := keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "")
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: model}, nil)
	var ue *UsageError
	if !errors.As(err, &ue) || len(*ran) != 0 {
		t.Fatalf("--model alone on a keyed CLI: %v (ran %d)", err, len(*ran))
	}
	for _, want := range []string{"no installed CLI is known to serve sonnet", "claude runs on an API key (ANTHROPIC_API_KEY is set)", "route.allow_metered"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q:\n%v", want, err)
		}
	}
	// A model nobody serves is not put down to the key.
	_, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Model: "no-such-model"}}, nil)
	if !errors.As(err, &ue) || strings.Contains(err.Error(), "API key") || len(*ran) != 0 {
		t.Errorf("a model nobody serves: %v (ran %d)", err, len(*ran))
	}
	// Nor does one CLI's key stop a model another CLI serves on its plan.
	both := map[string]string{"ANTHROPIC_API_KEY": "k"}
	bc, bran := keyedCoreWith(t, &both, "", talks, "claude", "codex")
	bres, err := bc.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Model: "gpt-6-astra"}}, nil)
	if err != nil || len(*bran) != 1 || bres.Route.Harness != "codex" || bres.Route.PoolQuotaSource == router.SourceAPIKey {
		t.Errorf("a model codex serves, with claude on a key: %+v, %v (ran %d)", bres.Route, err, len(*bran))
	}
	// A model the catalog has on that CLI through a gateway, with no
	// gateway here, would run on the CLI's own sign-in, which is the key.
	// Named alone, the CLI is still AFK's pick, and it isn't started.
	gw := engine.RouteFlags{Model: "qwen36-27b"}
	_, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: gw}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) || len(*ran) != 0 {
		t.Fatalf("--model alone of a gateway model on a keyed CLI: %v (ran %d)", err, len(*ran))
	}
	for _, want := range []string{"qwen36-27b would run on claude here", "claude runs on an API key (ANTHROPIC_API_KEY is set)", "route.allow_metered", "--harness claude"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "k)") {
		t.Errorf("the error prints the key: %v", err)
	}
	// Named with its CLI it runs, on the key, and the route says so.
	gres, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "qwen36-27b"}}, nil)
	if err != nil || len(*ran) != 1 || gres.Route.PoolQuotaSource != router.SourceAPIKey {
		t.Errorf("the same model with --harness claude: %+v, %v (ran %d)", gres.Route, err, len(*ran))
	}
	// With pay-per-token routes on it is picked, as what it is.
	c, ran = keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "[route]\nallow_metered = true\n")
	if gres, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: gw}, nil); err != nil || len(*ran) != 1 || gres.Route.CostClass != router.MeteredPool {
		t.Errorf("the gateway model alone with them on: %+v, %v (ran %d)", gres.Route, err, len(*ran))
	}
	// Without the key the same model alone is started as before.
	c, ran = keyedCore(t, nil, "")
	if gres, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: gw}, nil); err != nil || len(*ran) != 1 || gres.Route.PoolQuotaSource == router.SourceAPIKey {
		t.Errorf("the gateway model alone with no key: %+v, %v (ran %d)", gres.Route, err, len(*ran))
	}
	c, ran = keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "[route]\nallow_metered = true\n")
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: model}, nil)
	if err != nil || len(*ran) != 1 || res.Route.Harness != "claude" || res.Route.CostClass != router.MeteredPool {
		t.Errorf("with them on: %+v, %v", res.Route, err)
	}
	// On the plan, a model alone is served as before.
	c, ran = keyedCore(t, nil, "")
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: model}, nil)
	if err != nil || len(*ran) != 1 || res.Route.Harness != "claude" || res.Route.PoolQuotaSource == router.SourceAPIKey {
		t.Errorf("on the plan: %+v, %v", res.Route, err)
	}
}

// A run on a CLI's API key that fails on its quota sets that key aside,
// as a plan is set aside: the next run doesn't walk into it again. The
// plan and the other pay-per-token routes are left alone, and the error
// says how to take it back.
func TestAFailedRunOnAKeySetsTheKeyAside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	fail := func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":true,"result":"429 rate limit exceeded"}`), nil, 1
	}
	for name, flags := range map[string]engine.RouteFlags{"routed": {}, "by a model alone": {Model: "sonnet"}} {
		env := map[string]string{"ANTHROPIC_API_KEY": "k"}
		c, ran := keyedCoreWith(t, &env, "[route]\nallow_metered = true\n", fail, "claude")
		if _, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test", Flags: flags}, nil); err != nil {
			t.Fatalf("%s: the first run: %v", name, err)
		}
		_, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test", Flags: flags}, nil)
		if len(*ran) != 1 || err == nil {
			t.Fatalf("%s: started %d times, want 1 (the key is set aside): %v", name, len(*ran), err)
		}
		for _, want := range []string{"claude's API key (ANTHROPIC_API_KEY is set) is set aside", "429 rate limit exceeded", "afk pools clear api-key-claude"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the error doesn't say %q:\n%v", name, want, err)
			}
		}
		st, err := c.load(context.Background(), c.Cwd)
		if err != nil {
			t.Fatal(err)
		}
		if p, aside := st.r.KeySetAside("claude"); !aside || p.State != "exhausted" || p.CostClass != router.MeteredPool {
			t.Errorf("%s: the key's state: %+v %v", name, p, aside)
		}
		if p := st.r.Probe.Pools["anthropic-max"]; p.SetAside || p.State != "available" {
			t.Errorf("%s: the plan was set aside too: %+v", name, p)
		}
		b, _ := os.ReadFile(c.Getenv("AFK_ROUTER_SIGNALS_FILE"))
		if !strings.Contains(string(b), `"api-key-claude"`) || strings.Contains(string(b), `"api-metered"`) || strings.Contains(string(b), `"anthropic-max"`) {
			t.Errorf("%s: recorded: %s", name, b)
		}
		// Once the key is gone the plan runs: it was never set aside.
		delete(env, "ANTHROPIC_API_KEY")
		if _, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test", Flags: flags}, nil); len(*ran) != 2 {
			t.Errorf("%s: on the plan again: started %d times, %v", name, len(*ran), err)
		}
	}
	// A route pinned by hand is recorded against the key as well.
	env := map[string]string{"ANTHROPIC_API_KEY": "k"}
	c, _ := keyedCoreWith(t, &env, "", fail, "claude")
	_, _ = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil)
	if b, _ := os.ReadFile(c.Getenv("AFK_ROUTER_SIGNALS_FILE")); !strings.Contains(string(b), `"api-key-claude"`) || strings.Contains(string(b), `"api-metered"`) {
		t.Errorf("a pinned run: recorded %s", b)
	}
}

// A conversation that began on the plan, on a CLI that has an API key by
// the next turn. With pay-per-token routes off the follow-up is refused
// and nothing runs. With them on it runs, says so first, and the route
// it reports is the key's and carries none of the plan's figures.
func TestAFollowUpWhenTheCLIIsOnAKeyNow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	env := map[string]string{}
	c, ran := keyedCoreWith(t, &env, "", talks, "claude")
	cv := first(t, c, "claude")
	if cv.Route.PoolQuotaSource == router.SourceAPIKey {
		t.Fatalf("the first turn: %+v", cv.Route)
	}
	env["ANTHROPIC_API_KEY"] = "k"
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) || len(*ran) != 1 {
		t.Fatalf("pay-per-token off: %v (ran %d)", err, len(*ran))
	}
	for _, want := range []string{"this conversation is on claude", "now runs on an API key (ANTHROPIC_API_KEY is set)", "route.allow_metered"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error doesn't say %q:\n%v", want, err)
		}
	}

	env = map[string]string{}
	c, ran = keyedCoreWith(t, &env, "[route]\nallow_metered = true\n", talks, "claude")
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, nil)
	if err != nil || res.Route.EntitlementPool != "anthropic-max" {
		t.Fatalf("the first turn: %+v, %v", res.Route, err)
	}
	cv = &Conversation{Route: res.Route, Session: res.Session}
	used := 40.0
	cv.Route.PoolUsedPct, cv.Route.PoolHeadroomPct = &used, &used
	env["ANTHROPIC_API_KEY"] = "k"
	var notes []string
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "next", Continue: cv}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.Continued || len(*ran) != 2 {
		t.Fatalf("pay-per-token on: %+v, %v (ran %d)", res, err, len(*ran))
	}
	if len(notes) == 0 || notes[0] != "afk: claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)" {
		t.Errorf("the notes: %q", notes)
	}
	if r := res.Route; r.CostClass != router.MeteredPool || r.EntitlementPool != router.MeteredPool || r.PoolQuotaSource != router.SourceAPIKey || r.PoolHeadroomPct != nil || r.PoolUsedPct != nil {
		t.Errorf("the route: %+v", r)
	}

	// A conversation that began on the key, by a pin with pay-per-token
	// routes off, carries on there: that was the person's choice.
	kenv := map[string]string{"ANTHROPIC_API_KEY": "k"}
	kc, kran := keyedCoreWith(t, &kenv, "", talks, "claude")
	kres, err := kc.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil)
	if err != nil || kres.Route.PoolQuotaSource != router.SourceAPIKey {
		t.Fatalf("the pinned first turn: %+v, %v", kres.Route, err)
	}
	kres, err = kc.Print(context.Background(), PrintRequest{Prompt: "next", Continue: &Conversation{Route: kres.Route, Session: kres.Session}}, nil)
	if err != nil || !kres.Continued || len(*kran) != 2 || kres.Route.PoolQuotaSource != router.SourceAPIKey {
		t.Errorf("a follow-up in a conversation pinned to the key: %+v, %v (ran %d)", kres.Route, err, len(*kran))
	}

	// The other way round: it began on a key, and the key is gone. The
	// follow-up is a plan run and says nothing of a key.
	delete(env, "ANTHROPIC_API_KEY")
	cv = &Conversation{Route: res.Route, Session: res.Session}
	notes = nil
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "and again", Continue: cv}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.Continued || len(*ran) != 3 {
		t.Fatalf("the key gone: %+v, %v", res, err)
	}
	if r := res.Route; r.PoolQuotaSource != "" || r.PoolUsageNote != "" || r.EntitlementPool != "anthropic-max" || r.CostClass != "subscription" {
		t.Errorf("the route with the key gone: %+v", r)
	}
	if strings.Contains(strings.Join(notes, "\n"), "API key") {
		t.Errorf("the key gone, and the notes say: %q", notes)
	}
}

// A key set aside is said only when that is what stops the route.
func TestTheHintForAKeySetAside(t *testing.T) {
	why := "429 rate limit exceeded"
	r := &router.Router{Probe: &router.Probe{
		Bindings:    map[string][]string{router.MeteredPool: {"claude", "codex"}},
		APIKey:      map[string]string{"claude": "ANTHROPIC_API_KEY is set", "codex": "signed in with an API key"},
		KeySetAside: map[string]router.Pool{"claude": {State: "exhausted", DegradedReason: &why}, "codex": {State: "warning"}},
	}}
	got := apiKeyHint(r, []string{"claude", "codex"}, true)
	if !strings.Contains(got, `claude's API key (ANTHROPIC_API_KEY is set) is set aside: a run failed with "429 rate limit exceeded"; if that was wrong, run: afk pools clear api-key-claude`) || strings.Contains(got, "codex") {
		t.Errorf("with pay-per-token on: %q", got)
	}
	// With them off, that is the reason, for both.
	if got := apiKeyHint(r, []string{"claude", "codex"}, false); strings.Contains(got, "set aside") || !strings.Contains(got, "claude runs on an API key") || !strings.Contains(got, "codex runs on an API key") {
		t.Errorf("with pay-per-token off: %q", got)
	}
}

// A served call names its route, but the caller isn't the person: a CLI
// that bills a key is not started for it with pay-per-token routes off,
// even with serve.plan_runs on. With them on it runs, as a pay-per-token
// route. Without the key it is a plan run.
func TestAServedPinDoesNotStartACLIOnAKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	served := engine.RouteFlags{Harness: "claude", Model: "sonnet", NotYourPin: true}
	c, ran := keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "")
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: served}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) || !strings.Contains(err.Error(), "afk serve or afk acp doesn't go there") || !strings.Contains(err.Error(), "route.allow_metered") || len(*ran) != 0 {
		t.Fatalf("a served pin on a key: %v (ran %v)", err, *ran)
	}
	c, ran = keyedCore(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "[route]\nallow_metered = true\n")
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: served}, nil)
	if err != nil || !res.OK || len(*ran) != 1 || res.Route.PoolQuotaSource != router.SourceAPIKey {
		t.Errorf("with pay-per-token on: %+v, %v", res.Route, err)
	}
	c, ran = keyedCore(t, nil, "")
	if res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: served}, nil); err != nil || !res.OK || len(*ran) != 1 {
		t.Errorf("no key: %+v, %v", res, err)
	}
}

func TestKeyNote(t *testing.T) {
	if n := KeyNote(engine.Route{Harness: "claude", PoolQuotaSource: router.SourceAPIKey, PoolUsageNote: "claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)"}); n != "claude runs on an API key, billed per token (ANTHROPIC_API_KEY is set)" {
		t.Error(n)
	}
	if n := KeyNote(engine.Route{Harness: "claude", PoolQuotaSource: router.SourceAPIKey}); n != "claude runs on an API key, billed per token" {
		t.Error(n)
	}
	if n := KeyNote(engine.Route{Harness: "claude", PoolQuotaSource: "claude_rate_limit_event"}); n != "" {
		t.Error(n)
	}
}

// The record of a run on a model you named says which plan it drew on,
// as router.RunPlan reads it back: the CLI's own on its sign-in, and
// none when the CLI bills an API key.
func TestTheRecordOfAPinSaysWhichPlanItDrewOn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	pin := engine.RouteFlags{Harness: "claude", Model: "sonnet"}
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, "anthropic-max"},
		{map[string]string{"ANTHROPIC_API_KEY": "k"}, ""},
	} {
		c, _ := keyedCore(t, tc.env, "")
		res, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: pin}, nil)
		if err != nil || !res.OK || !res.Route.Pinned {
			t.Fatalf("the pin didn't run: %+v, %v", res, err)
		}
		dir := t.TempDir()
		now := time.Now()
		if _, err := runrec.Write(dir, runrec.Record{ID: "r-pin1", Route: res.Route.Redacted(), EndedAt: runrec.Stamp(now)}); err != nil {
			t.Fatal(err)
		}
		recs := runrec.LoadAll(dir, now.Add(-time.Hour))
		if len(recs) != 1 {
			t.Fatalf("%+v", recs)
		}
		if got := router.RunPlan(recs[0].Route); got != tc.want {
			t.Errorf("with %v the record's plan is %q, want %q (%+v)", tc.env, got, tc.want, recs[0].Route)
		}
	}
}
