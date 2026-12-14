package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestFlightPatchDriftAndReplay(t *testing.T) {
	rig := newRaceRig(t)
	calls := 0
	rig.edit = func(name, dir string) {
		calls++
		writeIn(t, dir, name+"-secret.txt", "sensitive")
	}
	receipt := rig.pilot(t, t.Context(), pilotOpts(t, "test -f codex-secret.txt", "--max-starts", "3"), 0)
	run := func(code int, args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		if got := runsCmd(append([]string{"flight"}, args...), &out, &errs); got != code || calls != 2 {
			t.Fatalf("%d starts %d: %s %s", got, calls, &out, &errs)
		}
		return out.String()
	}
	saved := run(0, receipt.Verified, "--json")
	for _, hidden := range []string{"secret.txt", "sensitive", "private prompt", rig.repo} {
		if strings.Contains(saved, hidden) {
			t.Fatal(saved)
		}
	}
	var f flightReport
	if err := json.Unmarshal([]byte(saved), &f); err != nil || f.Budget == nil || f.Budget.Unused != 1 || len(f.Steps) != 2 || f.Steps[1].Overlap == nil || f.Steps[1].Overlap.OnlyB != 1 || f.Replay[0].Result != "budget-exhausted" || f.Replay[1].Result != "improved" {
		t.Fatal(err, saved)
	}
	if diff := run(0, receipt.Verified, "--diff"); !strings.Contains(diff, "codex-secret.txt") {
		t.Fatal(diff)
	}
	prefix := run(0, "--json", receipt.Attempts[0].Run)
	if !strings.Contains(prefix, `"result":"unknown"`) || strings.Contains(prefix, receipt.Verified) {
		t.Fatal(prefix)
	}
	writeIn(t, rig.dirs["codex"], "codex-secret.txt", "altered")
	if got := run(0, receipt.Verified); !strings.Contains(got, "comparison unavailable") || !strings.Contains(got, "verified improvement") {
		t.Fatal(got)
	}
	if got := run(1, receipt.Verified, "--diff"); got != "" {
		t.Fatal("emitted changed patch")
	}
	run(2, receipt.Verified, "--json", "--diff")
	run(2, "--json")
	run(2, receipt.Verified, "--json", "--json")
	run(1, receipt.Attempts[0].Run, "--diff")
}

func TestFlightConversation(t *testing.T) {
	w := 200000
	records := []runrec.Record{
		{ID: "r-1", Task: "r-1", Session: "secret", Title: "private", Context: &runrec.Context{Used: 150000, Window: &w}},
		{ID: "r-2", Task: "r-1", Previous: "r-1", RolledFrom: "r-1", Handoff: "private.md", Context: &runrec.Context{Used: 2000, Compactions: 1}},
	}
	f, err := buildFlight(t.Context(), "", records)
	if err != nil || f.Budget != nil || len(f.Replay) != 0 || f.Steps[1].Via != "rollover" {
		t.Fatal(f, err)
	}
	var out bytes.Buffer
	if err := f.show(&out); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"75%", "rollover", "window unknown", "compaction"} {
		if !strings.Contains(out.String(), s) {
			t.Fatal(out.String())
		}
	}
	b, _ := json.Marshal(f)
	if strings.Contains(string(b), "secret") || strings.Contains(string(b), "private") {
		t.Fatal(string(b))
	}
}

func TestFlightAdmissionAndUnknown(t *testing.T) {
	step := &runrec.PilotStep{Action: "start", MaxStarts: 1}
	d := &runrec.Adaptive{Verdict: "not-started", Reason: "not-started", Autopilot: step}
	rec := runrec.Record{ID: "r-a", Task: "r-a", Where: "race", Adaptive: d}
	f, err := buildFlight(t.Context(), "", []runrec.Record{rec})
	if err != nil || f.Budget.Unused != 1 || f.Replay[0].Starts != 0 || f.Replay[0].Result != "not-started" {
		t.Fatal(err, f)
	}
	step.Launched = true
	d.Verdict, d.Reason = "still-failing", "budget-exhausted"
	f, err = buildFlight(t.Context(), "", []runrec.Record{rec})
	if err != nil || f.Replay[1].Result != "unknown" {
		t.Fatal(err, f)
	}
	step.MaxStarts = 0
	if _, err := buildFlight(t.Context(), "", []runrec.Record{rec}); err == nil {
		t.Fatal("invalid limit")
	}
	rec.Race = &runrec.Race{Blind: true}
	if _, err := buildFlight(t.Context(), "", []runrec.Record{rec}); err == nil {
		t.Fatal("accepted blind pair")
	}
}

func TestFlightLargerLimitCannotAuthorizeSecondRetry(t *testing.T) {
	rig := newRaceRig(t)
	rig.rc.c.Installed = func(name string) bool { return name == "claude" }
	calls := 0
	rig.edit = func(name, dir string) {
		calls++
		writeIn(t, dir, "candidate", strings.Repeat("x", calls))
	}
	receipt := rig.pilot(t, t.Context(), pilotOpts(t, "false", "--max-starts", "2"), 1)
	if len(receipt.Attempts) != 2 || receipt.Attempts[1].Action != "retry" || receipt.Reason != "budget-exhausted" {
		t.Fatal(receipt)
	}
	records, err := taskRecords(rig.rc.runs, receipt.Attempts[1].Run)
	if err != nil {
		t.Fatal(err)
	}
	report, err := buildFlight(t.Context(), rig.rc.root, records)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"budget-exhausted", "budget-exhausted", "retry-exhausted", "retry-disabled"} {
		if report.Replay[i].Result != want {
			t.Fatal(report.Replay)
		}
	}
	if calls != 2 || report.Replay[2].Starts != 2 || report.Replay[3].Starts != 1 {
		t.Fatal(calls, report.Replay)
	}
}
