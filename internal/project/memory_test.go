package project

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func newMemory(t *testing.T) Memory {
	t.Helper()
	root := t.TempDir()
	return Memory{State: t.TempDir(), Root: root, Dir: root}
}

func TestMemoryScopeAndForget(t *testing.T) {
	m := newMemory(t)
	if m.Hint() != "" {
		t.Fatal("phantom welcome")
	}
	if err := m.Edit("decision", "", "Keep parser pure"); err != nil {
		t.Fatal(err)
	}
	if err := m.Edit("decision", "", "stale edit"); err == nil {
		t.Fatal("lost concurrent edit")
	}
	if err := m.Edit("next", "", "first\nsecond"); err == nil {
		t.Fatal("multi-line input accepted")
	}
	if err := m.Edit("next", "", strings.Repeat("x", 301)); err == nil {
		t.Fatal("accepted long note")
	}
	st, err := os.Stat(m.path())
	if err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	other := m
	other.Dir = filepath.Join(m.Root, "nested")
	v, err := other.Recall()
	if err != nil || v.Decision != "Keep parser pure" || strings.Contains(m.Hint(), "parser") {
		t.Fatal(v, err)
	}
	other.Root = other.Dir
	if other.Hint() != "" {
		t.Fatal("crossed checkouts")
	}
	if err = m.Edit("forget", "", ""); err != nil {
		t.Fatal(err)
	}
	if err = m.Begin().Record(runrec.Record{Evidence: &evidence.Report{Preset: "go", Verdict: "pass"}}); err != nil {
		t.Fatal(err)
	}
	j, err := m.load()
	if err != nil || !j.Off || j.Decision != "" || len(j.Recent) != 0 {
		t.Fatal(j, err)
	}
	if err = m.Edit("enable", "", ""); err != nil || m.Hint() != "" {
		t.Fatal(err)
	}
}

