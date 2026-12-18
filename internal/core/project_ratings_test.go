package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func TestCheckoutRatingsLiveAndReport(t *testing.T) {
	c, _, _ := printCore(t, nil)
	trustRepo(t, c)
	root := config.GitRoot(c.Cwd)
	dir := runrec.DirFor(c.Home, c.getenv)
	sub := filepath.Join(root, "src")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	m := project.Memory{State: filepath.Dir(dir), Root: root, Dir: sub}
	save := func(id, task, feedback string, pinned bool) runrec.Record {
		t.Helper()
		r := rated("codex", "alias", "coding_standard", feedback, pinned)
		r.Route.CanonicalModel = "sol"
		r.ID, r.Task, r.Dir, r.Where, r.Headless = id, task, sub, "here", true
		r.StartedAt, r.EndedAt = runrec.Stamp(c.now()), runrec.Stamp(c.now())
		rec := m.Begin()
		rec.Area = "go"
		switch id {
		case "r-0001", "r-0005":
			rec.Area = "rust"
		case "r-0002":
			r.Evidence = &evidence.Report{Preset: "go", Verdict: "pass"}
		case "r-0003":
			r.Evidence = &evidence.Report{Preset: "go", Verdict: "repeated", Exit: 1}
		case "r-0004":
			r.Evidence = &evidence.Report{Checks: 12, PassClaim: true}
		}
		if _, err := runrec.Write(dir, r); err != nil {
			t.Fatal(err)
		}
		if err := rec.Record(r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := save("r-0001", "r-0001", runrec.WrongPick, false)
	save("r-0002", "r-0001", runrec.Solved, false)
	save("r-0003", "r-0003", runrec.Solved, false)
	save("r-0004", "r-0004", runrec.Partly, false)
	save("r-0005", "r-0004", runrec.WrongPick, true)
	// Same folder and class, but no entry for this rating in the journal.
	outsider := first
	outsider.ID, outsider.Task = "r-0006", "r-0006"
	if _, err := runrec.Write(dir, outsider); err != nil {
		t.Fatal(err)
	}
	recs := runrec.Load(dir, time.Time{})
	k := recKey(first)
	l := c.LearningReport(recs, "")
	stats, refs := l.Stats, l.Projects
	s := stats[k]
	if m.RatingIdentity() == "" {
		if s.Runs() != 5 || s.ProjectSignal().Of != 0 || len(refs) > 0 {
			t.Fatal("unexpected learning without identity", s)
		}
		t.Skip("checkout identity unavailable on this filesystem")
	}
	if s.Runs() != 5 || s.ProjectSolved != 2 || s.ProjectPartly != 1 || s.ProjectWrong != 0 || s.ProjectSignal().Points <= 0 || !slices.Equal(refs[k], []string{"r-0004", "r-0003", "r-0002"}) {
		t.Fatalf("stats %+v, refs %v", s, refs)
	}
	st, err := c.loadForTurn(t.Context(), "", false, "")
	if err != nil || st.r.Outcomes[k] != s {
		t.Fatalf("live route and report disagree: %v", err)
	}
	area := l.Areas[k]["go"]
	if len(l.Areas[k]) != 1 || area.Tasks != 3 || area.Solved != 2 || area.Partly != 1 || area.Passed != 1 || area.Failed != 1 || !slices.Equal(area.Runs, refs[k]) {
		t.Fatalf("duplicate task, pinned rating or self-reported checks: %+v", l.Areas)
	}
	st, err = c.loadForTurn(t.Context(), "", false, "fix parser.go")
	if err != nil || st.r.Outcomes[k].Area != area.AreaRating {
		t.Fatalf("area mismatch: %v", err)
	}
	env := c.Getenv
	c.Getenv = func(k string) string {
		if k == "AFK_ROUTER_LEARN" {
			return "0"
		}
		return env(k)
	}
	st, err = c.loadForTurn(t.Context(), "", false, "fix parser.go")
	if err != nil || len(st.r.Outcomes) != 0 {
		t.Fatalf("learning disabled: %v", err)
	}
	c.Getenv = env
	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	checkEmpty := func(scope string) {
		t.Helper()
		l := c.LearningReport(recs, scope)
		got, refs := l.Stats, l.Projects
		if got[k].ProjectSignal().Of != 0 || len(l.Areas) != 0 || len(refs) != 0 || got[k].Runs() != 5 {
			t.Fatalf("unexpected learning: %+v %v", got, refs)
		}
	}
	checkEmpty(other)
	c.TrustDir = other
	checkEmpty(root)
	c.TrustDir = ""
	for _, field := range []string{"forget", "enable"} {
		if err := m.Edit(field, "", ""); err != nil {
			t.Fatal(err)
		}
		checkEmpty(root)
	}
}

func TestProjectRatingKeys(t *testing.T) {
	r := rated("codex", "alias", "review", runrec.Solved, false)
	r.Route.CanonicalModel = "sol"
	r.Where, r.Headless, r.Conversation = "here", true, "thread"
	var records []runrec.Record
	for i := range OutcomesPerRoute + 4 {
		x := r
		x.ID = string(rune('A' + i))
		switch i {
		case 0, 1: // same conversation
		case 2:
			x.Route.TaskClass = "security"
		case 3:
			x.Route.Harness = "other"
		default:
			x.Conversation = ""
		}
		records = append(records, x)
	}
	stats := Outcomes(records)
	l := Learning{Stats: stats}
	var turns []project.RatedTurn
	for _, r := range records {
		turns = append(turns, project.RatedTurn{Record: r})
	}
	l.projectRatings(turns)
	refs := l.Projects
	if len(refs) != 3 || len(refs[recKey(r)]) != OutcomesPerRoute || refs[recKey(r)][1] != "E" {
		t.Fatal(refs)
	}
}
