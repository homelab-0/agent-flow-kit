package sessions

import (
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

func rec(id, conv, cli, sess, start, end string) runrec.Record {
	return runrec.Record{ID: id, Conversation: conv, Route: engine.Route{Harness: cli, Model: "m"}, Session: sess, StartedAt: start, EndedAt: end, Where: "here"}
}

func TestBuild(t *testing.T) {
	w := 1000000
	turn2 := rec("r-0002", "r-0001", "claude", "s-claude-1", "2026-12-02T10:05:00Z", "2026-12-02T10:06:00Z")
	turn2.Dir, turn2.Context = "/repo", &runrec.Context{Used: 10, Window: &w}
	fresh := rec("r-0003", "r-0003", "claude", "s-claude-2", "2026-12-02T11:00:00Z", "2026-12-02T11:01:00Z")
	fresh.Link, fresh.RolledFrom = 2, "r-0002"
	bgDone := rec("r-0004", "", "codex", "s-codex-1", "2026-12-02T09:00:00Z", "2026-12-02T09:30:00Z")
	bgDone.Where = "bg"
	recs := []runrec.Record{
		fresh, turn2,
		rec("r-0001", "r-0001", "claude", "s-claude-1", "2026-12-02T10:00:00Z", "2026-12-02T10:01:00Z"),
		// No session named: can't be opened, not listed.
		rec("r-0005", "", "grok", "", "2026-12-02T12:00:00Z", "2026-12-02T12:01:00Z"),
		bgDone,
	}
	jobs := []bg.Job{
		{ID: "r-0004", Status: bg.Done, Dir: "/wt/r-0004", Prompt: "update the changelog\nand more"},
		{ID: "r-0006", Status: bg.Running, Harness: "claude", Dir: "/wt/r-0006", Created: "2026-12-02T13:00:00Z", Started: "2026-12-02T13:00:05Z", Prompt: "fix it"},
		{ID: "r-0007", Status: bg.Failed, Created: "2026-12-02T08:00:00Z"},
	}
	list := Build(recs, jobs)
	if len(list) != 4 {
		t.Fatalf("got %d sessions: %+v", len(list), list)
	}
	if list[0].ID != "r-0006" || list[0].State != Running || list[0].Dir != "/wt/r-0006" || list[0].Prompt != "fix it" {
		t.Errorf("the running background run first: %+v", list[0])
	}
	if s := list[1]; s.ID != "r-0003" || s.Link != 2 || s.RolledFrom != "r-0002" {
		t.Errorf("the fresh session: %+v", s)
	}
	if s := list[2]; s.ID != "r-0001" || s.Turns != 2 || s.Dir != "/repo" || s.Context == nil || s.Last != "2026-12-02T10:06:00Z" || len(s.Runs) != 2 || s.Runs[0] != "r-0001" || s.Model != "m" || s.Via != "sign-in" {
		t.Errorf("the conversation: %+v", s)
	}
	if s := list[3]; s.ID != "r-0004" || s.Dir != "/wt/r-0004" || s.Prompt != "update the changelog" || s.State != Idle {
		t.Errorf("the background run that ended: %+v", s)
	}

	for what, want := range map[string]string{"1": "r-0006", "3": "r-0001", "r-0002": "r-0001", "s-claude-2": "r-0003", "s-codex": "r-0004"} {
		if s, err := Find(list, what); err != nil || s.ID != want {
			t.Errorf("Find(%q) = %s %v, want %s", what, s.ID, err, want)
		}
	}
	for _, what := range []string{"", "0", "9", "s-cl", "r-9999"} {
		if _, err := Find(list, what); err == nil {
			t.Errorf("Find(%q) found one", what)
		}
	}
	if _, err := Find(list, "s-claude"); err != ErrMany {
		t.Errorf("an ambiguous start: %v", err)
	}
}

func TestAge(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for at, want := range map[string]string{"2026-12-02T11:59:20Z": "40s", "2026-12-02T11:48:00Z": "12m", "2026-12-02T09:00:00Z": "3h", "2026-11-28T12:00:00Z": "4d", "x": "?"} {
		if got := Age(at, now); got != want {
			t.Errorf("Age(%s) = %s, want %s", at, got, want)
		}
	}
}
