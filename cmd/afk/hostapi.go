package main

import (
	"context"
	"net/http"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/usagehist"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// hostRoutes adds AFK's resources to the host's API. Every handler calls
// the same code the commands and the TUI call.
func hostRoutes(api *host.API, h *hostDeps) {
	api.Get("/v1/afk/host", func(context.Context, *host.Request) (any, error) {
		return map[string]any{
			"schema": host.Schema, "machine": h.machine, "pid": os.Getpid(), "version": afkVersion(),
			"started": h.started.UTC().Format(time.RFC3339), "socket": h.socket, "serve": h.serve,
		}, nil
	})
	api.Get("/v1/afk/runs", func(_ context.Context, r *host.Request) (any, error) {
		since := time.Now().Add(-30 * 24 * time.Hour)
		if s := r.URL.Query().Get("since"); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return nil, host.Errorf(http.StatusBadRequest, "since is a time such as 2026-12-01T00:00:00Z")
			}
			since = t
		}
		limit := 200
		if s := r.URL.Query().Get("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > runrec.MaxLoad {
				return nil, host.Errorf(http.StatusBadRequest, "limit is a number from 1 to %d", runrec.MaxLoad)
			}
			limit = n
		}
		return map[string]any{"schema": "afk-runs/1", "machine": h.machine, "runs": listRuns(h.home, since, limit)}, nil
	})
	api.Get("/v1/afk/runs/{id}", func(_ context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		if !runevents.ValidID(id) {
			return nil, host.Errorf(http.StatusBadRequest, "%q is not a run id", id)
		}
		d, ok := runDetail(h.home, id)
		if !ok {
			return nil, host.Errorf(http.StatusNotFound, "no run %s", id)
		}
		d.Machine = h.machine
		return d, nil
	})
	api.Get("/v1/afk/runs/{id}/events", func(_ context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		evs, err := runevents.Read(eventsDir(), id, after)
		if err != nil {
			return nil, host.Errorf(http.StatusBadRequest, "%v", err)
		}
		if evs == nil {
			evs = []runevents.Event{}
		}
		return map[string]any{"schema": runevents.Schema, "run": id, "events": evs, "over": runevents.Over(evs)}, nil
	})
	api.Do(http.MethodPost, "/v1/afk/runs/{id}/stop", "run.stop", host.Manage, nil, func(_ context.Context, r *host.Request) (any, error) {
		id := r.PathValue("id")
		j, err := bg.Load(bgDir(), id)
		if err != nil {
			return nil, host.Errorf(http.StatusNotFound, "%s is not a background run", id)
		}
		if j.Status.Ended() {
			return nil, host.Errorf(http.StatusConflict, "%s already ended (%s)", id, j.Status)
		}
		if err := bg.RequestStop(bgDir(), id); err != nil {
			return nil, err
		}
		return map[string]string{"run": id, "asked": "stop"}, nil
	})
	api.Get("/v1/afk/plans", func(ctx context.Context, _ *host.Request) (any, error) {
		p, at, err := h.plans(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"schema": "afk-plans/1", "machine": h.machine, "read_at": at.UTC().Format(time.RFC3339), "probe": p}, nil
	})
	api.Get("/v1/afk/usage/history", func(_ context.Context, r *host.Request) (any, error) {
		to := time.Now()
		from := to.Add(-35 * 24 * time.Hour)
		for k, t := range map[string]*time.Time{"from": &from, "to": &to} {
			if s := r.URL.Query().Get(k); s != "" {
				v, err := time.Parse(time.RFC3339, s)
				if err != nil {
					return nil, host.Errorf(http.StatusBadRequest, "%s is a time such as 2026-12-01T00:00:00Z", k)
				}
				*t = v
			}
		}
		c := h.newCore()
		rs, err := usagehist.Load(c.UsageHistoryPath(), from, to)
		if err != nil {
			return nil, err
		}
		if rs == nil {
			rs = []usagehist.Reading{}
		}
		return map[string]any{"schema": "afk-usage-history/1", "machine": h.machine, "readings": rs}, nil
	})
	api.Get("/v1/afk/audit", func(_ context.Context, r *host.Request) (any, error) {
		n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if n <= 0 || n > 1000 {
			n = 100
		}
		out := api.Audit.Last(n)
		if out == nil {
			out = []host.Entry{}
		}
		return map[string]any{"entries": out}, nil
	})
}

