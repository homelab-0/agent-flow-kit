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

	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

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
