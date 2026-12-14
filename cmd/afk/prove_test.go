package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func TestLearnFromExactPatch(t *testing.T) {
	r, parent, _ := recoveryFixture(t)
	prove := func(want int, flags ...string) {
		t.Helper()
		var out, errb bytes.Buffer
		if code := runsCmd(append([]string{"prove", parent.ID}, flags...), &out, &errb); code != want {
			t.Fatal(code, out.String(), errb.String())
		}
	}
	read := func() *runrec.Proof {
		rec, err := runrec.Get(r.rc.runs, parent.ID)
		if err != nil {
			t.Fatal(err)
		}
		return rec.Proof
	}
	prove(0, "--check", "test -f notes")
	if read() != nil {
		t.Fatal("learned without consent")
	}
	prove(2, "--learn", "--check", "true", "--repeat", "1")
	prove(0, "--learn", "--check", "true")
	if read() != nil {
		t.Fatal("already passing")
	}
	prove(0, "--learn", "--check", "test -f notes", "--json")
	if p := read(); p == nil || p.Verdict != "improved" {
		t.Fatal(p)
	}
	var out bytes.Buffer
	if benchMineCmd([]string{"--json"}, &out, io.Discard) != 0 || !strings.Contains(out.String(), parent.ID) || !strings.Contains(out.String(), `"improved": 1`) {
		t.Fatal(out.String())
	}
	prove(1, "--learn", "--check", "test ! -f notes")
	if p := read(); p == nil || p.Verdict != "regressed" {
		t.Fatal(p)
	}
	writeIn(t, parent.Dir, "notes", "manual edit")
	prove(1, "--learn", "--check", "test -f notes", "--apply")
	if _, err := os.Stat(filepath.Join(r.repo, "notes")); !os.IsNotExist(err) {
		t.Fatal("applied unbound edits")
	}
	prove(0, "--forget")
	if read() != nil {
		t.Fatal("forgotten proof remained")
	}
}

func TestCheckWritesDoNotEarnRoutingCredit(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) { writeIn(t, dir, "fix", name) }
	code, out, errs := r.race(t, raceOpts{Prompt: "fix report", Check: "echo changed > fix"}, "")
	if code != 0 {
		t.Fatal(out, errs)
	}
	rec, err := runrec.Get(r.rc.runs, raceID(t, out))
	if err != nil || rec.Race.Check != nil || rec.Patch != "" {
		t.Fatal(rec, err)
	}
}

func proofFixture(t *testing.T) worktree.Tree {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixtures")
	}
	rig := newRaceRig(t)
	ctx := context.Background()
	tree, err := worktree.Create(ctx, worktreeRoot(), rig.repo, "r-abc", "bg")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(tree.Path, "fixed"), []byte("done\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err = worktree.Settle(ctx, worktreeRoot(), &tree); err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestProofApply(t *testing.T) {
	tree := proofFixture(t)
	t.Setenv("AFK_TEST_SECRET", "private")
	var out, alerts bytes.Buffer
	check := "test -z \"$AFK_TEST_SECRET\" && test ! -e .git && grep -q done fixed"
	// grep missing input returns exit 2 on the baseline.
	code := runsCmd([]string{"prove", tree.Run, "--check", check, "--apply", "--json"}, &out, &alerts)
	var r comparison
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || code != 0 || !r.Applied || r.Verdict != "improved" || len(r.Before) != 2 || len(r.After) != 2 || len(r.Patch) != 64 || strings.Contains(out.String(), "SECRET") {
		t.Fatalf("code %d %s %s", code, out.String(), alerts.String())
	}
	for _, dir := range []string{tree.Path, tree.Repo} {
		if b, err := os.ReadFile(filepath.Join(dir, "fixed")); err != nil || string(b) != "done\n" {
			t.Fatal(dir, err)
		}
	}
}

func TestProofVerdicts(t *testing.T) {
	tree := proofFixture(t)
	for _, tc := range []struct{ cmd, want string }{
		{"true", "already-passing"}, {"false", "still-failing"}, {"test ! -e fixed", "regressed"},
		{"echo output >generated", "check-modified-files"}, {"if test -e fixed; then echo overwrite >fixed; else exit 1; fi", "check-modified-files"},
		{"afk_no_such_check_123", "inconclusive"},
	} {
		r := compareRun(context.Background(), tree, tc.cmd, time.Second*3, 2, true, false, io.Discard)
		if r.Verdict != tc.want || r.Applied {
			t.Fatalf("%s: %+v", tc.cmd, r)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(tree.Path, "fixed")); string(b) != "done\n" {
		t.Fatal("edited worktree")
	}
	if _, err := os.Stat(filepath.Join(tree.Repo, "fixed")); !os.IsNotExist(err) {
		t.Fatal("applied unexpectedly")
	}
	if got := (comparison{Before: []checkSample{{Status: "fail", Exit: 1}, {Status: "pass"}}, After: []checkSample{{Status: "pass"}, {Status: "pass"}}}).verdict(); got != "unstable" {
		t.Fatal(got)
	}
}

func TestProofRefusesDirtyOrChanged(t *testing.T) {
	tree := proofFixture(t)
	if err := os.WriteFile(filepath.Join(tree.Repo, "local"), []byte("mine"), 0644); err != nil {
		t.Fatal(err)
	}
	r := compareRun(context.Background(), tree, "test -e fixed", 3*time.Second, 2, true, false, io.Discard)
	if r.Applied || r.Verdict != "improved" || !strings.Contains(r.Problem, "local changes") {
		t.Fatalf("%+v", r)
	}
	r = compareRun(context.Background(), tree, "sleep 10", 30*time.Millisecond, 2, true, false, io.Discard)
	if r.Applied || len(r.Before) != 1 || r.Before[0].Status != "timeout" {
		t.Fatalf("%+v", r)
	}
	if code := runsCmd([]string{"prove", tree.Run, "--repeat", "1", "--check", "true", "--apply"}, io.Discard, io.Discard); code != 2 {
		t.Fatal(code)
	}
}
