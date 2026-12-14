package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// raceRig is a racer over claude and codex stubs in a git checkout. edit
// says what each CLI writes in the folder it runs in.
type raceRig struct {
	rc   *racer
	repo string
	mu   sync.Mutex
	dirs map[string]string
	edit func(name, dir string)
}

func newRaceRig(t *testing.T) *raceRig {
	t.Helper()
	h, _, home := hereWith(t, "")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	repo := h.c.Cwd
	r := &raceRig{repo: repo, dirs: map[string]string{}}
	c := h.c.In(repo)
	c.Headless = func(_ context.Context, argv, _ []string, dir string) ([]byte, []byte, int) {
		name := filepath.Base(argv[0])
		r.mu.Lock()
		r.dirs[name] = dir
		edit := r.edit
		r.mu.Unlock()
		if edit != nil {
			edit(name, dir)
		}
		return []byte(said(name, "done by "+name)), nil, 0
	}
	runs, err := runrec.Dir()
	if err != nil {
		t.Fatal(err)
	}
	r.rc = &racer{c: c, repo: repo, root: worktreeRoot(), runs: runs}
	return r
}

func (r *raceRig) race(t *testing.T, o raceOpts, answer string) (int, string, string) {
	t.Helper()
	if o.CheckTimeout == 0 {
		o.CheckTimeout = time.Minute
	}
	if o.Mode == "" {
		o.Mode = "edits"
	}
	var out, errb bytes.Buffer
	code := r.rc.main(context.Background(), o, bufio.NewReader(strings.NewReader(answer)), answer != "", &out, &errb)
	return code, out.String(), errb.String()
}

func writeIn(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Error(err)
	}
}

func raceID(t *testing.T, out string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if id, ok := strings.CutPrefix(l, "Race "); ok {
			return strings.TrimSpace(id)
		}
	}
	t.Fatalf("no race id in:\n%s", out)
	return ""
}

// A race runs both vendors in worktrees of their own, leaves the working
// copy alone until you choose, and keeps the side you pick.
func TestARaceKeepsTheSideYouChoose(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) {
		if name == "claude" {
			writeIn(t, dir, "claude.go", "package report\n")
		} else {
			writeIn(t, dir, "codex.go", "package report\n")
		}
	}
	code, out, errs := r.race(t, raceOpts{Prompt: "add a report", Check: "test -f claude.go"}, "")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, name := range []string{"claude", "codex"} {
		if d := r.dirs[name]; d == "" || strings.HasPrefix(d, r.repo) {
			t.Fatalf("%s ran in %q, not a worktree", name, d)
		}
	}
	for _, f := range []string{"claude.go", "codex.go"} {
		if _, err := os.Stat(filepath.Join(r.repo, f)); err == nil {
			t.Fatalf("%s reached the working copy before a choice", f)
		}
	}
	for _, want := range []string{"a  claude", "b  codex", "1 file changed: claude.go", "1 file changed: codex.go", "check passed", "check failed (exit 1)", "│ done by claude", "afk race keep "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	id := raceID(t, out)
	sides, err := raceSides(r.rc.runs, id)
	if err != nil || len(sides) != 2 {
		t.Fatalf("sides %v %v", sides, err)
	}
	recA, _ := runrec.Get(r.rc.runs, sides[0].Run)
	recB, _ := runrec.Get(r.rc.runs, sides[1].Run)
	if recA.Where != "race" || recA.Race.Side != "a" || recA.Race.Other != recB.ID || recA.Race.Check == nil || *recA.Race.Check != 0 || recA.Race.Kept != nil {
		t.Fatalf("side a's record %+v %+v", recA, recA.Race)
	}
	if recB.Race.Check == nil || *recB.Race.Check != 1 || recB.Worktree != "afk/"+recB.ID {
		t.Fatalf("side b's record %+v %+v", recB, recB.Race)
	}
	if recA.Title != "add a report" || recB.Title != "add a report" {
		t.Errorf("titles %q %q", recA.Title, recB.Title)
	}
	for _, rec := range []runrec.Record{recA, recB} {
		evs, err := runevents.Read(eventsDir(), rec.ID, 0)
		if err != nil || len(evs) < 3 || evs[0].Where != "race" || evs[1].Harness != rec.Route.Harness || !runevents.Over(evs) {
			t.Errorf("side %s's events %+v %v", rec.ID, evs, err)
		}
	}

	var o, e bytes.Buffer
	if code := raceKeepCmd([]string{id, "b"}, &o, &e); code != 0 {
		t.Fatalf("keep b: %d %s %s", code, o.String(), e.String())
	}
	if _, err := os.Stat(filepath.Join(r.repo, "codex.go")); err != nil {
		t.Fatal("side b's change wasn't brought in")
	}
	if _, err := os.Stat(filepath.Join(r.repo, "claude.go")); err == nil {
		t.Fatal("side a's change came in too")
	}
	if list, _ := worktree.List(r.rc.root); len(list) != 0 {
		t.Fatalf("worktrees left: %+v", list)
	}
	recA, _ = runrec.Get(r.rc.runs, recA.ID)
	recB, _ = runrec.Get(r.rc.runs, recB.ID)
	if recA.Race.Kept == nil || *recA.Race.Kept || recB.Race.Kept == nil || !*recB.Race.Kept {
		t.Fatalf("kept: a %v b %v", recA.Race.Kept, recB.Race.Kept)
	}
	o.Reset()
	e.Reset()
	if code := raceKeepCmd([]string{id, "a"}, &o, &e); code != 1 || !strings.Contains(e.String(), "already settled: you kept side b") {
		t.Fatalf("second keep: %d %q", code, e.String())
	}
}

