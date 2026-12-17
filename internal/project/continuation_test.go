package project

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestContinuationRecap(t *testing.T) {
	changes := 2
	first := runrec.Record{ID: "r-1111", Task: "r-1111", Evidence: &evidence.Report{Preset: "npm", Verdict: "repeated"}, FilesChanged: &changes}
	second := runrec.Record{ID: "r-2222", Task: first.Task, Previous: first.ID, Title: "PRIVATE", Session: "PRIVATE", FilesChanged: &changes, Evidence: &evidence.Report{Preset: "npm", Verdict: "pass", Repair: true}}
	runs := map[string]runrec.Record{first.ID: first, second.ID: second}
	var v Recall
	latest := entry{Run: second.ID, Preset: "npm", Verdict: "pass"}
	v.summarize(latest, runs)
	text := strings.Join(v.Recap, " ")
	for _, want := range []string{"2 linked turns", "2 files changed", "failed twice", "passed after one repair"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text+v.Draft(), "PRIVATE") || v.Suggestion != "" || v.CheckPreset != "npm" {
		t.Fatal(v)
	}
	first.Task = "other"
	runs[first.ID] = first
	v = Recall{}
	v.summarize(latest, runs)
	if strings.Contains(strings.Join(v.Recap, " "), "linked") {
		t.Fatal("crossed tasks")
	}
	delete(runs, second.ID)
	v = Recall{}
	v.summarize(entry{Run: second.ID}, runs)
	if !strings.Contains(strings.Join(v.Recap, " "), "unavailable") || v.Suggestion != "" {
		t.Fatal(v)
	}
}

func TestContinuationUnfinished(t *testing.T) {
	changed := 1
	partly, solved := runrec.Partly, runrec.Solved
	for _, tt := range []struct {
		name string
		r    runrec.Record
		want string
	}{
		{"interrupted", runrec.Record{Exit: 130}, "partial work"},
		{"rated", runrec.Record{Outcome: &partly}, "unresolved"},
		{"claim", runrec.Record{Evidence: &evidence.Report{PassClaim: true}}, "checks still"},
		{"late edit", runrec.Record{Evidence: &evidence.Report{AfterCheck: true, Checks: 1}}, "checks still"},
		{"untested", runrec.Record{FilesChanged: &changed}, "checks still"},
		{"solved", runrec.Record{Outcome: &solved, FilesChanged: &changed}, ""},
		{"no evidence", runrec.Record{}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var v Recall
			v.summarize(entry{Run: "r-1234"}, map[string]runrec.Record{"r-1234": tt.r})
			if !strings.Contains(v.Suggestion, tt.want) || tt.want == "" && v.Suggestion != "" {
				t.Fatal(v)
			}
		})
	}
}

func TestContinuationDraftClassification(t *testing.T) {
	for next, want := range map[string]string{"Add parser tests": "coding", "Review the parser": "review", "Refactor the parser": "complex"} {
		v := Recall{Next: next}
		v.summarize(entry{Preset: "go", Verdict: "fail"}, nil)
		if v.Suggestion != "" || router.GuessTask(v.Draft()) != want {
			t.Fatal(v.Draft())
		}
	}
}
