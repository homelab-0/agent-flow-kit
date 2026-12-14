package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// Resolve one slot at a time. No second login is required for the first
// attempt. A named challenger is a constraint, never a suggestion.
func (rc *racer) adaptiveOptions(ctx context.Context, f engine.RouteFlags, o raceOpts, first *raceSide) []engine.Route {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f.OwnSignIn = true
	slot := 0
	if first != nil {
		slot = 1
		f.Pools = &engine.PoolLimits{Avoid: []string{router.RunPlan(first.Route)}}
	}
	if len(o.Harnesses) > slot {
		f.Harness = o.Harnesses[slot]
	}
	ex, err := rc.c.Explain(ctx, f, o.Prompt)
	if err != nil {
		return nil
	}
	// The winning route accounts for shared plan headroom. Per-CLI
	// scores alone can put a full plan back on top. Keep the winner
	// first and filter every alternative before considering history.
	rows := []engine.Route{ex.Choice}
	if f.Harness != "" {
		if ex.Choice.Harness != f.Harness {
			return nil
		}
	} else {
		rows = append(rows, ex.ByHarness...)
	}
	// Explain can include a full plan for diagnostic purposes, even as
	// its winner when everything is busy. Don't offer an unusable slot.
	settings, err := rc.c.LoadSettings(rc.repo)
	if err != nil {
		return nil
	}
	blocked, err := rc.c.SharedPlanBlocks(settings)
	if err != nil {
		return nil
	}
	var options []engine.Route
	seen := map[string]bool{}
	for _, r := range rows {
		if !nativePlan(r) || blocked[router.RunPlan(r)] != "" {
			continue
		}
		if first != nil && (r.Harness == first.Route.Harness || makerOf(r) == makerOf(first.Route) || router.RunPlan(r) == router.RunPlan(first.Route)) {
			continue
		}
		if !seen[r.Harness] {
			options = append(options, r)
			seen[r.Harness] = true
		}
	}
	return options
}

func (rc *racer) prepareAdaptive(ctx context.Context, r engine.Route) (*raceSide, error) {
	if rc.runs == "" {
		return nil, errors.New("adaptive review needs saved run records")
	}
	id, err := runrec.Reserve(rc.runs)
	if err != nil {
		return nil, errors.New("cannot reserve a run record")
	}
	t, err := worktree.Create(ctx, rc.root, rc.repo, id, "race")
	if err != nil {
		_ = os.Remove(filepath.Join(rc.runs, id+".json"))
		return nil, errors.New("cannot create a worktree, check that this directory exists in a committed Git checkout")
	}
	return &raceSide{Run: id, Route: r, tree: &t, blind: true, record: true}, nil
}

func approveChallenger(ctx context.Context, in *bufio.Reader, out io.Writer) bool {
	fmt.Fprint(out, "The patch failed both checks. Start one other agent on a different plan? Type yes to continue [no] ")
	defer fmt.Fprintln(out)
	answer := make(chan bool, 1)
	go func() {
		line, err := in.ReadString('\n')
		answer <- err == nil && strings.EqualFold(strings.TrimSpace(line), "yes")
	}()
	select {
	case <-ctx.Done():
		return false
	case ok := <-answer:
		return ok
	}
}

// A single result is a run, never a one-sided ballot. Deliberately omit
// the prompt, agent, diagnostic output, filenames and check command.
type adaptiveRun struct {
	Schema    string            `json:"schema"`
	Run       string            `json:"run"`
	Launched  bool              `json:"launched"`
	OK        bool              `json:"ok"`
	Files     int               `json:"files"`
	Verdict   string            `json:"verdict"`
	Evidence  bool              `json:"evidence_saved"`
	Reason    string            `json:"reason"`
	Consensus *runrec.Consensus `json:"consensus,omitempty"`
}

