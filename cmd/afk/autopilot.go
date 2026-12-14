package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const pilotUsage = `afk autopilot --check "command" [--max-starts 1|2|3] [options] "fix this bug"

Verify a failure twice on the committed base before starting any agent.
Only a repeatable improvement succeeds. AFK never applies the changes.
The check runs with your privileges. Use trusted code and a focused test.

  --max-starts N       authorize up to N native plan starts (default 1)
  --preview            forecast the path if each attempt fails, no checks or starts
  --harness CLI        choose the starter only
  --check-timeout 10m  limit each check (up to 1h)
  --task KIND          route as for afk --task
  --mode MODE          race permissions (default edits, may use auto)
  --learn              save individual verification evidence
  --json               emit one receipt

After a repeatable failure AFK prefers an independent vendor. When no
unused vendor is eligible it can retry the starter once from scratch.
A consensus skip stops the task. All patches stay available for review.
`

func pilotQuestions(in io.Reader, out io.Writer) ([]string, bool) {
	r := bufio.NewReader(in)
	ask := func(label string) string {
		fmt.Fprint(out, label+" ")
		v, err := r.ReadString('\n')
		if err != nil {
			return ""
		}
		return strings.TrimSpace(v)
	}
	fmt.Fprintln(out, "AFK Autopilot · trusted checks run with your privileges on committed code and candidate patches.")
	prompt := ask("Task (empty cancels)")
	if prompt == "" {
		return nil, false
	}
	check := ask("Check that reproduces the failure")
	if check == "" {
		return nil, false
	}
	limit := ask("Maximum agent starts (1, 2 or 3) [1]")
	if limit == "" {
		limit = "1"
	}
	if limit != "1" && limit != "2" && limit != "3" {
		return nil, false
	}
	fmt.Fprintf(out, "Up to %s native starts. Agents may use auto in worktrees. No automatic apply.\n", limit)
	if ask("Type yes to run [no]") != "yes" {
		return nil, false
	}
	return []string{"--max-starts", limit, "--check", check, "--", prompt}, true
}

func autopilotCmd(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, pilotUsage)
		return 0
	}
	if len(args) == 0 && isTerminal(stdin) && isTerminal(stdout) {
		var ok bool
		if args, ok = pilotQuestions(stdin, stdout); !ok {
			fmt.Fprintln(stdout, "Canceled.")
			return 0
		}
	}
	o, err := parseAttempts(args, true)
	if err != nil {
		fmt.Fprintln(stderr, "afk autopilot:", err)
		return 2
	}
	runs, err := runrec.Dir()
	if err != nil {
		fmt.Fprintln(stderr, "afk autopilot: cannot locate run records")
		return 1
	}
	c := core.New()
	rc := &racer{c: c, repo: c.Cwd, root: worktreeRoot(), runs: runs}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	return rc.autopilot(ctx, o, stdout, stderr)
}

type pilotRoute struct {
	route  engine.Route
	action string
}

type pilotAttempt struct {
	Run       string            `json:"run,omitempty"`
	CLI       string            `json:"cli"`
	Model     string            `json:"model"`
	Action    string            `json:"action"`
	Launched  bool              `json:"launched"`
	Verdict   string            `json:"verdict,omitempty"`
	Reason    string            `json:"reason"`
	Consensus *runrec.Consensus `json:"consensus,omitempty"`
	Evidence  bool              `json:"evidence_saved,omitempty"`
}

type pilotReceipt struct {
	Schema   string         `json:"schema"`
	Preview  bool           `json:"preview"`
	Limit    int            `json:"max_starts"`
	Starts   int            `json:"starts"`
	Baseline string         `json:"baseline"`
	Reason   string         `json:"reason"`
	Attempts []pilotAttempt `json:"attempts"`
	Verified string         `json:"verified_run,omitempty"`
}

