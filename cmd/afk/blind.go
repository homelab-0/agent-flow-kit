package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// Assign letters before either launch. Argument order and completion
// order must not determine which patch is A.
func shuffleRace(sides *[2]engine.Route) error {
	for _, r := range sides {
		if !nativePlan(r) {
			return errors.New("blind competition requires two native subscription plans")
		}
	}
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	if b[0]&1 == 1 {
		sides[0], sides[1] = sides[1], sides[0]
	}
	return nil
}

func nativePlan(r engine.Route) bool {
	pool := router.RunPlan(r)
	return pool != "" && pool == router.OwnPlan(r.Harness) && !r.IsGateway() && !r.IsLocal() && r.PoolQuotaSource != router.SourceAPIKey && !r.ExtraUsage
}

func blindPlan(pick engine.Route) func(context.Context, engine.Route) error {
	return func(_ context.Context, r engine.Route) error {
		if r.Harness != pick.Harness || r.Model != pick.Model || !nativePlan(r) {
			return errors.New("blind race route changed or left its subscription")
		}
		return nil
	}
}

// Both CLIs have finished. Each check gets its own disposable snapshot,
// independent of both retained patches and the other side's check.
func judgePatch(ctx context.Context, o raceOpts, s *raceSide) {
	s.verdict = "no-patch"
	if s.tree == nil {
		return
	}
	s.verdict = "unavailable"
	if s.rec.Patch == "" {
		return
	}
	s.verdict = "unchecked"
	if o.Check == "" {
		return
	}
	s.verdict = "inconclusive"
	if ctx.Err() != nil {
		return
	}
	r := compareRun(ctx, *s.tree, o.Check, o.CheckTimeout, 2, false, false, io.Discard)
	if r.Patch != s.rec.Patch || r.Problem != "" {
		return
	}
	s.verdict = r.Verdict
	if o.Learn && s.OK {
		s.rec.Proof = r.proof(s.tree.Repo)
		switch r.Verdict {
		case "improved", "regressed", "already-passing", "still-failing":
			trial := *s.rec.Proof
			trial.Checkout = trialScope(filepath.Join(s.tree.Repo, s.tree.Sub))
			s.trial = &trial
		}
		if !core.ValidProof(s.rec) {
			s.rec.Proof = nil
		}
	}
}

// An allowlist keeps new fields on a raceSide out of blind output.
// Even file names, errors, check logs and timing can identify the agent.
type blindSide struct {
	Side     string `json:"side"`
	OK       bool   `json:"ok"`
	Files    int    `json:"files"`
	Verdict  string `json:"verdict"`
	Evidence bool   `json:"evidence_saved"`
}
type blindBallot struct {
	Schema    string            `json:"schema"`
	Race      string            `json:"race"`
	Sides     []blindSide       `json:"sides"`
	Consensus *runrec.Consensus `json:"consensus,omitempty"`
}

func ballot(rs *race) blindBallot {
	b := blindBallot{Schema: "afk-blind-race/1", Race: rs.ID}
	if len(rs.Sides) > 0 && rs.Sides[0].rec.Race != nil {
		b.Consensus = rs.Sides[0].rec.Race.Consensus
	}
	for _, s := range rs.Sides {
		count := len(s.Files)
		if s.rec.FilesChanged != nil {
			count = *s.rec.FilesChanged
		}
		b.Sides = append(b.Sides, blindSide{Side: s.Side, OK: s.rec.Exit == 0, Files: count, Verdict: s.verdict, Evidence: s.rec.Proof != nil})
	}
	return b
}

func showBallot(w io.Writer, rs *race) {
	fmt.Fprintln(w, "Race", rs.ID)
	b := ballot(rs)
	if d := b.Consensus; d != nil {
		fmt.Fprintln(w, consensusLine(*d))
	}
	for _, s := range b.Sides {
		status := "finished"
		if !s.OK {
			status = "failed"
		}
		evidence := ""
		if s.Evidence {
			evidence = "  verification saved"
		}
		fmt.Fprintf(w, "  %s  %-9s  %-12s  %s%s\n", s.Side, status, files(s.Files), s.Verdict, evidence)
	}
	fmt.Fprintf(w, "Inspect with afk race diff %s a or b. Patch contents may identify the author.\n", rs.ID)
}

