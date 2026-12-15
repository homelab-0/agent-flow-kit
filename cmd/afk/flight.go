package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const flightUsage = "usage: afk runs flight <run> [--json | --diff]"

// The timeline is an allowlist. No raw records, note paths, prompts,
// commands, patch text or transcript events in either report format.
type flightReport struct {
	Schema string         `json:"schema"`
	Task   string         `json:"task_id"`
	Steps  []flightStep   `json:"steps"`
	Budget *flightBudget  `json:"budget,omitempty"`
	Replay []flightReplay `json:"replay,omitempty"`
}

type flightStep struct {
	taskTurn
	Evidence   *evidence.Report  `json:"evidence,omitempty"`
	Checkpoint bool              `json:"checkpoint_available,omitempty"`
	Started    string            `json:"started_at,omitempty"`
	Seconds    int64             `json:"duration_s"`
	Files      *int              `json:"files_changed,omitempty"`
	Context    *runrec.Context   `json:"context,omitempty"`
	Comparison string            `json:"comparison,omitempty"`
	Overlap    *worktree.Overlap `json:"overlap,omitempty"`
}

type flightBudget struct {
	Max    int `json:"max_starts"`
	Starts int `json:"starts"`
	Unused int `json:"unused"`
}

type flightReplay struct {
	Policy string `json:"policy"`
	Starts int    `json:"observed_starts"`
	Result string `json:"result"`
}

// Replay only an observed prefix. If the alternate policy needs another
// agent's answer, the outcome is unknown even when today's router could
// offer another plan.
func replayFlight(steps []flightStep, limit int, retry bool) flightReplay {
	replay := flightReplay{Policy: fmt.Sprintf("limit %d", limit)}
	if !retry {
		replay.Policy = "no retry"
	}
	for _, s := range steps {
		d := s.Decision
		if !retry && s.Via == "retry" {
			replay.Result = "retry-disabled"
			return replay
		}
		if d.Autopilot.Launched {
			replay.Starts++
		}
		replay.Result = d.Reason
		if d.Verdict != "still-failing" || d.Reason == "interrupted" {
			return replay
		}
		if replay.Starts >= limit {
			replay.Result = "budget-exhausted"
			return replay
		}
		// pilotNext checks the cap first and then forbids a second
		// retry, even if a larger budget would have room for one.
		if s.Via == "retry" {
			replay.Result = "retry-exhausted"
			return replay
		}
		switch d.Reason {
		case "retry":
			if !retry {
				replay.Result = "retry-disabled"
				return replay
			}
			replay.Result = "unknown"
		case "independent", "budget-exhausted":
			replay.Result = "unknown"
		default:
			return replay
		}
	}
	return replay
}

func flightCompare(ctx context.Context, root string, a, b runrec.Record, w io.Writer) (worktree.Overlap, error) {
	if !a.AdaptiveSolo() || !b.AdaptiveSolo() || a.Adaptive.Autopilot == nil || b.Adaptive.Autopilot == nil || a.Task == "" || a.Task != b.Task || b.Previous != a.ID || a.Worktree == "" || b.Worktree == "" || a.Patch == "" || b.Patch == "" {
		return worktree.Overlap{}, errors.New("comparison needs two consecutive retained Autopilot patches")
	}
	left := &raceSide{Side: "previous", Run: a.ID, Branch: a.Worktree, rec: a}
	right := &raceSide{Side: "selected", Run: b.ID, Branch: b.Worktree, rec: b}
	return compareRetained(ctx, root, left, right, w)
}

func buildFlight(ctx context.Context, root string, records []runrec.Record) (flightReport, error) {
	if len(records) == 0 {
		return flightReport{}, errors.New("empty task history")
	}
	f := flightReport{Schema: "afk-flight/1", Task: records[0].Task}
	for i, r := range records {
		if r.Race != nil {
			return flightReport{}, errors.New("use afk race review for race pairs")
		}
		s := flightStep{taskTurn: savedTurn(r), Evidence: r.Evidence, Checkpoint: checkpointAvailable(r), Started: r.StartedAt, Seconds: r.DurationS, Files: r.FilesChanged, Context: r.Context}
		d := s.Decision
		if i == 0 && d != nil {
			f.Budget = &flightBudget{Max: d.Autopilot.MaxStarts}
		}
		if (d != nil) != (f.Budget != nil) {
			return flightReport{}, errors.New("inconsistent task kind")
		}
		if d != nil {
			b := f.Budget
			if b.Max < 1 || b.Max > 3 || d.Autopilot.MaxStarts != b.Max || i >= b.Max ||
				(i == 0 && s.Via != "start") || (i > 0 && (s.Via != "independent" && s.Via != "retry" || f.Steps[i-1].Decision.Reason != s.Via || f.Steps[i-1].Decision.Verdict != "still-failing")) {
				return flightReport{}, errors.New("inconsistent Autopilot attempt history")
			}
			if d.Autopilot.Launched {
				b.Starts++
			}
			if i > 0 {
				s.Comparison = "unavailable"
				if o, err := flightCompare(ctx, root, records[i-1], r, nil); err == nil {
					s.Comparison = "previous"
					s.Overlap = &o
				}
			}
		}
		f.Steps = append(f.Steps, s)
	}
	if b := f.Budget; b != nil {
		b.Unused = b.Max - b.Starts
		for limit := 1; limit <= 3; limit++ {
			f.Replay = append(f.Replay, replayFlight(f.Steps, limit, true))
		}
		f.Replay = append(f.Replay, replayFlight(f.Steps, b.Max, false))
	}
	return f, nil
}

