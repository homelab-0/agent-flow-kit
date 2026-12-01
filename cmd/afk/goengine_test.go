package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/cli"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func f(v float64) *float64 { return &v }

func TestExplainTextMatchesTheBashLayout(t *testing.T) {
	ex := &engine.Explain{
		Task: "coding", TaskGuessed: true, Prefer: "balanced",
		Choice: engine.Route{
			Harness: "claude", Model: "sonnet", Effort: "medium", EntitlementPool: "anthropic-max",
			PoolHeadroomPct: f(98), PoolState: "available", EffectiveScore: f(98.41),
			BenchmarkName: "LMArena", BenchmarkBasis: "estimate", Reason: "because",
		},
		ByHarness: []engine.Route{{Harness: "codex", Model: "gpt-6.1-sol", EffectiveScore: f(95.77),
			EntitlementPool: "openai-plus", PoolHeadroomPct: f(86), PoolState: "available", CostClass: "subscription"}},
	}
	want := "task: coding (guessed from the prompt)  prefer: balanced\n" +
		"choice: claude / sonnet [effort medium]\n" +
		"  pool: anthropic-max (98% left, available)\n" +
		"  score: 98.41 LMArena [estimate]\n" +
		"  why: because\n" +
		"best per installed CLI:\n" +
		"  codex     gpt-6.1-sol — score 95.77, pool openai-plus 86% left (available), subscription\n"
	if got := explainText(ex); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestExplainTextShowsThePoolBasis(t *testing.T) {
	ex := &engine.Explain{
		Task: "coding", Prefer: "balanced",
		Choice: engine.Route{Harness: "claude", Model: "sonnet", EntitlementPool: "anthropic-max",
			PoolState: "available", PoolQuotaSource: "unknown"},
		ByHarness: []engine.Route{
			{Harness: "claude", Model: "sonnet", EffectiveScore: f(98), EntitlementPool: "anthropic-max",
				PoolState: "available", PoolQuotaSource: "unknown", CostClass: "subscription"},
			{Harness: "codex", Model: "gpt-6.1-sol", EffectiveScore: f(95), EntitlementPool: "openai-plus",
				PoolHeadroomPct: f(76), PoolState: "available", PoolQuotaSource: "codex_rate_limits", CostClass: "subscription"},
			{Harness: "opencode", Model: "big-pickle", EffectiveScore: f(80), EntitlementPool: "opencode-free",
				PoolHeadroomPct: f(100), PoolState: "available", CostClass: "free"},
		},
	}
	got := explainText(ex)
	for _, want := range []string{
		// Nothing reported Claude's usage: no figure is shown for it.
		"  pool: anthropic-max (usage unknown, available)\n",
		"pool anthropic-max usage unknown (available), subscription\n",
		"pool openai-plus 76% left (available, measured), subscription\n",
		// No basis: the format is unchanged.
		"pool opencode-free 100% left (available), free\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestLaunchPlanCmdRefusals(t *testing.T) {
	c := &core.Core{Getenv: func(string) string { return "" }}
	var out, errb bytes.Buffer
	if code := launchPlanCmd(c, cli.Args{LaunchPlan: true}, strings.NewReader(""), &out, &errb); code != 2 {
		t.Fatalf("no route: %d", code)
	}
	errb.Reset()
	args := cli.Args{LaunchPlan: true, Route: "-", Mode: "print"}
	if code := launchPlanCmd(c, args, strings.NewReader(`{"harness":"claude"}`), &out, &errb); code != 2 || !strings.Contains(errb.String(), "needs a prompt") {
		t.Fatalf("print without prompt: %d %q", code, errb.String())
	}
	out.Reset()
	// A plan login is never sent through a gateway.
	args = cli.Args{LaunchPlan: true, Route: `{"harness":"claude","entitlement_pool":"anthropic-max","cost_class":"subscription","launch_class":"claude-gateway"}`}
	if code := launchPlanCmd(c, args, nil, &out, &errb); code != 4 || !strings.Contains(out.String(), "never sent through a gateway") {
		t.Fatalf("plan through a gateway: %d %q", code, out.String())
	}
}

func TestBadModeIsUsageError(t *testing.T) {
	for _, argv := range [][]string{
		{"--explain", "--json", "--mode", "reckless", "x"},
		{"--mode", "reckless", "x"},
		{"--mode", "print", "x"},
	} {
		if code := runGo(cli.Parse(argv)); code != 2 {
			t.Errorf("%v: exit %d, want 2", argv, code)
		}
	}
}

func TestEngineFailureExitCodes(t *testing.T) {
	if code := engineFailure(&core.UsageError{Msg: "yolo needs a trusted git repository"}); code != 2 {
		t.Errorf("usage error: exit %d, want 2", code)
	}
	if code := engineFailure(errors.New("boom")); code != 4 {
		t.Errorf("other error: exit %d, want 4", code)
	}
}

func TestOneUnknownWordIsNotRun(t *testing.T) {
	// The check alone: runGo past it could start a real CLI.
	for _, c := range []struct {
		argv []string
		want string // in the message; "" for let through
	}{
		{[]string{"gateway"}, "afk -p gateway, or afk -- gateway"},
		{[]string{"--harness", "claude", "gateway"}, "afk -p gateway"},
		{[]string{"-y", "gateway"}, "afk -p gateway"},
		{[]string{"it's"}, `afk -p 'it'\''s'`},
		{[]string{"a;b"}, "afk -p 'a;b'"},
		{[]string{"-p", "gateway"}, ""},
		{[]string{"--explain", "gateway"}, ""},
		{[]string{"--", "gateway"}, ""},
		{[]string{"fix", "it"}, ""},
		{[]string{""}, ""},
	} {
		got := oneWordRefused(cli.Parse(c.argv))
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%q: %q, want it to contain %q", c.argv, got, c.want)
		}
	}
}