func (r pilotReceipt) show(out io.Writer) {
	fmt.Fprintf(out, "Autopilot · baseline %s · %d/%d starts\n", r.Baseline, r.Starts, r.Limit)
	if r.Preview {
		fmt.Fprintln(out, "Forecast if every patch still fails. No checks or agents started.")
	}
	for i, a := range r.Attempts {
		fmt.Fprintf(out, "  %d  %s  %s  %s  %s  → %s\n", i+1, a.Action, tui.CleanOutput(a.CLI+" "+a.Model), a.Run, a.Verdict, a.Reason)
		if a.Consensus != nil {
			fmt.Fprintln(out, "     "+consensusLine(*a.Consensus))
		}
	}
	fmt.Fprintf(out, "Stop · %s. No changes applied.\n", r.Reason)
	if !r.Preview {
		switch r.Reason {
		case "already-passing":
			fmt.Fprintln(out, "The committed base already passed twice. Choose a check that reproduces the bug.")
		case "unstable", "baseline-changed", "inconclusive", "unavailable":
			fmt.Fprintln(out, "The check was unavailable or inconsistent. Verify it outside AFK before retrying.")
		case "check-modified-files":
			fmt.Fprintln(out, "The check changed files. Send its output to a temporary directory.")
		case "duplicate-patch":
			fmt.Fprintln(out, "An earlier attempt already failed with this exact patch. Review the check or change the task.")
		case "no-starter", "not-started", "no-eligible-plan":
			fmt.Fprintln(out, "Check native sign-ins and shared plan limits with afk status.")
		case "retry-exhausted":
			fmt.Fprintln(out, "No unused vendor was available and the starter already retried once.")
		case "save-failed", "setup-failed", "changed", "checkout-changed":
			fmt.Fprintln(out, "Inspect afk worktrees and the original checkout before continuing.")
		}
	}
	if r.Verified != "" {
		fmt.Fprintf(out, "Review with afk runs diff %s. Recheck and apply with afk runs prove %s --check \"<command>\" --apply.\n", r.Verified, r.Verified)
	}
	if !r.Preview && len(r.Attempts) > 0 && r.Reason != "save-failed" {
		fmt.Fprintln(out, "Flight Recorder · afk runs flight", r.Attempts[len(r.Attempts)-1].Run)
	}
}

// Never ask a CLI to diagnose an uncertain check. A baseline which
// already passes is not evidence that the requested bug has been fixed.
func pilotBaseline(ctx context.Context, t worktree.Tree, o raceOpts) (int, string) {
	exit := -1
	for range 2 {
		var sample checkSample
		changed, err := worktree.Baseline(ctx, t, func(dir string) error {
			var e error
			sample, e = sampleCheck(ctx, dir, o.Check, o.CheckTimeout)
			return e
		})
		switch {
		case err != nil:
			return -1, "unavailable"
		case changed:
			return -1, "check-modified-files"
		case exit != -1 && sample.Exit != exit:
			return -1, "unstable"
		}
		exit = sample.Exit
	}
	if exit == 0 {
		return exit, "already-passing"
	}
	return exit, "failing"
}

// Recompute availability between attempts. A known ineffective challenger
// is a reason to stop, not permission to spend its slot on a retry.
func (rc *racer) pilotNext(ctx context.Context, o raceOpts, f engine.RouteFlags, used []pilotRoute) (pilotRoute, *runrec.Consensus, string) {
	if len(used) >= o.MaxStarts {
		return pilotRoute{}, nil, "budget-exhausted"
	}
	if len(used) == 0 {
		rows := rc.adaptiveOptions(ctx, f, o, nil)
		if len(rows) == 0 {
			return pilotRoute{}, nil, "no-starter"
		}
		return pilotRoute{rows[0], "start"}, nil, "start"
	}
	first := used[0].route
	if used[len(used)-1].action == "retry" {
		return pilotRoute{}, nil, "retry-exhausted"
	}
	options := rc.adaptiveOptions(ctx, f, o, &raceSide{Route: first})
	var fresh []engine.Route
next:
	for _, r := range options {
		for _, prev := range used {
			if r.Harness == prev.route.Harness || makerOf(r) == makerOf(prev.route) || router.RunPlan(r) == router.RunPlan(prev.route) {
				continue next
			}
		}
		fresh = append(fresh, r)
	}
	history, err := rc.history(o.Check, first)
	if err != nil {
		return pilotRoute{}, nil, "history-unavailable"
	}
	pick, d := history.choose(fresh, "still-failing")
	if d.Basis == "skip" {
		return pilotRoute{}, &d, "consensus-skip"
	}
	if pick.Harness != "" {
		return pilotRoute{pick, "independent"}, &d, "independent"
	}
	o.Harnesses = []string{first.Harness}
	for _, r := range rc.adaptiveOptions(ctx, f, o, nil) {
		if r.Model == first.Model && router.RunPlan(r) == router.RunPlan(first) {
			return pilotRoute{r, "retry"}, nil, "retry"
		}
	}
	return pilotRoute{}, nil, "no-eligible-plan"
}