func blindDecision(w io.Writer, choice string, applied []string, sides []*raceSide) {
	if choice == "none" {
		fmt.Fprintln(w, "Kept neither.")
	} else {
		fmt.Fprintf(w, "Kept side %s. Applied %s as uncommitted changes.\n", choice, files(len(applied)))
	}
	revealSides(w, sides)
	fmt.Fprintln(w, "Retained patches stay in afk worktrees. Remove a reviewed copy with afk runs discard <run>.")
}

func revealSides(w io.Writer, sides []*raceSide) {
	for _, s := range sides {
		fmt.Fprintf(w, "  %s  %s  (%s)\n", s.Side, tui.CleanOutput(routeName(s.Route)), s.Run)
	}
}

func blindTree(root string, s *raceSide) (worktree.Tree, error) {
	t, err := worktree.Load(root, s.Run)
	if err != nil || t.Running || t.Where != "race" || t.Branch != s.Branch || t.Base != s.rec.Base || t.Dir() != s.rec.Dir || s.tree != nil && t != *s.tree {
		return worktree.Tree{}, fmt.Errorf("side %s no longer matches its original worktree", s.Side)
	}
	return t, nil
}

func blindCandidate(ctx context.Context, root string, s *raceSide) (*worktree.Candidate, error) {
	t, err := blindTree(root, s)
	if err != nil {
		return nil, err
	}
	c, err := worktree.Capture(ctx, t)
	if err != nil {
		return nil, fmt.Errorf("side %s cannot be verified, inspect afk worktrees", s.Side)
	}
	if c.Digest() != s.rec.Patch {
		c.Close()
		return nil, fmt.Errorf("side %s changed since the race, retaining both sides for review", s.Side)
	}
	return c, nil
}

func blindDiff(stdout io.Writer, root string, sides []*raceSide, letter string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, s := range sides {
		if s.Side != letter {
			continue
		}
		if !s.blind {
			return errors.New("diff by letter requires a blind race")
		}
		if s.Branch == "" {
			fmt.Fprintln(stdout, "No patch on side", letter)
			return nil
		}
		c, err := blindCandidate(ctx, root, s)
		if err != nil {
			return err
		}
		defer c.Close()
		return pageOut(stdout, c.Show)
	}
	return errors.New("choose side a or b")
}

// Verify the pair the user judged and apply only the frozen bytes of
// the selected candidate. Leave both worktrees for explicit cleanup.
func applyBlind(ctx context.Context, root string, sides []*raceSide, chosen *raceSide) ([]string, error) {
	var selected *worktree.Candidate
	for _, s := range sides {
		if s.Branch == "" {
			if s == chosen {
				return nil, errors.New("that side has no patch, choose the other side or none")
			}
			continue
		}
		c, err := blindCandidate(ctx, root, s)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		if s == chosen {
			selected = c
		}
	}
	if chosen == nil {
		return nil, nil
	}
	if selected == nil {
		return nil, errors.New("missing selected patch")
	}
	t, err := worktree.Load(root, chosen.Run)
	if err != nil {
		return nil, err
	}
	files, err := worktree.Changes(ctx, t)
	if err != nil {
		return nil, err
	}
	if err = selected.Apply(ctx); err != nil {
		return nil, err
	}
	return files, nil
}

func raceReviewCmd(argv []string, stdout, stderr io.Writer) int {
	reveal := argv[0] == "reveal"
	review := argv[0] == "review"
	asJSON := review && len(argv) == 3 && argv[2] == "--json"
	if !asJSON && ((reveal || review) && len(argv) != 2 || !reveal && !review && len(argv) != 3) {
		fmt.Fprintln(stderr, "usage: afk race review <race> [--json], afk race diff <race> a|b or afk race reveal <race>")
		return 2
	}
	runs, err := runrec.Dir()
	if err == nil {
		var sides []*raceSide
		sides, err = loadRace(runs, argv[1], reveal)
		if err == nil {
			switch {
			case !sides[0].blind:
				err = errors.New("this was not a blind race")
			case reveal:
				revealSides(stdout, sides)
			case review:
				rs := &race{ID: argv[1], Sides: sides}
				if asJSON {
					return printJSON(stdout, stderr, ballot(rs))
				}
				showBallot(stdout, rs)
				fmt.Fprintln(stdout, later(rs))
			default:
				err = blindDiff(stdout, worktreeRoot(), sides, argv[2])
			}
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk race:", err)
		return 1
	}
	return 0
}
