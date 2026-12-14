package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func pilotOpts(t *testing.T, check string, flags ...string) raceOpts {
	t.Helper()
	o, err := parseAttempts(append([]string{"--json", "--check", check, "--harness", "claude", "fix the parser private prompt"}, flags...), true)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (r *raceRig) pilot(t *testing.T, ctx context.Context, o raceOpts, want int) pilotReceipt {
	t.Helper()
	var out, errs bytes.Buffer
	code := r.rc.autopilot(ctx, o, &out, &errs)
	var a pilotReceipt
	if json.Unmarshal(out.Bytes(), &a) != nil || a.Schema != "afk-autopilot/1" || code != want || a.Starts > a.Limit || a.Limit != o.MaxStarts || len(a.Attempts) > o.MaxStarts {
		t.Fatal(code, out.String(), errs.String())
	}
	for _, s := range []string{"private prompt", "secret.txt", r.repo, "private-log"} {
		if strings.Contains(out.String()+errs.String(), s) {
			t.Fatal(out.String(), errs.String())
		}
	}
	return a
}

func TestPilotFlags(t *testing.T) {
	for _, flags := range [][]string{{"--max-starts", "0"}, {"--max-starts=4"}, {"--max-starts", "1", "--max-starts", "2"}, {"--max-starts", "--preview"}, {"--preview=false"}, {"--keep", "a"}, {"--allow-second"}, {"--adaptive"}, {"--blind"}, {"--consensus"}, {"--preview", "--learn"}, {"--check", "true"}, {"--harness", "claude", "--harness", "codex"}, {"--check-timeout", "2h"}, {"--=oops", "--preview"}} {
		args := append([]string{"--check", "false", "fix it"}, flags...)
		if _, err := parseAttempts(args, true); err == nil {
			t.Fatal(args)
		}
	}
	for _, args := range [][]string{{}, {"fix it"}, {"--check", "false"}, {"--check", "--max-starts", "3", "fix"}} {
		if _, err := parseAttempts(args, true); err == nil {
			t.Fatal(args)
		}
	}
	if _, err := parseRace([]string{"--max-starts", "2", "fix"}); err == nil {
		t.Fatal("race accepted autopilot budget")
	}
	if o := pilotOpts(t, "false"); o.MaxStarts != 1 || !o.Blind || o.Mode != "edits" {
		t.Fatal(o)
	}
	args, ok := pilotQuestions(strings.NewReader("fix\nfalse\n2\nyes\n"), &bytes.Buffer{})
	if o, e := parseAttempts(args, true); !ok || e != nil || o.MaxStarts != 2 || o.Prompt != "fix" {
		t.Fatal(o, e)
	}
	for _, answer := range []string{"", "fix\nfalse\n1\n", "fix\nfalse\n3\nno\n", "fix\nfalse\n12\nyes\n"} {
		if _, ok := pilotQuestions(strings.NewReader(answer), &bytes.Buffer{}); ok {
			t.Fatal("accepted", answer)
		}
	}
}

func TestPilotBaselineAndPreviewCostNothing(t *testing.T) {
	for _, tt := range []struct{ check, reason string }{
		{"true", "already-passing"}, {"touch out", "check-modified-files"}, {"exit 126", "unavailable"}, {"sleep 5", "unavailable"}, {"flaky", "unstable"}, {"preview", "budget-exhausted"},
	} {
		t.Run(tt.reason, func(t *testing.T) {
			r := blindRig(t)
			o := pilotOpts(t, tt.check, "--max-starts=3")
			code := 1
			marker := filepath.Join(t.TempDir(), "marker")
			switch tt.check {
			case "preview":
				o.Check = fmt.Sprintf("touch %q", marker)
				o.Preview = true
				code = 0
			case "sleep 5":
				o.CheckTimeout = time.Millisecond * 30
			case "flaky":
				o.Check = fmt.Sprintf("if test -f %q; then exit 1; fi; touch %q", marker, marker)
			}
			a := r.pilot(t, t.Context(), o, code)
			if a.Starts != 0 || a.Reason != tt.reason || len(r.dirs) != 0 {
				t.Fatal(a, r.dirs)
			}
			if o.Preview {
				if _, err := os.Stat(marker); !os.IsNotExist(err) || len(a.Attempts) != 3 || a.Attempts[1].Action != "independent" || a.Attempts[2].Action != "retry" {
					t.Fatal(err, a)
				}
			}
			if trees, err := worktree.List(r.rc.root); err != nil || len(trees) > 0 {
				t.Fatal(trees, err)
			}
			if records, err := filepath.Glob(filepath.Join(r.rc.runs, "r-*.json")); err != nil || len(records) != 0 {
				t.Fatal(records, err)
			}
		})
	}
}

func TestPilotCapsAndHistory(t *testing.T) {
	for _, tt := range []struct {
		cap, check, reason, want string
		code                     int
	}{
		{"1", "false", "budget-exhausted", "claude", 1},
		{"2", "false", "budget-exhausted", "claude,codex", 1},
		{"3", "false", "budget-exhausted", "claude,codex,claude", 1},
		{"3", "test -f claude-secret.txt", "improved", "claude", 0},
		{"3", "test -f codex-secret.txt", "improved", "claude,codex", 0},
		{"3", "test -f retry", "improved", "claude,codex,claude", 0},
		{"3", "if test -f claude-secret.txt; then touch artifact; fi; false", "check-modified-files", "claude", 1},
	} {
		t.Run(tt.cap+tt.reason, func(t *testing.T) {
			r := newRaceRig(t)
			var calls []string
			r.edit = func(name, dir string) {
				calls = append(calls, name)
				if _, err := os.Stat(filepath.Join(dir, "claude-secret.txt")); !os.IsNotExist(err) {
					t.Error("inherited a patch")
				}
				writeIn(t, dir, name+"-secret.txt", fmt.Sprint(len(calls)))
				if len(calls) == 3 {
					writeIn(t, dir, "retry", "fixed")
				}
			}
			o := pilotOpts(t, tt.check, "--max-starts", tt.cap, "--learn")
			a := r.pilot(t, t.Context(), o, tt.code)
			if a.Reason != tt.reason || strings.Join(calls, ",") != tt.want || a.Starts != len(calls) || len(a.Attempts) != a.Starts {
				t.Fatal(a, calls)
			}
			last := a.Attempts[len(a.Attempts)-1]
			hist, err := traceTask(r.rc.runs, last.Run)
			if err != nil || len(hist.Turns) != a.Starts || hist.Task != a.Attempts[0].Run {
				t.Fatal(err, hist)
			}
			for i, turn := range hist.Turns {
				step := a.Attempts[i]
				if !step.Launched || turn.Decision == nil || turn.Via != step.Action || turn.Decision.Verdict != step.Verdict || turn.Decision.Reason != step.Reason || turn.Decision.Autopilot.MaxStarts != a.Limit {
					t.Fatal(turn, step)
				}
				rec, err := runrec.Get(r.rc.runs, turn.Run)
				if err != nil || rec.Race != nil || !rec.AdaptiveSolo() || !nativePlan(rec.Route) || core.ValidProof(rec) != (a.Verified == rec.ID) {
					t.Fatal(err, rec)
				}
				if _, err := os.Stat(filepath.Join(r.repo, turn.CLI+"-secret.txt")); !os.IsNotExist(err) {
					t.Fatal("changed original checkout")
				}
			}
			if (tt.code == 0) != (a.Verified == last.Run) {
				t.Fatal(a)
			}
		})
	}
}

func TestPilotStopsOnDriftAndDuplicates(t *testing.T) {
	for _, why := range []string{"duplicate-patch", "checkout-changed", "baseline-changed", "no-patch", "agent-failed", "interrupted"} {
		t.Run(why, func(t *testing.T) {
			r := newRaceRig(t)
			o := pilotOpts(t, "false", "--max-starts=3")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			marker := filepath.Join(t.TempDir(), "drift")
			if why == "baseline-changed" {
				o.Check = fmt.Sprintf("test -f %q", marker)
			}
			r.edit = func(name, dir string) {
				if why == "no-patch" {
					return
				}
				writeIn(t, dir, "identical", "same")
				switch why {
				case "checkout-changed":
					cmd := exec.Command("git", "-C", r.repo, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "new")
					if err := cmd.Run(); err != nil {
						t.Fatal(err)
					}
				case "baseline-changed":
					writeIn(t, filepath.Dir(marker), "drift", "")
				case "interrupted":
					cancel()
				}
			}
			code, want := 1, 1
			if why == "duplicate-patch" {
				want = 2
			}
			if why == "interrupted" {
				code = 130
			}
			if why == "agent-failed" {
				r.rc.c.Headless = func(_ context.Context, _, _ []string, dir string) ([]byte, []byte, int) {
					writeIn(t, dir, "partial", "")
					return nil, []byte("private-log"), 1
				}
			}
			a := r.pilot(t, ctx, o, code)
			if a.Starts != want || a.Verified != "" || a.Reason != why {
				t.Fatal(a)
			}
		})
	}
}

func TestPilotStarterCapacityAndOneRetry(t *testing.T) {
	r := newRaceRig(t)
	c := r.rc.c
	c.Installed = func(h string) bool { return h == "claude" }
	setConfig(t, c.Home, "[limits.plan]\nshared = true\nconcurrent = 1\nper_hour = 0\n")
	finish, err := bg.ReservePlan(statedir.Dir(c.Home, c.Getenv), router.OwnPlan("claude"), bg.Limits{Concurrent: 1}, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	o := pilotOpts(t, "false", "--max-starts=3")
	a := r.pilot(t, t.Context(), o, 1)
	if a.Starts != 0 || a.Reason != "no-starter" {
		t.Fatal(a)
	}
	finish(false)
	calls := 0
	r.edit = func(name, dir string) { calls++; writeIn(t, dir, "candidate", fmt.Sprint(calls)) }
	a = r.pilot(t, t.Context(), o, 1)
	if a.Starts != 2 || a.Reason != "retry-exhausted" || a.Attempts[1].Action != "retry" {
		t.Fatal(a)
	}
}

func TestPilotSaveFailure(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(_ string, dir string) {
		writeIn(t, dir, "fixed", "yes")
		// Block the atomic rename even when the tests run as root.
		path := filepath.Join(r.rc.runs, filepath.Base(dir)+".json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := r.pilot(t, t.Context(), pilotOpts(t, "test -f fixed", "--learn", "--max-starts", "3"), 1)
	if a.Reason != "save-failed" || a.Verified != "" || a.Starts != 1 || len(a.Attempts) != 1 ||
		a.Attempts[0].Verdict != "improved" || a.Attempts[0].Evidence {
		t.Fatal(a)
	}
}

func TestPilotThirdStartExcluded(t *testing.T) {
	r := newRaceRig(t)
	if err := os.MkdirAll(filepath.Join(r.rc.c.Home, ".grok"), 0700); err != nil {
		t.Fatal(err)
	}
	writeIn(t, r.rc.c.Home, ".grok/auth.json", `{"fixture":true}`)
	r.rc.c.Installed = func(h string) bool { return h == "claude" || h == "codex" || h == "grok" }
	o := consensusOpts(t, "false", "--allow-second", "--learn")
	r.edit = func(name, dir string) { writeIn(t, dir, name, o.Prompt) }
	for i := 0; i < 3; i++ {
		o.Prompt = fmt.Sprintf("fix the parser for example %d", i)
		if code, out, errs := r.race(t, o, ""); code != 1 {
			t.Fatal(out, errs)
		}
	}
	o = pilotOpts(t, "false", "--max-starts", "3")
	o.Prompt = "fix the parser for example 27"
	a := r.pilot(t, t.Context(), o, 1)
	if a.Starts != 2 || a.Reason != "consensus-skip" || a.Attempts[1].CLI != "grok" {
		t.Fatal(a)
	}
	var out bytes.Buffer
	a.show(&out)
	if !strings.Contains(out.String(), "Skip next start") {
		t.Fatal(out.String())
	}
}

func TestPilotCapacityLostAtAdmission(t *testing.T) {
	r := blindRig(t)
	c := r.rc.c
	setConfig(t, c.Home, "[limits.plan]\nshared = true\nconcurrent = 1\nper_hour = 0\n")
	o := pilotOpts(t, "false")
	pick, _, _ := r.rc.pilotNext(t.Context(), o, engine.RouteFlags{Repo: r.repo, Perm: o.Mode, NotYourPin: true}, nil)
	if pick.action == "" {
		t.Fatal("no starter")
	}
	s, err := r.rc.prepareAdaptive(t.Context(), pick.route)
	if err != nil {
		t.Fatal(err)
	}
	finish, err := bg.ReservePlan(statedir.Dir(c.Home, c.Getenv), router.RunPlan(pick.route), bg.Limits{Concurrent: 1}, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer finish(false)
	r.rc.runSide(t.Context(), o, s)
	if s.launched || len(r.dirs) > 0 || s.OK {
		t.Fatal("launched with no room")
	}
}
