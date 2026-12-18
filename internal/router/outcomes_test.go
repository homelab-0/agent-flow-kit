package router

import (
	"math"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestOutcomeAdjustment(t *testing.T) {
	for _, tc := range []struct {
		st       OutcomeStats
		min, max float64
	}{
		{OutcomeStats{Solved: 1}, 0, 0},                // one run doesn't count
		{OutcomeStats{Solved: 5}, 4, 4.5},              // 5/9 * 0.4 * 20
		{OutcomeStats{Wrong: 5}, -6.7, -6.6},           // 5/9 * -0.6 * 20
		{OutcomeStats{Solved: 3, Partly: 2}, 2.2, 2.3}, // rate 0.8
		{OutcomeStats{Solved: 300}, 6, 6},              // capped
		{OutcomeStats{Wrong: 300}, -8, -8},             // capped
	} {
		if a := tc.st.Adjustment(); a < tc.min || a > tc.max {
			t.Errorf("%+v: %v, want %v..%v", tc.st, a, tc.min, tc.max)
		}
	}
}

func TestOutcomeKeyPrefersTheCanonicalModel(t *testing.T) {
	if k := OutcomeKeyFor("claude", "anthropic/claude-opus", "opus", "coding_complex"); k.Model != "anthropic/claude-opus" {
		t.Errorf("key %+v", k)
	}
	if k := OutcomeKeyFor("codex", "", "sol", "coding_standard"); k.Model != "sol" {
		t.Errorf("key %+v", k)
	}
}

func TestVerificationReordersEligibleRoutes(t *testing.T) {
	r := &Router{Catalog: DefaultCatalog(), Probe: &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}}, Pools: map[string]Pool{}}}
	in := Input{Stage: "build", Risk: "medium"}
	first := r.Select(in)
	key := OutcomeKeyFor(first.Harness, first.CanonicalModel, first.Model, first.TaskClass)
	r.Outcomes = map[OutcomeKey]OutcomeStats{key: {Seen: 20, Regressed: 20}}
	if next := r.Select(in); next.IsFallback() || next.CandidateID == first.CandidateID {
		t.Fatalf("regressions did not change selection: %s", next.Reason)
	}
	r.Outcomes[key] = OutcomeStats{Seen: 20, Improved: 20}
	if next := r.Select(in); next.OutcomeAdjustment == nil || *next.OutcomeAdjustment <= 0 || next.CandidateID != first.CandidateID {
		t.Fatal(next.Reason)
	}
	in.ExcludePools = []string{first.EntitlementPool}
	if next := r.Select(in); next.CandidateID == first.CandidateID {
		t.Fatal("proof bypassed plan exclusion")
	}
}

func TestRatingsMoveTheScore(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}}, Pools: map[string]Pool{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	in := Input{Stage: "build", Risk: "medium"}
	before := r.Select(in)
	if before.IsFallback() || before.OutcomeAdjustment != nil {
		t.Fatalf("without ratings: %+v", before)
	}
	k := OutcomeKeyFor(before.Harness, before.CanonicalModel, before.Model, before.TaskClass)
	r.Outcomes = map[OutcomeKey]OutcomeStats{k: {Seen: 20, Wrong: 20}}
	after := r.Select(Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{before.Harness}})
	if after.CandidateID == before.CandidateID {
		if after.OutcomeAdjustment == nil || *after.OutcomeAdjustment >= 0 || after.EffectiveScore >= before.EffectiveScore {
			t.Fatalf("20 wrong picks left the score as it was: %+v", after)
		}
		if after.OutcomeRuns == nil || *after.OutcomeRuns != 20 {
			t.Errorf("outcome_runs %v", after.OutcomeRuns)
		}
	}
	// The pick itself moves off the route you keep marking wrong.
	if got := r.Select(in); got.CandidateID == before.CandidateID {
		t.Errorf("still picks %s after 20 wrong picks (score %v)", got.CandidateID, got.EffectiveScore)
	}
}