// runItem is one run as the lists show it: the record once the run has
// ended, the job while a background run waits or runs, and what its
// events say while a run in AFK goes on.
type runItem struct {
	ID string `json:"id"`
	// Status is queued, running, done, failed or stopped (unknown for a
	// run whose events stopped without an end, its process killed).
	Status  string `json:"status"`
	Where   string `json:"where,omitempty"`
	Title   string `json:"title,omitempty"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
	Pool    string `json:"pool,omitempty"`
	Started string `json:"started,omitempty"`
	Ended   string `json:"ended,omitempty"`
	// Waiting is why a queued background run hasn't started.
	Waiting string `json:"waiting,omitempty"`
	// Events is whether the run has an events file to follow or read.
	Events bool `json:"events"`
	// Changes is whether the run's changes wait in a worktree of its own,
	// to be applied or discarded.
	Changes bool           `json:"changes"`
	Record  *runrec.Record `json:"record,omitempty"`
}

// Only paired candidates use the Inbox's "pick a side" action.
func runLocation(r *runrec.Record) string {
	if r.AdaptiveSolo() {
		return "adaptive"
	}
	return r.Where
}

// listRuns is the runs since since, newest first: background jobs that
// haven't ended, runs going on in AFK, and every run record.
func listRuns(home string, since time.Time, limit int) []runItem {
	evDir := eventsDir()
	seen := map[string]bool{}
	out := []runItem{}
	waiting := map[string]bool{}
	if trees, err := worktree.List(worktreeRoot()); err == nil {
		for _, t := range trees {
			waiting[t.Run] = !t.Running
		}
	}
	jobs, _ := bg.List(bgDir())
	for _, j := range jobs {
		j = bg.Shown(bgDir(), j)
		if j.Status.Ended() {
			continue
		}
		seen[j.ID] = true
		it := runItem{ID: j.ID, Status: string(j.Status), Where: "bg", Title: runrec.TitleOf(j.Prompt), Harness: j.Route.Harness, Model: j.Route.Model, Pool: j.Pool, Started: j.Started, Waiting: j.Waiting}
		if it.Harness == "" {
			it.Harness, it.Model = j.Harness, j.Model
		}
		if it.Started == "" {
			it.Started = j.Created
		}
		_, it.Events = runevents.Last(evDir, j.ID)
		out = append(out, it)
	}
	for _, r := range runrec.Load(runrec.DirFor(home, os.Getenv), since) {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		r := r
		it := runItem{ID: r.ID, Where: runLocation(&r), Title: r.Title, Harness: r.Route.Harness, Model: r.Route.Model, Started: r.StartedAt, Ended: r.EndedAt, Record: &r}
		it.Status = runrec.StatusOf(r)
		out = append(out, it)
	}
	// Runs going on in AFK have events and no record yet. All are listed
	// before the newest are kept: they are often the newest of all.
	for _, id := range runevents.Runs(evDir) {
		if seen[id] {
			continue
		}
		last, ok := runevents.Last(evDir, id)
		head := runevents.Head(evDir, id)
		if !ok || len(head) == 0 {
			continue
		}
		first := head[0]
		if t, err := time.Parse(time.RFC3339Nano, last.At); err != nil || t.Before(since) {
			continue
		}
		it := runItem{ID: id, Where: first.Where, Started: first.At, Events: true, Status: "running"}
		for _, e := range head {
			if e.Kind == runevents.Route {
				it.Harness, it.Model = e.Harness, e.Model
			}
		}
		if last.Kind == runevents.Ended {
			it.Status, it.Ended = last.Status, last.At
		} else if !runevents.Writing(evDir, id) {
			// No end, and nothing writes it: its process was killed.
			it.Status = "unknown"
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Started > out[j].Started })
	if len(out) > limit {
		out = out[:limit]
	}
	// A record's events are read only for the runs kept.
	for i := range out {
		out[i].Changes = waiting[out[i].ID]
		if out[i].Record == nil {
			continue
		}
		if last, ok := runevents.Last(evDir, out[i].ID); ok {
			out[i].Events = true
			if last.Kind == runevents.Ended && last.Status != "" {
				out[i].Status = last.Status
			}
		}
	}
	return out
}

// runView is one run in full.
type runView struct {
	Machine string         `json:"machine"`
	Run     runItem        `json:"run"`
	Record  *runrec.Record `json:"record,omitempty"`
	// Job is a background run's job: its task, and its answer once it
	// ended. The task is shown only here, where afk bg show shows it.
	Job *bg.Job `json:"job,omitempty"`
}

func runDetail(home, id string) (runView, bool) {
	var v runView
	if r, err := runrec.Get(runrec.DirFor(home, os.Getenv), id); err == nil {
		v.Record = &r
	}
	if j, err := bg.Load(bgDir(), id); err == nil {
		j = bg.Shown(bgDir(), j)
		v.Job = &j
	}
	last, hasEvents := runevents.Last(eventsDir(), id)
	if v.Record == nil && v.Job == nil && !hasEvents {
		return v, false
	}
	v.Run = runItem{ID: id, Events: hasEvents, Record: v.Record}
	if t, err := worktree.Load(worktreeRoot(), id); err == nil && !t.Running {
		v.Run.Changes = true
	}
	switch {
	case v.Record != nil:
		r := v.Record
		v.Run.Where, v.Run.Title, v.Run.Harness, v.Run.Model, v.Run.Started, v.Run.Ended = runLocation(r), r.Title, r.Route.Harness, r.Route.Model, r.StartedAt, r.EndedAt
		v.Run.Status = runrec.StatusOf(*r)
	case v.Job != nil:
		v.Run.Where, v.Run.Title, v.Run.Started, v.Run.Waiting = "bg", runrec.TitleOf(v.Job.Prompt), v.Job.Started, v.Job.Waiting
		v.Run.Harness, v.Run.Model = v.Job.Route.Harness, v.Job.Route.Model
	default:
		v.Run.Status = "running"
		if !runevents.Writing(eventsDir(), id) {
			v.Run.Status = "unknown"
		}
	}
	if v.Job != nil {
		v.Run.Status, v.Run.Pool = string(v.Job.Status), v.Job.Pool
	}
	if hasEvents && last.Kind == runevents.Ended && last.Status != "" && (v.Job == nil || v.Job.Status.Ended()) {
		v.Run.Status = last.Status
	}
	return v, true
}
