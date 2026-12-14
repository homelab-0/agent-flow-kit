package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func adaptiveOpts(t *testing.T, check string, flags ...string) raceOpts {
	t.Helper()
	o, err := parseRace(append([]string{"--adaptive", "--check", check, "fix the parser"}, flags...))
	if err != nil || !o.Blind || !o.Adaptive {
		t.Fatal(o, err)
	}
	return o
}

func TestAdaptiveFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--adaptive"}, {"--adaptive", "--check", " "}, {"--allow-second"}, {"--blind", "--allow-second"},
		{"--adaptive", "--check", "true", "--allow-second=false"}, {"--adaptive", "--check", "true", "--keep", "none"},
		{"--adaptive", "--check", "true", "--harness="}, {"--adaptive=false"}, {"--json=false"},
	} {
		if _, err := parseRace(args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestWebRaceDiffNeedsRecord(t *testing.T) {
	r := blindRig(t)
	code, out, errs := r.race(t, adaptiveOpts(t, "true", "--json"), "")
	var a adaptiveRun
	if code != 0 || json.Unmarshal([]byte(out), &a) != nil {
		t.Fatal(code, out, errs)
	}
	tree, err := worktree.Load(r.rc.root, a.Run)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := runrec.Get(r.rc.runs, a.Run)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		w := &capWriter{max: 4096}
		err := webRunDiff(t.Context(), r.rc.runs, tree, w)
		if (err == nil) != want || (w.b.Len() > 0) != want {
			t.Fatalf("wanted diff %t, got %d bytes and %v", want, w.b.Len(), err)
		}
	}
	check(true)
	writeIn(t, tree.Dir(), "unchecked", "late edit")
	check(false)
	path := filepath.Join(r.rc.runs, a.Run+".json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(false)
	writeIn(t, r.rc.runs, a.Run+".json", "{")
	check(false)
	rec.Adaptive = nil
	if _, err := runrec.Write(r.rc.runs, rec); err != nil {
		t.Fatal(err)
	}
	check(false)
	rec.Race = &runrec.Race{ID: a.Run, Side: "a", Other: "r-other"}
	if _, err := runrec.Write(r.rc.runs, rec); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestWebAdaptivePatch(t *testing.T) {
	for _, change := range []string{"none", "edit", "base", "paired"} {
		t.Run(change, func(t *testing.T) {
			r := blindRig(t)
			o := adaptiveOpts(t, "test -f claude-secret.txt", "--harness", "claude", "--json")
			code, out, errs := r.race(t, o, "")
			var a adaptiveRun
			if code != 0 || json.Unmarshal([]byte(out), &a) != nil || a.Verdict != "improved" {
				t.Fatal(code, out, errs)
			}
			tree, err := worktree.Load(r.rc.root, a.Run)
			if err != nil {
				t.Fatal(err)
			}
			rec, err := runrec.Get(r.rc.runs, a.Run)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "edit":
				writeIn(t, tree.Dir(), "unchecked", "late edit")
				if c, err := webRacePatch(t.Context(), tree, rec, false); err == nil {
					c.Close()
					t.Fatal("showed a different patch alongside the original verdict")
				}
			case "base":
				cmd := exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "moved")
				cmd.Dir = r.repo
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(string(b), err)
				}
			case "paired":
				rec.Adaptive = nil
				rec.Race = &runrec.Race{Blind: true, Side: "a", ID: rec.ID}
				if _, err := runrec.Write(r.rc.runs, rec); err != nil {
					t.Fatal(err)
				}
				c, err := webRacePatch(t.Context(), tree, rec, false)
				if err != nil {
					t.Fatal(err)
				}
				c.Close()
			}
			_, err = applyWebRun(t.Context(), r.rc.runs, tree)
			if (err == nil) != (change == "none") {
				t.Fatalf("apply after %s: %v", change, err)
			}
			if _, err = os.Stat(filepath.Join(r.repo, "unchecked")); !os.IsNotExist(err) {
				t.Fatal("applied late edit")
			}
			if _, err = os.Stat(filepath.Join(r.repo, "claude-secret.txt")); (err == nil) != (change == "none") {
				t.Fatal("wrong checkout state", err)
			}
			if _, err = os.Stat(filepath.Join(tree.Dir(), "claude-secret.txt")); err != nil {
				t.Fatal("lost retained patch", err)
			}
		})
	}
}

