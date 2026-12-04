package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/failsig"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// eventsDir is where each run's events file goes: events in the state
// folder.
func eventsDir() string {
	e := configEnv()
	return runevents.Dir(config.PathsFor(e.Home, e.Getenv).State)
}

// eventsKept is how long a run's events file is kept after its last
// change: the run record stays, the step by step view goes.
const eventsKept = 30 * 24 * time.Hour

// pruned is when this process last cleared old events files: once a
// day at most, when a run starts.
var (
	pruneMu sync.Mutex
	pruned  time.Time
)

// pruneEvents clears events files older than eventsKept, unless that was
// done less than a day ago.
func pruneEvents(dir string, now time.Time) {
	pruneMu.Lock()
	defer pruneMu.Unlock()
	if !pruned.IsZero() && now.Sub(pruned) < 24*time.Hour {
		return
	}
	pruned = now
	runevents.Prune(dir, now.Add(-eventsKept))
}

// openRunEvents starts run id's events file with a Started event. It
// returns nil (which records nothing) when the file can't be opened, or
// for a run whose record isn't kept: its fallback id may come again.
func openRunEvents(id, where string) *runevents.Writer {
	if !runevents.ValidID(id) {
		return nil
	}
	dir := eventsDir()
	pruneEvents(dir, time.Now())
	// The id was just reserved, so a file under it is left from a run
	// whose record went (a record that couldn't be written frees its id
	// again): it isn't this run's.
	_ = os.Remove(runevents.Path(dir, id))
	w, err := runevents.Open(dir, id)
	if err != nil {
		return nil
	}
	w.Add(runevents.Event{Kind: runevents.Started, Where: where})
	return w
}

// eventsStarted is a PrintRequest.Started that records each attempt's
// route, then calls next (when set).
func eventsStarted(w *runevents.Writer, next func(engine.Route)) func(engine.Route) {
	if w == nil {
		return next
	}
	return func(r engine.Route) {
		w.Add(runevents.Event{Kind: runevents.Route, Harness: r.Harness, Model: r.Model})
		if next != nil {
			next(r)
		}
	}
}

// eventsOf is a PrintRequest.Events that records what the CLI reports,
// then calls next (when set). The answer's text isn't recorded.
func eventsOf(w *runevents.Writer, next func(engine.Route, session.Event)) func(engine.Route, session.Event) {
	if w == nil {
		return next
	}
	return func(r engine.Route, ev session.Event) {
		addSessionEvent(w, ev)
		if next != nil {
			next(r, ev)
		}
	}
}

// addSessionEvent records one event a CLI's stream reported.
func addSessionEvent(w *runevents.Writer, ev session.Event) {
	switch ev.Kind {
	case session.Started:
		if ev.Session != "" {
			w.Add(runevents.Event{Kind: runevents.Session, SessionID: ev.Session})
		}
	case session.Tool, session.File:
		if ev.Step != nil {
			w.Add(runevents.Event{Kind: runevents.Step, Step: &runevents.StepInfo{
				ID: ev.Step.ID, Name: ev.Step.Name, Detail: ev.Step.Detail, Op: ev.Step.Op, Status: ev.Step.Status,
			}})
		}
	case session.Used:
		if ev.Usage != nil {
			w.Add(runevents.Event{Kind: runevents.Usage, Input: ev.Usage.Input, Output: ev.Usage.Output})
		}
	case session.Ctx:
		if ev.Context != nil {
			w.Add(runevents.Event{Kind: runevents.Context, Used: ev.Context.Used, Window: ev.Context.Window})
		}
	case session.Compacted:
		w.Add(runevents.Event{Kind: runevents.Compacted})
	}
}

// endRunEvents writes how a run ended and closes its events file.
// cliErr is the CLI's own error text (oneshot's ErrorText): only what kind
// of failure it was is written, since a CLI's output can carry the task
// or the answer.
func endRunEvents(w *runevents.Writer, ok, stopped bool, exit int, cliErr string) {
	switch {
	case stopped:
		w.End(runevents.Stopped, exit, "")
	case ok:
		w.End(runevents.Done, exit, "")
	default:
		w.End(runevents.Failed, exit, failureKind(cliErr))
	}
}

// failureKind says what kind of failure a CLI's error text is, in words
// that never repeat the text.
func failureKind(cliErr string) string {
	switch {
	case strings.TrimSpace(cliErr) == "":
		return "the CLI failed"
	case failsig.Auth(cliErr):
		return "the CLI isn't signed in"
	case failsig.Quota(cliErr):
		return "the plan's usage limit was reached"
	case failsig.Overloaded(cliErr):
		return "the provider was overloaded or rate limited"
	case oneshot.Classify(cliErr) == oneshot.KindModel:
		return "the provider refused the model"
	}
	return "the CLI failed"
}

// dropRunEvents closes and removes the events file of a run that keeps
// no record.
func dropRunEvents(w *runevents.Writer, id string) {
	if w == nil {
		return
	}
	w.Close()
	_ = os.Remove(runevents.Path(eventsDir(), id))
}

