package core

import (
	"context"
	"errors"
	"fmt"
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

// A pin of a free model is a free route to a rule, as it is to the router.
func TestAPinnedFreeModelIsStoppedByNeverFree(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"client code stays on paid plans\"\nnever = [\"free\", \"local\", \"gateway\"]\n")
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test",
		Flags: engine.RouteFlags{Harness: "opencode", Model: "opencode/big-pickle-free"}}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) || !strings.Contains(nr.Msg, "client code stays on paid plans") {
		t.Fatalf("want a no-route error that names the rule, got %v", err)
	}
	// A CLI on its own plan is none of that rule's business.
	c, ran, _ := printCore(t, func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":false,"result":"done"}` + "\n"), nil, 0
	})
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[[route.rule]]\nname = \"paid\"\nnever = [\"free\", \"local\", \"gateway\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "x", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil); err != nil || len(*ran) != 1 {
		t.Fatalf("claude / sonnet on its plan: err %v, ran %v", err, *ran)
	}
}

// When AFK can't tell what a pinned route costs, the error says that, not
// that the route is what the rule names.
func TestAPinAFKCannotClassifySaysSo(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"nothing billed per token\"\nnever = [\"metered\"]\n")
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "x", Flags: engine.RouteFlags{Harness: "pi", Model: "some/model"}}, nil)
	var nr *NoRouteError
	if !errors.As(err, &nr) || !strings.Contains(nr.Msg, "can't tell") || !strings.Contains(nr.Msg, "nothing billed per token") {
		t.Fatalf("got %v", err)
	}
}

// --repo names the project whose settings apply; the CLI still starts in
// the working directory, so that folder's rules hold too.
func TestRepoFlagDoesNotMoveATaskOutOfItsFoldersRules(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"client code stays off Codex\"\nrepo = \"~/work/acme/**\"\nnever = [\"codex\"]\n")
	acme := filepath.Join(c.Home, "work", "acme")
	other := filepath.Join(c.Home, "elsewhere")
	mine := filepath.Join(c.Home, "mine")
	for _, d := range []string{filepath.Join(acme, ".git"), filepath.Join(acme, ".afk"), other, mine} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(acme, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"acme stays off Grok","never":["grok"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c.Cwd = acme
	for _, repo := range []string{"", other} {
		for _, pin := range []string{"codex", "grok"} {
			if _, err := c.Explain(ctx, engine.RouteFlags{Harness: pin, Repo: repo}, "fix"); err == nil {
				t.Errorf("in acme with --repo %q, %s was allowed", strings.TrimPrefix(repo, c.Home), pin)
			}
		}
		_, err := c.Print(ctx, PrintRequest{Prompt: "x", Flags: engine.RouteFlags{Harness: "codex", Model: "gpt-6-astra", Repo: repo}}, nil)
		var nr *NoRouteError
		if !errors.As(err, &nr) {
			t.Errorf("in acme with --repo %q, pinned codex: %v", strings.TrimPrefix(repo, c.Home), err)
		}
	}
	// And the project --repo names brings its rules along.
	c.Cwd = mine
	if _, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix"); err != nil {
		t.Fatalf("outside acme: %v", err)
	}
	for _, pin := range []string{"codex", "grok"} {
		if _, err := c.Explain(ctx, engine.RouteFlags{Harness: pin, Repo: acme}, "fix"); err == nil {
			t.Errorf("with --repo acme, %s was allowed", pin)
		}
	}
}

// A project's rules hold in the project's subfolders.
func TestProjectRulesHoldInASubfolder(t *testing.T) {
	c := rulesCore(t, "")
	repo := filepath.Join(c.Home, "repos", "app")
	sub := filepath.Join(repo, "internal", "api")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"no Codex in this repo","never":["codex"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, sub} {
		c.Cwd = dir
		if ex, err := c.Explain(context.Background(), engine.RouteFlags{Harness: "codex"}, "fix"); err == nil {
			t.Errorf("in %s the project's rule is gone: route %s / %s", strings.TrimPrefix(dir, c.Home), ex.Choice.Harness, ex.Choice.Model)
		}
		ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "fix")
		if err != nil || len(ex.Rules) != 1 || !ex.Rules[0].Applies || ex.Rules[0].Source != "project" || ex.Choice.Harness == "codex" {
			t.Errorf("in %s: %+v %v", strings.TrimPrefix(dir, c.Home), ex.Rules, err)
		}
	}
}

