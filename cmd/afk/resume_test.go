package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

const keepTurns = "[session]\ncheckpoints = true\n"

func TestResumeFromEarlierTurn(t *testing.T) {
	h, stubs, _ := hereWith(t, keepTurns)
	stubs.answer = func(name string, _ []string) (string, int) { return said(name, "private decision"), 0 }
	a, cv, _, out := h.send(t, "original goal", engine.RouteFlags{Harness: "claude"}, nil)
	if a == nil || !checkpointAvailable(a.rec) {
		t.Fatalf("no checkpoint: %s", out)
	}
	b, _, _, _ := h.send(t, "later unrelated request", engine.RouteFlags{}, cv)
	if b == nil || !checkpointAvailable(b.rec) {
		t.Fatal("second turn missing")
	}
	if err := a.rate("solved"); err != nil {
		t.Fatal(err)
	}
	path := checkpointPath(a.dir, a.rec)
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	for _, id := range []string{"", b.rec.ID} {
		p, err := prepareResume(a.dir, a.rec.Dir, id)
		if err != nil || p.cp.Run != b.rec.ID || p.changes() != "" {
			t.Fatal(id, err)
		}
	}
	p, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.handoff, h.resume = p.handoff(), p
	c, next, draft, out := h.send(t, "implement it", engine.RouteFlags{}, nil)
	if c == nil || next == nil || draft != "" || h.handoff != nil || len(stubs.ran) != 3 {
		t.Fatalf("restore failed: %q %s", draft, out)
	}
	args := stubs.last()
	text := strings.Join(args, " ")
	if !strings.Contains(text, "original goal") || !strings.Contains(text, "private decision") || strings.Contains(text, "later unrelated") || slices.Contains(args, "--resume") || !strings.Contains(text, "implement it") {
		t.Fatalf("wrong context: %s", text)
	}
	if next.info(false).Turn != 3 || c.rec.Task != a.rec.ID || c.rec.Previous != a.rec.ID || c.rec.ResumedFrom != a.rec.ID || c.rec.Conversation != c.rec.ID || c.rec.Handoff != "" {
		t.Fatal("incorrect lineage")
	}
	var buf, errs bytes.Buffer
	if code := flightCmd([]string{c.rec.ID, "--json"}, &buf, &errs); code != 0 || !strings.Contains(buf.String(), `"via":"resume"`) || !strings.Contains(buf.String(), `"checkpoint_available":true`) {
		t.Fatal(buf.String(), errs.String())
	}
	if strings.Contains(buf.String(), "private") || strings.Contains(buf.String(), path) || strings.Contains(buf.String(), "original goal") || strings.Contains(buf.String(), b.rec.ID) {
		t.Fatal("private or future context in flight report")
	}
	if err := p.admit(t.Context(), engine.Route{Harness: "codex", Model: "other"}); err == nil {
		t.Fatal("accepted different destination")
	}
}

func TestManualCheckpointPrivacyAndForget(t *testing.T) {
	h, stubs, home := hereWith(t, "")
	cv := h.began(t, "claude")
	a := h.last
	if a.rec.Checkpoint != "" {
		t.Fatal("default persisted a private note")
	}
	if err := a.saveCheckpoint(cv); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareResume(a.dir, home, a.rec.ID); err == nil {
		t.Fatal("cross-project resume")
	}
	var out, errs bytes.Buffer
	if code := resumeCmd([]string{"--preview", a.rec.ID}, nil, &out, &errs); code != 0 || strings.Contains(out.String(), "add a flag") || len(stubs.ran) != 1 {
		t.Fatal(code, out.String(), errs.String())
	}
	if code := resumeCmd([]string{"--forget", a.rec.ID}, nil, &out, &errs); code != 0 || checkpointAvailable(a.rec) {
		t.Fatal(code, errs.String())
	}
	if _, err := runrec.Get(a.dir, a.rec.ID); err != nil {
		t.Fatal("lost run")
	}
	if _, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID); err == nil {
		t.Fatal("resumed deleted note")
	}
	for _, args := range [][]string{{"--forget"}, {"--auto", "--forget", a.rec.ID}, {"--preview", "--forget", a.rec.ID}, {"--preview", "--preview"}, {"unknown"}} {
		if resumeCmd(args, nil, &out, &errs) != 2 {
			t.Fatal(args)
		}
	}
}

func TestResumeDetectsDriftAndTampering(t *testing.T) {
	h, stubs, _ := hereWith(t, keepTurns)
	h.began(t, "claude")
	a := h.last
	writeIn(t, a.rec.Dir, "changed", "now")
	p, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID)
	if err != nil || !strings.Contains(p.changes(), "working files") {
		t.Fatal(err)
	}
	if err := p.admit(t.Context(), a.route); err != nil {
		t.Fatal(err)
	}
	writeIn(t, a.rec.Dir, "changed", "again")
	h.handoff, h.resume = p.handoff(), p
	_, next, draft, out := h.send(t, "continue", engine.RouteFlags{}, nil)
	if next != nil || draft != "continue" || len(stubs.ran) != 1 || h.handoff == nil || !strings.Contains(out, "changed again") {
		t.Fatalf("checkout drift ignored: %q %s", draft, out)
	}
	if err := os.WriteFile(checkpointPath(a.dir, a.rec), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID); err == nil {
		t.Fatal("accepted tampering")
	}
	if err := p.admit(t.Context(), a.route); err == nil {
		t.Fatal("accepted changed note")
	}
}

