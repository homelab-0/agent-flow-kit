package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestConsensusFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--consensus"}, {"--consensus=false", "--check", "true"}, {"--preview"}, {"--preview", "--adaptive", "--check", "true"},
		{"--consensus", "--preview", "--check", "true", "--allow-second"}, {"--consensus", "--preview", "--check", "true", "--learn"},
		{"--consensus", "--check", "true", "--keep", "none"}, {"--check", "--consensus", "false"},
	} {
		if _, err := parseRace(args); err == nil {
			t.Fatal(args)
		}
	}
}

func consensusOpts(t *testing.T, check string, flags ...string) raceOpts {
	t.Helper()
	o, err := parseRace(append([]string{"--consensus", "--json", "--harness", "claude", "--harness", "codex", "--check", check, "fix the parser for example 42"}, flags...))
	if err != nil || !o.Consensus || !o.Adaptive || !o.Blind {
		t.Fatal(o, err)
	}
	return o
}

func TestConsensusLearnsFromPairs(t *testing.T) {
	for _, rescue := range []bool{true, false} {
		t.Run(fmt.Sprint(rescue), func(t *testing.T) {
			r := newRaceRig(t)
			check := "test -f solved"
			n := 0
			r.edit = func(name, dir string) {
				file := name + "-secret.txt"
				if rescue && name == "codex" {
					file = "solved"
				}
				writeIn(t, dir, file, fmt.Sprint(n))
			}
			preview := func(want string, count int) {
				t.Helper()
				before := runrec.LoadAll(r.rc.runs, time.Time{})
				r.dirs = map[string]string{}
				c, out, errs := r.race(t, consensusOpts(t, check, "--preview"), "")
				noIdentity(t, out+errs)
				var p struct {
					Schema    string           `json:"schema"`
					Failed    runrec.Consensus `json:"still-failing"`
					Regressed runrec.Consensus `json:"regressed"`
				}
				if c != 0 || json.Unmarshal([]byte(out), &p) != nil || p.Schema != "afk-consensus-preview/1" || p.Failed.Basis != want || p.Failed.Trials != count || p.Regressed.Trials != 0 ||
					len(r.dirs) != 0 || len(runrec.LoadAll(r.rc.runs, time.Time{})) != len(before) {
					t.Fatal(c, out, errs, r.dirs)
				}
			}
			preview("adaptive", 0)
			for n = 0; n < 4; n++ {
				o := consensusOpts(t, check, "--allow-second", "--learn")
				o.Prompt = fmt.Sprintf("fix the parser for example %d", n)
				if n == 0 {
					o.Learn = false
				}
				if n == 1 {
					o.Consensus, o.Adaptive = false, false
				} // parallel blind checks also teach
				r.dirs = map[string]string{}
				c, out, errs := r.race(t, o, "")
				noIdentity(t, out+errs)
				var b blindBallot
				if c > 1 || json.Unmarshal([]byte(out), &b) != nil || len(b.Sides) != 2 || len(r.dirs) != 2 {
					t.Fatal(n, c, out, errs, r.dirs)
				}
				if code, again := blindReview(t, "review", b.Race, "--json"); code != 0 || out != again {
					t.Fatal(out, again)
				}
				if n == 0 || n == 2 {
					preview("adaptive", n)
				}
			}
			want := "skip"
			if rescue {
				want = "preferred"
			}
			preview(want, 3)
			r.dirs = map[string]string{}
			c, out, errs := r.race(t, consensusOpts(t, check, "--allow-second"), "")
			noIdentity(t, out+errs)
			if rescue {
				var b blindBallot
				if c != 0 || json.Unmarshal([]byte(out), &b) != nil || b.Consensus == nil || b.Consensus.Rescues != 3 || b.Consensus.Basis != want || len(r.dirs) != 2 {
					t.Fatal(c, out, errs, r.dirs)
				}
				pairs, err := pendingRaces(r.rc.runs, r.rc.root)
				if err != nil || len(pairs) != 5 {
					t.Fatal(err, len(pairs))
				}
				desk := &raceDesk{pairs: pairs, width: 85, height: 21}
				for i, rs := range desk.pairs {
					if rs.ID == b.Race {
						desk.index = i
					}
				}
				if !strings.Contains(desk.render(), "3 rescues") {
					t.Fatal(desk.render())
				}
			} else {
				var solo adaptiveRun
				if c != 1 || json.Unmarshal([]byte(out), &solo) != nil || solo.Reason != "consensus-skip" || solo.Consensus == nil || solo.Consensus.Excluded != 1 || len(r.dirs) != 1 {
					t.Fatal(c, out, errs, r.dirs)
				}
				rec, err := runrec.Get(r.rc.runs, solo.Run)
				if err != nil || rec.Adaptive == nil || rec.Adaptive.Consensus == nil || *rec.Adaptive.Consensus != *solo.Consensus {
					t.Fatal(err, rec)
				}
			}
			// Neither a passing history nor a typed answer sent with JSON grants permission.
			r.dirs = map[string]string{}
			c, out, errs = r.race(t, consensusOpts(t, check), "yes\n")
			if c != 1 || len(r.dirs) != 1 || rescue && !strings.Contains(out, "approval-required") {
				t.Fatal(c, out, errs)
			}
			// A different check never inherits this decision.
			r.dirs = map[string]string{}
			c, out, errs = r.race(t, consensusOpts(t, "false", "--allow-second"), "")
			if c != 1 || len(r.dirs) != 2 || !strings.Contains(out, `"adaptive"`) {
				t.Fatal(c, out, errs)
			}
		})
	}
}

