package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// runRules runs afk rules on c and returns what it printed.
func runRules(t *testing.T, c *core.Core, argv ...string) (rc int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	rc = rulesRun(c, argv, &o, &e)
	return rc, o.String(), e.String()
}

func TestRulesAddListSetRemove(t *testing.T) {
	c := panelCore(t)
	if rc, out, _ := runRules(t, c); rc != 0 || !strings.Contains(out, "No rules yet") {
		t.Fatalf("an empty list: rc %d %q", rc, out)
	}
	// Wrong uses change nothing.
	for _, bad := range [][]string{
		{"add"}, {"add", "a", "b", "--never", "free"}, {"add", "does nothing"},
		{"add", "x", "--never"}, {"add", "x", "--sometimes", "free"}, {"add", "x", "--task", "poetry", "--never", "free"},
		{"set", "x"}, {"remove"}, {"frobnicate"},
	} {
		if rc, _, errOut := runRules(t, c, bad...); rc == 0 || errOut == "" {
			t.Errorf("afk rules %v: rc %d, stderr %q", bad, rc, errOut)
		}
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if b, err := os.ReadFile(cfg); err == nil && strings.Contains(string(b), "route.rule") {
		t.Fatalf("a refused rule reached config.toml:\n%s", b)
	}

	rc, out, errOut := runRules(t, c, "add", "security work goes to Claude", "--task", "security", "--use=claude")
	if rc != 0 || !strings.Contains(out, `Added the rule "security work goes to Claude": for security tasks: use claude.`) || errOut != "" {
		t.Fatalf("add: rc %d %q %q", rc, out, errOut)
	}
	if rc, _, errOut := runRules(t, c, "add", "security work goes to Claude", "--never", "free"); rc == 0 || !strings.Contains(errOut, "already") {
		t.Errorf("a second rule with the same name: rc %d %q", rc, errOut)
	}
	// A name AFK doesn't know is saved, with a note.
	rc, _, errOut = runRules(t, c, "add", "client code stays on paid plans", "--repo", "~/work/acme/**", "--never", "free, local,gatway")
	if rc != 0 || !strings.Contains(errOut, "gatway is not a CLI, a class or a pool") {
		t.Fatalf("add with an unknown name: rc %d %q", rc, errOut)
	}
	rc, out, _ = runRules(t, c)
	want := "security work goes to Claude\n    for security tasks: use claude\nclient code stays on paid plans\n    in ~/work/acme/**: never free, local, gatway\n"
	if rc != 0 || out != want {
		t.Fatalf("list:\n%s\nwant:\n%s", out, want)
	}

	if rc, out, _ := runRules(t, c, "set", "client code stays on paid plans", "--never", "free,local,gateway", "--repo", "", "--name", "paid plans only"); rc != 0 || !strings.Contains(out, `now called "paid plans only"`) {
		t.Fatalf("set: rc %d %q", rc, out)
	}
	if rc, _, errOut := runRules(t, c, "set", "no such rule", "--never", "free"); rc == 0 || !strings.Contains(errOut, "no such rule") {
		t.Errorf("set on a rule that isn't there: rc %d %q", rc, errOut)
	}
	rc, out, _ = runRules(t, c, "--json")
	var doc struct {
		Rules []config.Rule `json:"rules"`
	}
	if err := json.Unmarshal([]byte(out), &doc); rc != 0 || err != nil || len(doc.Rules) != 2 {
		t.Fatalf("list --json: rc %d %v %s", rc, err, out)
	}
	if r := doc.Rules[1]; r.Name != "paid plans only" || r.Repo != "" || strings.Join(r.Never, ",") != "free,local,gateway" || r.Project {
		t.Errorf("after set: %+v", r)
	}

	if rc, out, _ := runRules(t, c, "remove", "security work goes to Claude"); rc != 0 || !strings.Contains(out, "Removed") {
		t.Fatalf("remove: rc %d %q", rc, out)
	}
	if rc, _, errOut := runRules(t, c, "remove", "security work goes to Claude"); rc != 1 || !strings.Contains(errOut, "no rule called") {
		t.Errorf("removing it twice: rc %d %q", rc, errOut)
	}
	if rc, out, _ := runRules(t, c); rc != 0 || out != "paid plans only\n    never free, local, gateway\n" {
		t.Errorf("list after remove: %q", out)
	}
}

func TestRulesListShowsTheProjectsRules(t *testing.T) {
	c := panelCore(t)
	repo := filepath.Join(c.Home, "repos", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".afk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"no free tiers here","never":["free"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.Cwd = repo
	if rc, _, errOut := runRules(t, c, "add", "mine", "--never", "local"); rc != 0 {
		t.Fatal(errOut)
	}
	rc, out, _ := runRules(t, c)
	want := "mine\n    never local\nFrom this project (.afk/config.json):\nno free tiers here\n    never free\n"
	if rc != 0 || out != want {
		t.Fatalf("list:\n%s\nwant:\n%s", out, want)
	}
	// A project's rule is the project's to change.
	if rc, _, _ := runRules(t, c, "remove", "no free tiers here"); rc == 0 {
		t.Error("a project's rule was removed from config.toml")
	}
}

func TestRulesTest(t *testing.T) {
	c := panelCore(t)
	for _, add := range [][]string{
		{"add", "security work goes to Claude", "--task", "security", "--use", "claude"},
		{"add", "no local models", "--never", "local"},
	} {
		if rc, _, errOut := runRules(t, c, add...); rc != 0 {
			t.Fatal(errOut)
		}
	}
	rc, out, errOut := runRules(t, c, "test", "--task", "security", "audit the login flow")
	if rc != 0 {
		t.Fatalf("rc %d %s", rc, errOut)
	}
	for _, want := range []string{"task: security\n", `applies: "security work goes to Claude" (use claude)`, `applies: "no local models" (never local)`, "route: claude / "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	rc, out, _ = runRules(t, c, "test", "--task", "coding", "fix the failing test")
	if rc != 0 || !strings.Contains(out, `doesn't apply: "security work goes to Claude" (it is for security tasks)`) {
		t.Errorf("rc %d:\n%s", rc, out)
	}
	if rc, _, errOut := runRules(t, c, "test"); rc != 2 || !strings.Contains(errOut, "needs a prompt") {
		t.Errorf("no prompt: rc %d %q", rc, errOut)
	}
	// When the rules leave nothing, the test says which rule did it.
	if rc, _, errOut := runRules(t, c, "set", "security work goes to Claude", "--use", "codex"); rc != 0 {
		t.Fatal(errOut)
	}
	rc, _, errOut = runRules(t, c, "test", "--task", "security", "audit the login flow")
	if rc == 0 || !strings.Contains(errOut, `"security work goes to Claude"`) {
		t.Errorf("rc %d %q", rc, errOut)
	}
}

func TestRulesFromTheConfigTab(t *testing.T) {
	c := panelCore(t)
	s := newPanelSource(c, "")
	ctx := context.Background()
	rows := func() map[string]string {
		t.Helper()
		v, err := s.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range v.Rows {
			out[r[0]] = r[1]
		}
		return out
	}
	if _, ok := rows()[ruleNew]; !ok {
		t.Fatal("no row to add a rule")
	}
	if _, err := s.ConfigSet(ctx, ruleNew, "  "); err == nil {
		t.Error("a rule with no name was added")
	}
	msg, err := s.ConfigSet(ctx, ruleNew, "paid plans only")
	if err != nil || !strings.Contains(msg, "does nothing until") {
		t.Fatalf("%q %v", msg, err)
	}
	if _, err := s.ConfigSet(ctx, ruleNew, "paid plans only"); err == nil {
		t.Error("a second rule with the same name was added")
	}
	sec := ruleKey + "paid plans only"
	if r := rows(); r[sec+".name"] != "does nothing yet" || r[sec+".never"] != "not set" {
		t.Errorf("rows after adding: %v", r)
	}
	for _, bad := range [][2]string{{sec + ".task", "poetry"}, {sec + ".repo", "relative/path"}, {sec + ".name", ""}, {ruleKey + "no such rule.never", "free"}} {
		if _, err := s.ConfigSet(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("%s = %q was accepted", bad[0], bad[1])
		}
	}
	for _, set := range [][2]string{{sec + ".never", "free, local"}, {sec + ".task", "security,review"}, {sec + ".repo", "~/work/acme/**"}} {
		if _, err := s.ConfigSet(ctx, set[0], set[1]); err != nil {
			t.Fatalf("%s: %v", set[0], err)
		}
	}
	r := rows()
	if r[sec+".name"] != "for security, review tasks in ~/work/acme/**: never free, local" || r[sec+".task"] != "security, review" || r[sec+".repo"] != "~/work/acme/**" || r[sec+".never"] != "free, local" || r[sec+".use"] != "not set" {
		t.Errorf("rows after editing: %v", r)
	}
	// Emptying a field takes it out; renaming moves the rows.
	if _, err := s.ConfigSet(ctx, sec+".task", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigSet(ctx, sec+".name", "acme stays on paid plans"); err != nil {
		t.Fatal(err)
	}
	sec = ruleKey + "acme stays on paid plans"
	if r := rows(); r[sec+".task"] != "every kind of task" || r[sec+".never"] != "free, local" || r[ruleKey+"paid plans only.name"] != "" {
		t.Errorf("rows after renaming: %v", r)
	}
	v, _ := s.Config(ctx)
	if v.Edit[sec+".never"].Remove != sec || v.Edit[sec+".name"].Value != "acme stays on paid plans" {
		t.Errorf("the rule's rows don't say what x removes or what to edit: %+v", v.Edit[sec+".name"])
	}
	if msg, err := s.ConfigRemove(ctx, sec); err != nil || !strings.Contains(msg, "removed") {
		t.Fatalf("%q %v", msg, err)
	}
	if r := rows(); r[sec+".name"] != "" {
		t.Errorf("rows after removing: %v", r)
	}
}

func TestExplainTextNamesTheRulesThatApplied(t *testing.T) {
	ex := &engine.Explain{Task: "security", Choice: engine.Route{Harness: "claude", Model: "opus"}, Rules: []engine.RuleInfo{
		{Name: "security work goes to Claude", Source: "config", Task: []string{"security"}, Use: []string{"claude"}, Applies: true, Removed: 4},
		{Name: "no free tiers here", Source: "project", Never: []string{"free"}, Applies: true, Removed: 1},
		{Name: "docs go local", Source: "config", Task: []string{"research"}, Use: []string{"local"}},
	}}
	got := explainText(ex)
	for _, want := range []string{
		`  rule: "security work goes to Claude" (use claude): removed 4 routes` + "\n",
		`  rule: "no free tiers here" (never free, this project's): removed 1 route` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("explain lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "docs go local") {
		t.Errorf("a rule that didn't apply is in the explain text:\n%s", got)
	}
}

// afk rules set with several flags writes them all or none.
func TestRulesSetIsOneChange(t *testing.T) {
	c := panelCore(t)
	if rc, _, errOut := runRules(t, c, "add", "paid", "--never", "free"); rc != 0 {
		t.Fatal(errOut)
	}
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	before, _ := os.ReadFile(cfg)
	for _, bad := range [][]string{
		{"set", "paid", "--task", "security", "--never", "Free Tier"},
		{"set", "paid", "--use", "claude", "--repo", "~/work/["},
		{"set", "paid", "--never", "free,local", "--name", " "},
	} {
		if rc, _, errOut := runRules(t, c, bad...); rc == 0 || errOut == "" {
			t.Errorf("afk rules %v: rc %d, stderr %q", bad, rc, errOut)
		}
		if b, _ := os.ReadFile(cfg); string(b) != string(before) {
			t.Fatalf("afk rules %v was refused and still changed config.toml:\n%s", bad, b)
		}
	}
}

func TestRulesInAProjectSubfolderAndInlineRules(t *testing.T) {
	c := panelCore(t)
	repo := filepath.Join(c.Home, "repos", "app")
	sub := filepath.Join(repo, "cmd", "tool")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, ".afk"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, ".afk", "config.json"), []byte(`{"route":{"rules":[{"name":"no free tiers here","never":["free"]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.Cwd = sub
	if rc, out, _ := runRules(t, c); rc != 0 || !strings.Contains(out, "From this project (.afk/config.json):\nno free tiers here\n") {
		t.Errorf("list in a subfolder: rc %d\n%s", rc, out)
	}
	// A rule written as an inline list is listed, and remove says why it
	// can't take it out.
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[route]\nrule = [{ name = \"inline\", never = [\"local\"] }]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, out, _ := runRules(t, c); rc != 0 || !strings.HasPrefix(out, "inline\n    never local\n") {
		t.Fatalf("list: rc %d\n%s", rc, out)
	}
	if rc, _, errOut := runRules(t, c, "remove", "inline"); rc != 1 || !strings.Contains(errOut, "afk config edit") || strings.Contains(errOut, "no rule called") {
		t.Errorf("remove of an inline rule: rc %d %q", rc, errOut)
	}
}

func TestRuleLineSaysWhatItCouldNotTell(t *testing.T) {
	ru := engine.RuleInfo{Name: "paid plans only", Use: []string{"plan"}, Removed: 3, Unsure: 3}
	if got := ruleLine(ru); !strings.Contains(got, "removed 3 routes, because AFK can't tell which sign-in they run on") {
		t.Errorf("every route unplaced: %s", got)
	}
	ru.Unsure = 1
	if got := ruleLine(ru); !strings.Contains(got, "removed 3 routes, 1 of them because AFK can't tell") {
		t.Errorf("one route unplaced: %s", got)
	}
	ru.Removed = 1
	if got := ruleLine(ru); !strings.Contains(got, "removed 1 route, because AFK can't tell which sign-in it runs on") {
		t.Errorf("the one route unplaced: %s", got)
	}
	ru.Removed, ru.Unsure, ru.Note = 3, 0, "taken to apply: too many folders"
	got := ruleLine(ru)
	if strings.Contains(got, "can't tell") || !strings.HasSuffix(got, "\n    taken to apply: too many folders") {
		t.Errorf("a rule taken to apply: %q", got)
	}
}
