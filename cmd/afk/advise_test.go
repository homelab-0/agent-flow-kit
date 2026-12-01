package main

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestIsAdviseCommand(t *testing.T) {
	for argv, want := range map[string]bool{
		"advise --cli claude review it": true,
		"advise --cli=codex x":          true,
		"advise --help":                 true,
		"advise -h":                     true,
		"advise --task quick grep it":   true,
		"advise --harness claude grep":  true,
		"advise --prefer=cheap grep":    true,
		"advise --effort low grep it":   true,
		"advise --yolo fix it":          true,
		"advise --mode=yolo fix it":     true,
		"advise me how ls -h works":     false,
		"advise me on the database":     false,
		"advise -- --cli claude":        false,
		"route --cli claude":            false,
		"advise":                        false,
	} {
		if got := isAdviseCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v, want %v", argv, got, want)
		}
	}
}

func TestParseAdvise(t *testing.T) {
	f, err := parseAdvise(strings.Fields("--cli claude --task review --prefer cheap --json look at it"))
	if err != nil || f.cli != "claude" || f.task != "review" || f.prefer != "cheap" || !f.json || strings.Join(f.rest, " ") != "look at it" {
		t.Errorf("%+v %v", f, err)
	}
	if _, err := parseAdvise([]string{"--cli"}); err == nil {
		t.Error("--cli with no value was taken")
	}
	if _, err := parseAdvise([]string{"--nope"}); err == nil {
		t.Error("an unknown option was taken")
	}
	// A routing option typed in place of --cli is an error, never a run.
	if _, err := parseAdvise(strings.Fields("--harness claude grep it")); err == nil || !strings.Contains(err.Error(), "--cli") {
		t.Errorf("--harness: %v", err)
	}
	// The hint says how to run a prompt that starts with "advise".
	if _, err := parseAdvise(strings.Fields("--yolo fix it")); err == nil || !strings.Contains(err.Error(), "afk -p advise") {
		t.Errorf("--yolo: %v", err)
	}
	var out, errb strings.Builder
	if code := adviseCmd(strings.Fields("--task quick grep the repo"), &out, &errb); code != 2 || !strings.Contains(errb.String(), "--cli") {
		t.Errorf("no --cli: %d %q", code, errb.String())
	}
}

func TestAdviceText(t *testing.T) {
	left := 42.0
	a := &engine.Advice{
		CLI: "claude", Task: "quick", TaskGuessed: true, Prefer: "balanced", Model: "claude-sonnet-5-5", SubagentModel: "sonnet",
		Route:        engine.Route{Reason: "cheapest that scores well", EntitlementPool: "anthropic-max", PoolHeadroomPct: &left, PoolState: "available"},
		Note:         "give it as model on the Agent tool call",
		Alternatives: []engine.AdviceAlt{{Prefer: "best", SubagentModel: "opus"}},
	}
	got := adviceText(a)
	for _, w := range []string{"claude sub-agent: sonnet (claude-sonnet-5-5), effort default", "guessed", "42% left, available", "with --prefer best: opus", "Agent tool"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	a.Route.PoolHeadroomPct = nil
	if !strings.Contains(adviceText(a), "usage unknown") || strings.Contains(adviceText(a), "billed:") {
		t.Error("an unreported plan isn't said to be unknown")
	}
	// A route billed beyond the plan says so in words.
	a.Route.ExtraUsage, a.Route.PoolUsageNote = true, "claude's plan is spent, so this run draws on its extra usage"
	if !strings.Contains(adviceText(a), "billed: claude's plan is spent") {
		t.Errorf("extra usage not said:\n%s", adviceText(a))
	}
}