// A side whose change no longer applies is not kept: nothing changes,
// nothing is removed, and you can still choose.
func TestAKeptSideThatDoesntApplyChangesNothing(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) {
		writeIn(t, dir, "report.go", "package report // by "+name+"\n")
	}
	code, out, errs := r.race(t, raceOpts{Prompt: "fix the report"}, "")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	id := raceID(t, out)
	// You change the same file while the race waits.
	writeIn(t, r.repo, "report.go", "package report // mine\n")
	sides, err := raceSides(r.rc.runs, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := keep(t.Context(), r.rc.root, r.rc.runs, sides, "a"); err == nil || !strings.Contains(err.Error(), "report.go") {
		t.Fatalf("keep a: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(r.repo, "report.go")); string(b) != "package report // mine\n" {
		t.Fatalf("working copy changed: %q", b)
	}
	if list, _ := worktree.List(r.rc.root); len(list) != 2 {
		t.Fatalf("worktrees: %+v", list)
	}
	rec, _ := runrec.Get(r.rc.runs, id)
	if rec.Race.Kept != nil {
		t.Fatal("a choice that failed was recorded")
	}
	if _, _, err := keep(t.Context(), r.rc.root, r.rc.runs, sides, "none"); err != nil {
		t.Fatal(err)
	}
	if list, _ := worktree.List(r.rc.root); len(list) != 0 {
		t.Fatalf("worktrees left after none: %+v", list)
	}
	if b, _ := os.ReadFile(filepath.Join(r.repo, "report.go")); string(b) != "package report // mine\n" {
		t.Fatalf("none changed the working copy: %q", b)
	}
}

// Choosing at the prompt, after looking at a diff.
func TestARaceAsksWhichToKeep(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(name, dir string) {
		if name == "claude" {
			writeIn(t, dir, "claude.go", "package report\n")
		}
	}
	code, out, errs := r.race(t, raceOpts{Prompt: "add a report"}, "d a\nd b\nmaybe\na\n")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	for _, want := range []string{"+++ b/claude.go", "Side b changed no files.", `"maybe" is not a`, "Kept side a: 1 file brought into"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(r.repo, "claude.go")); err != nil {
		t.Fatal("side a wasn't kept")
	}
}

// --keep none with --json removes both and reports both sides.
func TestARaceWithKeepNone(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(_, dir string) { writeIn(t, dir, "x.go", "package report\n") }
	code, out, errs := r.race(t, raceOpts{Prompt: "add x", Keep: "none", JSON: true}, "")
	if code != 0 || !strings.Contains(out, `"kept":"none"`) || !strings.Contains(out, `"side":"b"`) || !strings.Contains(out, `+++ b/x.go`) {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if list, _ := worktree.List(r.rc.root); len(list) != 0 {
		t.Fatalf("worktrees left: %+v", list)
	}
	if _, err := os.Stat(filepath.Join(r.repo, "x.go")); err == nil {
		t.Fatal("none brought a change in")
	}
}

// A race needs a second vendor; it never pairs a route with itself.
func TestARaceNeedsTwoVendors(t *testing.T) {
	r := newRaceRig(t)
	r.rc.c.Installed = func(name string) bool { return name == "claude" }
	code, _, errs := r.race(t, raceOpts{Prompt: "add a report"}, "")
	if code == 0 || !strings.Contains(errs, "needs a CLI from another vendor") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if len(r.dirs) != 0 {
		t.Fatalf("ran %v", r.dirs)
	}
}

func TestPickRaceKeepsVendorsApart(t *testing.T) {
	r := newRaceRig(t)
	sides, err := pickRace(t.Context(), r.rc.c, engine.RouteFlags{Repo: r.repo, Perm: "edits"}, "add a report", nil)
	if err != nil {
		t.Fatal(err)
	}
	if makerOf(sides[0]) == makerOf(sides[1]) || sides[0].Harness == sides[1].Harness {
		t.Fatalf("sides %s and %s", routeName(sides[0]), routeName(sides[1]))
	}
	sides, err = pickRace(t.Context(), r.rc.c, engine.RouteFlags{Repo: r.repo, Perm: "edits"}, "add a report", []string{"codex", "claude"})
	if err != nil || sides[0].Harness != "codex" || sides[1].Harness != "claude" {
		t.Fatalf("named sides %v %v", sides, err)
	}
}

func TestMakerOf(t *testing.T) {
	for _, tc := range []struct {
		r    engine.Route
		want string
	}{
		{engine.Route{Harness: "opencode", Model: "anthropic/claude-sonnet-5-5"}, "anthropic"},
		{engine.Route{Harness: "codex", Model: "gpt-5.5"}, "openai"},
		{engine.Route{Harness: "grok", Model: "grok-5"}, "xai"},
		{engine.Route{Harness: "kiro", Model: "auto"}, "aws"},
		{engine.Route{Harness: "codex", Model: "x", Raw: map[string]any{"model_family": "openai"}}, "openai"},
	} {
		if got := makerOf(tc.r); got != tc.want {
			t.Errorf("makerOf(%s/%s) = %q, want %q", tc.r.Harness, tc.r.Model, got, tc.want)
		}
	}
}

func TestParseRace(t *testing.T) {
	o, err := parseRace([]string{"--check", "go test ./...", "--harness=claude", "--harness", "codex", "--keep", "a", "fix", "the", "bug"})
	if err != nil || o.Prompt != "fix the bug" || o.Check != "go test ./..." || len(o.Harnesses) != 2 || o.Keep != "a" || o.Mode != "edits" || o.ModeGiven {
		t.Fatalf("%+v %v", o, err)
	}
	if o, _ := parseRace([]string{"--mode", "auto", "x"}); o.Mode != "auto" || !o.ModeGiven {
		t.Fatalf("--mode: %+v", o)
	}
	o, err = parseRace([]string{"--", "--weird prompt"})
	if err != nil || o.Prompt != "--weird prompt" {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range [][]string{
		{"--keep", "c", "x"}, {"--mode", "wild", "x"}, {"--harness", "claude", "--harness", "claude", "x"},
		{"--check-timeout", "soon", "x"}, {"--nope", "x"}, {"--check"},
		{"--check", "--adaptive", "fix"}, {"--task", "--adaptive", "fix"},
		{"--adaptive", "--allow-second", "--check", "--json", "fix"},
		{"--check=--json", "fix"}, {"--check", "  -x", "fix"}, {"--check=", "fix"},
		{"-p", "--adaptive", "fix"}, {"--harness", "--", "fix"},
		{"--harness", "a", "--harness", "b", "--harness", "c", "x"},
	} {
		if _, err := parseRace(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// A check that runs too long is stopped with everything it started, and
// one that passes while leaving a child behind still passes.
func TestRaceCheckStopsWhatItStarted(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, _, _ = runShell(ctx, dir, "sleep 30 & sleep 30")
	if time.Since(start) > 15*time.Second {
		t.Fatalf("the timed-out check took %s", time.Since(start))
	}
	start = time.Now()
	out, exit, err := runShell(context.Background(), dir, "echo ok; sleep 30 & echo $! > child.pid")
	if err != nil || exit != 0 || !strings.Contains(string(out), "ok") {
		t.Fatalf("a passing check with a child: %q %d %v", out, exit, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("a child holding the output kept afk waiting %s", time.Since(start))
	}
	b, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for exec.Command("kill", "-0", strings.TrimSpace(string(b))).Run() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the check's child is still running")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, exit, err := runShell(context.Background(), dir, "exit 3"); err != nil || exit != 3 {
		t.Fatalf("exit 3: %d %v", exit, err)
	}
}

// Two named CLIs that would run the same maker's models don't race.
func TestNamedSidesMustBeTwoVendors(t *testing.T) {
	r := newRaceRig(t)
	if _, err := pickRace(t.Context(), r.rc.c, engine.RouteFlags{Repo: r.repo, Perm: "edits"}, "x", []string{"claude", "claude"}); err == nil {
		t.Fatal("claude raced itself")
	}
}

// A race already settled elsewhere can't be settled again at the prompt,
// and a record that doesn't belong to a race is never acted on.
func TestKeepRefusesASettledOrForeignRace(t *testing.T) {
	r := newRaceRig(t)
	r.edit = func(_, dir string) { writeIn(t, dir, "x.go", "package report\n") }
	code, out, errs := r.race(t, raceOpts{Prompt: "add x"}, "")
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	id := raceID(t, out)
	sides, err := raceSides(r.rc.runs, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := keep(t.Context(), r.rc.root, r.rc.runs, sides, "a"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := keep(t.Context(), r.rc.root, r.rc.runs, sides, "none"); err == nil || !strings.Contains(err.Error(), "already settled") {
		t.Fatalf("second keep: %v", err)
	}
	// A serve run's record is not a race.
	if _, err := runrec.Write(r.rc.runs, runrec.Record{ID: "r-5e", Where: "serve", Race: &runrec.Race{ID: "r-5e", Side: "a", Other: "r-5e"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := raceSides(r.rc.runs, "r-5e"); err == nil {
		t.Fatal("a serve record was read as a race")
	}
}

func TestRaceCheckTracksRewritesAndRemovals(t *testing.T) {
	r := newRaceRig(t)
	tr, err := worktree.Create(t.Context(), r.rc.root, r.repo, "r-beef", "race")
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, tr.Path, "report.go", "first edit")
	writeIn(t, tr.Path, "discarded", "temporary")
	ch := r.rc.check(t.Context(), &tr, raceOpts{Check: "printf another >report.go; rm discarded; touch generated", CheckTimeout: time.Minute})
	if !ch.Passed || strings.Join(ch.Wrote, ",") != "discarded,generated,report.go" {
		t.Fatalf("missed check changes: %+v", ch)
	}
}
func TestRaceCheckBoundsOutput(t *testing.T) {
	out, exit, err := runShell(t.Context(), t.TempDir(), "printf '%100000s' start; printf done")
	if err != nil || exit != 0 || len(out) > 4097 || !bytes.HasSuffix(out, []byte("done")) {
		t.Fatalf("output %d, exit %d, error %v", len(out), exit, err)
	}
}
