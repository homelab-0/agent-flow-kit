package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func TestParseBG(t *testing.T) {
	j, err := parseBG([]string{"--mode", "auto", "--harness=codex", "--model", "gpt-5", "--effort", "high", "fix", "the", "--", "--flaky", "test"})
	if err != nil || j.Mode != "auto" || j.Harness != "codex" || j.Model != "gpt-5" || j.Effort != "high" || j.Prompt != "fix the --flaky test" {
		t.Errorf("%+v %v", j, err)
	}
	if j, _ := parseBG([]string{"hi"}); j.Mode != "edits" {
		t.Errorf("default mode %q", j.Mode)
	}
	for _, bad := range [][]string{{"--mode", "wild", "x"}, {"--model", "m", "x"}, {"--effort", "max", "x"}, {"--nope", "x"}, {"--task"}} {
		if _, err := parseBG(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A background run is queued with a worktree of its own, runs there on
// the supervisor, and leaves its answer, its changes and a run record.
func TestABackgroundRunWorksInItsOwnWorktree(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) { writeIn(t, dir, "notes.txt", "from "+name) }
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	j, err := queueBG(r.repo, bg.Job{Prompt: "write the release notes for v1", Mode: "edits", Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != bg.Queued || !strings.HasPrefix(j.ID, "r-") || j.Dir == r.repo {
		t.Fatalf("%+v", j)
	}
	if _, err := worktree.Load(worktreeRoot(), j.ID); err != nil {
		t.Fatalf("no worktree: %v", err)
	}
	var logs bytes.Buffer
	s := &bg.Supervisor{Dir: bgDir(), Poll: 10 * time.Millisecond, Idle: 50 * time.Millisecond,
		Run: runBGJob(func() *core.Core { return r.rc.c }, func(f string, a ...any) { logs.WriteString(f + "\n") })}
	if ok, err := s.Serve(context.Background()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	got, err := bg.Load(bgDir(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != bg.Done || got.Route.Harness != "claude" || !strings.Contains(got.Answer, "done by claude") ||
		got.Branch != "afk/"+j.ID || len(got.Files) != 1 || got.Files[0] != "notes.txt" {
		t.Errorf("%+v\n%s", got, logs.String())
	}
	if _, err := os.Stat(filepath.Join(r.repo, "notes.txt")); err == nil {
		t.Error("the run changed your working copy")
	}
	runs, _ := runrec.Dir()
	rec, err := runrec.Get(runs, j.ID)
	if err != nil || rec.Where != "bg" || rec.Worktree != got.Branch || rec.FilesChanged == nil || *rec.FilesChanged != 1 || rec.PromptHash == "" {
		t.Errorf("record %+v %v", rec, err)
	}
	tr, err := worktree.Load(worktreeRoot(), j.ID)
	if err != nil || tr.Busy() {
		t.Errorf("the worktree should wait, settled: %+v %v", tr, err)
	}

	var out, errb bytes.Buffer
	if code := bgShowCmd([]string{j.ID}, &out, &errb); code != 0 || !strings.Contains(out.String(), "done by claude") || !strings.Contains(out.String(), "afk runs diff|apply|discard "+j.ID) {
		t.Errorf("show %d %s %s", code, out.String(), errb.String())
	}
	out.Reset()
	if code := bgListCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), j.ID) || !strings.Contains(out.String(), "1 file changed") {
		t.Errorf("list %d %s", code, out.String())
	}
	out.Reset()
	if code := bgListCmd([]string{"--json"}, &out, &errb); code != 0 || strings.Contains(out.String(), "done by claude") || !strings.Contains(out.String(), `"afk-bg/1"`) {
		t.Errorf("list --json leaves the answer to show: %s", out.String())
	}
	out.Reset()
	if code := bgOneCmd("remove", []string{j.ID}, &out, &errb); code != 0 || !strings.Contains(out.String(), "afk runs discard") {
		t.Errorf("remove %d %s %s", code, out.String(), errb.String())
	}
}

func TestBackgroundRunsNeedAGitCheckout(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	if _, err := queueBG(t.TempDir(), bg.Job{Prompt: "x", Mode: "edits"}); err == nil || !strings.Contains(err.Error(), "git") {
		t.Errorf("%v", err)
	}
	runs, _ := runrec.Dir()
	if recs := runrec.LoadAll(runs, time.Time{}); len(recs) != 0 {
		t.Errorf("a reserved record was left: %+v", recs)
	}
}