// Each signal moves the score its own way, and only once it has enough
// runs.
func TestEachSignalMovesTheScore(t *testing.T) {
	for _, tc := range []struct {
		name      string
		good, bad OutcomeStats
		few       OutcomeStats
	}{
		{"ratings", OutcomeStats{Solved: 6}, OutcomeStats{Wrong: 6}, OutcomeStats{Solved: 1}},
		{"races", OutcomeStats{Kept: 6}, OutcomeStats{NotKept: 6}, OutcomeStats{Kept: 1}},
		{"checks", OutcomeStats{CheckPass: 6}, OutcomeStats{CheckFail: 6}, OutcomeStats{CheckPass: 1}},
		{"verified", OutcomeStats{Improved: 6}, OutcomeStats{Regressed: 6}, OutcomeStats{Improved: 2}},
		{"exit", OutcomeStats{ExitOK: 20}, OutcomeStats{ExitOK: 10, ExitFailed: 10}, OutcomeStats{ExitFailed: 4}},
		{"picks", OutcomeStats{Taken: 6}, OutcomeStats{PassedOver: 6}, OutcomeStats{PassedOver: 2}},
		{"asked again", OutcomeStats{Asked: 6}, OutcomeStats{Asked: 6, AskedAgain: 6}, OutcomeStats{Asked: 2, AskedAgain: 2}},
	} {
		up, down := tc.good.Adjustment(), tc.bad.Adjustment()
		// What an ordinary run looks like (a clean exit, AFK's pick taken,
		// not asked again) can only take points away.
		onlyDown := tc.name == "exit" || tc.name == "picks" || tc.name == "asked again"
		if (onlyDown && up != 0) || (!onlyDown && up <= 0) || down >= 0 {
			t.Errorf("%s: good %+v moved %v, bad %+v moved %v", tc.name, tc.good, up, tc.bad, down)
		}
		if tc.few.Moves() || tc.few.Adjustment() != 0 {
			t.Errorf("%s: %+v has too few runs, yet moved %v", tc.name, tc.few, tc.few.Adjustment())
		}
		sigs := tc.bad.Signals()
		if len(sigs) != 1 || sigs[0].Name != tc.name || !sigs[0].Counted() {
			t.Errorf("%s: signals %+v", tc.name, sigs)
		}
	}
}

// Ratings are the strongest signal: as many runs move the score more.
func TestRatingsCountTheMost(t *testing.T) {
	rated := OutcomeStats{Wrong: 6}.Adjustment()
	for _, st := range []OutcomeStats{{NotKept: 6}, {CheckFail: 6}, {ExitFailed: 6}, {PassedOver: 6}, {Asked: 6, AskedAgain: 6}} {
		if a := st.Adjustment(); a <= rated {
			t.Errorf("%+v moved %v, more than 6 wrong picks (%v)", st, a, rated)
		}
	}
}

func TestSignalsTogetherAreCapped(t *testing.T) {
	bad := OutcomeStats{Wrong: 30, NotKept: 30, CheckFail: 30, ExitFailed: 30, PassedOver: 30, Asked: 30, AskedAgain: 30}
	if a := bad.Adjustment(); a != -outcomeMaxDown {
		t.Errorf("all bad moved %v, want the cap %v", a, -outcomeMaxDown)
	}
	good := OutcomeStats{Solved: 30, Kept: 30, CheckPass: 30, ExitOK: 30, Taken: 30, Asked: 30}
	if a := good.Adjustment(); a != outcomeMaxUp {
		t.Errorf("all good moved %v, want the cap %v", a, outcomeMaxUp)
	}
}

