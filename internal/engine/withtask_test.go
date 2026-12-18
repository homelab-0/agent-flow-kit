package engine

import (
	"encoding/json"
	"testing"
)

// WithTask changes what a route says of its task in both of its forms:
// the typed fields, and the object MarshalJSON writes.
func TestWithTask(t *testing.T) {
	src := `{"harness":"claude","model":"sonnet","effort":"medium","entitlement_pool":"anthropic-max","stage":"build","risk":"low","task_class":"coding_standard","reason":"best for coding","benchmark_name":"x","benchmark_score":81.5,"effective_score":83.25,"pacing_adjustment":-1,"score_parts":[{"label":"headroom","points":1.75}],"benchmark_parts":[{"name":"a","score":81.5,"weight":1}],"project_rating":{"tasks":4},"project_pick":"another route","outcome_adjustment":1,"outcome_runs":5,"future_field":7}`
	var r Route
	if err := json.Unmarshal([]byte(src), &r); err != nil {
		t.Fatal(err)
	}
	read := func(r Route) (Route, map[string]any) {
		t.Helper()
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var back Route
		var raw map[string]any
		if json.Unmarshal(b, &back) != nil || json.Unmarshal(b, &raw) != nil {
			t.Fatalf("not a route: %s", b)
		}
		return back, raw
	}
	// Another class: the task, and nothing of the other class's scores.
	o := r.WithTask("review-security", "high", "security", "carried on")
	for name, got := range map[string]Route{"typed": o, "written": func() Route { b, _ := read(o); return b }()} {
		if got.Stage != "review-security" || got.Risk != "high" || got.TaskClass != "security" || got.Reason != "carried on" {
			t.Errorf("%s: %s / %s / %s, reason %q", name, got.Stage, got.Risk, got.TaskClass, got.Reason)
		}
		if got.ProjectRating != nil || got.ProjectPick != "" || got.Raw["outcome_runs"] != nil || got.Raw["outcome_adjustment"] != nil || got.BenchmarkScore != nil || got.EffectiveScore != nil || got.PacingAdjustment != nil || got.ScoreParts != nil || got.BenchmarkParts != nil {
			t.Errorf("%s: the other class's scores are kept: %+v", name, got)
		}
		if got.Harness != "claude" || got.Model != "sonnet" || got.Effort != "medium" || got.EntitlementPool != "anthropic-max" {
			t.Errorf("%s: the route itself changed: %+v", name, got)
		}
	}
	if _, raw := read(o); raw["future_field"] != float64(7) {
		t.Errorf("a field this version doesn't know was dropped: %v", raw)
	}
	// The route it was made from is as it was.
	if back, raw := read(r); back.TaskClass != "coding_standard" || back.EffectiveScore == nil || raw["reason"] != "best for coding" || r.Reason != "best for coding" || len(r.ScoreParts) != 1 {
		t.Errorf("WithTask changed the route it was called on: %+v", back)
	}
	// The same class: a stage or risk may differ, and the pick stands.
	s := r.WithTask("build", "high", "coding_standard", "carried on")
	if back, _ := read(s); back.ProjectRating == nil || back.ProjectPick == "" || back.Raw["outcome_runs"] == nil || back.Risk != "high" || back.Reason != "best for coding" || back.EffectiveScore == nil || *back.EffectiveScore != 83.25 || len(back.ScoreParts) != 1 || s.Reason != "best for coding" {
		t.Errorf("the same class: %+v", back)
	}
	// A route built in code has only its typed fields.
	built := Route{Harness: "claude", TaskClass: "coding_standard", Reason: "x"}.WithTask("research", "low", "research", "carried on")
	if back, _ := read(built); back.TaskClass != "research" || back.Stage != "research" || back.Reason != "carried on" || built.Raw != nil {
		t.Errorf("a route built in code: %+v", back)
	}
}

func TestHeldRouteDropsAreaScoreWithinSameClass(t *testing.T) {
	var r Route
	if err := json.Unmarshal([]byte(`{"task_area":"go","task_class":"coding_standard","effective_score":87,"project_pick":"area changed this pick","outcome_adjustment":2,"project_rating":{"area":{"name":"go","tasks":4}}}`), &r); err != nil {
		t.Fatal(err)
	}
	held := r.WithTask("build", "low", "coding_standard", "same conversation")
	if held.ProjectPick != "" || held.TaskArea != "" || held.ProjectRating != nil || held.EffectiveScore != nil || held.Raw["task_area"] != nil || held.Raw["project_rating"] != nil || held.Raw["outcome_adjustment"] != nil || r.ProjectRating.Area.Name != "go" {
		t.Fatal(held)
	}
}
