package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// keyedCore is printCore with only Claude Code installed, the given
// variables set and the given config.toml.
func keyedCore(t *testing.T, env map[string]string, toml string) (*Core, *[][]string) {
	t.Helper()
	c, ran, _ := printCore(t, func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":false,"result":"done"}` + "\n"), nil, 0
	})
	base := c.Getenv
	c.Getenv = func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		return base(k)
	}
	c.Installed = func(h string) bool { return h == "claude" }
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