// runsEventsCmd is afk runs follow and afk runs events.
func runsEventsCmd(sub string, argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	var ids []string
	for _, a := range argv {
		switch {
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk runs %s: unknown option %s\n", sub, a)
			return 2
		default:
			ids = append(ids, a)
		}
	}
	if len(ids) != 1 {
		fmt.Fprintf(stderr, "afk runs %s: needs one run id (afk bg list and afk sessions show them)\n", sub)
		return 2
	}
	id := ids[0]
	if !runevents.ValidID(id) {
		fmt.Fprintf(stderr, "afk runs %s: %q is not a run id\n", sub, id)
		return 2
	}
	dir := eventsDir()
	show := func(e runevents.Event) {
		if asJSON {
			b, _ := json.Marshal(e)
			fmt.Fprintln(stdout, string(b))
			return
		}
		if line := eventLine(e); line != "" {
			fmt.Fprintln(stdout, line)
		}
	}
	if sub == "events" {
		evs, err := runevents.Read(dir, id, 0)
		if err != nil {
			fmt.Fprintf(stderr, "afk runs events: %v\n", err)
			return 1
		}
		if len(evs) == 0 {
			fmt.Fprintf(stderr, "afk runs events: %s has no events: it ran before AFK kept them, or it was an interactive session\n", id)
			return 1
		}
		for _, e := range evs {
			show(e)
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A run that has no events yet may be queued: it is waited for while
	// its job is still waiting or running. Anything else with no file is
	// unknown, or ran before AFK kept events.
	if _, err := os.Stat(runevents.Path(dir, id)); err != nil && !runLive(id) {
		fmt.Fprintf(stderr, "afk runs follow: %s has no events: it isn't running, and it ran before AFK kept them or was an interactive session\n", id)
		return 1
	}
	// A writer that died without an end (its process was killed) is
	// given up on once nothing says the run goes on (its job, or the
	// process that wrote its start) and nothing new came for a while.
	quiet := time.Time{}
	gone := func() bool {
		if runLive(id) || runevents.Writing(dir, id) {
			quiet = time.Time{}
			return false
		}
		if quiet.IsZero() {
			quiet = time.Now()
		}
		return time.Since(quiet) > 10*time.Second
	}
	shown := func(e runevents.Event) {
		quiet = time.Time{}
		show(e)
	}
	_, err := runevents.Follow(ctx, dir, id, 0, 250*time.Millisecond, gone, shown)
	if errors.Is(err, runevents.ErrGone) {
		fmt.Fprintf(stderr, "afk runs follow: %s stopped without saying how it ended (its process was stopped or killed, or it keeps no record)\n", id)
		return 1
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(stderr, "afk runs follow: %v\n", err)
		return 1
	}
	return 0
}

// runLive reports whether a background run of this id is queued or
// running. A queued one with no supervisor to start it gets one. Runs in
// AFK and race sides hold their events file while they write it, which
// runevents.Writing checks.
func runLive(id string) bool {
	return runLiveAt(id, time.Now())
}

// supervisorTried is when a follow last started a supervisor: at most one
// every supervisorRetry, so one that dies at start isn't started 4 times a
// second.
var (
	supervisorMu    sync.Mutex
	supervisorTried time.Time
)

const supervisorRetry = 15 * time.Second

func runLiveAt(id string, now time.Time) bool {
	j, err := bg.Load(bgDir(), id)
	if err != nil {
		return false
	}
	j = bg.Shown(bgDir(), j)
	if j.Status == bg.Queued {
		if _, ok := bg.SupervisorPID(bgDir()); !ok {
			supervisorMu.Lock()
			if now.Sub(supervisorTried) >= supervisorRetry {
				supervisorTried = now
				_ = ensureSupervisor()
			}
			supervisorMu.Unlock()
		}
	}
	return !j.Status.Ended()
}

// eventLine is one event as afk runs follow prints it ("" for one it
// doesn't print).
func eventLine(e runevents.Event) string {
	at := e.At
	if t, err := time.Parse(time.RFC3339Nano, e.At); err == nil {
		at = t.Local().Format("15:04:05")
	}
	switch e.Kind {
	case runevents.Started:
		return at + "  started (" + e.Where + ")"
	case runevents.Route:
		r := e.Harness
		if e.Model != "" {
			r += " / " + e.Model
		}
		return at + "  on " + r
	case runevents.Session:
		return at + "  session " + e.SessionID
	case runevents.Step:
		// A call is shown once, when it ends; a file change when it
		// happens.
		if e.Step == nil || (e.Step.Status == session.StepStarted && e.Step.Op == "") {
			return ""
		}
		mark := "·"
		switch e.Step.Status {
		case session.StepDone:
			mark = "✓"
		case session.StepFailed:
			mark = "✗"
		}
		what := e.Step.Name
		if e.Step.Op != "" {
			what = e.Step.Op
		}
		if e.Step.Detail != "" {
			what += "  " + e.Step.Detail
		}
		return at + "  " + mark + " " + what
	case runevents.Usage:
		return fmt.Sprintf("%s  tokens: %d in, %d out", at, e.Input, e.Output)
	case runevents.Context:
		if e.Window > 0 {
			return fmt.Sprintf("%s  context: %d of %d", at, e.Used, e.Window)
		}
		return fmt.Sprintf("%s  context: %d", at, e.Used)
	case runevents.Compacted:
		return at + "  the CLI compacted the session"
	case runevents.Truncated:
		return at + "  (later steps not kept: the run's events file is full)"
	case runevents.Ended:
		s := at + "  " + e.Status
		if e.Exit != 0 {
			s += fmt.Sprintf(" (exit %d)", e.Exit)
		}
		if e.Error != "" {
			s += ": " + e.Error
		}
		return s
	}
	return ""
}
