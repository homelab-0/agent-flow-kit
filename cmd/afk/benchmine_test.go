package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func mineRecords(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AFK_STATE_DIR", "")
	t.Setenv("HOME", t.TempDir())
	dir, err := runrec.Dir()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	n := 0
	put := func(h, model, tc string, edit func(*runrec.Record)) {
		n++
		id, err := runrec.Reserve(dir)
		if err != nil {
			t.Fatal(err)
		}
		r := runrec.Record{ID: id, Where: "here", Headless: true, Route: engine.Route{Harness: h, Model: model, TaskClass: tc},
			StartedAt: runrec.Stamp(now.Add(-time.Duration(n) * time.Hour)), EndedAt: runrec.Stamp(now.Add(-time.Duration(n)*time.Hour + time.Minute))}
		if edit != nil {
			edit(&r)
		}
		if _, err := runrec.Write(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	solved, wrong := runrec.Solved, runrec.WrongPick
	for i := 0; i < 5; i++ {
		put("claude", "opus", "coding_standard", func(r *runrec.Record) { r.Outcome = &solved })
	}
	put("claude", "opus", "coding_standard", func(r *runrec.Record) { r.Outcome = &wrong; r.Exit = 1 })
	put("codex", "sol", "coding_standard", nil)
	put("codex", "sol", "review", nil)
}

func TestBenchMineShowsYourRuns(t *testing.T) {
	mineRecords(t)
	var out, errb bytes.Buffer
	if rc := benchMineCmd(nil, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	s := out.String()
	for _, want := range []string{"route.learn is on", "coding_standard", "review", "rated well", "83% of 6", "too few runs", "claude", "opus"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// A share needs five runs: codex's one run is never a percentage.
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, "codex") && strings.Contains(l, "%") {
			t.Errorf("one run shown as a share: %q", l)
		}
	}
}

func TestBenchMineJSONMatchesTheRecords(t *testing.T) {
	mineRecords(t)
	var out, errb bytes.Buffer
	if rc := benchMineCmd([]string{"--json", "--task", "coding"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	var got struct {
		Schema string `json:"schema"`
		Learn  bool   `json:"learn"`
		Rows   []struct {
			TaskClass string         `json:"task_class"`
			Harness   string         `json:"harness"`
			Runs      int            `json:"runs"`
			Counts    map[string]int `json:"counts"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got.Schema != "afk-bench-mine/1" || !got.Learn || len(got.Rows) != 2 {
		t.Fatalf("%+v", got)
	}
	c := got.Rows[0]
	if c.Harness != "claude" || c.Runs != 6 || c.Counts["solved"] != 5 || c.Counts["wrong_pick"] != 1 || c.Counts["exit_ok"] != 5 || c.Counts["exit_failed"] != 1 {
		t.Errorf("claude row %+v", c)
	}
}

func TestBenchMineSaysWhenLearningIsOff(t *testing.T) {
	mineRecords(t)
	t.Setenv("AFK_ROUTER_LEARN", "0")
	var out, errb bytes.Buffer
	if rc := benchMineCmd(nil, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	if s := out.String(); !strings.Contains(s, "route.learn is off") || !strings.Contains(s, "off\n") {
		t.Errorf("learning off not shown:\n%s", s)
	}
}

func TestBenchMineRefusesBadOptions(t *testing.T) {
	for _, args := range [][]string{{"--days", "0"}, {"--days"}, {"--days", "106752"}, {"--task"}, {"--task", "--json"}, {"--nope"}} {
		var out, errb bytes.Buffer
		if rc := benchMineCmd(args, &out, &errb); rc != 2 {
			t.Errorf("%v: rc %d", args, rc)
		}
	}
}

func TestBenchMineProjectEvidence(t *testing.T) {
	mineRecords(t)
	dir, err := runrec.Dir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	if err := os.Mkdir(".git", 0755); err != nil {
		t.Fatal(err)
	}
	m := project.Memory{Root: root, Dir: root, State: filepath.Dir(dir)}
	saved := 0
	for _, r := range runrec.Load(dir, time.Time{}) {
		if r.Outcome == nil || *r.Outcome != runrec.Solved || saved >= 3 {
			continue
		}
		r.Dir = root
		if _, err := runrec.Write(dir, r); err != nil {
			t.Fatal(err)
		}
		rec := m.Begin()
		rec.Area = "go"
		if err := rec.Record(r); err != nil {
			t.Fatal(err)
		}
		saved++
	}
	var out, errb bytes.Buffer
	if rc := benchMineCmd([]string{"--json"}, &out, &errb); rc != 0 {
		t.Fatal(errb.String())
	}
	var v struct{ Rows []mineRow }
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if m.RatingIdentity() == "" {
		if len(v.Rows) == 0 || len(v.Rows[0].ProjectRuns) != 0 {
			t.Fatal(out.String())
		}
		t.Skip("checkout identity unavailable on this filesystem")
	}
	if len(v.Rows) == 0 || len(v.Rows[0].Areas) != 1 || len(v.Rows[0].Areas[0].Runs) != 3 || v.Rows[0].Areas[0].Name != "go" || v.Rows[0].Areas[0].Points != 0 || len(v.Rows[0].Signals) < 2 || len(v.Rows[0].ProjectRuns) != 3 || v.Rows[0].Counts.ProjectSolved != 3 || v.Rows[0].Signals[1].Name != "project" || v.Rows[0].Signals[1].Points != 1.43 {
		t.Fatal(out.String())
	}
	out.Reset()
	if rc := benchMineCmd(nil, &out, &errb); rc != 0 || !strings.Contains(out.String(), "rated here") || !strings.Contains(out.String(), "3 tasks") || !strings.Contains(out.String(), "Areas in this checkout") {
		t.Fatal(out.String(), errb.String())
	}
}