func TestConsensusKeepsApprovalAndVerification(t *testing.T) {
	r := blindRig(t)
	for _, tt := range []struct {
		check, reason string
		code          int
	}{
		{"true", "passed", 0}, {"touch new", "unverified", 1}, {"exit 127", "unverified", 1},
	} {
		r.dirs = map[string]string{}
		c, out, errs := r.race(t, consensusOpts(t, tt.check, "--allow-second"), "")
		if c != tt.code || len(r.dirs) != 1 || !strings.Contains(out, tt.reason) || strings.Contains(out, "consensus") {
			t.Fatal(c, out, errs)
		}
	}
	marker := filepath.Join(t.TempDir(), "must-not-run")
	r.dirs = map[string]string{}
	c, out, errs := r.race(t, consensusOpts(t, "touch "+marker, "--preview"), "")
	if _, err := os.Stat(marker); !os.IsNotExist(err) || c != 0 || len(r.dirs) != 0 {
		t.Fatal(err, c, out, errs)
	}
	o := consensusOpts(t, "false")
	o.JSON = false
	c, out, errs = r.race(t, o, "no\n")
	if c != 1 || len(r.dirs) != 1 || !strings.Contains(out, "Type yes") || !strings.Contains(out, "declined") {
		t.Fatal(c, out, errs)
	}
}

func TestConsensusRank(t *testing.T) {
	rows := []engine.Route{{Harness: "a"}, {Harness: "b"}, {Harness: "c"}}
	counts := func(i int) trialKey { return trialKey{"still-failing", trialRoute(rows[i])} }
	h := trialHistory{}
	check := func(routes []engine.Route, want, basis string, excluded int) {
		t.Helper()
		pick, d := h.choose(routes, "still-failing")
		if pick.Harness != want || d.Basis != basis || d.Excluded != excluded {
			t.Fatal(pick.Harness, d)
		}
	}
	check(nil, "", "no-challenger", 0)
	h[counts(1)] = trialCounts{2, 2}
	check(rows, "a", "adaptive", 0)
	h[counts(1)] = trialCounts{3, 2}
	check(rows, "b", "preferred", 0)
	check(rows[:1], "a", "adaptive", 0)
	h[counts(2)] = trialCounts{6, 4}
	check(rows, "b", "preferred", 0)
	h[counts(2)] = trialCounts{5, 4}
	check(rows, "c", "preferred", 0)
	h[counts(0)] = trialCounts{3, 0}
	h[counts(1)] = trialCounts{5, 0}
	check(rows, "c", "preferred", 2)
	check(rows[:2], "", "skip", 2)
	h[counts(2)] = trialCounts{4, 2}
	check(rows, "c", "adaptive", 2)
}

func TestConsensusChangesTheActualChallenger(t *testing.T) {
	r := newRaceRig(t)
	if err := os.MkdirAll(filepath.Join(r.rc.c.Home, ".grok"), 0700); err != nil {
		t.Fatal(err)
	}
	writeIn(t, r.rc.c.Home, ".grok/auth.json", `{"fixture":true}`)
	r.rc.c.Installed = func(name string) bool { return name == "claude" || name == "codex" || name == "grok" }
	o := consensusOpts(t, "false", "--allow-second", "--learn")
	o.Harnesses = o.Harnesses[:1]
	var calls []string
	r.edit = func(name, dir string) {
		calls = append(calls, name)
		writeIn(t, dir, name, o.Prompt)
	}
	for i := 0; i < 3; i++ {
		o.Prompt = fmt.Sprintf("fix the parser for example %d", i)
		c, out, errs := r.race(t, o, "")
		if c != 1 || len(calls) != 2 {
			t.Fatal(c, out, errs, calls)
		}
		if i == 0 {
			o.Harnesses = append(o.Harnesses, calls[1])
		}
		calls = nil
	}
	original := o.Harnesses[1]
	o.Harnesses = o.Harnesses[:1]
	c, out, errs := r.race(t, o, "")
	var b blindBallot
	if c != 1 || len(calls) != 2 || calls[0] != "claude" || calls[1] == original || json.Unmarshal([]byte(out), &b) != nil || b.Consensus == nil || b.Consensus.Excluded != 1 {
		t.Fatal(c, out, errs, calls, original)
	}
}