func (rc *racer) adaptive(ctx context.Context, o raceOpts, f engine.RouteFlags, in *bufio.Reader, ask bool, stdout, stderr io.Writer) (*race, int) {
	fail := func(err error) (*race, int) {
		fmt.Fprintln(stderr, "afk race:", err)
		if ctx.Err() != nil {
			return nil, 130
		}
		return nil, 1
	}
	starts := rc.adaptiveOptions(ctx, f, o, nil)
	if len(starts) == 0 {
		return fail(errors.New("no eligible native plan for the first attempt, check afk status"))
	}
	pick := starts[0]
	if o.Preview {
		history, err := rc.history(o.Check, pick)
		if err != nil {
			return fail(errors.New("cannot read consensus history"))
		}
		choices := rc.adaptiveOptions(ctx, f, o, &raceSide{Route: pick})
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return nil, previewConsensus(history, choices, o.JSON, stdout, stderr)
	}
	var decision *runrec.Consensus
	first, err := rc.prepareAdaptive(ctx, pick)
	if err != nil {
		return fail(err)
	}
	fmt.Fprintln(stderr, "Adaptive race. Starting one plan. Edits may use auto in isolated worktrees. Ctrl+C stops the race.")
	rc.runSide(ctx, o, first)
	judgePatch(ctx, o, first)
	// Save before asking. An interrupted prompt or a failed second setup
	// must leave a usable standalone run.
	if _, err = runrec.Write(rc.runs, first.rec); err != nil {
		return fail(errors.New("could not save the first run, inspect afk worktrees"))
	}
	stop := func(reason, message string) (*race, int) {
		code := raceExit(&race{adaptive: true, Sides: []*raceSide{first}})
		if ctx.Err() != nil {
			reason, message, code = "interrupted", "Interrupted.", 130
		}
		if !rc.refreshFirst(first) {
			return fail(errors.New("first run record changed, inspect afk worktrees"))
		}
		first.rec.Adaptive = &runrec.Adaptive{Verdict: first.verdict, Reason: reason, Consensus: decision}
		if _, err := runrec.Write(rc.runs, first.rec); err != nil {
			return fail(errors.New("cannot save the adaptive result, inspect afk worktrees"))
		}
		if o.JSON {
			result := adaptiveRun{Schema: "afk-adaptive-run/1", Run: first.Run, Launched: first.launched, OK: first.OK, Files: len(first.Files), Verdict: first.verdict, Evidence: first.rec.Proof != nil, Reason: reason, Consensus: decision}
			if c := printJSON(stdout, stderr, result); c != 0 {
				return nil, c
			}
		} else {
			fmt.Fprintf(stdout, "Run %s  %s  %s\n%s No second agent started.\n", first.Run, files(len(first.Files)), first.verdict, message)
			if first.rec.Proof != nil {
				fmt.Fprintln(stdout, "Verification saved.")
			}
			if first.Branch != "" {
				fmt.Fprintf(stdout, "Inspect with afk runs diff %s. Recheck before applying with afk runs prove %s --check \"<command>\" --apply.\n", first.Run, first.Run)
			}
		}
		return nil, code
	}
	switch {
	case ctx.Err() != nil || !first.launched || !first.OK:
		return stop("agent-failed", "The first agent did not finish successfully. Check afk status and plan limits.")
	case first.verdict == "improved" || first.verdict == "already-passing":
		return stop("passed", "The patch passed both checks.")
	case first.verdict != "still-failing" && first.verdict != "regressed":
		return stop("unverified", "No repeatable patch failure.")
	case !o.Consensus && !o.AllowSecond && !ask:
		return stop("approval-required", "A challenger requires explicit approval.")
	}
	options := rc.adaptiveOptions(ctx, f, o, first)
	var next engine.Route
	if o.Consensus {
		history, err := rc.history(o.Check, pick)
		if err != nil {
			return stop("unavailable", "Cannot read consensus history.")
		}
		selected, d := history.choose(options, first.verdict)
		decision = &d
		next = selected
		if !o.JSON {
			fmt.Fprintln(stdout, consensusLine(d))
		}
		if d.Basis == "skip" {
			return stop("consensus-skip", "No challenger cleared the history check.")
		}
		if !o.AllowSecond && !ask && len(options) > 0 {
			return stop("approval-required", "A challenger requires explicit approval.")
		}
	} else if len(options) > 0 {
		next = options[0]
	}
	if next.Harness == "" {
		return stop("no-challenger", "No eligible challenger on a different plan.")
	}
	if (!o.AllowSecond && !approveChallenger(ctx, in, stdout)) || ctx.Err() != nil {
		return stop("declined", "Challenger declined.")
	}
	// Assign letters independently of launch order, including when both
	// harnesses were explicitly pinned.
	order := [2]engine.Route{pick, next}
	if err := shuffleRace(&order); err != nil {
		return stop("unavailable", "Could not assign blind labels.")
	}
	second, err := rc.prepareAdaptive(ctx, next)
	if err != nil {
		return stop("unavailable", "Cannot prepare the second worktree or run record.")
	}
	a, b := first.tree, second.tree
	if a.Base != b.Base || a.Repo != b.Repo || a.Sub != b.Sub || !rc.unchanged(ctx, first) || !rc.refreshFirst(first) || ctx.Err() != nil {
		rc.abandon(&race{Sides: []*raceSide{second}})
		return stop("changed", "The checkout or first candidate could not be verified again.")
	}
	fmt.Fprintln(stderr, "Starting one challenger from the same commit.")
	rc.runSide(ctx, o, second)
	if !second.launched {
		// Retain a diagnostic record for denied admission without creating
		// a ballot for an agent that never ran.
		if _, err = runrec.Write(rc.runs, second.rec); err != nil {
			return fail(errors.New("could not save the denied attempt, inspect afk worktrees"))
		}
		return stop("not-started", "The challenger could not launch. Check afk status and plan limits.")
	}
	judgePatch(ctx, o, second)
	rs := &race{adaptive: true, consensus: decision, Sides: []*raceSide{first, second}}
	if order[0].Harness != pick.Harness {
		rs.Sides[0], rs.Sides[1] = second, first
	}
	rs.Sides[0].Side, rs.Sides[1].Side = "a", "b"
	rs.ID = rs.Sides[0].Run
	if err := rc.saveAdaptivePair(rs, first, second); err != nil {
		return fail(err)
	}
	return rs, 0
}