// A failover never leaves the routes a rule allows.
func TestFailoverStaysInsideTheRules(t *testing.T) {
	c, ran, _ := printCore(t, func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":true,"result":"429 rate limit exceeded"}`), nil, 1
	})
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[[route.rule]]\nname = \"only claude\"\nuse = [\"claude\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(*ran) == 0 {
		t.Fatal("nothing ran")
	}
	for _, a := range *ran {
		if filepath.Base(a[0]) != "claude" {
			t.Errorf("failover ran %s under use=[claude]", a[0])
		}
	}
}

// The CLI starts in the folder you are in, so that folder's own project
// file holds when --repo names another folder of the same repository.
func TestRepoFlagInsideOneRepositoryKeepsTheFoldersRules(t *testing.T) {
	c := rulesCore(t, "")
	repo := filepath.Join(c.Home, "repos", "mono")
	svc := filepath.Join(repo, "svc")
	docs := filepath.Join(repo, "docs")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(svc, ".afk"), filepath.Join(svc, "internal", "api"), docs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(svc, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"svc stays off Codex","never":["codex"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, cwd := range []string{svc, filepath.Join(svc, "internal", "api")} {
		c.Cwd = cwd
		for _, other := range []string{"", repo, docs} {
			ex, err := c.Explain(ctx, engine.RouteFlags{Repo: other}, "fix")
			if err != nil {
				t.Fatal(err)
			}
			if len(ex.Rules) != 1 || !ex.Rules[0].Applies || ex.Choice.Harness == "codex" {
				t.Errorf("in %s with --repo %q: route %s, rules %+v", cwd[len(repo):], other, ex.Choice.Harness, ex.Rules)
			}
			if _, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex", Model: "gpt-6-astra", Repo: other}, "fix"); err == nil {
				t.Errorf("in %s with --repo %q: pinned codex is allowed", cwd[len(repo):], other)
			}
		}
	}
	// Standing in docs, --repo svc brings svc's rule along.
	c.Cwd = docs
	if ex, err := c.Explain(ctx, engine.RouteFlags{Repo: svc}, "fix"); err != nil || len(ex.Rules) != 1 {
		t.Errorf("in docs with --repo svc: %+v %v", ex.Rules, err)
	}
	if ex, err := c.Explain(ctx, engine.RouteFlags{}, "fix"); err != nil || len(ex.Rules) != 0 {
		t.Errorf("in docs: %+v %v", ex.Rules, err)
	}
}

// No rule is listed twice, however the two folders overlap.
func TestRepoFlagListsEachRuleOnce(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"mine\"\nnever = [\"grok\"]\n")
	a, b := filepath.Join(c.Home, "a"), filepath.Join(c.Home, "b")
	for _, d := range []string{a, b} {
		for _, sub := range []string{".git", ".afk", "sub"} {
			if err := os.MkdirAll(filepath.Join(d, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(d, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"`+filepath.Base(d)+`","never":["codex"]}]}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for _, tc := range []struct {
		cwd, repo string
		want      int
	}{{a, "", 2}, {a, a, 2}, {filepath.Join(a, "sub"), a, 2}, {a, filepath.Join(a, "sub"), 2}, {a, b, 3}, {filepath.Join(a, "sub"), filepath.Join(b, "sub"), 3}, {a, "sub", 2}} {
		c.Cwd = tc.cwd
		ex, err := c.Explain(ctx, engine.RouteFlags{Repo: tc.repo}, "fix")
		if err != nil || len(ex.Rules) != tc.want {
			t.Errorf("in %s with --repo %q: %d rules, want %d: %+v %v", tc.cwd[len(c.Home):], tc.repo, len(ex.Rules), tc.want, ex.Rules, err)
		}
	}
}

// OpenCode on another vendor's model, pinned: AFK can't see how it is
// paid for, so a rule about a class stops it and says so.
func TestAPinOfOpenCodeOnAnotherVendorsModelIsNotAPlanRoute(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"nothing billed per token\"\nnever = [\"metered\"]\n")
	ctx := context.Background()
	for _, model := range []string{"xai/grok-4.5", "xai/grok-4.6", "ollama/qwen3"} {
		_, err := c.Explain(ctx, engine.RouteFlags{Harness: "opencode", Model: model}, "fix")
		if err == nil || !strings.Contains(err.Error(), "can't tell") {
			t.Errorf("pinned opencode / %s: %v", model, err)
		}
	}
}

// Two project files on the way up may each have a rule of the same name
// (LoadRepo keeps both). Each is shown with what it removed itself.
func TestSameNamedRulesInTwoProjectFilesKeepTheirOwnCounts(t *testing.T) {
	c := rulesCore(t, "")
	repo := filepath.Join(c.Home, "repos", "mono")
	svc := filepath.Join(repo, "svc")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), filepath.Join(svc, ".afk")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"where this code may go","never":["a-cli-not-here"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"where this code may go","never":["codex"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.Cwd = svc
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Rules) != 2 {
		t.Fatalf("rules: %+v", ex.Rules)
	}
	for _, ru := range ex.Rules {
		if len(ru.Never) == 1 && ru.Never[0] == "a-cli-not-here" && ru.Removed != 0 {
			t.Errorf("the root's rule names a CLI that isn't here and is said to have removed %d routes", ru.Removed)
		}
		if len(ru.Never) == 1 && ru.Never[0] == "codex" && ru.Removed == 0 {
			t.Errorf("svc's rule removed codex and is said to have removed nothing")
		}
	}
}

// Codex gave no answer about its sign-in. A rule about free tiers, local
// models and gateways isn't about it, so Codex still routes; one that
// tells the plan from an API key stops it, and the message says AFK
// couldn't tell, for routing as it does for a pin.
func TestCodexWithNoAnswerAboutItsSignIn(t *testing.T) {
	ctx := context.Background()
	c := rulesCore(t, "[[route.rule]]\nname = \"client code stays on paid plans\"\nnever = [\"free\", \"local\", \"gateway\"]\n")
	c.CodexLogin = func(context.Context) string { return "" }
	ex, err := c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test")
	if err != nil || ex.Choice.Harness != "codex" {
		t.Fatalf("never = [free, local, gateway] and --harness codex: %v", err)
	}
	c = rulesCore(t, "[[route.rule]]\nname = \"paid plans only\"\nuse = [\"plan\"]\n")
	c.CodexLogin = func(context.Context) string { return "" }
	_, err = c.Explain(ctx, engine.RouteFlags{Harness: "codex"}, "fix the failing test")
	if err == nil || !strings.Contains(err.Error(), "paid plans only") || !strings.Contains(err.Error(), "can't tell which sign-in") {
		t.Errorf("use = [plan] and --harness codex: %v", err)
	}
}

// A rule that applies only because AFK stopped looking says so in the
// explain document, and a pattern is looked up once for one question.
func TestARuleTakenToApplySaysSo(t *testing.T) {
	c := rulesCore(t, "[[route.rule]]\nname = \"client folders\"\nrepo = \"~/src/*/*/client-*\"\nnever = [\"a-cli-not-here\"]\n\n[[route.rule]]\nname = \"elsewhere\"\nrepo = \"~/nowhere/**\"\nnever = [\"a-cli-not-here\"]\n")
	for i := 0; i < 70; i++ {
		for j := 0; j < 70; j++ {
			if err := os.MkdirAll(filepath.Join(c.Home, "src", fmt.Sprintf("org%02d", i), fmt.Sprintf("repo%02d", j)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if len(ex.Rules) != 2 {
		t.Fatalf("rules: %+v", ex.Rules)
	}
	if ru := ex.Rules[0]; !ru.Applies || !strings.Contains(ru.Note, "taken to apply") {
		t.Errorf("the wide rule: applies=%v note=%q", ru.Applies, ru.Note)
	}
	if ru := ex.Rules[1]; ru.Applies || ru.Note != "" {
		t.Errorf("the rule for another folder: applies=%v note=%q", ru.Applies, ru.Note)
	}
}

func TestAPatternIsLookedUpOnceForAQuestion(t *testing.T) {
	// The real path: on macOS the temporary folder is behind a link.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "work", "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := &state{home: home, roots: []string{filepath.Join(home, "elsewhere")}}
	ru := config.Rule{RouteRule: config.RouteRule{Name: "x", Repo: "~/work/*", Never: []string{"free"}}}
	if st.applies(ru, "coding") {
		t.Fatal("applies in a folder it doesn't name")
	}
	// The disk changes; the answer for this question doesn't.
	if err := os.Symlink(filepath.Join(home, "elsewhere"), filepath.Join(home, "work", "b")); err != nil {
		t.Skip(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st.applies(ru, "coding") {
		t.Error("the same question got two answers")
	}
	if fresh := (&state{home: home, roots: st.roots}); !fresh.applies(ru, "coding") {
		t.Error("the next question should see the link")
	}
}