func TestConsensusHistoryIntegrity(t *testing.T) {
	now := time.Now()
	scope, check := strings.Repeat("a", 64), strings.Repeat("b", 64)
	pair := func(n int) []runrec.Record {
		var out []runrec.Record
		for i, h := range []string{"claude", "codex"} {
			route := engine.Route{Harness: h, Model: h, TaskClass: "debug", CostClass: "subscription", EntitlementPool: router.OwnPlan(h)}
			trial := &runrec.Proof{Checkout: scope, Check: check, Patch: fmt.Sprintf("%064x", 2*n+i), Base: strings.Repeat("0", 40), Pairs: 2, Verdict: []string{"regressed", "already-passing"}[i]}
			id := func(j int) string { return fmt.Sprintf("r-%04x", 2*n+j) }
			out = append(out, runrec.Record{ID: id(i), Where: "race", EndedAt: runrec.Stamp(now), Route: route, Base: trial.Base, Patch: trial.Patch, PromptHash: runrec.HashPrompt(fmt.Sprintf("fix the parser for example %d", n)), Race: &runrec.Race{ID: id(1), Side: []string{"b", "a"}[i], Other: id(1 - i), Blind: true, Trial: trial, Verdict: trial.Verdict}})
		}
		return out
	}
	orig := pair(1)
	count := func(records []runrec.Record) trialCounts {
		return pairedHistory(records, now, scope, check, orig[0].Route)[trialKey{"regressed", trialRoute(orig[1].Route)}]
	}
	if count(orig) != (trialCounts{1, 1}) || count(orig[:1]).trials != 0 || count(append(orig, orig...)).trials != 0 {
		t.Fatal(count(orig))
	}
	for _, mutate := range []func(*runrec.Record){
		func(r *runrec.Record) { r.Race.Other = "r-aaaa" }, func(r *runrec.Record) { r.Race.Blind = false },
		func(r *runrec.Record) { r.Race.Trial = nil }, func(r *runrec.Record) { r.Race.Trial.Pairs = 1 },
		func(r *runrec.Record) { r.Race.Trial.Checkout = check }, func(r *runrec.Record) { r.Race.Trial.Check = scope },
		func(r *runrec.Record) { r.Exit = 1 }, func(r *runrec.Record) { r.Route.ExtraUsage = true },
		func(r *runrec.Record) { r.Patch = check }, func(r *runrec.Record) { r.PromptHash = "" },
		func(r *runrec.Record) { r.Route.TaskClass = "write" }, func(r *runrec.Record) { r.Route.Model = "other" },
		func(r *runrec.Record) { r.Race.Trial.Base = scope; r.Base = scope },
		func(r *runrec.Record) { r.Race.Trial.Verdict = "improved"; r.Race.Verdict = "improved" },
		func(r *runrec.Record) { r.EndedAt = runrec.Stamp(now.Add(-trialAge - time.Hour)) },
		func(r *runrec.Record) { r.EndedAt = runrec.Stamp(now.Add(time.Hour)) },
	} {
		rows := pair(1)
		mutate(&rows[1])
		if count(rows).trials != 0 {
			t.Fatal(rows)
		}
	}
	more := pair(2)
	for i := range more {
		more[i].PromptHash = orig[i].PromptHash
	}
	if count(append(orig, more...)).trials != 1 {
		t.Fatal("duplicate task counted")
	}
	more = pair(2)
	for i := range more {
		more[i].Patch = orig[i].Patch
		more[i].Race.Trial.Patch = orig[i].Patch
	}
	if count(append(orig, more...)).trials != 1 {
		t.Fatal("replayed patches counted")
	}
	for i := 2; i < 20; i++ {
		orig = append(orig, pair(i)...)
	}
	if count(orig).trials != trialWindow {
		t.Fatal(count(orig))
	}
}
