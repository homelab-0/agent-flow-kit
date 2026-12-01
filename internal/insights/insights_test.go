package insights

import (
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func practice(t *testing.T, id string) Practice {
	t.Helper()
	ps, err := Practices()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("no practice %s", id)
	return Practice{}
}

func run(task, harness, model, effort string, ago time.Duration) runrec.Record {
	return runrec.Record{StartedAt: now.Add(-ago).Format(time.RFC3339), Route: engine.Route{TaskClass: task, Harness: harness, Model: model, Effort: effort}}
}

func TestEveryBuiltInPracticeHasASourceAndACheck(t *testing.T) {
	ps, err := Practices()
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) < 8 {
		t.Errorf("%d practices", len(ps))
	}
	for _, p := range ps {
		if !strings.HasPrefix(p.Source, "https://") || p.Why == "" || p.Fix == "" {
			t.Errorf("%+v", p)
		}
	}
}

func TestBadPracticesAreRefused(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"[[practice]]\nid = \"a\"\ntitle = \"A\"\ncheck = \"nope\"\nsource = \"https://x\"\nchecked = \"2026-12-01\"\n", "no check"},
		{"[[practice]]\nid = \"a\"\ntitle = \"A\"\ncheck = \"billed-runs\"\nchecked = \"2026-12-01\"\n", "needs an id"},
		{"[[practice]]\nid = \"a\"\ntitle = \"A\"\ncheck = \"billed-runs\"\nsource = \"https://x\"\nchecked = \"yesterday\"\n", "is a date"},
		{"[[practice]]\nid = \"a\"\ntitle = \"A\"\ncheck = \"billed-runs\"\nsource = \"https://x\"\nchecked = \"2026-12-01\"\n[[practice]]\nid = \"a\"\ntitle = \"A\"\ncheck = \"billed-runs\"\nsource = \"https://x\"\nchecked = \"2026-12-01\"\n", "twice"},
		{"[[practice]]\nid = \"a\"\nsurprise = 1\n", "practices"},
	} {
		if _, err := parse([]byte(c.body)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.want, err)
		}
	}
}

func TestInstructionsOverBudget(t *testing.T) {
	p := practice(t, "instructions-size")
	in := Inputs{CLIs: []CLI{
		{Harness: "claude", Display: "Claude Code", Instructions: []File{{Path: "~/.claude/CLAUDE.md", Bytes: 15000, Lines: 200}, {Path: "/repo/CLAUDE.md", Bytes: 9000, Lines: 50}}},
		{Harness: "codex", Display: "Codex", Instructions: []File{{Path: "~/.codex/AGENTS.md", Bytes: 900, Lines: 20}}},
	}}
	fs := checkInstructionsSize(p, in)
	if len(fs) != 1 || fs[0].Harness != "claude" || !strings.Contains(fs[0].What, "24000 bytes and 250 lines") || len(fs[0].Evidence) != 2 {
		t.Errorf("%+v", fs)
	}
}

func TestSubagentsWithoutAModel(t *testing.T) {
	p := practice(t, "agent-model")
	in := Inputs{CLIs: []CLI{
		{Harness: "claude", Display: "Claude Code", SubagentModels: true, Agents: []Agent{{Name: "grep", Path: "a/grep.md"}, {Name: "review", Model: "opus"}, {Name: "x", Model: "inherit", Path: "a/x.md"}}},
		{Harness: "grok", Display: "Grok", Agents: []Agent{{Name: "y"}}},
	}}
	fs := checkAgentModel(p, in)
	if len(fs) != 1 || !strings.Contains(fs[0].What, "2 sub-agents") || !strings.Contains(fs[0].Fix, "--cli claude") {
		t.Errorf("%+v", fs)
	}
}

