package core

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func TestAdviseStaysOnTheAskersOwnModels(t *testing.T) {
	c, _ := testCore(t)
	man, _ := harness.ManifestFor("claude")
	for _, task := range []string{"quick", "coding", "complex", "review", "architecture"} {
		for _, prefer := range []string{"cheap", "balanced", "best"} {
			a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude", Task: task, Prefer: prefer}, "look over the auth module")
			if err != nil {
				t.Fatalf("%s/%s: %v", task, prefer, err)
			}
			if a.Schema != engine.SchemaAdvice || a.CLI != "claude" || a.Route.Harness != "claude" {
				t.Fatalf("%s/%s: %+v", task, prefer, a)
			}
			// Never a gateway or a local engine: a sub-agent can't be
			// pointed at one.
			if a.Route.IsGateway() || a.Route.IsLocal() {
				t.Errorf("%s/%s: a sub-agent was sent off the plan: %+v", task, prefer, a.Route)
			}
			// Only names Claude Code's sub-agents take.
			if !slices.Contains(man.Subagents.Accepts, a.SubagentModel) {
				t.Errorf("%s/%s: %q is not a model the Agent tool takes", task, prefer, a.SubagentModel)
			}
			for _, alt := range a.Alternatives {
				if alt.Prefer == a.Prefer || alt.Model == a.Model || !slices.Contains(man.Subagents.Accepts, alt.SubagentModel) {
					t.Errorf("%s/%s: alternative %+v", task, prefer, alt)
				}
			}
			if a.Note == "" || len(a.Ways) == 0 {
				t.Errorf("%s/%s: no word on where the name goes: %+v", task, prefer, a)
			}
		}
	}
}

func TestAdviseNeedsACLIItKnows(t *testing.T) {
	c, _ := testCore(t)
	var ue *UsageError
	if _, err := c.Advise(context.Background(), engine.RouteFlags{}, "x"); !errors.As(err, &ue) {
		t.Errorf("no CLI: %v", err)
	}
	if _, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "nosuch"}, "x"); !errors.As(err, &ue) {
		t.Errorf("unknown CLI: %v", err)
	}
}

func TestAdviseSaysWhenItDoesntKnowHowTheCLIPicks(t *testing.T) {
	c, _ := testCore(t)
	a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "codex", Task: "coding"}, "write the parser")
	if err != nil {
		t.Fatal(err)
	}
	if a.Route.Harness != "codex" || a.SubagentModel != a.Model || len(a.Ways) != 0 || a.Note == "" {
		t.Errorf("%+v", a)
	}
}

func TestSubagentNames(t *testing.T) {
	man, _ := harness.ManifestFor("claude")
	for in, want := range map[string]string{"opus": "opus", "claude-opus-5-5": "opus", "claude-sonnet-5-5": "sonnet", "claude-haiku-5-5": "haiku", "claude-fable-5-2": "claude-fable-5-2"} {
		if got := man.Subagents.NameFor(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	keep := subagentFilter("claude")
	if keep == nil || !keep("sonnet", "") || keep("claude-fable-5-2", "") || !keep("claude-opus-5-5", "") {
		t.Error("the filter doesn't keep to the Agent tool's names")
	}
	if subagentFilter("codex") != nil || subagentFilter("") != nil {
		t.Error("a CLI with no fixed set should keep every model")
	}
}