func (rc *racer) autopilot(ctx context.Context, o raceOpts, out, errs io.Writer) int {
	receipt := pilotReceipt{Schema: "afk-autopilot/1", Limit: o.MaxStarts, Preview: o.Preview, Baseline: "unchecked", Attempts: []pilotAttempt{}}
	finish := func(reason string, code int) int {
		if ctx.Err() != nil {
			reason, code = "interrupted", 130
			receipt.Verified = ""
		}
		receipt.Reason = reason
		if o.JSON {
			if c := printJSON(out, errs, receipt); c != 0 {
				return c
			}
		} else {
			receipt.show(out)
		}
		return code
	}
	if o.MaxStarts < 1 || o.MaxStarts > 3 || !o.Blind || o.Check == "" {
		return finish("invalid-options", 2)
	}
	f := engine.RouteFlags{Repo: rc.repo, Perm: o.Mode, PermIsDefault: !o.ModeGiven, Task: o.Task, NotYourPin: true}
	var used []pilotRoute
	var prior []*raceSide
	var base worktree.Tree
	baseline := -1
	var side *raceSide
	if !o.Preview {
		var err error
		side, err = rc.prepareAdaptive(ctx, engine.Route{})
		if err != nil {
			fmt.Fprintln(errs, "afk autopilot:", err)
			return finish("setup-failed", 1)
		}
		// Never discard a started worktree. Only an unused setup lives here.
		defer func() {
			if side != nil {
				rc.abandon(&race{Sides: []*raceSide{side}})
			}
		}()
		base = *side.tree
		if !o.JSON {
			fmt.Fprintln(errs, "Checking the committed baseline twice. Edits may use auto in isolated worktrees.")
		}
		baseline, receipt.Baseline = pilotBaseline(ctx, base, o)
		if receipt.Baseline != "failing" {
			return finish(receipt.Baseline, 1)
		}
	}
	next, _, reason := rc.pilotNext(ctx, o, f, used)
	for next.action != "" && ctx.Err() == nil {
		used = append(used, next)
		a := pilotAttempt{Action: next.action, CLI: next.route.Harness, Model: next.route.Model}
		if o.Preview {
			next, a.Consensus, a.Reason = rc.pilotNext(ctx, o, f, used)
			receipt.Attempts = append(receipt.Attempts, a)
			reason = a.Reason
			continue
		}
		if side == nil {
			var err error
			side, err = rc.prepareAdaptive(ctx, next.route)
			if err != nil {
				return finish("setup-failed", 1)
			}
		}
		s := side
		s.Route = next.route
		if s.tree.Base != base.Base || s.tree.Repo != base.Repo || s.tree.Sub != base.Sub {
			return finish("checkout-changed", 1)
		}
		if !o.JSON {
			fmt.Fprintf(errs, "Attempt %d/%d · %s · %s\n", len(used), o.MaxStarts, next.action, tui.CleanOutput(a.CLI))
		}
		attempt := o
		if a.Action == "retry" {
			attempt.Prompt += "\n\nAFK retry: the prior patch failed verification twice. Start fresh, reconsider the root cause and use a different approach."
		}
		admitted, changed := false, false
		s.beforeStart = func(ctx context.Context) error {
			if admitted || receipt.Starts >= o.MaxStarts || ctx.Err() != nil {
				return errors.New("autopilot start denied")
			}
			for _, old := range prior {
				rec, err := runrec.Get(rc.runs, old.Run)
				if err != nil || !rec.AdaptiveSolo() || rec.Adaptive.Autopilot == nil ||
					rec.Task != base.Run || rec.Previous != old.rec.Previous || rec.Base != base.Base ||
					rec.Patch != old.rec.Patch || !rc.unchanged(ctx, old) {
					changed = true
					return errors.New("previous patch changed")
				}
			}
			if err := worktree.CheckStart(ctx, *s.tree); err != nil {
				changed = true
				return err
			}
			admitted = true
			return nil
		}
		side = nil
		rc.runSide(ctx, attempt, s)
		if s.launched {
			receipt.Starts++
		}
		a.Launched, a.Run = s.launched, s.Run
		s.rec.Task = base.Run
		if len(prior) > 0 {
			s.rec.Previous = prior[len(prior)-1].Run
		}
		step := &runrec.PilotStep{Action: a.Action, MaxStarts: o.MaxStarts, Launched: s.launched}
		a.Verdict = pilotVerdict(ctx, s, o, baseline, changed, prior, step)
		reason = a.Verdict
		next = pilotRoute{}
		if ctx.Err() != nil {
			reason = "interrupted"
		} else if a.Verdict == "still-failing" {
			next, a.Consensus, reason = rc.pilotNext(ctx, o, f, used)
		}
		a.Reason = reason
		s.rec.Adaptive = &runrec.Adaptive{Verdict: a.Verdict, Reason: reason, Consensus: a.Consensus, Autopilot: step}
		if _, err := runrec.Write(rc.runs, s.rec); err != nil {
			a.Reason = "save-failed"
			receipt.Attempts = append(receipt.Attempts, a)
			return finish("save-failed", 1)
		}
		a.Evidence = s.rec.Proof != nil
		receipt.Attempts = append(receipt.Attempts, a)
		if !o.JSON && next.action != "" {
			fmt.Fprintf(errs, "Both checks failed. Next action · %s\n", next.action)
		}
		if a.Verdict == "improved" {
			receipt.Verified = s.Run
			return finish("improved", 0)
		}
		prior = append(prior, s)
	}
	if o.Preview && len(used) > 0 && reason != "history-unavailable" {
		return finish(reason, 0)
	}
	return finish(reason, 1)
}