func TestProjectInstructionsSkillsMCPAndPermissions(t *testing.T) {
	in := Inputs{
		Project: []ProjectRow{{Harness: "claude", State: "ok"}, {Harness: "codex", State: "shadowed", Note: "Codex reads AGENTS.override.md", Fix: "afk instructions link AGENTS.override.md"}, {Harness: "grok", State: "none"}},
		Skills:  []Skill{{Name: "long", DescChars: 900}, {Name: "short", DescChars: 80}},
		CLIs: []CLI{{Harness: "claude", Display: "Claude Code", MCP: strings.Split("a b c d e f g h i j k", " "),
			Loosened: []Setting{{Name: "permissions", Value: "bypassPermissions", File: "~/.claude/settings.json"}}}},
	}
	if fs := checkProjectInstructions(practice(t, "project-instructions"), in); len(fs) != 1 || fs[0].Fix != "afk instructions link AGENTS.override.md" {
		t.Errorf("project: %+v", fs)
	}
	if fs := checkSkillDescription(practice(t, "skill-description"), in); len(fs) != 1 || !strings.Contains(fs[0].What, "long") {
		t.Errorf("skills: %+v", fs)
	}
	if fs := checkMCPServers(practice(t, "mcp-servers"), in); len(fs) != 1 || !strings.Contains(fs[0].What, "11 MCP servers") {
		t.Errorf("mcp: %+v", fs)
	}
	if fs := checkLoosened(practice(t, "loosened-permissions"), in); len(fs) != 1 || !strings.Contains(fs[0].What, "bypassPermissions") {
		t.Errorf("loosened: %+v", fs)
	}
}

func TestRunChecksLookOnlyAtTheirDays(t *testing.T) {
	day := 24 * time.Hour
	runs := []runrec.Record{
		run("quick", "claude", "opus", "max", day),
		run("quick", "claude", "opus", "xhigh", 2*day),
		run("quick", "claude", "opus", "max", 3*day),
		run("quick", "claude", "opus", "max", 40*day), // too old
		run("quick", "codex", "gpt", "max", day),      // under min_runs
		run("coding", "claude", "opus", "max", day),
	}
	in := Inputs{Now: now, Runs: runs}
	fs := checkQuickHighEffort(practice(t, "quick-on-high-effort"), in)
	if len(fs) != 1 || fs[0].Harness != "claude" || !strings.Contains(fs[0].What, "3 of 3 quick runs") {
		t.Errorf("%+v", fs)
	}
	billed := run("coding", "codex", "gpt", "", day)
	billed.Route.CostClass = "api-metered"
	extra := run("coding", "claude", "opus", "", day)
	extra.Route.ExtraUsage = true
	in.Runs = append(in.Runs, billed, extra)
	if fs := checkBilled(practice(t, "billed-runs"), in); len(fs) != 2 {
		t.Errorf("billed: %+v", fs)
	}
}

func TestSummariseSaysUnknownWhereNoTokensWereReported(t *testing.T) {
	day := 24 * time.Hour
	solved := runrec.Solved
	a := run("coding", "claude", "opus", "", day)
	a.Tokens = &runrec.Tokens{Input: 1000, Output: 200}
	a.Outcome = &solved
	b := run("coding", "claude", "opus", "", day)
	b.Turn = 2
	c := run("quick", "grok", "grok-4", "", day)
	old := run("quick", "grok", "grok-4", "", 60*day)
	us := Summarise([]runrec.Record{a, b, c, old}, now.Add(-30*day))
	if len(us) != 2 {
		t.Fatalf("%+v", us)
	}
	co := us[0]
	if co.Task != "coding" || co.Runs != 2 || co.TokenRuns != 1 || *co.In != 1000 || *co.Out != 200 || co.Rated != 1 || co.Solved != 1 || co.FollowUps != 1 {
		t.Errorf("%+v", co)
	}
	if q := us[1]; q.Runs != 1 || q.In != nil || q.Out != nil {
		t.Errorf("no tokens reported must stay unknown: %+v", q)
	}
}

func TestShellArg(t *testing.T) {
	for _, c := range []struct{ goos, in, want string }{
		{"linux", "/home/a/AGENTS.md", "/home/a/AGENTS.md"},
		{"linux", "/work/My Project/A.md", "'/work/My Project/A.md'"},
		{"linux", "/work/it's/CLAUDE.md", `'/work/it'\''s/CLAUDE.md'`},
		{"linux", "-x/A.md", "'-x/A.md'"},
		{"windows", `C:\Users\me\AGENTS.md`, `C:\Users\me\AGENTS.md`},
		{"windows", `C:\My Work\AGENTS.md`, `"C:\My Work\AGENTS.md"`},
	} {
		if got := shellArgFor(c.goos, c.in); got != c.want {
			t.Errorf("%s %s: %s", c.goos, c.in, got)
		}
	}
}
