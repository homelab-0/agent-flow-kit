package main

import (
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
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

func runRecoveryQueue(t *testing.T, r *raceRig, id string) bg.Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	newCore := func() *core.Core { return r.rc.c }
	s := bg.Supervisor{Dir: bgDir(), Poll: 5 * time.Millisecond, Idle: 30 * time.Millisecond, Run: runBGJob(newCore, t.Logf), Admit: admitBG(newCore), Log: t.Logf}
	if ok, err := s.Serve(ctx); !ok || err != nil {
		t.Fatal(ok, err)
	}
	j, err := bg.Load(bgDir(), id)
	if err != nil || !j.Status.Ended() {
		t.Fatal(j, err)
	}
	return j
}

func recoveryFixture(t *testing.T) (*raceRig, bg.Job, string) {
	t.Helper()
	r := newRaceRig(t)
	// Control when the supervisor starts, to test changes while queued.
	old := bgExe
	bgExe = func() (string, error) { return exec.LookPath("true") }
	t.Cleanup(func() { bgExe = old })
	r.edit = func(name, dir string) { writeIn(t, dir, "notes", "from "+name) }
	j, err := queueBG(r.repo, bg.Job{Prompt: "private original", Harness: "claude", Mode: "edits"})
	if err != nil {
		t.Fatal(err)
	}
	j = runRecoveryQueue(t, r, j.ID)
	if j.Status != bg.Done {
		t.Fatal(j)
	}
	var out, errb bytes.Buffer
	if code := runsCmd([]string{"recover", j.ID, "--harness", "codex", "--auto", "--json"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	var preview struct {
		Digest string `json:"patch_sha256"`
		Status string
	}
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || preview.Status != "preview" || len(preview.Digest) != 64 || strings.Contains(out.String(), "private original") {
		t.Fatal(out.String(), err)
	}
	if jobs, _ := bg.List(bgDir()); len(jobs) != 1 {
		t.Fatal("preview queued work", jobs)
	}
	return r, j, preview.Digest
}

func startRecovery(t *testing.T, id, digest string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := runsCmd([]string{"recover", id, "--harness", "codex", "--auto", "--start", digest, "--prompt", "finish notes", "--json"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	var receipt struct{ Run, Status string }
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.Status != "queued" || receipt.Run == "" {
		t.Fatal(out.String(), err)
	}
	return receipt.Run
}

func TestRecoveryPreservesBothCopiesAndHistory(t *testing.T) {
	r, j, digest := recoveryFixture(t)
	// A stopped job from a version before background history existed.
	j.Status = bg.Stopped
	if err := bg.Save(bgDir(), j); err != nil {
		t.Fatal(err)
	}
	parent, err := runrec.Get(r.rc.runs, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	parent.Task = ""
	parent.Exit = 130
	if _, err = runrec.Write(r.rc.runs, parent); err != nil {
		t.Fatal(err)
	}
	writeIn(t, r.repo, "local", "uncommitted")
	r.edit = func(name, dir string) {
		b, err := os.ReadFile(filepath.Join(dir, "notes"))
		if name != "codex" || dir == j.Dir || string(b) != "from claude" || err != nil {
			t.Errorf("wrong seed %s %s %q %v", name, dir, b, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "local")); !os.IsNotExist(err) {
			t.Error("copied checkout changes")
		}
		writeIn(t, dir, "finished", "ok")
	}
	next := startRecovery(t, j.ID, digest)
	got := runRecoveryQueue(t, r, next)
	if got.Status != bg.Done || got.Route.Harness != "codex" || got.Prompt != "finish notes" || len(got.Files) != 2 || got.Recovery.Digest != digest {
		t.Fatalf("%+v", got)
	}
	for _, dir := range []string{r.repo, j.Dir} {
		if _, err := os.Stat(filepath.Join(dir, "finished")); !os.IsNotExist(err) {
			t.Fatal("edited original", dir)
		}
	}
	if b, err := os.ReadFile(filepath.Join(j.Dir, "notes")); err != nil || string(b) != "from claude" {
		t.Fatal("lost original patch")
	}
	hist, err := traceTask(r.rc.runs, next)
	if err != nil || hist.Task != j.ID || len(hist.Turns) != 2 || hist.Turns[0].Status != "stopped" || hist.Turns[1].Via != "recover" {
		t.Fatal(hist, err)
	}
}

func TestRecoveryRejectsStalePatchAndUnknownEnd(t *testing.T) {
	r, j, digest := recoveryFixture(t)
	var out, errb bytes.Buffer
	try := func(want string) {
		t.Helper()
		errb.Reset()
		code := runsCmd([]string{"recover", j.ID, "--harness", "codex", "--start", digest, "--prompt", "finish"}, &out, &errb)
		if code == 0 || !strings.Contains(errb.String(), want) {
			t.Fatal(code, out.String(), errb.String())
		}
		if jobs, _ := bg.List(bgDir()); len(jobs) != 1 {
			t.Fatal("queued stale work", jobs)
		}
	}
	writeIn(t, j.Dir, "notes", "drift")
	try("patch hash")
	writeIn(t, j.Dir, "notes", "from claude")
	next := startRecovery(t, j.ID, digest)
	queued, err := bg.Load(bgDir(), next)
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, queued.Dir, "unexpected", "change")
	got := runRecoveryQueue(t, r, next)
	if got.Status != bg.Failed || !strings.Contains(got.Error, "patch changed") || r.dirs["codex"] != "" {
		t.Fatal(got)
	}
	j.Status = bg.Running
	if err := bg.Save(bgDir(), j); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if runsCmd([]string{"recover", j.ID, "--harness", "codex"}, &out, &errb) == 0 || !strings.Contains(errb.String(), "confirmed end") {
		t.Fatal(errb.String())
	}
}

func TestRecoveryRequiresOwnPlan(t *testing.T) {
	j := bg.Job{Harness: "codex", Recovery: &bg.Recovery{}}
	check := recoveryCheck(j, worktree.Tree{})
	for _, r := range []engine.Route{
		{Harness: "codex", Pinned: true}, // no admitted pool
		{Harness: "codex", CostClass: "api-metered"},
		{Harness: "codex", Pinned: true, ExtraUsage: true},
		{Harness: "claude", Pinned: true},
		{Harness: "codex", CostClass: "subscription", EntitlementPool: "another"},
	} {
		if err := check(context.Background(), r); err == nil || !strings.Contains(err.Error(), "own subscription") {
			t.Fatal(r, err)
		}
	}
	if bgCore(core.New, j).OwnWorktree || !bgFlags(j).OwnSignIn || !bgFlags(j).PermIsDefault {
		t.Fatal("recovery bypassed permissions")
	}
}

func TestRecoveryFromFailedAttempt(t *testing.T) {
	r := newRaceRig(t)
	r.rc.c.Headless = func(_ context.Context, _, _ []string, dir string) ([]byte, []byte, int) {
		writeIn(t, dir, "notes", "half done")
		return nil, []byte("interrupted work"), 1
	}
	j, err := queueBG(r.repo, bg.Job{Prompt: "draft", Harness: "claude", Mode: "read-only"})
	if err != nil {
		t.Fatal(err)
	}
	got := runRecoveryQueue(t, r, j.ID)
	if got.Status != bg.Failed || got.Route.Harness != "claude" || got.Branch == "" {
		t.Fatalf("%+v", got)
	}
	history, err := traceTask(r.rc.runs, j.ID)
	if err != nil || history.Turns[0].CLI != "claude" || history.Turns[0].Status != "failed" {
		t.Fatal(history, err)
	}
	var out, errb bytes.Buffer
	if runsCmd([]string{"recover", j.ID, "--harness", "codex", "--auto"}, &out, &errb) == 0 || !strings.Contains(errb.String(), "permissions") {
		t.Fatal(out.String(), errb.String())
	}
	if runsCmd([]string{"recover", j.ID, "--harness", "codex", "--json"}, &out, &errb) != 0 || !strings.Contains(out.String(), "read-only") {
		t.Fatal(out.String(), errb.String())
	}
}
