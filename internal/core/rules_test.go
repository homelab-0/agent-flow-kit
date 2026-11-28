package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// rulesCore is a machine with every CLI installed and the given
// config.toml; nothing may run on it.
func rulesCore(t *testing.T, toml string) *Core {
	t.Helper()
	c, _, _ := printCore(t, func([]string) ([]byte, []byte, int) {
		t.Fatal("nothing may run")
		return nil, nil, 1
	})
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n"+toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestARuleNarrowsTheRoute(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"security work goes to Codex\"\ntask = [\"security\"]\nuse = [\"codex\"]\n")
	ctx := context.Background()

	ex, err := c.Explain(ctx, engine.RouteFlags{Task: "security"}, "audit the login flow")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Choice.Harness != "codex" || ex.Choice.EntitlementPool != "openai-plus" {
		t.Fatalf("the rule says only codex, yet the route is %s / %s on %s", ex.Choice.Harness, ex.Choice.Model, ex.Choice.EntitlementPool)
	}
	if len(ex.Rules) != 1 || !ex.Rules[0].Applies || ex.Rules[0].Removed == 0 || ex.Rules[0].Source != "config" {
		t.Fatalf("rules in the explain document: %+v", ex.Rules)
	}
	if got := ex.Applied(); len(got) != 1 || got[0].Name != "security work goes to Codex" {
		t.Fatalf("applied: %+v", got)
	}

	// Another kind of task is none of the rule's business.
	ex, err = c.Explain(ctx, engine.RouteFlags{Task: "coding", Harness: "claude"}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Choice.Harness != "claude" {
		t.Fatalf("route %s / %s", ex.Choice.Harness, ex.Choice.Model)
	}
	if len(ex.Rules) != 1 || ex.Rules[0].Applies || ex.Rules[0].Removed != 0 || len(ex.Applied()) != 0 {
		t.Fatalf("a rule for security tasks applied to a coding task: %+v", ex.Rules)
	}
}

func TestWhenRulesLeaveNoRouteItSaysWhichAndStartsNothing(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"only the new one\"\nuse = [\"a-cli-not-here\"]\n")
	ctx := context.Background()
	_, err := c.Explain(ctx, engine.RouteFlags{}, "fix the failing test")
	var nr *NoRouteError
	if !errors.As(err, &nr) {
		t.Fatalf("want a NoRouteError, got %v", err)
	}
	for _, want := range []string{`the rule "only the new one"`, "never sets a rule aside", "afk rules"} {
		if !strings.Contains(nr.Msg, want) {
			t.Errorf("message %q lacks %q", nr.Msg, want)
		}
	}
	// printCore fails the test if anything is started.
	res, err := c.Print(ctx, PrintRequest{Prompt: "fix the failing test"}, nil)
	if err == nil && res.OK {
		t.Fatalf("print ran something: %+v", res)
	}
}

func TestAPinnedRouteObeysTheRules(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"no Claude for now\"\nnever = [\"claude\"]\n")
	_, err := c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Model: "sonnet"}, "fix the failing test")
	var nr *NoRouteError
	if !errors.As(err, &nr) {
		t.Fatalf("want a NoRouteError, got %v", err)
	}
	for _, want := range []string{`"no Claude for now"`, "claude / sonnet", "never sets a rule aside"} {
		if !strings.Contains(nr.Msg, want) {
			t.Errorf("message %q lacks %q", nr.Msg, want)
		}
	}
}

func TestAProjectsRulesNarrowToo(t *testing.T) {
	c := rulesCore(t, "")
	repo := filepath.Join(c.Home, "repos", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".afk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"no Codex in this repo","never":["codex"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// Outside the project nothing changes.
	if ex, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test"); err != nil || ex.Choice.Harness != "codex" || len(ex.Rules) != 0 {
		t.Fatalf("outside the project: %v %+v", err, ex)
	}
	c.Cwd = filepath.Join(repo)
	_, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test")
	var nr *NoRouteError
	if !errors.As(err, &nr) || !strings.Contains(nr.Msg, `this project's rule "no Codex in this repo"`) {
		t.Fatalf("in the project: %v", err)
	}
	ex, err := c.Explain(ctx, engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Choice.Harness == "codex" || len(ex.Rules) != 1 || ex.Rules[0].Source != "project" || !ex.Rules[0].Applies {
		t.Fatalf("route %s, rules %+v", ex.Choice.Harness, ex.Rules)
	}
}

// A rule matched on the folder holds in a subfolder of the repository and
// nowhere else.
func TestARuleForAFolder(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"client code stays off Codex\"\nrepo = \"~/work/acme/**\"\nnever = [\"codex\"]\n")
	sub := filepath.Join(c.Home, "work", "acme", "api", "internal")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(c.Home, "work", "acme", "api", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ex, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test"); err != nil || ex.Rules[0].Applies {
		t.Fatalf("outside the folder: %v %+v", err, ex)
	}
	c.Cwd = sub
	var nr *NoRouteError
	if _, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test"); !errors.As(err, &nr) {
		t.Fatalf("inside the folder: %v", err)
	}
}

// The config package can't import the router, so it keeps its own copies
// of the names a rule may use.
func TestRuleNamesMatchTheRouters(t *testing.T) {
	if !reflect.DeepEqual(config.RuleTasks, router.Tasks) {
		t.Errorf("tasks: config %v, router %v", config.RuleTasks, router.Tasks)
	}
	if !reflect.DeepEqual(config.RuleClasses, router.RuleClasses) {
		t.Errorf("classes: config %v, router %v", config.RuleClasses, router.RuleClasses)
	}
}