func TestAdaptiveStops(t *testing.T) {
	for _, tt := range []struct {
		check, verdict, reason string
		code                   int
	}{
		{"test -f claude-secret.txt", "improved", "passed", 0},
		{"true", "already-passing", "passed", 0},
		{"touch junk", "check-modified-files", "unverified", 1},
		{"exit 127", "inconclusive", "unverified", 1},
		{"sleep 5", "inconclusive", "unverified", 1},
		{"false", "still-failing", "no-challenger", 1},
	} {
		t.Run(tt.check, func(t *testing.T) {
			r := blindRig(t)
			o := adaptiveOpts(t, tt.check, "--json", "--allow-second", "--learn", "--harness", "claude")
			if tt.check == "sleep 5" {
				o.CheckTimeout = 30 * time.Millisecond
			}
			if tt.reason == "no-challenger" {
				r.rc.c.Installed = func(h string) bool { return h == "claude" }
			}
			code, out, errs := r.race(t, o, "yes\n")
			noIdentity(t, out+errs)
			var a adaptiveRun
			if err := json.Unmarshal([]byte(out), &a); err != nil || code != tt.code || a.Schema != "afk-adaptive-run/1" || !a.OK || !a.Launched || a.Files != 1 || a.Reason != tt.reason || a.Verdict != tt.verdict || a.Evidence != (a.Verdict == "improved") {
				t.Fatal(code, out, errs, err)
			}
			rec, err := runrec.Get(r.rc.runs, a.Run)
			if err != nil || !rec.AdaptiveSolo() || rec.Adaptive.Reason != a.Reason || (rec.Proof != nil) != a.Evidence || rec.Patch == "" || len(r.dirs) != 1 || r.dirs["claude"] == "" {
				t.Fatal(rec, r.dirs, err)
			}
			items := listRuns(r.rc.c.Home, time.Time{}, 10)
			if len(items) != 1 || items[0].Where != "adaptive" || !items[0].Changes {
				t.Fatal(items)
			}
			if view, ok := runDetail(r.rc.c.Home, a.Run); !ok || view.Run.Where != items[0].Where {
				t.Fatal("solo run detail disagrees with the inbox", view.Run.Where)
			}
			if _, err = os.Stat(filepath.Join(r.repo, "claude-secret.txt")); !os.IsNotExist(err) {
				t.Fatal("applied without consent")
			}
			if _, err = os.Stat(filepath.Join(rec.Dir, "claude-secret.txt")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAdaptiveRequiresApproval(t *testing.T) {
	for _, answer := range []string{"", "\n", "y\n", "yes", "no\nyes\n", "yes\n"} {
		t.Run("answer="+answer, func(t *testing.T) {
			r := blindRig(t)
			o := adaptiveOpts(t, "false")
			o.JSON = answer == "yes\n" || answer == ""
			code, out, errs := r.race(t, o, answer)
			noIdentity(t, out+errs)
			if code != 1 || len(r.dirs) != 1 || !strings.Contains(out, "still-failing") {
				t.Fatal(code, out, errs, r.dirs)
			}
			if o.JSON && !strings.Contains(out, "approval-required") {
				t.Fatal(out)
			}
		})
	}
}

func TestAdaptivePair(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		r := newRaceRig(t)
		var calls []string
		r.edit = func(name, dir string) {
			if _, err := os.Stat(filepath.Join(dir, "claude-secret.txt")); !os.IsNotExist(err) {
				t.Error("second inherited first patch")
			}
			calls = append(calls, name)
			writeIn(t, dir, name+"-secret.txt", name)
		}
		o := adaptiveOpts(t, "test -f codex-secret.txt", "--harness", "claude", "--harness", "codex", "--learn")
		var answer string
		if interactive {
			answer = "yes\n\n"
		} else {
			o.AllowSecond, o.JSON = true, true
		}
		code, out, errs := r.race(t, o, answer)
		noIdentity(t, out+errs)
		if code != 0 || strings.Join(calls, ",") != "claude,codex" {
			t.Fatal(code, out, errs, calls)
		}
		var ballot blindBallot
		if interactive {
			if !strings.Contains(out, "Type yes") {
				t.Fatal(out)
			}
			code, out = blindReview(t, "review", raceID(t, out), "--json")
		}
		if err := json.Unmarshal([]byte(out), &ballot); err != nil || code != 0 || ballot.Schema != "afk-blind-race/1" || len(ballot.Sides) != 2 {
			t.Fatal(err, code, out)
		}
		sides, err := raceSides(r.rc.runs, ballot.Race)
		if err != nil || sides[0].rec.Base != sides[1].rec.Base {
			t.Fatal(err)
		}
		var winner string
		for _, item := range listRuns(r.rc.c.Home, time.Time{}, 10) {
			if item.Where != "race" || item.Record == nil || item.Record.AdaptiveSolo() {
				t.Fatal(item)
			}
		}
		for i, row := range ballot.Sides {
			if sides[i].Route.Harness == "codex" {
				winner = row.Side
				if row.Verdict != "improved" || !row.Evidence {
					t.Fatal(out)
				}
			} else if row.Verdict != "still-failing" || row.Evidence {
				t.Fatal(out)
			}
		}
		if c, s := blindReview(t, "reveal", ballot.Race); c == 0 {
			t.Fatal(s)
		}
		if c, s := blindReview(t, "keep", ballot.Race, winner); c != 0 {
			t.Fatal(s)
		}
		if _, err = os.Stat(filepath.Join(r.repo, "codex-secret.txt")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAdaptiveNeverEscalatesUnverifiedWork(t *testing.T) {
	for _, what := range []string{"empty", "failed", "unstable", "changed-base", "missing-challenger"} {
		t.Run(what, func(t *testing.T) {
			r := blindRig(t)
			o := adaptiveOpts(t, "false", "--json", "--allow-second", "--harness", "claude")
			want := "unverified"
			switch what {
			case "empty":
				r.edit = nil
			case "failed":
				want = "agent-failed"
				initial := r.rc.c.Headless
				r.rc.c.Headless = func(ctx context.Context, argv, env []string, dir string) ([]byte, []byte, int) {
					initial(ctx, argv, env, dir)
					return nil, []byte("secret"), 1
				}
			case "unstable":
				flag := filepath.Join(t.TempDir(), "flag")
				o.Check = "if test -f '" + flag + "'; then exit 1; fi; touch '" + flag + "'"
			case "changed-base":
				want = "changed"
				r.edit = func(name, dir string) {
					writeIn(t, dir, name+"-secret.txt", name)
					cmd := exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-qm", "new base")
					cmd.Dir = r.repo
					if b, err := cmd.CombinedOutput(); err != nil {
						t.Error(string(b), err)
					}
				}
			case "missing-challenger":
				want = "no-challenger"
				o.Harnesses = append(o.Harnesses, "uninstalled")
			}
			code, out, errs := r.race(t, o, "")
			noIdentity(t, out+errs)
			var a adaptiveRun
			if err := json.Unmarshal([]byte(out), &a); err != nil || code == 0 || a.Reason != want || len(r.dirs) != 1 || (what == "unstable" && a.Verdict != "unstable") {
				t.Fatal(code, out, errs, err)
			}
		})
	}
}

func TestAdaptiveUsesPlanWithRoom(t *testing.T) {
	r := blindRig(t)
	c := r.rc.c
	setConfig(t, c.Home, "[limits.plan]\nshared = true\nconcurrent = 1\nper_hour = 0\n")
	o := adaptiveOpts(t, "true", "--json", "--allow-second")
	f := engine.RouteFlags{Repo: r.repo, Perm: o.Mode, NotYourPin: true, PermIsDefault: true}
	starts := r.rc.adaptiveOptions(t.Context(), f, o, nil)
	if len(starts) == 0 {
		t.Fatal("no first choice")
	}
	pick := starts[0]
	finish, err := bg.ReservePlan(statedir.Dir(c.Home, c.Getenv), router.RunPlan(pick), bg.Limits{Concurrent: 1}, c.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer finish(false)
	code, out, errs := r.race(t, o, "")
	if code != 0 || len(r.dirs) != 1 || r.dirs[pick.Harness] != "" {
		t.Fatal("failed to use remaining plan", code, out, errs, r.dirs)
	}
	o.Check = "false"
	r.dirs = map[string]string{}
	code, out, errs = r.race(t, o, "")
	if code != 1 || len(r.dirs) != 1 || !strings.Contains(out, "no-challenger") {
		t.Fatal("offered a full plan", code, out, errs, r.dirs)
	}
	// Pinning the full plan must not start either CLI.
	o.Harnesses = []string{pick.Harness}
	r.dirs = map[string]string{}
	code, out, errs = r.race(t, o, "")
	if code == 0 || len(r.dirs) != 0 {
		t.Fatal(code, out, errs, r.dirs)
	}
}

type onRead func()

func TestAbandonPreservesPopulatedRun(t *testing.T) {
	r := newRaceRig(t)
	side, err := r.rc.prepareAdaptive(t.Context(), engine.Route{})
	if err != nil {
		t.Fatal(err)
	}
	path, err := runrec.Write(r.rc.runs, runrec.Record{ID: side.Run, Where: "bg"})
	if err != nil {
		t.Fatal(err)
	}
	r.rc.abandon(&race{Sides: []*raceSide{side}})
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func (f onRead) Read(p []byte) (int, error) { f(); return copy(p, "yes\n"), nil }

func TestAdaptiveRechecksOnApproval(t *testing.T) {
	for _, cancelRun := range []bool{true, false} {
		r := blindRig(t)
		ctx, cancel := context.WithCancel(t.Context())
		reader := bufio.NewReader(onRead(func() {
			if cancelRun {
				cancel()
			} else {
				for _, dir := range r.dirs {
					writeIn(t, dir, "drift", "later")
				}
			}
		}))
		var out bytes.Buffer
		code := r.rc.main(ctx, adaptiveOpts(t, "false"), reader, true, &out, &out)
		cancel()
		paths, err := filepath.Glob(filepath.Join(r.rc.runs, "r-*.json"))
		if err != nil || len(paths) != 1 {
			t.Fatal("leaked challenger reservation", paths, err)
		}
		if len(r.dirs) != 1 || (cancelRun && code != 130) || (!cancelRun && (code != 1 || !strings.Contains(out.String(), "verified again"))) {
			t.Fatal(code, out.String())
		}
	}
}