func (rc *racer) unchanged(ctx context.Context, first *raceSide) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c, err := blindCandidate(ctx, rc.root, first)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// Keep ratings and proof edits made while waiting for approval or a challenger.
func (rc *racer) refreshFirst(first *raceSide) bool {
	rec, err := runrec.Get(rc.runs, first.Run)
	if err != nil || rec.Where != "race" || rec.Race != nil || rec.Adaptive != nil ||
		rec.Patch != first.rec.Patch || rec.Base != first.rec.Base || rec.StartedAt != first.rec.StartedAt ||
		rec.Dir != first.rec.Dir || rec.Worktree != first.rec.Worktree {
		return false
	}
	first.rec = rec
	return true
}

func (rc *racer) saveAdaptivePair(rs *race, first, second *raceSide) error {
	if !rc.refreshFirst(first) {
		_, _ = runrec.Write(rc.runs, second.rec)
		return errors.New("first run changed, cannot link candidates. Inspect afk worktrees")
	}
	// Publish the link on the existing first record last. If it fails,
	// return the second run to standalone status as well.
	rs.link(second)
	if _, err := runrec.Write(rc.runs, second.rec); err == nil {
		rs.link(first)
		if _, err = runrec.Write(rc.runs, first.rec); err == nil {
			return nil
		}
		second.rec.Race = nil
		_, _ = runrec.Write(rc.runs, second.rec)
	}
	return errors.New("could not save the blind comparison, inspect afk worktrees")
}
