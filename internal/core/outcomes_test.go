package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestVerificationScopedAndDistinct(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	key := router.OutcomeKeyFor("codex", "", "sol", "coding_standard")
	var recs []runrec.Record
	for i := 0; i < 8; i++ {
		r := rated("codex", "sol", "coding_standard", "", false)
		r.ID, r.Where = fmt.Sprintf("r-%d", i), "bg"
		r.Patch, r.Base = fmt.Sprintf("%064x", i), fmt.Sprintf("%040x", 10)
		r.Proof = &runrec.Proof{Checkout: CheckoutID(repo), Patch: r.Patch, Base: r.Base, Check: fmt.Sprintf("%064x", 20), Pairs: 2, Verdict: "improved"}
		recs = append(recs, r)
	}
	recs[3].Proof.Verdict = "already-passing"
	recs[4].Proof.Pairs = 1
	recs[5].RecoveryDigest = "other-agent"
	recs[6].Proof.Patch = recs[0].Patch
	recs[7].Proof.Verdict = "regressed"
	dup := recs[0]
	dup.ID = "r-duplicate"
	recs = append(recs, dup)
	stats, refs := OutcomeReport(recs, filepath.Join(repo, "sub"))
	if s := stats[key]; s.Improved != 3 || s.Regressed != 1 || len(refs[key]) != 4 || s.Adjustment() <= 0 {
		t.Fatal(s, refs)
	}
	stats, _ = OutcomeReport(recs, t.TempDir())
	if stats[key].Moves() {
		t.Fatal("leaked to another checkout")
	}
}

func TestCheckoutIDResolvesRootAliases(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(repo, alias); err != nil {
		t.Skip(err)
	}
	if got := CheckoutID(filepath.Join(alias, "missing")); got == "" || got != CheckoutID(repo) {
		t.Fatal("different checkout through alias", got)
	}
}

func rated(h, model, tc, outcome string, pinned bool) runrec.Record {
	r := runrec.Record{Schema: runrec.Schema, Route: engine.Route{Harness: h, Model: model, TaskClass: tc, Pinned: pinned}}
	if outcome != "" {
		r.Outcome = &outcome
	}
	return r
}

func TestOutcomesTally(t *testing.T) {
	recs := []runrec.Record{
		rated("codex", "sol", "coding_standard", runrec.Solved, false),
		rated("codex", "sol", "coding_standard", runrec.Partly, false),
		rated("codex", "sol", "coding_standard", runrec.WrongPick, false),
		rated("codex", "sol", "coding_standard", "", false),              // unrated
		rated("codex", "sol", "", runrec.Solved, false),                  // no task class
		rated("codex", "sol", "coding_standard", runrec.WrongPick, true), // you pinned it
	}
	got := Outcomes(recs)
	k := router.OutcomeKeyFor("codex", "", "sol", "coding_standard")
	// Every record with a task class has an exit status too.
	if st := got[k]; st != (router.OutcomeStats{Seen: 5, Solved: 1, Partly: 1, Wrong: 1, ExitOK: 5}) || len(got) != 1 {
		t.Fatalf("tally %+v", got)
	}
	var many []runrec.Record
	for i := 0; i < OutcomesPerRoute+10; i++ {
		many = append(many, rated("claude", "opus", "coding_complex", runrec.Solved, false))
	}
	if n := Outcomes(many)[router.OutcomeKeyFor("claude", "", "opus", "coding_complex")].Runs(); n != OutcomesPerRoute {
		t.Errorf("kept %d ratings, want the newest %d", n, OutcomesPerRoute)
	}
}

func TestLoadReadsRatingsUnlessLearningIsOff(t *testing.T) {
	c, _, _ := printCore(t, func([]string) ([]byte, []byte, int) { return nil, nil, 0 })
	dir := runrec.DirFor(c.Home, c.getenv)
	rec := rated("codex", "sol", "coding_standard", runrec.Solved, false)
	rec.ID, rec.EndedAt = "r-ab12", runrec.Stamp(time.Now())
	if _, err := runrec.Write(dir, rec); err != nil {
		t.Fatal(err)
	}
	st, err := c.load(context.Background(), c.Home)
	if err != nil {
		t.Fatal(err)
	}
	if st.r.Outcomes[router.OutcomeKeyFor("codex", "", "sol", "coding_standard")].Solved != 1 {
		t.Fatalf("outcomes %+v", st.r.Outcomes)
	}
	get := c.Getenv
	c.Getenv = func(k string) string {
		if k == "AFK_ROUTER_LEARN" {
			return "0"
		}
		return get(k)
	}
	st, err = c.load(context.Background(), c.Home)
	if err != nil {
		t.Fatal(err)
	}
	if st.r.Outcomes != nil {
		t.Errorf("learning is off, yet outcomes were read: %+v", st.r.Outcomes)
	}
}

func TestPacingIsOnUnlessTurnedOff(t *testing.T) {
	c, _, _ := printCore(t, func([]string) ([]byte, []byte, int) { return nil, nil, 0 })
	st, err := c.load(context.Background(), c.Home)
	if err != nil {
		t.Fatal(err)
	}
	if !st.r.Pacing {
		t.Error("pacing is off by default")
	}
	get := c.Getenv
	c.Getenv = func(k string) string {
		if k == "AFK_ROUTER_PACING" {
			return "off"
		}
		return get(k)
	}
	if st, err = c.load(context.Background(), c.Home); err != nil || st.r.Pacing {
		t.Errorf("AFK_ROUTER_PACING=off left pacing on (%v)", err)
	}
}
