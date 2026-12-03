package router

import (
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func lightProbe(t *testing.T) *Probe {
	now := time.Unix(1_796_000_000, 0).Unix()
	return reportedProbe(t, map[string]harness.Account{
		"codex": {
			Plan: "pro", ModelsKnown: true, At: now,
			Models:  []string{"gpt-6.2-sol", "gpt-6-astra", "gpt-6-luna"},
			Windows: []harness.Window{{Minutes: 10080, UsedPct: 0, ResetsAt: now + 3600}},
		},
	})
}

// A quick task (one tool call, a typo) runs at low effort on a plan's
// light model, and the strongest model is kept for bigger work. Coding
// work on the same plan still gets the strong one.
func TestAQuickTaskTakesALightModelAtLowEffort(t *testing.T) {
	p := lightProbe(t)
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	base := Input{Stage: "build", Risk: "low", OnlyHarnesses: []string{"codex"}, Now: time.Unix(1_796_000_000, 0)}

	coding := r.Select(base)
	if coding.Model != "gpt-6-astra" || coding.Effort != "medium" {
		t.Fatalf("coding = %s at %s", coding.Model, coding.Effort)
	}
	quick := base
	quick.Light = true
	got := r.Select(quick)
	if got.Model != "gpt-6-luna" || got.Effort != "low" || got.EffortReason != "quick_task" {
		t.Fatalf("quick = %s at %s (%s)", got.Model, got.Effort, got.EffortReason)
	}
	found := false
	for _, sp := range got.ScoreParts {
		found = found || (sp.Label == "light model on a quick task" && sp.Points == lightPoints)
	}
	if !found {
		t.Errorf("score parts = %+v", got.ScoreParts)
	}
}

// A quick task is never pushed onto a light model the plan doesn't have:
// without one it stays on the plan, at low effort.
func TestAQuickTaskWithoutALightModelStaysOnThePlan(t *testing.T) {
	now := time.Unix(1_796_000_000, 0).Unix()
	p := reportedProbe(t, map[string]harness.Account{
		"codex": {Plan: "pro", ModelsKnown: true, At: now, Models: []string{"gpt-6-astra"},
			Windows: []harness.Window{{Minutes: 10080, UsedPct: 0, ResetsAt: now + 3600}}},
	})
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	got := r.Select(Input{Stage: "build", Risk: "low", Light: true, OnlyHarnesses: []string{"codex"}, Now: time.Unix(1_796_000_000, 0)})
	if got.Model != "gpt-6-astra" || got.Effort != "low" {
		t.Fatalf("quick = %s at %s", got.Model, got.Effort)
	}
}

func TestLightAndStrongModels(t *testing.T) {
	for m, want := range map[string]string{
		"gpt-6-luna": "light", "gpt-5.6-luna": "light", "haiku": "light", "claude-haiku-4-5-20251001": "light",
		"gpt-5.3-codex-spark": "light", "gemini-3.8-flash-lite": "light",
		"gpt-6-astra": "strong", "opus": "strong", "claude-fable-5-2": "strong", "gpt-6.2-astra": "strong",
		"gpt-6.2-sol": "", "sonnet": "", "gemini-3.8-flash": "", "deepseek-v4.1-flash-free": "", "qwen36-27b": "",
	} {
		c := Candidate{Model: m}
		got := ""
		if lightModel(c) {
			got = "light"
		} else if strongModel(c) {
			got = "strong"
		}
		if got != want {
			t.Errorf("%s = %q, want %q", m, got, want)
		}
	}
}

// A model a CLI reported that the catalog lacks takes the leaderboards'
// scores for it by name, as measured scores; one they don't list stays
// unrated.
func TestAReportedModelTakesTheBoardsScoresByName(t *testing.T) {
	p := lightProbe(t)
	cat := DefaultCatalog()
	s := 88.0
	cat.Models = []ScoredModel{{ID: "board:gpt 6.2 sol", Name: "GPT-6.2-Sol", Benchmarks: map[string]Benchmark{"coding_standard": {Score: &s, Basis: "measured"}}}}
	r := &Router{Catalog: cat, Probe: p}
	var sol, luna Candidate
	for _, c := range r.scoreReported(withReported(r.candidates(false), p)) {
		switch c.Model {
		case "gpt-6.2-sol":
			sol = c
		case "gpt-6-luna":
			luna = c
		}
	}
	if sol.unrated || !sol.measuredOnly || sol.Benchmarks["coding_standard"].Score == nil || *sol.Benchmarks["coding_standard"].Score != 88 {
		t.Errorf("gpt-6.2-sol = %+v", sol)
	}
	if !luna.unrated {
		t.Errorf("gpt-6-luna = %+v", luna)
	}
}
