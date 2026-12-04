package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func TestParseBG(t *testing.T) {
	j, err := parseBG([]string{"--mode", "auto", "--harness=codex", "--model", "gpt-5", "--effort", "high", "fix", "the", "--", "--flaky", "test"}, false)
	if err != nil || j.Mode != "auto" || !j.ModeGiven || j.Harness != "codex" || j.Model != "gpt-5" || j.Effort != "high" || j.Prompt != "fix the --flaky test" {
		t.Errorf("%+v %v", j, err)
	}
	if j, _ := parseBG([]string{"hi"}, false); j.Mode != "edits" || j.ModeGiven || !bgFlags(j).PermIsDefault {
		t.Errorf("default mode %q", j.Mode)
	}
	for _, bad := range [][]string{{"--mode", "wild", "x"}, {"--model", "m", "x"}, {"--effort", "max", "x"}, {"--nope", "x"}, {"--task"}} {
		if _, err := parseBG(bad, false); err == nil {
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
	if rec.Title != "write the release notes for v1" {
		t.Errorf("title %q", rec.Title)
	}
	// What the run did, as it did it, for afk runs follow and the web UI.
	evs, err := runevents.Read(eventsDir(), j.ID, 0)
	if err != nil || len(evs) < 3 || evs[0].Kind != runevents.Started || evs[0].Where != "bg" ||
		evs[1].Kind != runevents.Route || evs[1].Harness != "claude" || !runevents.Over(evs) || evs[len(evs)-1].Status != runevents.Done {
		t.Errorf("events %+v %v", evs, err)
	}
	out0, errb0 := bytes.Buffer{}, bytes.Buffer{}
	if code := runsCmd([]string{"follow", j.ID}, &out0, &errb0); code != 0 || !strings.Contains(out0.String(), "started (bg)") || !strings.Contains(out0.String(), "on claude") || !strings.Contains(out0.String(), "done") {
		t.Errorf("follow %d %q %q", code, out0.String(), errb0.String())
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

// A run stopped before it started leaves no worktree and no record, and
// afk runs leaves a queued run's worktree alone.
func TestAStoppedQueuedRunLeavesNothing(t *testing.T) {
	r := newRaceRig(t)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	j, err := queueBG(r.repo, bg.Job{Prompt: "write the release notes for v1", Mode: "edits"})
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := runsCmd([]string{"discard", j.ID}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "still queued") {
		t.Errorf("discard of a queued run: %d %s", code, errb.String())
	}
	if err := bg.RequestStop(bgDir(), j.ID); err != nil {
		t.Fatal(err)
	}
	logf := func(string, ...any) {}
	s := &bg.Supervisor{Dir: bgDir(), Poll: 10 * time.Millisecond, Idle: 50 * time.Millisecond,
		Run: runBGJob(func() *core.Core { return r.rc.c }, logf), Abandon: abandonBG(logf)}
	if ok, err := s.Serve(context.Background()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if got, _ := bg.Load(bgDir(), j.ID); got.Status != bg.Stopped {
		t.Errorf("%+v", got)
	}
	if _, err := worktree.Load(worktreeRoot(), j.ID); err == nil {
		t.Error("its worktree is still there")
	}
	runs, _ := runrec.Dir()
	if _, err := os.Stat(filepath.Join(runs, j.ID+".json")); err == nil {
		t.Error("its reserved record is still there")
	}
}

// Two queued tasks on one plan run one after the other under the default
// limits.plan.concurrent of 1: the second waits, and says why.
func TestQueuedRunsOnOnePlanRunInTurn(t *testing.T) {
	r := newRaceRig(t)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	release := make(chan struct{})
	var once sync.Once
	r.edit = func(name, dir string) {
		first := false
		once.Do(func() { first = true })
		if first {
			<-release
		}
	}
	var ids []string
	for _, p := range []string{"write the release notes for v1", "write the release notes for v2"} {
		j, err := queueBG(r.repo, bg.Job{Prompt: p, Mode: "edits", Harness: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, j.ID)
	}
	logf := func(string, ...any) {}
	newCore := func() *core.Core { return r.rc.c }
	s := &bg.Supervisor{Dir: bgDir(), Poll: 10 * time.Millisecond, Idle: 50 * time.Millisecond, Recheck: 20 * time.Millisecond,
		Run: runBGJob(newCore, logf), Abandon: abandonBG(logf), Admit: admitBG(newCore)}
	done := make(chan error, 1)
	go func() { _, err := s.Serve(context.Background()); done <- err }()
	waiting := ""
	for deadline := time.Now().Add(20 * time.Second); waiting == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, id := range ids {
			if j, _ := bg.Load(bgDir(), id); j.Status == bg.Queued && j.Waiting != "" {
				waiting = j.Waiting
			}
		}
	}
	var out, errb bytes.Buffer
	if code := queueCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "waiting: no plan has room: claude has 1 background run running (limits.plan.concurrent is 1)") {
		t.Errorf("afk queue %d %s %s", code, out.String(), errb.String())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(waiting, "limits.plan.concurrent is 1") {
		t.Errorf("waiting: %q", waiting)
	}
	for _, id := range ids {
		if j, _ := bg.Load(bgDir(), id); j.Status != bg.Done || j.Pool != "anthropic-max" || j.Waiting != "" || slices.Contains(j.AvoidPools, "anthropic-max") || !slices.Contains(j.AvoidPools, "openai-plus") {
			t.Errorf("%s: %+v", id, j)
		}
	}
	out.Reset()
	if code := queueCmd([]string{"--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"runs":[]`) {
		t.Errorf("afk queue --json %d %s", code, out.String())
	}
}

// A task queued for a reset waits while no plan's CLI says its window is
// about to reset.
func TestARunQueuedForAResetWaitsForOne(t *testing.T) {
	r := newRaceRig(t)
	t.Setenv("XDG_STATE_HOME", filepath.Join(t.TempDir(), "state"))
	j, err := queueBG(r.repo, bg.Job{Prompt: "write the release notes for v1", Mode: "edits", When: "reset"})
	if err != nil {
		t.Fatal(err)
	}
	got, why := admitBG(func() *core.Core { return r.rc.c })(context.Background(), j, []bg.Job{j}, nil)
	if !strings.Contains(why, "no plan's window is within 6h of its reset with quota unused") || got.Pool != "" {
		t.Errorf("%q %+v", why, got)
	}
	if j, err := parseBG([]string{"--when", "reset", "x"}, true); err != nil || j.When != "reset" {
		t.Errorf("%+v %v", j, err)
	}
	if _, err := parseBG([]string{"--when", "reset", "x"}, false); err == nil {
		t.Error("afk bg took --when")
	}
	if _, err := parseBG([]string{"--when=later", "x"}, true); err == nil {
		t.Error("--when later")
	}
}

// A background run is in its own worktree, so a CLI with no edits mode
// steps up to auto there rather than running read-only.
func TestBGCoreRunsInItsOwnWorktree(t *testing.T) {
	c := bgCore(func() *core.Core { return &core.Core{} }, bg.Job{Dir: t.TempDir(), Repo: t.TempDir()})
	if !c.OwnWorktree || !c.NoTerminal {
		t.Fatalf("bgCore: OwnWorktree=%v NoTerminal=%v", c.OwnWorktree, c.NoTerminal)
	}
}

// A job an older afk queued has no mode_given. Its edits was afk bg's
// default; any other mode was given with --mode and stays as given.
func TestAnOlderJobsModeIsADefaultOnlyWhenEdits(t *testing.T) {
	if !bgModeIsDefault(bg.Job{Mode: "edits"}) || bgModeIsDefault(bg.Job{Mode: "auto"}) || bgModeIsDefault(bg.Job{Mode: "edits", ModeGiven: true}) {
		t.Fatal("bgModeIsDefault")
	}
}