func TestResumeStateOutsideRepo(t *testing.T) {
	h, _, _ := hereWith(t, "")
	t.Setenv("AFK_STATE_DIR", filepath.Join(h.c.Cwd, "afk-state"))
	cv := h.began(t, "claude")
	if err := h.last.saveCheckpoint(cv); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatal(err)
	}
}

func TestResumePermissionsUseCurrentInstruction(t *testing.T) {
	h, stubs, _ := hereWith(t, keepTurns+"[permissions]\ntask = { research = \"read-only\", coding = \"edits\" }\n")
	a, _, _, _ := h.send(t, "implement this feature", engine.RouteFlags{Harness: "claude"}, nil)
	if a == nil {
		t.Fatal("missing initial run")
	}
	p, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ task, mode string }{{"", "plan"}, {"coding", "acceptEdits"}} {
		h.handoff, h.resume = p.handoff(), p
		r, _, _, out := h.send(t, "explain this function", engine.RouteFlags{Task: tc.task}, nil)
		if r == nil || !slices.Contains(stubs.last(), tc.mode) {
			t.Fatalf("wanted %s: %q %s", tc.mode, stubs.last(), out)
		}
	}
}

func TestCheckpointPreservesRating(t *testing.T) {
	h, _, _ := hereWith(t, "")
	cv := h.began(t, "claude")
	a := h.last
	web := *a
	if err := web.rate(runrec.Partly); err != nil {
		t.Fatal(err)
	}
	if err := a.saveCheckpoint(cv); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		rec, err := runrec.Get(a.dir, a.rec.ID)
		if err != nil || rec.Outcome == nil || *rec.Outcome != want || !checkpointAvailable(rec) {
			t.Fatalf("lost rating or note: %+v %v", rec, err)
		}
	}
	check(runrec.Partly)
	if err := web.rate(runrec.Solved); err != nil {
		t.Fatal(err)
	}
	check(runrec.Solved)
}

func TestResumeOnAnotherNativePlan(t *testing.T) {
	h, stubs, _ := hereWith(t, keepTurns)
	h.began(t, "claude")
	a := h.last
	p, err := prepareResume(a.dir, a.rec.Dir, a.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rc := &racer{c: h.c, repo: a.rec.Dir}
	options := rc.adaptiveOptions(t.Context(), engine.RouteFlags{Repo: a.rec.Dir}, raceOpts{Prompt: p.cp.Goal, Harnesses: []string{"codex"}}, nil)
	if len(options) != 1 || options[0].Harness != "codex" {
		t.Fatal(options)
	}
	p.route = options[0]
	h.handoff, h.resume = p.handoff(), p
	r, _, _, out := h.send(t, "test the flag", engine.RouteFlags{}, nil)
	if r == nil || !slices.Equal(stubs.names(), []string{"claude", "codex"}) || !strings.Contains(strings.Join(stubs.last(), " "), "add a flag") || r.rec.ResumedFrom != a.rec.ID || !nativePlan(r.route) {
		t.Fatal(stubs.names(), out)
	}
}

func TestCheckpointInterruptedWrite(t *testing.T) {
	h, _, _ := hereWith(t, keepTurns)
	cv := h.began(t, "claude")
	r := h.last
	if err := r.saveCheckpoint(cv); err != nil {
		t.Fatal(err)
	}
	path := checkpointPath(r.dir, r.rec)
	if err := os.Truncate(path, 8); err != nil {
		t.Fatal(err)
	}
	if err := r.saveCheckpoint(cv); err == nil {
		t.Fatal("reported truncated note saved")
	}
	if _, err := prepareResume(r.dir, r.rec.Dir, r.rec.ID); err == nil {
		t.Fatal("resumed partial note")
	}
	var errs bytes.Buffer
	if code := resumeCmd([]string{"--forget", r.rec.ID}, nil, &errs, &errs); code != 0 {
		t.Fatal(errs.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial note retained")
	}
}

func TestCheckpointStorePinned(t *testing.T) {
	dir := t.TempDir()
	checkout := t.TempDir()
	alias := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skip(err)
	}
	store, err := checkpointStore(alias, checkout)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(checkout, alias); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteFile("note", []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(checkout, "note")); !os.IsNotExist(err) {
		t.Fatal("redirected private data")
	}
	if err := store.Remove("note"); err != nil {
		t.Fatal(err)
	}
	if unsafe, err := checkpointStore(alias, checkout); err == nil {
		unsafe.Close()
		t.Fatal("allowed storage inside checkout")
	}
}

func TestResumeFolderAlias(t *testing.T) {
	h, _, home := hereWith(t, keepTurns)
	h.began(t, "claude")
	a := h.last
	alias := filepath.Join(home, "link")
	if err := os.Symlink(a.rec.Dir, alias); err != nil {
		t.Skip(err)
	}
	p, err := prepareResume(a.dir, alias, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(alias)
	t.Setenv("PWD", alias)
	if err := p.admit(t.Context(), a.route); err != nil {
		t.Fatal(err)
	}
}
