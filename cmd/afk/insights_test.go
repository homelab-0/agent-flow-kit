package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/insights"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func testInsights(t *testing.T) insightsDeps {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	return insightsDeps{now: func() time.Time { return now }, cwd: t.TempDir(), gather: func(repo string) (insights.Inputs, []string) {
		return insights.Inputs{
			CLIs: []insights.CLI{{Harness: "claude", Display: "Claude Code", SubagentModels: true, Agents: []insights.Agent{{Name: "grep", Path: "/h/.claude/agents/grep.md"}}}},
			Runs: []runrec.Record{
				{StartedAt: now.Add(-time.Hour).Format(time.RFC3339), Route: engine.Route{TaskClass: "coding", Harness: "claude", Model: "opus"}, Tokens: &runrec.Tokens{Input: 12000, Output: 3000}},
				{StartedAt: now.Add(-40 * 24 * time.Hour).Format(time.RFC3339), Route: engine.Route{TaskClass: "quick", Harness: "grok", Model: "grok-4"}},
			},
		}, []string{"MCP servers: boom"}
	}}
}

func TestInsightsShowsFindingsAndUsage(t *testing.T) {
	d := testInsights(t)
	var out, errb strings.Builder
	if code := runInsights(d, nil, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	s := out.String()
	for _, want := range []string{"Sub-agents with a model of their own", "1 sub-agent with no model of its own, so it runs on the main session's model (grep)", "/h/.claude/agents/grep.md", "afk advise --cli claude", "source: https://code.claude.com/docs/en/sub-agents", "Runs in the last 30 days", "coding", "12k / 3000", "not rated", "! MCP servers: boom"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "grok") {
		t.Errorf("a run older than 30 days was counted:\n%s", s)
	}
	out.Reset()
	if code := runInsights(d, []string{"usage", "--days", "60", "--json"}, &out, &errb); code != 0 {
		t.Fatal(code, errb.String())
	}
	if s := out.String(); !strings.Contains(s, `"schema":"afk-insights/1"`) || !strings.Contains(s, `"grok"`) || !strings.Contains(s, `"findings":[]`) {
		t.Errorf("%s", s)
	}
	out.Reset()
	runInsights(d, []string{"checks"}, &out, &errb)
	if strings.Contains(out.String(), "Runs in the last") {
		t.Errorf("checks only:\n%s", out.String())
	}
}

func TestInsightsRefusals(t *testing.T) {
	d := testInsights(t)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--days", "0"}, 2, "--days"},
		{[]string{"--days"}, 2, "needs a value"},
		{[]string{"everything"}, 2, "unknown argument"},
		{[]string{"--repo", filepath.Join(os.TempDir(), "no-such-afk-repo")}, 1, "not a folder"},
	} {
		var out, errb strings.Builder
		if code := runInsights(d, c.args, &out, &errb); code != c.code || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v: %d %q", c.args, code, errb.String())
		}
	}
}

func TestInsightsIsACommandOnlyWithItsOwnWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"insights":                    true,
		"insights usage --days 7":     true,
		"insights --json checks":      true,
		"insights on the parser":      false,
		"insights --repo . usage":     true,
		"insights --days=7 --repo=.":  true,
		"insights help":               true,
		"insights usage help":         false,
		"fix the insights":            false,
		"insights checks are flaky ?": false,
	} {
		if got := isInsightsCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func TestSkillDescriptionReadsFoldedLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "SKILL.md")
	os.WriteFile(p, []byte("---\nname: x\ndescription: >\n  first part\n  second part\nother: y\n---\nbody\n"), 0o644)
	if d, ok := skillDescription(p); !ok || d != "first part second part" {
		t.Errorf("%q %v", d, ok)
	}
	os.WriteFile(p, []byte("---\ndescription: |\n  first\n\n  after a blank line\nname: x\n---\n"), 0o644)
	if d, ok := skillDescription(p); !ok || d != "first after a blank line" {
		t.Errorf("blank line: %q %v", d, ok)
	}
	os.WriteFile(p, []byte("---\ndescription: \"one line\"\n---\n"), 0o644)
	if d, _ := skillDescription(p); d != "one line" {
		t.Errorf("%q", d)
	}
}

func TestInsightsEqualsFormsAndHelp(t *testing.T) {
	d := testInsights(t)
	var out, errb strings.Builder
	if code := runInsights(d, []string{"usage", "--days=60", "--repo=" + d.cwd, "--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"days":60`) {
		t.Errorf("%d %s %s", code, out.String(), errb.String())
	}
	out.Reset()
	if code := runInsights(d, []string{"help"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "--repo") {
		t.Errorf("%d %s", code, out.String())
	}
}

func TestInsightsSaysWhenNothingCouldBeRead(t *testing.T) {
	d := testInsights(t)
	d.gather = func(string) (insights.Inputs, []string) { return insights.Inputs{}, []string{"harnesses: boom"} }
	var out, errb strings.Builder
	runInsights(d, []string{"checks"}, &out, &errb)
	if s := out.String(); strings.Contains(s, "All practices check out") || !strings.Contains(s, "couldn't be read") {
		t.Errorf("%s", s)
	}
}

func TestSameFilesOnceDropsTheSameFileSeenTwice(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "AGENTS.md")
	os.WriteFile(a, []byte("x"), 0o644)
	l := filepath.Join(dir, "CLAUDE.md")
	if err := os.Symlink(a, l); err != nil {
		t.Skip(err)
	}
	got := sameFilesOnce([]insights.File{{Path: a}, {Path: l}, {Path: filepath.Join(dir, "missing.md")}})
	if len(got) != 2 || got[0].Path != a {
		t.Errorf("%+v", got)
	}
}
