package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// A relative check like "go test ." can mean different things in two
// packages of the same checkout. Bind paired receipts to the working dir.
func trialScope(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(real)))
}

const (
	trialAge    = 90 * 24 * time.Hour
	trialWindow = 12
	minTrials   = 3
)

type trialKey struct {
	failure    string
	challenger router.OutcomeKey
}

type trialCounts struct{ trials, rescues int }
type trialHistory map[trialKey]trialCounts

func trialRoute(r engine.Route) router.OutcomeKey {
	return router.OutcomeKeyFor(r.Harness, r.CanonicalModel, r.Model, r.TaskClass)
}

var trialPrompt = regexp.MustCompile(`^sha256:[0-9a-f]{32}$`)

// Index each pair in the direction we need, regardless of launch order or
// blind label. A rescue means passing the same check that the starter failed.
// A changed baseline between sides is evidence of neither success nor failure.
func pairedHistory(records []runrec.Record, now time.Time, scope, check string, starter engine.Route) trialHistory {
	history := trialHistory{}
	if scope == "" {
		return history
	}
	byID := map[string]*runrec.Record{}
	for i := range records {
		r := &records[i]
		if _, dup := byID[r.ID]; dup {
			byID[r.ID] = nil
			continue
		}
		end, err := time.Parse(time.RFC3339, r.EndedAt)
		if err != nil || end.After(now) || now.Sub(end) > trialAge || !inboxID.MatchString(r.ID) ||
			!core.ValidTrial(*r) || !nativePlan(r.Route) || r.Race.Trial.Checkout != scope || r.Race.Trial.Check != check ||
			!trialPrompt.MatchString(r.PromptHash) {
			continue
		}
		byID[r.ID] = r
	}
	type task struct {
		key  trialKey
		hash string
	}
	type patches struct {
		key                 trialKey
		base, first, second string
	}
	seen := map[task]bool{}
	replayed := map[patches]bool{}
	for i := range records { // newest first
		a := &records[i]
		if byID[a.ID] != a || trialRoute(a.Route) != trialRoute(starter) {
			continue
		}
		b := byID[a.Race.Other]
		if b == nil || b.Race.Other != a.ID || a.ID == b.ID || a.Race.ID != b.Race.ID ||
			a.Base != b.Base || a.PromptHash != b.PromptHash || a.Route.TaskClass != b.Route.TaskClass ||
			a.Route.Harness == b.Route.Harness || makerOf(a.Route) == makerOf(b.Route) {
			continue
		}
		if !(a.Race.Side == "a" && b.Race.Side == "b" && a.Race.ID == a.ID ||
			a.Race.Side == "b" && b.Race.Side == "a" && a.Race.ID == b.ID) {
			continue
		}
		pass := ""
		switch a.Race.Verdict {
		case "still-failing":
			pass = "improved"
		case "regressed":
			pass = "already-passing"
		default:
			continue
		}
		if b.Race.Verdict != a.Race.Verdict && b.Race.Verdict != pass {
			continue
		}
		k := trialKey{a.Race.Verdict, trialRoute(b.Route)}
		t, p := task{k, a.PromptHash}, patches{k, a.Base, a.Patch, b.Patch}
		n := history[k]
		if n.trials >= trialWindow || seen[t] || replayed[p] {
			continue
		}
		seen[t], replayed[p] = true, true
		n.trials++
		if b.Race.Verdict == pass {
			n.rescues++
		}
		history[k] = n
	}
	return history
}

func (rc *racer) history(check string, starter engine.Route) (trialHistory, error) {
	now := time.Now()
	records, _, err := runrec.LoadAllCounted(rc.runs, now.Add(-trialAge))
	if err != nil {
		return nil, err
	}
	return pairedHistory(records, now, trialScope(rc.repo), fmt.Sprintf("%x", sha256.Sum256([]byte(check))), starter), nil
}

// Preserve normal order for thin or mixed evidence. Only promote a
// challenger that passed on a majority of at least three prior failures.
// Ties keep the router's choice. No score can admit an ineligible plan.
func (h trialHistory) choose(rows []engine.Route, failure string) (engine.Route, runrec.Consensus) {
	d := runrec.Consensus{Basis: "no-challenger"}
	best := -1
	for i, r := range rows {
		n := h[trialKey{failure, trialRoute(r)}]
		if n.trials >= minTrials && n.rescues == 0 {
			d.Excluded++
			if best < 0 {
				d.Basis = "skip"
				d.Trials += n.trials
			}
			continue
		}
		strong := n.trials >= minTrials && 2*n.rescues > n.trials
		if best >= 0 && (!strong || d.Basis == "preferred" && n.rescues*d.Trials <= d.Rescues*n.trials) {
			continue
		}
		best = i
		d.Trials, d.Rescues = n.trials, n.rescues
		d.Basis = "adaptive"
		if strong {
			d.Basis = "preferred"
		}
	}
	if best < 0 {
		return engine.Route{}, d
	}
	return rows[best], d
}

func consensusLine(d runrec.Consensus) string {
	switch d.Basis {
	case "skip":
		return fmt.Sprintf("Skip second start. No rescues in %d paired checks across %d eligible challengers.", d.Trials, d.Excluded)
	case "no-challenger":
		return "No eligible challenger."
	}
	label := "Adaptive order"
	if d.Basis == "preferred" {
		label = "Prefer challenger"
	}
	return fmt.Sprintf("%s · %d rescues in %d matching pairs · %d excluded", label, d.Rescues, d.Trials, d.Excluded)
}

func previewConsensus(h trialHistory, rows []engine.Route, asJSON bool, out, errs io.Writer) int {
	_, fail := h.choose(rows, "still-failing")
	_, regress := h.choose(rows, "regressed")
	if asJSON {
		return printJSON(out, errs, map[string]any{"schema": "afk-consensus-preview/1", "still-failing": fail, "regressed": regress})
	}
	fmt.Fprintln(out, "Consensus preview · no agents or checks started")
	fmt.Fprintln(out, "If still failing   ", consensusLine(fail))
	fmt.Fprintln(out, "If regressed       ", consensusLine(regress))
	fmt.Fprintln(out, "Passing or uncertain results stop after one. A second start needs approval.")
	return 0
}