func TestMemoryFeedbackAndPrivacy(t *testing.T) {
	m := newMemory(t)
	dir := filepath.Join(m.State, "runs")
	solved, wrong := runrec.Solved, runrec.WrongPick
	r := runrec.Record{ID: "r-1234", Where: "here", StartedAt: "2026-01-01T10:00:00Z", Dir: m.Dir, Route: engine.Route{Harness: "claude", Model: "alpha"}, Session: "PRIVATE_SESSION", Title: "PRIVATE_TITLE", Outcome: &wrong}
	save := func() {
		t.Helper()
		if _, err := runrec.Write(dir, r); err != nil {
			t.Fatal(err)
		}
		if err := m.Begin().Record(r); err != nil {
			t.Fatal(err)
		}
	}
	save()
	r.ID, r.Route.Model, r.Outcome = "r-2345", "zulu", &solved
	r.Evidence = &evidence.Report{Preset: "go", Verdict: "fail", Exit: 3}
	save()
	b, err := os.ReadFile(m.path())
	if err != nil || strings.Contains(string(b), "PRIVATE") || strings.Contains(string(b), m.Root) || strings.Contains(string(b), "zulu") {
		t.Fatal(string(b), err)
	}
	view := func() string {
		v, err := m.Recall()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(v.Lines, "\n")
	}
	if v, err := m.Recall(); err != nil || !strings.Contains(v.Suggestion, "go check failed") {
		t.Fatal(v, err)
	}
	s := view()
	if strings.Contains(s, "PRIVATE") || !strings.Contains(s, "go failed (exit 3)") || !strings.Contains(s, "zulu · 1/1") || !strings.Contains(s, "alpha · 0/1") || strings.Index(s, "zulu") > strings.Index(s, "alpha") {
		t.Fatal(s)
	}
	if _, err = runrec.Rate(dir, r.ID, wrong); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(view(), "zulu · 0/1") {
		t.Fatal(view())
	}
	r.Dir = t.TempDir()
	if _, err = runrec.Write(dir, r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(view(), "zulu") {
		t.Fatal("reused run ID")
	}
	m.Dir = filepath.Join(m.Root, "sub")
	if !strings.Contains(view(), "other folder") || strings.Contains(m.Hint(), "failed") {
		t.Fatal(view())
	}
}

func TestMemoryBoundedAndCorrupt(t *testing.T) {
	m := newMemory(t)
	for range historyLimit + 2 {
		if err := m.Begin().Record(runrec.Record{Evidence: &evidence.Report{Preset: "npm", Verdict: "pass"}}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := m.load()
	if err != nil || len(j.Recent) != historyLimit || !strings.Contains(m.Hint(), "npm passed") {
		t.Fatal(err)
	}
	for _, s := range []string{"{", `{"Version":1,"Next":"\u001b[0m"}`, strings.Repeat(" ", 1<<17)} {
		if err := os.WriteFile(m.path(), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Recall(); err == nil || m.Hint() != "" || m.Edit("next", "", "test") == nil {
			t.Fatal("invalid memory accepted or overwritten")
		}
	}
	if err := os.Remove(m.path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(m.State, "other"), m.path()); err == nil {
		if m.Edit("next", "", "test") == nil {
			t.Fatal("wrote linked state")
		}
	}
}

func TestMemoryOutsideWorktree(t *testing.T) {
	m := newMemory(t)
	m.State = filepath.Join(m.Root, "state")
	if err := m.Edit("decision", "", "private"); err == nil {
		t.Fatal("saved in worktree")
	}
	m.State = t.TempDir()
	if err := os.Symlink(m.Root, filepath.Dir(m.path())); err == nil {
		if err := m.Edit("decision", "", "private"); err == nil {
			t.Fatal("saved via linked folder")
		}
	}
}

func TestMemoryCheckoutAlias(t *testing.T) {
	m := newMemory(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(m.Root, alias); err != nil {
		t.Skip(err)
	}
	m.Root, m.Dir = alias, alias
	m.State = filepath.Join(alias, "state")
	if err := m.Edit("next", "", "private"); err == nil {
		t.Fatal("saved in checkout alias")
	}
	if _, err := os.Stat(m.State); !os.IsNotExist(err) {
		t.Fatal("created a directory before validation")
	}
}

func TestMemoryEraseInvalidatesPendingWrites(t *testing.T) {
	m := newMemory(t)
	before := m.Begin()
	if err := m.Edit("decision", "", "private"); err != nil {
		t.Fatal(err)
	}
	lock, err := journalLock(m.path() + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Edit("forget", "", ""); err == nil {
		t.Fatal("stole a live lock")
	}
	lock.Close()
	if err := m.Edit("forget", "", ""); err != nil {
		t.Fatal(err)
	}
	disabled := m.Begin()
	if err := m.Edit("enable", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, pending := range []Recording{before, disabled} {
		if err := pending.Record(runrec.Record{}); err != nil {
			t.Fatal(err)
		}
		if m.Hint() != "" {
			t.Fatal("revived old activity")
		}
	}
	if err := m.Begin().Record(runrec.Record{}); err != nil || m.Hint() == "" {
		t.Fatal(err)
	}
}

func TestMemoryRecoverAndErase(t *testing.T) {
	m := newMemory(t)
	if err := m.Edit("decision", "", "private"); err != nil {
		t.Fatal(err)
	}
	path := m.path()
	copies := []string{path + ".tmp.1234", path + ".old", path + ".old-2", path + ".old-2.old", path + ".old.old-3", filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".old.afk-moving-1234"), filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".afk-moving-1234")}
	for _, p := range copies {
		if err := os.WriteFile(p, []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Recall(); err == nil || m.Begin().Record(runrec.Record{}) == nil {
		t.Fatal("accepted conflicting state")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Edit("forget", "", ""); err != nil {
		t.Fatal(err)
	}
	j, err := m.load()
	if err != nil || !j.Off || j.Decision != "" {
		t.Fatal(j, err)
	}
	for _, p := range copies {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("retained stale copy", p)
		}
	}
}

func TestRatedTurnsRequiresMatchingEntry(t *testing.T) {
	m := newMemory(t)
	if err := os.Mkdir(filepath.Join(m.Root, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	rating := runrec.Solved
	r := runrec.Record{ID: "r-1234", Schema: runrec.Schema, Where: "here", Dir: m.Dir, StartedAt: "start", Outcome: &rating}
	if err := m.Begin().Record(r); err != nil {
		t.Fatal(err)
	}
	if m.RatingIdentity() == "" {
		if len(m.RatedTurns([]runrec.Record{r})) != 0 {
			t.Fatal("used unbound feedback")
		}
		t.Skip("checkout identity unavailable on this filesystem")
	}
	if len(m.RatedTurns([]runrec.Record{r})) != 1 {
		t.Fatal("expected eligible rating")
	}
	other := r
	other.Dir = t.TempDir()
	reused := r
	reused.StartedAt = "later"
	for _, recs := range [][]runrec.Record{{other}, {reused}, {r, r}, nil} {
		if got := m.RatedTurns(recs); len(got) > 0 {
			t.Fatal(got)
		}
	}
	if err := os.WriteFile(m.path()+".old", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := m.RatedTurns([]runrec.Record{r}); len(got) > 0 {
		t.Fatal("conflicting journal", got)
	}
}

func TestRatingIdentityAcrossCheckoutReplacement(t *testing.T) {
	for _, kind := range []string{"directory", "worktree"} {
		t.Run(kind, func(t *testing.T) {
			m := newMemory(t)
			dot := filepath.Join(m.Root, ".git")
			create := func() {
				t.Helper()
				if kind == "directory" {
					if err := os.Mkdir(dot, 0755); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(dot, []byte("gitdir: ../worktrees/example"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			create()
			rating := runrec.Solved
			var records []runrec.Record
			add := func(p Recording, id string) {
				t.Helper()
				r := runrec.Record{Schema: runrec.Schema, Where: "here", StartedAt: "start", ID: id, Dir: m.Dir, Outcome: &rating}
				if err := p.Record(r); err != nil {
					t.Fatal(err)
				}
				records = append(records, r)
			}
			legacy := m.Begin()
			legacy.checkout = ""
			add(legacy, "r-0000")
			add(m.Begin(), "r-0001")
			if m.RatingIdentity() == "" {
				t.Skip("checkout identity unavailable on this filesystem")
			}
			if got := m.RatedTurns(records); len(got) != 1 || got[0].ID != "r-0001" {
				t.Fatal("legacy or missing vote", got)
			}
			pending := m.Begin()
			if err := os.Rename(dot, dot+".old"); err != nil {
				t.Fatal(err)
			}
			create()
			add(pending, "r-0002")
			if got := m.RatedTurns(records); len(got) != 0 {
				t.Fatal("reused path inherited ratings", got)
			}
			add(m.Begin(), "r-0003")
			if got := m.RatedTurns(records); len(got) != 1 || got[0].ID != "r-0003" {
				t.Fatal("replacement mixed ratings", got)
			}
		})
	}
}

func TestMissingCheckoutIdentityCannotVote(t *testing.T) {
	m := newMemory(t)
	rating := runrec.Solved
	r := runrec.Record{ID: "r-abcd", Schema: runrec.Schema, Where: "here", Dir: m.Dir, StartedAt: "start", Outcome: &rating}
	if err := m.Begin().Record(r); err != nil {
		t.Fatal(err)
	}
	if m.RatingIdentity() != "" || len(m.RatedTurns([]runrec.Record{r})) != 0 {
		t.Fatal("missing Git entry contributed a rating")
	}
}
