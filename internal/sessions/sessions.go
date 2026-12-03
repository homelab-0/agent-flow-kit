// Package sessions lists the CLI sessions AFK started, from its run
// records and its background jobs: one row for each session a CLI named,
// whatever turned it into runs (turns run here, a background run, a race
// side), so that any of them can be found and opened again.
package sessions

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// States a session can be in.
const (
	// Idle: nothing of AFK's is running in it; it can be opened.
	Idle = "idle"
	// Queued and Running are a background run's: it can be opened once
	// it ends.
	Queued  = "queued"
	Running = "running"
)

// Session is one CLI session AFK started.
type Session struct {
	// ID is AFK's name for it: the run its conversation began with, or
	// its only run.
	ID string `json:"id"`
	// CLI and Session are the CLI and the id it gave the session ("" for
	// a background run that hasn't named one yet).
	CLI     string `json:"cli"`
	Session string `json:"session,omitempty"`
	// Route is the route its last run was on (kept out of --json, which
	// says Model and Via); Via is how it was launched: the CLI's own
	// sign-in, a gateway or a local engine.
	Route engine.Route `json:"-"`
	Model string       `json:"model,omitempty"`
	Via   string       `json:"via"`
	// Dir is the folder it ran in, where the CLI keeps it ("" when the
	// records don't say).
	Dir string `json:"dir,omitempty"`
	// Repo is the checkout a background run started from, where it is
	// opened once its worktree is gone.
	Repo string `json:"repo,omitempty"`
	// Where is how it was started: here, bg, race.
	Where string `json:"where"`
	State string `json:"state"`
	// Turns is how many runs it has had, Runs their ids, oldest first.
	Turns int      `json:"turns"`
	Runs  []string `json:"runs"`
	// Started and Last are when its first run started and its last one
	// ended (or, for a background run, was last heard of).
	Started string `json:"started"`
	Last    string `json:"last"`
	// Context is how full its window was after its last run, as its CLI
	// reported it.
	Context *runrec.Context `json:"context,omitempty"`
	// Link and RolledFrom are its place in a chain of rolled over
	// sessions.
	Link       int    `json:"link,omitempty"`
	RolledFrom string `json:"rolled_from,omitempty"`
	// Worktree is the branch a run of it left changes on.
	Worktree string `json:"worktree,omitempty"`
	// Prompt is a background run's task, first line only: run records
	// keep none, so other sessions have none.
	Prompt string `json:"prompt,omitempty"`
}

// Build makes the list from run records and background jobs, the most
// recent first. Runs whose CLI named no session can't be opened and are
// left out, except a background run that is queued or running.
func Build(recs []runrec.Record, jobs []bg.Job) []Session {
	byKey := map[string]*Session{}
	var order []*Session
	// Oldest first, so a session's first run names it.
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].StartedAt < recs[j].StartedAt })
	for _, r := range recs {
		if r.Session == "" || r.Route.Harness == "" {
			continue
		}
		key := r.Route.Harness + "\x00" + r.Session
		s, ok := byKey[key]
		if !ok {
			id := r.ID
			if r.Conversation != "" {
				id = r.Conversation
			}
			s = &Session{ID: id, CLI: r.Route.Harness, Session: r.Session, Where: r.Where, State: Idle, Started: r.StartedAt, Link: r.Link, RolledFrom: r.RolledFrom}
			byKey[key] = s
			order = append(order, s)
		}
		s.Turns++
		s.Runs = append(s.Runs, r.ID)
		s.Route = r.Route
		if r.Dir != "" {
			s.Dir = r.Dir
		}
		if r.EndedAt > s.Last {
			s.Last = r.EndedAt
		}
		if r.Context != nil {
			s.Context = r.Context
		}
		if r.Worktree != "" {
			s.Worktree = r.Worktree
		}
	}
	byRun := map[string]*Session{}
	for _, s := range order {
		for _, id := range s.Runs {
			byRun[id] = s
		}
	}
	for _, j := range jobs {
		s := byRun[j.ID]
		switch {
		case s != nil:
			// The record of a background run has no folder of its own:
			// the job knows its worktree.
			if s.Dir == "" {
				s.Dir = j.Dir
			}
			s.Repo = j.Repo
			s.Prompt = firstLine(j.Prompt)
			if !j.Status.Ended() {
				s.State = string(j.Status)
			}
		case j.Status == bg.Queued || j.Status == bg.Running:
			last := j.Started
			if last == "" {
				last = j.Created
			}
			s := &Session{ID: j.ID, CLI: j.Harness, Route: j.Route, Dir: j.Dir, Repo: j.Repo, Where: "bg", State: string(j.Status),
				Started: j.Created, Last: last, Prompt: firstLine(j.Prompt), Runs: []string{j.ID}}
			if j.Route.Harness != "" {
				s.CLI = j.Route.Harness
			}
			order = append(order, s)
		}
	}
	out := make([]Session, 0, len(order))
	for _, s := range order {
		s.Model = s.Route.Model
		switch {
		case s.Route.IsGateway():
			s.Via = "gateway"
		case s.Route.IsLocal():
			s.Via = "local"
		default:
			s.Via = "sign-in"
		}
		out = append(out, *s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return out
}

// firstLine is a task's first line, cut to 80 characters.
func firstLine(p string) string {
	p, _, _ = strings.Cut(strings.TrimSpace(p), "\n")
	p = strings.TrimSpace(p)
	if r := []rune(p); len(r) > 80 {
		p = string(r[:79]) + "…"
	}
	return p
}

// ErrNone and ErrMany are why Find found no session, or more than one.
var (
	ErrNone = errors.New("no session AFK started matches that")
	ErrMany = errors.New("more than one session matches that")
)

// Find picks a session from the list: by its number in the list (1 for
// the first), its AFK id, the id of any of its runs, or the CLI's own
// session id (or a start of it six characters or longer).
func Find(list []Session, what string) (Session, error) {
	what = strings.TrimSpace(what)
	if what == "" {
		return Session{}, ErrNone
	}
	// A number is a row of the list; a longer run of digits may be a
	// CLI's own session id.
	if n, err := strconv.Atoi(what); err == nil && len(what) < 4 {
		if n >= 1 && n <= len(list) {
			return list[n-1], nil
		}
		return Session{}, ErrNone
	}
	var hits []Session
	for _, s := range list {
		match := s.ID == what || s.Session == what
		for _, r := range s.Runs {
			match = match || r == what
		}
		if !match && len(what) >= 6 && strings.HasPrefix(s.Session, what) {
			match = true
		}
		if match {
			hits = append(hits, s)
		}
	}
	switch len(hits) {
	case 0:
		return Session{}, ErrNone
	case 1:
		return hits[0], nil
	}
	// The exact id wins over starts of others.
	for _, s := range hits {
		if s.ID == what || s.Session == what || containsRun(s, what) {
			return s, nil
		}
	}
	return Session{}, ErrMany
}

func containsRun(s Session, id string) bool {
	for _, r := range s.Runs {
		if r == id {
			return true
		}
	}
	return false
}

// Age is how long ago t was, in a few characters: 40s, 12m, 3h, 2d.
func Age(t string, now time.Time) string {
	at, err := time.Parse(time.RFC3339, t)
	if err != nil {
		return "?"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d.Seconds())) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	}
	return strconv.Itoa(int(d.Hours()/24)) + "d"
}
