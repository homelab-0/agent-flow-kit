package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func blindRig(t *testing.T) *raceRig {
	r := newRaceRig(t)
	r.edit = func(name, dir string) { writeIn(t, dir, name+"-secret.txt", name) }
	return r
}

func blindReview(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := raceCmd(args, os.Stdin, &out, &out)
	return code, out.String()
}

func noIdentity(t *testing.T, out string) {
	t.Helper()
	for _, s := range []string{"claude", "codex", "sonnet", "gpt", "secret", "done by", "-secret.txt", "stderr-only", "afk/", "seconds", "output", "route", "branch", "harness"} {
		if strings.Contains(strings.ToLower(out), s) {
			t.Fatalf("leaked %q in %s", s, out)
		}
	}
}

func TestBlindReviewThenReveal(t *testing.T) {
	r := blindRig(t)
	code, out, errs := r.race(t, raceOpts{Prompt: "fix the parser", Blind: true, JSON: true, Learn: true, Check: "echo stderr-only >&2; test -f claude-secret.txt"}, "")
	if code != 0 {
		t.Fatal(code, out, errs)
	}
	noIdentity(t, out+errs)
	var b blindBallot
	if err := json.Unmarshal([]byte(out), &b); err != nil || b.Schema != "afk-blind-race/1" || len(b.Sides) != 2 || b.Race == "" {
		t.Fatal(out, err)
	}
	if code, _ := blindReview(t, "reveal", b.Race); code == 0 {
		t.Fatal("revealed before vote")
	}
	if code, reopened := blindReview(t, "review", b.Race, "--json"); code != 0 || reopened != out {
		t.Fatalf("reopened %d %s, want %s", code, reopened, out)
	}
	sides, err := raceSides(r.rc.runs, b.Race)
	if err != nil {
		t.Fatal(err)
	}
	winner := ""
	for i, s := range sides {
		row := b.Sides[i]
		if !row.OK || row.Side != s.Side || row.Files != 1 || s.rec.Race.Check != nil || s.rec.Race.Verdict != row.Verdict {
			t.Fatalf("%+v %+v", row, s.rec)
		}
		if s.Route.Harness == "claude" {
			winner = s.Side
			if row.Verdict != "improved" || !row.Evidence || s.rec.Proof == nil {
				t.Fatalf("%s %+v", out, s.rec)
			}
		} else if row.Verdict != "still-failing" || row.Evidence {
			t.Fatal(out)
		}
		if code, diff := blindReview(t, "diff", b.Race, s.Side); code != 0 || !strings.Contains(diff, "+"+s.Route.Harness) {
			t.Fatal(code, diff)
		}
	}
	if code, kept := blindReview(t, "keep", b.Race, winner); code != 0 || !strings.Contains(kept, winner+"  claude") || !strings.Contains(kept, "codex") {
		t.Fatal(code, kept)
	}
	if code, out := blindReview(t, "reveal", b.Race); code != 0 || !strings.Contains(out, winner+"  claude") {
		t.Fatal(code, out)
	}
	if _, err = os.Stat(filepath.Join(r.repo, "claude-secret.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(r.repo, "codex-secret.txt")); !os.IsNotExist(err) {
		t.Fatal("losing patch was applied")
	}
	for _, s := range sides {
		rec, err := runrec.Get(r.rc.runs, s.Run)
		if err != nil || rec.Race.Kept == nil || *rec.Race.Kept != (winner == s.Side) {
			t.Fatal(rec, err)
		}
		if _, err := os.Stat(filepath.Join(rec.Dir, s.Route.Harness+"-secret.txt")); err != nil {
			t.Fatal("blind vote deleted a patch", err)
		}
	}
}

func TestBlindFiltersBeforePairing(t *testing.T) {
	r := newRaceRig(t)
	if err := os.MkdirAll(filepath.Join(r.rc.c.Home, ".grok"), 0700); err != nil {
		t.Fatal(err)
	}
	writeIn(t, r.rc.c.Home, ".grok/auth.json", `{"fixture":true}`)
	r.rc.c.Installed = func(name string) bool { return name == "codex" || name == "claude" || name == "grok" }
	// Simulate a metered top candidate. Both remaining plans are eligible.
	filter := func(route engine.Route) bool {
		if route.Harness == "claude" {
			route.CostClass = "api-metered"
		}
		return nativePlan(route)
	}
	got, err := eligibleRace(t.Context(), r.rc.c, engine.RouteFlags{Repo: r.repo, Task: "complex", Perm: "edits", NotYourPin: true}, "add a report", nil, filter)
	if err != nil || got[0].Harness == "claude" || got[1].Harness == "claude" || got[0].Harness == got[1].Harness {
		t.Fatal(routeName(got[0]), routeName(got[1]), err)
	}
}

func TestBlindProtectsBothPatches(t *testing.T) {
	r := blindRig(t)
	code, out, errs := r.race(t, raceOpts{Prompt: "add a report", Blind: true, Check: "touch check-artifact"}, "")
	if code != 0 || strings.Count(out, "check-modified-files") != 2 {
		t.Fatal(code, out, errs)
	}
	noIdentity(t, out+errs)
	id := raceID(t, out)
	sides, err := raceSides(r.rc.runs, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sides {
		if _, err := os.Stat(filepath.Join(s.rec.Dir, "check-artifact")); !os.IsNotExist(err) {
			t.Fatal("check wrote to candidate")
		}
	}
	writeIn(t, sides[1].rec.Dir, "other", "changed")
	for _, args := range [][]string{{"diff", id, "b"}, {"keep", id, "a"}, {"keep", id, "b"}, {"keep", id, "none"}, {"reveal", id}} {
		if code, out := blindReview(t, args...); code == 0 {
			t.Fatal(args, out)
		}
	}
	if _, err := raceSides(r.rc.runs, id); err != nil {
		t.Fatal(err)
	}
	for _, s := range sides {
		if _, err := os.Stat(s.rec.Dir); err != nil {
			t.Fatal("lost patch", err)
		}
		if _, err := os.Stat(filepath.Join(r.repo, s.Route.Harness+"-secret.txt")); !os.IsNotExist(err) {
			t.Fatal("applied despite drift")
		}
	}
}

func TestBlindInteractive(t *testing.T) {
	r := blindRig(t)
	code, out, errs := r.race(t, raceOpts{Prompt: "add report", Blind: true}, "none\n")
	before, after, ok := strings.Cut(out, "Kept neither")
	if code != 0 || !ok || !strings.Contains(after, "claude") || !strings.Contains(after, "codex") {
		t.Fatal(code, out, errs)
	}
	noIdentity(t, before+errs)
}

func TestBlindOptionsAndPlan(t *testing.T) {
	for _, args := range [][]string{{"--blind", "--keep", "a"}, {"--blind", "--learn"}, {"--learn", "--check", "true"}, {"--blind=false"}} {
		if _, err := parseRace(args); err == nil {
			t.Fatal(args)
		}
	}
	if o, err := parseRace([]string{"--blind", "--learn", "--check", "true", "fix"}); err != nil || !o.Blind || !o.Learn {
		t.Fatal(o, err)
	}
	r := engine.Route{Harness: "codex", Model: "example", Pinned: true}
	guard := blindPlan(r)
	if err := guard(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	r.CostClass = "api-metered"
	if guard(t.Context(), r) == nil {
		t.Fatal("accepted API billing")
	}
}