// The Why panel lists each signal as a part of the score, and the parts
// add up to the adjustment.
func TestSignalsAreScoreParts(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}}, Pools: map[string]Pool{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	in := Input{Stage: "build", Risk: "medium"}
	before := r.Select(in)
	k := OutcomeKeyFor(before.Harness, before.CanonicalModel, before.Model, before.TaskClass)
	r.Outcomes = map[OutcomeKey]OutcomeStats{k: {Seen: 12, Solved: 5, Wrong: 1, Taken: 3, PassedOver: 2, Asked: 6, AskedAgain: 1, ExitOK: 9, ExitFailed: 3}}
	after := r.Select(Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{before.Harness}})
	if after.CandidateID != before.CandidateID {
		t.Skipf("picked %s", after.CandidateID)
	}
	want := map[string]bool{}
	for _, sig := range r.Outcomes[k].Signals() {
		if sig.Points != 0 {
			want[sig.Label] = true
		}
	}
	sum := 0.0
	for _, pt := range after.ScoreParts {
		if want[pt.Label] {
			delete(want, pt.Label)
			sum += pt.Points
		}
	}
	if len(want) != 0 {
		t.Errorf("signals missing from the score parts: %v in %+v", want, after.ScoreParts)
	}
	if after.OutcomeAdjustment == nil || math.Abs(sum-*after.OutcomeAdjustment) > 0.011 || *after.OutcomeRuns != 12 {
		t.Errorf("parts add to %v, adjustment %v, runs %v", sum, after.OutcomeAdjustment, after.OutcomeRuns)
	}
}

func TestCheckoutRatingContrast(t *testing.T) {
	for _, tc := range []struct {
		solved, partly, wrong int
		want                  float64
	}{
		{2, 0, 0, 0}, {3, 0, 2, 0}, {2, 1, 0, 2}, {4, 0, 0, 3}, {0, 0, 4, -3},
	} {
		s := OutcomeStats{Solved: 6, Wrong: 4, ProjectSolved: tc.solved, ProjectPartly: tc.partly, ProjectWrong: tc.wrong}
		if p := s.ProjectSignal(); p.Points != tc.want || s.Adjustment() != tc.want {
			t.Errorf("%+v gave %+v, want %g", s, p, tc.want)
		}
	}
}

func TestCheckoutRatingSelection(t *testing.T) {
	r := &Router{Catalog: DefaultCatalog(), Probe: &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}}, Pools: map[string]Pool{}}}
	in := Input{Stage: "build", Risk: "medium"}
	first := r.Select(in)
	key := OutcomeKeyFor(first.Harness, first.CanonicalModel, first.Model, first.TaskClass)
	r.Outcomes = map[OutcomeKey]OutcomeStats{key: {Seen: 10, Solved: 6, Wrong: 4, ProjectWrong: 4}}
	next := r.Select(in)
	if next.IsFallback() || next.CandidateID == first.CandidateID || !strings.Contains(next.ProjectPick, first.Model) || !strings.Contains(next.Reason, "0/4 solved here") {
		t.Fatal(first.Reason, next.Reason)
	}
	r.Outcomes[key] = OutcomeStats{Seen: 10, Solved: 6, Wrong: 4, ProjectSolved: 4}
	if got := r.Select(in); got.ProjectPick != "" || got.ProjectRating == nil || got.ProjectRating.Points != 3 || got.EffectiveScore != math.Round((first.EffectiveScore+3)*100)/100 {
		t.Fatal(got)
	}
	r.Outcomes[key] = OutcomeStats{Seen: 30, Solved: 25, Wrong: 5, ProjectSolved: 5, Improved: 20}
	if got := r.Select(in); got.ProjectPick != "" || got.ProjectRating == nil || got.ProjectRating.Points != 0 || *got.OutcomeAdjustment != 6 {
		t.Fatal(got)
	}
	in.ExcludePools = []string{first.EntitlementPool}
	if got := r.Select(in); got.CandidateID == first.CandidateID || got.ProjectPick != "" {
		t.Fatal(got)
	}
}

func TestCheckoutComparisonPreservesTieOrderAndUnratedGate(t *testing.T) {
	a := Route{seq: 0, Model: "first", EffectiveScore: 88.1}
	b := Route{seq: 1, Model: "second", EffectiveScore: 89.3, ProjectRating: &engine.ProjectRating{Points: 1.2}}
	c := Route{seq: 2, Model: "unrated", EffectiveScore: 99, BenchmarkBasis: BasisUnrated}
	routes := []Route{a, b, c}
	sortWithProjectRatings(routes)
	if routes[0].Model != "second" || !strings.Contains(routes[0].ProjectPick, "first") {
		t.Fatal(routes)
	}
}