func pilotVerdict(ctx context.Context, s *raceSide, o raceOpts, baseline int, changed bool, prior []*raceSide, step *runrec.PilotStep) string {
	switch {
	case changed:
		return "changed"
	case !s.launched:
		return "not-started"
	case !s.OK:
		return "agent-failed"
	case s.tree == nil:
		return "no-patch"
	case s.rec.Patch == "":
		return "unavailable"
	case slices.ContainsFunc(prior, func(old *raceSide) bool { return old.rec.Patch == s.rec.Patch }):
		// Don't let a flaky check turn the exact same failed bytes
		// into a verified fix on a later attempt.
		return "duplicate-patch"
	}
	r := compareRun(ctx, *s.tree, o.Check, o.CheckTimeout, 2, false, false, io.Discard)
	if r.Problem != "" || r.Patch != s.rec.Patch {
		return "inconclusive"
	}
	for _, sample := range r.Before {
		step.Before = append(step.Before, sample.Exit)
	}
	for _, sample := range r.After {
		step.After = append(step.After, sample.Exit)
	}
	if r.Verdict == "unstable" || r.Verdict == "check-modified-files" {
		return r.Verdict
	}
	if len(r.Before) != 2 || r.Before[0].Exit != baseline || r.Before[1].Exit != baseline {
		return "baseline-changed"
	}
	if o.Learn && r.Verdict == "improved" {
		s.rec.Proof = r.proof(s.tree.Repo)
		if !core.ValidProof(s.rec) {
			s.rec.Proof = nil
		}
	}
	return r.Verdict
}
