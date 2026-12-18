package project

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// The recap is rebuilt from the private journal and surviving run records.
// A saved next step always takes priority over inferred work.
func (v *Recall) suggest(s string) {
	if v.Next == "" && v.Suggestion == "" {
		v.Suggestion = s
	}
}

// Only the actual latest activity drives a draft. A missing record must
// never silently substitute a different task or an older successful run.
func (v *Recall) summarize(latest entry, runs map[string]runrec.Record) {
	if check := latest.check(); check != "" {
		v.CheckPreset = latest.Preset
		v.Recap = append(v.Recap, "Last AFK check · "+check)
		switch latest.Verdict {
		case "pass":
		case "fail", "repeated":
			v.suggest("Investigate why the last " + latest.Preset + " check failed. Identify the likely cause and suggest a fix. No edits.")
		default:
			v.suggest("The last " + latest.Preset + " check was inconclusive. Identify what still needs verification. No edits.")
		}
	}
	if latest.Run == "" {
		return
	}
	r, ok := runs[latest.Run]
	if !ok {
		v.Recap = append(v.Recap, "Last turn unavailable.")
		return
	}

	// Count only linked turns in this checkout, including a switch or a
	// rollover. Don't add per-turn file counts (they may overlap).
	seen := map[string]bool{r.ID: true}
	for cursor := r; cursor.Task != "" && cursor.Previous != "" && !seen[cursor.Previous]; {
		prev, ok := runs[cursor.Previous]
		if !ok || prev.Task != r.Task {
			break
		}
		if len(seen) == 1 && latest.Verdict == "pass" && r.Evidence != nil && r.Evidence.Repair && prev.Evidence != nil && prev.Evidence.Preset == latest.Preset && prev.Evidence.Verdict == "repeated" {
			v.Recap = append(v.Recap, "Recovery · failed twice, then passed after one repair.")
		}
		seen[prev.ID] = true
		cursor = prev
	}
	if len(seen) > 1 {
		v.Recap = append(v.Recap, fmt.Sprintf("Latest task · %d linked turns in memory", len(seen)))
	}
	parts := []string{"Last turn"}
	if evidence.ValidArea(latest.Area) {
		parts = append(parts, latest.Area)
	}
	if cleanNote(r.Route.Harness) && r.Route.Harness != "" {
		parts = append(parts, r.Route.Harness)
		if cleanNote(r.Route.Model) && r.Route.Model != "" {
			parts = append(parts, r.Route.Model)
		}
	}
	if r.Exit != 0 {
		parts = append(parts, runrec.StatusOf(r))
		v.suggest("The last agent run did not finish successfully. Inspect any partial work and identify a safe next step. No edits.")
	}
	if r.FilesChanged != nil && *r.FilesChanged >= 0 {
		parts = append(parts, fmt.Sprintf("%d files changed in Git", *r.FilesChanged))
	}
	if r.Commits != nil && *r.Commits > 0 {
		parts = append(parts, fmt.Sprintf("%d commits observed", *r.Commits))
	}
	v.Recap = append(v.Recap, strings.Join(parts, " · "))
	if r.Outcome != nil {
		switch *r.Outcome {
		case runrec.Partly, runrec.WrongPick:
			v.Recap = append(v.Recap, "Your rating · "+*r.Outcome)
			v.suggest("I marked the previous attempt unresolved. Inspect the current work and identify what remains. No edits.")
		case runrec.Solved:
			v.Recap = append(v.Recap, "Your rating · solved")
		}
	}
	if latest.check() != "" || r.Exit != 0 {
		return
	}
	report := r.Evidence
	if report != nil {
		switch {
		case report.AfterCheck:
			v.Recap = append(v.Recap, "Agent reported edits after a test command.")
		case report.Failures > 0:
			v.Recap = append(v.Recap, "Agent reported a failed test command.")
		case report.Checks > 0:
			v.Recap = append(v.Recap, fmt.Sprintf("Agent reported %d successful test commands.", report.Checks))
		case report.PassClaim:
			v.Recap = append(v.Recap, "No completed test command observed.")
		}
	}
	if r.Outcome != nil && *r.Outcome == runrec.Solved {
		return
	}
	if report != nil && (report.Failures > 0 || report.AfterCheck || report.PassClaim && report.Checks == 0) ||
		r.FilesChanged != nil && *r.FilesChanged > 0 && (report == nil || report.Checks == 0) {
		v.suggest("Inspect the current changes and identify which checks still need to run. No edits.")
	}
}

// Draft includes only authored notes and fixed instructions. Do not let
// generated framing classify every next step as a code review.
func (v Recall) Draft() string {
	draft := "Continue in this project. Inspect the current state first."
	if v.Decision != "" {
		draft += " Project decision — " + v.Decision
	}
	switch {
	case v.Next != "":
		draft += " Next step — " + v.Next
	case v.Suggestion != "":
		draft += " " + v.Suggestion
	default:
		draft += " Review the working changes and suggest a next step. No edits."
	}
	return draft
}

// A panel can outlive an erase or edit in another terminal.
func revision(j journal) string {
	data, _ := json.Marshal(j)
	return digest(string(data))
}

func (m Memory) Current(v Recall) bool {
	j, err := m.load()
	return err == nil && !j.Off && v.revision == revision(j)
}