func TestAreaRatingBudget(t *testing.T) {
	s := OutcomeStats{Solved: 6, Wrong: 4, ProjectSolved: 6, ProjectWrong: 4}
	for _, tc := range []struct {
		n, solved, partly int
		points            float64
	}{
		{2, 0, 0, 0}, {4, 0, 0, -2}, {4, 4, 0, 2}, {5, 3, 0, 0}, {4, 2, 1, .25},
	} {
		s.Area = engine.AreaRating{Name: "go", Tasks: tc.n, Solved: tc.solved, Partly: tc.partly, Passed: tc.n}
		if got := s.AreaEffect().Points; got != tc.points || s.Adjustment() != tc.points {
			t.Fatalf("%+v got %v", tc, got)
		}
	}
	s.ProjectSolved, s.ProjectWrong = 8, 2
	s.Area = engine.AreaRating{Name: "go", Tasks: 5, Solved: 5}
	if s.Adjustment() != 3 || s.AreaEffect().Points != .14 {
		t.Fatalf("checkout cap %+v %+v", s.Signals(), s.AreaEffect())
	}
	s.Improved = 30
	if s.Adjustment() != 6 || s.AreaEffect().Points != 0 {
		t.Fatal("shared learning cap")
	}
}

func TestSpecialtyChangesWinner(t *testing.T) {
	r := &Router{Catalog: DefaultCatalog(), Probe: &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}}, Pools: map[string]Pool{}}}
	in := Input{Stage: "build", Risk: "medium"}
	first := r.Select(in)
	key := OutcomeKeyFor(first.Harness, first.CanonicalModel, first.Model, first.TaskClass)
	s := OutcomeStats{Seen: 10, Solved: 6, Wrong: 4, ProjectSolved: 6, ProjectWrong: 4, Area: engine.AreaRating{Name: "go", Tasks: 4, Failed: 1}}
	r.Outcomes = map[OutcomeKey]OutcomeStats{key: s}
	next := r.Select(in)
	if next.CandidateID == first.CandidateID || next.TaskArea != "go" || !strings.Contains(next.ProjectPick, first.Model) || !strings.Contains(next.ProjectPick, "0/1 AFK checks passed") {
		t.Fatal(first.Reason, next.Reason)
	}
	s.Area = engine.AreaRating{Name: "python", Tasks: 6, Solved: 6}
	r.Outcomes[key] = s
	if got := r.Select(in); got.CandidateID != first.CandidateID || got.ProjectPick != "" || got.ProjectRating.Area.Points != 2 {
		t.Fatal(got)
	}
	in.ExcludePools = []string{first.EntitlementPool}
	if got := r.Select(in); got.CandidateID == first.CandidateID || got.ProjectPick != "" {
		t.Fatal(got)
	}
}

func TestAreaOffsetsWholeCheckout(t *testing.T) {
	// The net checkout adjustment is zero but removing just the area
	// signal still changes the winner.
	routes := []Route{{seq: 0, Model: "first", EffectiveScore: 90}, {seq: 1, Model: "second", EffectiveScore: 89, ProjectRating: &engine.ProjectRating{Area: &engine.AreaRating{Name: "go", Points: -2}}}}
	sortWithProjectRatings(routes)
	if routes[0].Model != "first" || !strings.Contains(routes[0].ProjectPick, "second") {
		t.Fatal(routes)
	}
}

func TestCheckoutComparisonMarksAreaOnDisplacedRoute(t *testing.T) {
	routes := []Route{{seq: 0, Model: "first", EffectiveScore: 90}, {seq: 1, Model: "second", EffectiveScore: 88, ProjectRating: &engine.ProjectRating{Points: -3, Area: &engine.AreaRating{Name: "go", Points: -1}}}}
	sortWithProjectRatings(routes)
	if routes[0].TaskArea != "go" || !strings.Contains(routes[0].ProjectPick, "Without checkout") {
		t.Fatal(routes[0].ProjectPick)
	}
}