func flightLabel(reason string) string {
	switch reason {
	case "still-failing":
		return "check still fails"
	case "improved":
		return "verified improvement"
	case "independent":
		return "try another vendor"
	case "retry":
		return "retry the starter"
	case "budget-exhausted":
		return "stop at start limit"
	case "retry-disabled":
		return "stop before retry"
	case "unknown":
		return "unknown (no recorded result)"
	case "consensus-skip":
		return "stop on consensus history"
	default:
		return strings.ReplaceAll(reason, "-", " ")
	}
}

func (f flightReport) show(w io.Writer) error {
	var out strings.Builder
	fmt.Fprintln(&out, "Flight Recorder ·", f.Task)
	if b := f.Budget; b != nil {
		meter := strings.Repeat("■", b.Starts) + strings.Repeat("□", b.Unused)
		fmt.Fprintf(&out, "Autopilot  %s  %d/%d starts · %d unused through this run\n", meter, b.Starts, b.Max, b.Unused)
	}
	for i, s := range f.Steps {
		fmt.Fprintf(&out, "\n● %02d  %s · %s · %s\n", i+1, s.Via, strings.TrimSpace(s.CLI+" "+s.Model), s.Run)
		fmt.Fprintf(&out, "│    %s · CLI %s · %ds", s.Started, s.Status, s.Seconds)
		if s.Files != nil {
			fmt.Fprintf(&out, " · files changed %d", *s.Files)
		}
		fmt.Fprintln(&out)
		if s.Evidence != nil {
			fmt.Fprintln(&out, "│    Reported activity ·", s.Evidence.Summary(s.Files))
		}
		if s.Checkpoint {
			fmt.Fprintln(&out, "│    Resume from here · afk resume", s.Run)
		}
		if c := s.Context; c != nil {
			cx := &session.Context{Used: c.Used}
			if c.Window != nil {
				cx.Window = *c.Window
			}
			fmt.Fprint(&out, "│    ", tui.ContextText(cx))
			if c.Compactions > 0 {
				fmt.Fprintf(&out, " · %d compactions in session", c.Compactions)
			}
			fmt.Fprintln(&out)
		} else {
			fmt.Fprintln(&out, "│    context unknown")
		}
		if d := s.Decision; d != nil {
			step := d.Autopilot
			if !step.Launched {
				fmt.Fprintln(&out, "│    agent did not start")
			}
			if len(step.Before) > 0 || len(step.After) > 0 {
				fmt.Fprintf(&out, "│    check exits · base %v → patch %v\n", step.Before, step.After)
			}
			result := flightLabel(d.Verdict)
			if d.Verdict != d.Reason {
				result += " → " + flightLabel(d.Reason)
			}
			fmt.Fprintln(&out, "│    "+result)
			if d.Consensus != nil {
				fmt.Fprintln(&out, "│    "+consensusLine(*d.Consensus))
			}
		}
		if o := s.Overlap; o != nil {
			fmt.Fprintf(&out, "│    paths vs previous · %d same · %d different · %d prior only · %d new only\n", o.Equal, o.Different, o.OnlyA, o.OnlyB)
		} else if s.Comparison != "" {
			fmt.Fprintln(&out, "│    patch comparison unavailable · missing or changed worktree")
		}
	}
	if f.Budget != nil {
		fmt.Fprintln(&out, "\nPolicy replay · recorded attempts only")
		for _, r := range f.Replay {
			fmt.Fprintf(&out, "  %-9s  starts %d · %s\n", r.Policy, r.Starts, flightLabel(r.Result))
		}
		last := f.Steps[len(f.Steps)-1]
		if last.Decision.Verdict == "improved" {
			fmt.Fprintln(&out, "\nReview patch · afk runs diff", last.Run)
		}
		if last.Overlap != nil {
			fmt.Fprintln(&out, "\nCompare · afk runs flight", last.Run, "--diff")
		}
	}
	_, err := io.WriteString(w, tui.CleanOutput(out.String()))
	return err
}

func flightCmd(args []string, out, errs io.Writer) int {
	id, mode := "", ""
	for _, arg := range args {
		switch {
		case (arg == "--help" || arg == "-h") && len(args) == 1:
			fmt.Fprintln(out, flightUsage)
			return 0
		case mode == "" && (arg == "--json" || arg == "--diff"):
			mode = arg
		case id == "" && arg != "" && !strings.HasPrefix(arg, "-"):
			id = arg
		default:
			fmt.Fprintln(errs, flightUsage)
			return 2
		}
	}
	if id == "" {
		fmt.Fprintln(errs, flightUsage)
		return 2
	}
	dir, err := runrec.Dir()
	var records []runrec.Record
	if err == nil {
		records, err = taskRecords(dir, id)
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		root := worktreeRoot()
		if mode == "--diff" {
			n := len(records)
			if n < 2 {
				err = errors.New("no previous patch")
			} else {
				err = pageOut(out, func(w io.Writer) error {
					_, e := flightCompare(ctx, root, records[n-2], records[n-1], w)
					return e
				})
			}
		} else {
			var report flightReport
			report, err = buildFlight(ctx, root, records)
			if err == nil {
				if mode == "--json" {
					err = json.NewEncoder(out).Encode(report)
				} else {
					err = pageOut(out, report.show)
				}
			}
		}
	}
	if err != nil {
		fmt.Fprintln(errs, "afk runs flight:", err)
		return 1
	}
	return 0
}
