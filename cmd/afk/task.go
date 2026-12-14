package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// Only export the fields the history view needs. Run records can contain
// private titles, paths and vendor session identifiers.
type taskTurn struct {
	Run    string `json:"run"`
	CLI    string `json:"cli"`
	Model  string `json:"model"`
	Status string `json:"status"`
	Via    string `json:"via"`
}

type taskHistory struct {
	Task  string     `json:"task_id"`
	Turns []taskTurn `json:"turns"`
}

func traceTask(dir, id string) (taskHistory, error) {
	var history taskHistory
	seen := make(map[string]bool)
	for {
		if seen[id] {
			return taskHistory{}, fmt.Errorf("cycle at run %q", id)
		}
		seen[id] = true
		r, err := runrec.Get(dir, id)
		if err != nil {
			return taskHistory{}, err
		}
		if r.Task == "" && r.Where == "bg" && r.Previous == "" {
			// Background runs saved before recovery are roots too.
			r.Task = r.ID
		}
		if r.Task == "" {
			return taskHistory{}, fmt.Errorf("run %q has no recorded task history", id)
		}
		if history.Task == "" {
			history.Task = r.Task
		}
		if r.Task != history.Task || (r.Previous == "") != (r.ID == r.Task) {
			return taskHistory{}, fmt.Errorf("inconsistent task history at run %q", id)
		}
		via := "turn"
		switch {
		case r.ID == r.Task:
			via = "start"
		case r.RecoveryDigest != "":
			via = "recover"
		case r.RolledFrom != "":
			via = "rollover"
		case r.Handoff != "":
			via = "switch"
		}
		history.Turns = append(history.Turns, taskTurn{Run: r.ID, CLI: r.Route.Harness, Model: r.Route.Model, Status: runrec.StatusOf(r), Via: via})
		if r.ID == history.Task {
			slices.Reverse(history.Turns)
			return history, nil
		}
		id = r.Previous
	}
}

func runsTaskCmd(args []string, stdout, stderr io.Writer) int {
	asJSON := slices.Contains(args, "--json")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--json" })
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "usage: afk runs task <run> [--json]")
		return 2
	}
	dir, err := runrec.Dir()
	var history taskHistory
	if err == nil {
		history, err = traceTask(dir, args[0])
	}
	if err == nil && asJSON {
		err = json.NewEncoder(stdout).Encode(history)
	} else if err == nil {
		fmt.Fprintln(stdout, "Task", tui.CleanOutput(history.Task))
		for _, r := range history.Turns {
			fmt.Fprintf(stdout, "%s  %-8s  %-7s  %s\n", tui.CleanOutput(r.Run), r.Via, r.Status, tui.CleanOutput(strings.TrimSpace(r.CLI+" "+r.Model)))
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk runs task:", err)
		return 1
	}
	return 0
}
