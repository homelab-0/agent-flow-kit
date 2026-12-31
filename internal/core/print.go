package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
	"github.com/homelab-0/agent-flow-kit/internal/progstat"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// PrintRequest is one afk -p run.
type PrintRequest struct {
	Flags  engine.RouteFlags // Flags.Perm is --mode or --yolo
	Prompt string
	// CurrentTask excludes historical handoff notes for routing. Prompt
	// still carries the complete request for the agent.
	CurrentTask *string
	// Pictures go with the prompt (PNG, JPEG, GIF or WebP). The route is
	// then one that takes them.
	Pictures [][]byte
	// Turns, when set, keeps the run open: each one received is sent to
	// the same process, until the channel is closed. The caller reads the
	// answers from Line, and sends the next turn after one has ended. The
	// CLI can end at any time, and nothing receives after that, so a sender
	// must also watch for Print returning. A turn with a picture of no type
	// AFK knows isn't sent, and ends the run with an error. Only a CLI that
	// takes messages can (CanStayOpen); there is no failover.
	Turns <-chan Turn
	Pass  []string
	// Started, when set, is told the route of each attempt as it starts.
	Started func(engine.Route)
	// BeforeAttempt can veto the actual route and inputs immediately
	// before each launch, including after a wait in the queue.
	BeforeAttempt func(context.Context, engine.Route) error
	// Line, when set, is given each line the CLI prints as it prints it
	// (afk serve reads a streamed answer from them). The run also asks
	// the CLI for its partial output, where its manifest has flags for
	// that.
	Line func(r engine.Route, line []byte)
	// Stop, when it returns true after a failed attempt, keeps the run
	// from trying another route (see oneshot.Deps.Stop).
	Stop func() bool
	// Answered, when it returns true for a run that was stopped, says the
	// stop was the answer: the model called a caller's tool, which ends
	// the turn (afk serve). The run then counts as finished, not stopped.
	Answered func() bool
	// Events, when set, is given what happens in the turn as it happens:
	// the answer's text, tool calls, file changes (package session). A
	// CLI whose manifest names no stream format reports nothing here; its
	// answer still comes when the run ends.
	Events func(r engine.Route, ev session.Event)
	// Continue, when set, makes the run a follow-up in a conversation:
	// it goes to the conversation's CLI and carries on its session. A
	// follow-up is never moved to another route, since the conversation
	// is not there. A run pinned to another CLI, or to a model the
	// conversation's CLI doesn't serve, is no follow-up: it starts a
	// session of its own where it was pinned.
	Continue *Conversation
	// RequireContinuationMode blocks automatic repairs if the launch
	// would start fresh or the effective permission mode changed.
	RequireContinuationMode string
	// BeforeStart runs after launch preparation, local model leases and
	// start hooks. Revalidate mutable inputs just before spawning the CLI.
	BeforeStart func(context.Context) error
	// RestartOn starts a fresh session for a local or gateway handoff.
	// The model and endpoint are revalidated. No old session ID is used.
	RestartOn *engine.Route
	// Where is the kind of run, for hooks: here, print, serve, race,
	// second or switch.
	Where string

	// hooks runs the hooks for this run (set by Print).
	hooks func(hooks.Event)
	// ranMode is the mode the attempt now running started in, "" until
	// it starts (set by Print, cleared by each attempt).
	ranMode *string
}

// Conversation is a conversation AFK is holding with one CLI: the route
// it is on and the CLI's own id for its session.
type Conversation struct {
	Route   engine.Route
	Session string
	// Reroute lets the router pick this turn's route as for a new task.
	// The turn carries the conversation on only when the pick is the
	// conversation's CLI; any other pick starts a new conversation there.
	Reroute bool
}

// followFlags are the flags a follow-up in cv is decided with, given the
// ones it came with, and the conversation's route when the follow-up keeps
// it (nil when the decision picks the route).
func followFlags(f engine.RouteFlags, cv *Conversation) (engine.RouteFlags, *engine.Route) {
	switch {
	case cv.Reroute:
		// The router picks, as for a new task.
	case f.Harness != "" && f.Harness != cv.Route.Harness:
		// Pinned to another CLI. The decision picks it, and a pick the
		// conversation is not on makes this a new one.
	case f.Model == "":
		f.Harness, f.Model = cv.Route.Harness, cv.Route.Model
		return f, &cv.Route
	case (cv.Route.IsGateway() || cv.Route.IsLocal()) && (f.Model == cv.Route.Model ||
		f.Model == cv.Route.CanonicalModel || (cv.Route.IsGateway() && f.Model == "gateway/"+cv.Route.Model) ||
		(cv.Route.IsLocal() && cv.Route.Engine != "" && f.Model == cv.Route.Engine+"/"+cv.Route.Model)):
		// A pin that holds (the composer's /model) naming the model a
		// gateway or local conversation is already on: the turn keeps
		// that route, checked as a follow-up, not as a new pin.
		f.Harness, f.Model = cv.Route.Harness, cv.Route.Model
		return f, &cv.Route
	case f.Harness == "":
		// A model is pinned and no CLI. The conversation's CLI takes
		// it when it serves that model; a model only another CLI
		// serves goes there, where the conversation is not.
		f.Stay = cv.Route.Harness
	}
	return f, nil
}

// heldRoute is the route a follow-up runs on: the conversation's, with
// what pays for it as it is now. now is this turn's pin of the same CLI
// and model, which says whether the CLI runs on an API key today. A
// conversation that began on the plan and is on a key now says so, and
// one that began on a key and is on the plan now stops saying it.
func heldRoute(held, now engine.Route, r *router.Router) engine.Route {
	wasKeyed, isKeyed := held.PoolQuotaSource == router.SourceAPIKey, now.PoolQuotaSource == router.SourceAPIKey
	switch {
	case isKeyed:
		held.EntitlementPool, held.CostClass = now.EntitlementPool, now.CostClass
		held.PoolQuotaSource, held.PoolUsageNote = now.PoolQuotaSource, now.PoolUsageNote
		if !wasKeyed {
			// The plan's figures are not the key's.
			held.PoolState, held.PoolHeadroomPct, held.PoolUsedPct = "available", nil, nil
		}
	case wasKeyed:
		held.EntitlementPool, held.CostClass = r.PoolFor(held.Harness, held.Model), ""
		if r.Catalog != nil {
			held.CostClass = r.Catalog.Pools[held.EntitlementPool].CostClass
		}
		held.PoolQuotaSource, held.PoolUsageNote = "", ""
	}
	// Extra usage is the plan's state now, not when the conversation began.
	switch {
	case !isKeyed && now.ExtraUsage:
		held.ExtraUsage, held.CostClass, held.PoolUsageNote = true, now.CostClass, now.PoolUsageNote
	case held.ExtraUsage && !now.ExtraUsage:
		held.ExtraUsage, held.PoolUsageNote = false, ""
		if !isKeyed {
			held.CostClass = ""
			if r.Catalog != nil {
				held.CostClass = r.Catalog.Pools[held.EntitlementPool].CostClass
			}
		}
	}
	return held.WithPay()
}

// CanContinue reports whether a follow-up can go to a CLI: its manifest
// says how a one-shot run carries on a session.
func CanContinue(harnessName string) bool {
	man, ok := harness.ManifestFor(harnessName)
	return ok && len(man.Session.Continue) > 0
}

// ContinueChecked reports whether the way AFK carries on a conversation
// with a CLI has been run against an install of it (session.
// continue_verified), rather than only read from its help or documentation.
func ContinueChecked(harnessName string) bool {
	man, ok := harness.ManifestFor(harnessName)
	return ok && len(man.Session.Continue) > 0 && man.Session.ContinueVerified != ""
}

// Headless runs a command with no terminal and returns what it printed.
type Headless func(ctx context.Context, argv, env []string, dir string) (stdout, stderr []byte, exit int)

// Print routes the prompt and runs the chosen CLI headless, with failover
// to the next route on a failure (see package oneshot). note gets the
// lines for the person (failover notices). A usage, install or routing
// problem before the first run is returned as an error.
func (c *Core) Print(ctx context.Context, req PrintRequest, note func(string)) (oneshot.Result, error) {
	if req.Prompt == "" {
		return oneshot.Result{}, &UsageError{"-p needs a prompt"}
	}
	if len(req.Pictures) > 0 || req.Turns != nil { // a later turn may have some
		req.Flags.Pictures = true
		if err := checkPictures(req.Pictures); err != nil {
			return oneshot.Result{}, err
		}
	}
	if req.Turns != nil {
		if req.Continue != nil {
			return oneshot.Result{}, &UsageError{"a run that stays open starts its own conversation"}
		}
		req.Stop = func() bool { return true }
	}
	var held *engine.Route
	if cv := req.Continue; cv != nil {
		if cv.Route.Harness == "" || !session.ValidID(cv.Session) {
			return oneshot.Result{}, &UsageError{"a follow-up needs a conversation to carry on"}
		}
		if !CanContinue(cv.Route.Harness) {
			return oneshot.Result{}, &UsageError{cv.Route.Harness + " can't carry on a conversation from a one-shot run"}
		}
		// The decision still runs, so the mode, the rules and what is
		// installed are checked as for any run.
		req.Flags, held = followFlags(req.Flags, cv)
	}
	if old := req.RestartOn; old != nil {
		if req.Continue != nil || req.Flags.OwnSignIn || !old.CanRestartEndpoint() ||
			req.Flags.Harness != old.Harness || req.Flags.Model != old.Model {
			return oneshot.Result{}, &UsageError{"a fresh endpoint session needs the original agent, model and endpoint"}
		}
		req.Flags.NotYourPin = true
	}
	// An automatic repair needs the same fresh endpoint, identity and
	// price checks as a handoff. Keep Continue so the CLI still resumes.
	strictEndpoint := req.RestartOn
	if req.RequireContinuationMode != "" && held != nil && (held.IsGateway() || held.IsLocal()) {
		strictEndpoint = held
	}
	current := req.Prompt
	if req.CurrentTask != nil {
		current = *req.CurrentTask
	}
	d, err := c.decideHeld(ctx, req.Flags, current, held, strictEndpoint)
	if err != nil {
		var usage *UsageError
		if s, serr := c.LoadSettings(c.cwd()); serr == nil && attended(req.Where) && ctx.Err() == nil && !errors.As(err, &usage) {
			c.fire(s, hooks.Event{Event: "needs.you", Where: req.Where, Text: "AFK can't run the prompt: " + cutText(err.Error(), 300), Error: cutText(err.Error(), 600)})
		}
		return oneshot.Result{}, err
	}
	first, err := toEngineRoute(d.choice)
	if err != nil {
		return oneshot.Result{}, err
	}
	if req.Flags.PermIsDefault && d.modeSource == "project" && note != nil {
		note("afk: this repository's permissions.default is " + d.mode + ", so the run is in " + d.mode + ", not " + req.Flags.Perm + " (--mode sets it)")
	}
	// A hook hears the mode a run ran in once it started (a CLI that
	// can't run the mode asked for runs another, and says so), and the
	// mode asked for before then.
	ranMode := ""
	fire := func(e hooks.Event) {
		switch {
		case e.Mode != "":
			ranMode = e.Mode
		case ranMode != "":
			e.Mode = ranMode
		default:
			e.Mode = d.mode
		}
		e.Where = req.Where
		if e.Pool == "" && e.CLI != "" {
			// A pinned route (a follow-up's, say) keeps its pool empty.
			e.Pool = d.st.r.PoolFor(e.CLI, e.Model)
		}
		c.fire(d.st.settings, e)
	}
	req.hooks, req.ranMode = fire, &ranMode
	if cv := req.Continue; cv != nil && !first.SameLaunch(cv.Route) {
		// The pick is another CLI, or the conversation's CLI launched
		// another way (on its own sign-in when the conversation went
		// through a gateway, say). The session is kept where it was
		// started, so the conversation is not there: this is a new one.
		req.Continue = nil
	}
	if cv := req.Continue; cv != nil && first.Model == cv.Route.Model {
		// The follow-up's pin names the CLI and the model only. The
		// route is the conversation's, as it was first chosen: its pool,
		// and how it is launched (a gateway or local route stays one).
		// A route the router picked afresh for this turn (/route) is
		// already this turn's.
		// A gateway or local route's pay is decideHeld's, read this turn.
		restored := first.Pinned && !first.IsGateway() && !first.IsLocal()
		if restored {
			first = heldRoute(cv.Route, first, d.st.r)
		}
		// The task is this turn's, which need not be the one the
		// conversation began with: a run is rated under its own. A route
		// pinned by hand carries no task, and still doesn't.
		if first.TaskClass != "" && (restored || !cv.Reroute) {
			stage, risk, class := d.taskFields()
			first = first.WithTask(stage, risk, class, "the conversation's route, picked for an earlier task")
		}
		if req.Flags.Effort != "" {
			first = first.WithEffort(req.Flags.Effort)
		}
	}
	signals := router.ProbeEnv{Home: c.Home, Getenv: c.getenv}.SignalsPath()
	// ran is whether any CLI was started: a route that can't be launched
	// counts as an attempt and runs nothing.
	ran := false
	// cur is the route being run, which a failure is recorded against.
	var cur engine.Route
	deps := oneshot.Deps{
		Run: func(ctx context.Context, r engine.Route, mode string) oneshot.Output {
			cur = r
			if req.BeforeAttempt != nil {
				if err := req.BeforeAttempt(ctx, r); err != nil {
					return oneshot.Output{AdmissionDenied: true, LaunchError: err.Error()}
				}
			}
			var started bool
			if d.st.settings.SharedPlanLimits {
				pool := router.RunPlan(r)
				finish, err := bg.ReservePlan(c.stateDir(), pool, bg.Limits(d.st.settings.PlanLimits), c.now)
				if err != nil {
					return oneshot.Output{AdmissionDenied: true, LaunchError: "AFK shared plan admission refused: " + err.Error()}
				}
				defer func() {
					if err := finish(started); err != nil && note != nil {
						note("afk: could not settle shared plan attempt: " + err.Error())
					}
				}()
				if ctx.Err() != nil {
					return oneshot.Output{Exit: 130}
				}
			}
			if req.Started != nil {
				req.Started(r)
			}
			out, started := c.runHeadless(ctx, r, mode, req, note)
			ran = ran || started
			c.notePlanUsage(r, out.Stdout)
			return out
		},
		Next: func(ctx context.Context, only []string, pool string) (engine.Route, bool) {
			// Read the pools again: the failure just recorded is in them.
			st, err := c.loadForTurn(ctx, d.repo, false, current)
			if err != nil {
				return engine.Route{}, false
			}
			r, ok, err := st.routeIn(d.task, d.prefer, router.Input{OnlyHarnesses: only, OnlyPool: pool, ExcludePools: d.exclude, OnlyPools: d.only, Pictures: req.Flags.Pictures})
			if err != nil || !ok {
				return engine.Route{}, false
			}
			er, err := toEngineRoute(r)
			return er, err == nil
		},
		Mark: func(kind oneshot.Kind, pool, model, reason string) {
			switch kind {
			case oneshot.KindModel:
				if req.Where == "pilot" {
					reason = "Pilot model unavailable"
				}
				var endpoint string
				if cur.IsGateway() {
					endpoint = cur.GatewayURL
				} else if cur.IsLocal() {
					endpoint = cur.EngineURL
				}
				_ = router.MarkModelUnavailable(signals, router.ModelSignalKey(model, endpoint), reason, c.now())
			case oneshot.KindPool:
				// A failure on a CLI's API key is that key's, not every
				// pay-per-token route's.
				if pool == router.MeteredPool && cur.PoolQuotaSource == router.SourceAPIKey {
					pool = router.KeyedPool(cur.Harness)
				}
				mark := router.MarkPoolDegraded
				if req.Where == "pilot" {
					mark = router.MarkPoolDegradedPrivate
				}
				_ = mark(signals, pool, reason, c.now())
			}
		},
		Note: note,
		Stop: req.Stop,
	}
	// What the working copy looked like before the first attempt, so a
	// failover can say when a failed route left edits behind.
	if snap := gitstat.Take(c.cwd()); snap.OK() {
		deps.Changed = func() *int { return snap.Since().Files }
	}
	pinned := req.Flags.Harness != "" || req.Flags.Model != "" || req.Continue != nil
	// The pinned route's JSON keeps entitlement_pool null; its failures
	// are still recorded against the pool that serves it.
	firstPool := ""
	if first.EntitlementPool == "" {
		firstPool = d.st.r.PoolFor(first.Harness, first.Model)
	}
	ev := RouteEvent("route.chosen", first)
	if ev.Pool == "" {
		ev.Pool = firstPool
	}
	ev.Text = "AFK picked " + routeText(first)
	fire(ev)
	began := c.now()
	res := oneshot.Do(ctx, oneshot.Request{First: first, Pinned: pinned, Harnesses: d.list, Effort: req.Flags.Effort, FirstPool: firstPool, Mode: d.mode, Failover: d.st.settings.Failover, RequireFinal: req.Where == "pilot"}, deps)
	res.Continued = req.Continue != nil && ran
	res.Launched = ran
	if res.Interrupted && req.Answered != nil && req.Answered() {
		res.OK, res.Interrupted, res.Exit, res.Error, res.ErrorText = true, false, 0, "", ""
		if res.Route.Harness == "" {
			res.Route = cur
		}
	}
	// Every prompt that got a route ends with run.end, a route that
	// couldn't be started too: hooks that saw route.chosen hear how it went.
	last := res.Route
	if !res.OK {
		last = cur
	}
	if last.Harness == "" {
		last = first
	}
	// Providers can echo Pilot's input in diagnostics. Keep the outcome
	// and route metadata for hooks, without copying that text into either
	// the event message or its error field.
	end := res
	if req.Where == "pilot" {
		end.Error, end.ErrorText = "", ""
	}
	fireEnd(fire, last, end, c.now().Sub(began), attended(req.Where))
	return res, nil
}

// attended says whether someone is waiting on a run of this kind: a run
// in AFK or afk -p, not a served call, a race side, a second opinion or
// /switch's summary (the switch goes on without one).
func attended(where string) bool { return where == "here" || where == "print" }

func routeText(r engine.Route) string {
	if r.Model == "" {
		return r.Harness
	}
	return r.Harness + " / " + r.Model
}

// fireEnd fires run.end for a run that ended, and run.failed (and
// needs.you, when someone is there for it) for one that failed.
func fireEnd(fire func(hooks.Event), r engine.Route, res oneshot.Result, took time.Duration, attended bool) {
	secs := int64(took.Round(time.Second) / time.Second)
	exit := res.Exit
	e := RouteEvent("run.end", r)
	e.Exit, e.DurationS, e.Tried = &exit, &secs, res.Tried
	switch {
	case res.OK:
		e.Outcome = "ok"
		e.Text = routeText(r) + " finished in " + hooks.Duration(secs)
	case res.Interrupted:
		e.Outcome = "stopped"
		e.Text = routeText(r) + " was stopped after " + hooks.Duration(secs)
	default:
		e.Outcome = "failed"
		e.Error = cutText(res.Error, 600)
		e.Text = fmt.Sprintf("%s failed after %s (exit %d)", routeText(r), hooks.Duration(secs), exit)
		if res.Error != "" {
			e.Text += ": " + cutText(res.Error, 200)
		}
	}
	fire(e)
	if e.Outcome != "failed" {
		return
	}
	e.Event = "run.failed"
	fire(e)
	if attended {
		e.Event = "needs.you"
		if res.NoOther {
			e.Text += "; no other route could take it"
		}
		fire(e)
	}
}

// cutText is s on one line, at most n bytes, cut at a whole character.
func cutText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func toEngineRoute(v any) (engine.Route, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return engine.Route{}, err
	}
	var r engine.Route
	if err := json.Unmarshal(b, &r); err != nil {
		return engine.Route{}, err
	}
	return r, nil
}

// runHeadless plans one print-mode launch and runs it with stdin closed.
// What the person should know about the launch (a stricter mode, the
// folder's settings, a CLI that starts without the project's
// instructions) goes to note before the CLI starts, not after it has
// done its work. started is whether the CLI was run at all: false when
// AFK would not, or could not, launch the route.
func (c *Core) runHeadless(ctx context.Context, r engine.Route, mode string, req PrintRequest, note func(string)) (out oneshot.Output, started bool) {
	if req.ranMode != nil {
		// A route that never starts didn't run in the last one's mode.
		*req.ranMode = ""
	}
	pass := req.Pass
	if req.Line != nil || req.Events != nil {
		if man, ok := harness.ManifestFor(r.Harness); ok && len(man.Stream.Flags) > 0 {
			pass = append(append([]string{}, pass...), man.Stream.Flags...)
		}
	}
	sess := ""
	if req.Continue != nil {
		sess = req.Continue.Session
	}
	give, err := givePictures(r.Harness, req)
	if err != nil {
		return oneshot.Output{Exit: 127, LaunchError: err.Error()}, false
	}
	defer give.clean()
	ctx = context.WithValue(ctx, feederKey{}, give.feed)
	pass = append(append([]string{}, pass...), give.flags...)
	plan, err := c.launchPlan(ctx, r, "print", mode, pass, req.Prompt, sess, req.Flags.Tools, give.feed != nil)
	if err != nil {
		reason := err.Error()
		var pe *engine.PlanError
		if errors.As(err, &pe) {
			reason = pe.Reason
		}
		var denied *costDenied
		return oneshot.Output{AdmissionDenied: errors.As(err, &denied), Exit: 127, LaunchError: fmt.Sprintf("cannot launch %s / %s here: %s", r.Harness, r.Model, reason)}, false
	}
	answerFile := ""
	var ans struct {
		Format string `json:"format"`
		File   string `json:"file"`
	}
	if json.Unmarshal(plan.Answer, &ans) == nil && ans.Format == "text-file" {
		answerFile = ans.File
	}
	defer func() {
		if answerFile != "" {
			_ = os.Remove(answerFile)
		}
	}()
	if wanted := req.RequireContinuationMode; wanted != "" && (sess == "" || plan.Mode != wanted) {
		return oneshot.Output{AdmissionDenied: true, Exit: 127, LaunchError: "continuation or permission mode changed"}, false
	}
	// A headless CLI's hooks must not report into the terminal tab AFK
	// runs in as if the tab were that CLI's (progstat.ScrubPane).
	// Nor may it take an agent session AFK was started from for its own.
	base := progstat.ScrubPane(c.environ())
	if man, ok := harness.ManifestFor(r.Harness); ok {
		base = man.ScrubNested(base)
	}
	env, err := launch.BuildEnv(base, plan.EnvSet, plan.EnvFrom, plan.EnvUnset)
	if err == nil {
		env, err = launch.ResolveRefs(ctx, env, plan.EnvRef, c.Home)
	}
	if err != nil {
		// The error names the variable, never its value.
		return oneshot.Output{Exit: 126, Stderr: []byte("afk: not starting: " + err.Error())}, false
	}
	// The keys AFK hands the CLI never come back out in what it prints.
	red := launch.RedactorFor(env, plan.EnvRef, plan.EnvFrom)
	launch.PrepareDirs(plan.EnvSet)
	modeNote, configNote, instrNote := plan.ModeNote, plan.ConfigNote, plan.InstructionsNote
	if note != nil {
		// A run that an API key pays for says so before it starts, each
		// time: it costs money the plan would not.
		keyNote := KeyNote(r)
		for _, n := range []string{keyNote, modeNote, configNote} {
			if n != "" {
				note("afk: " + n)
			}
		}
		if instrNote != "" {
			note("afk: note: " + instrNote)
		}
		// Said once: the run's output doesn't carry them again.
		modeNote, configNote, instrNote = "", "", ""
	}
	var line func([]byte)
	if req.Events != nil {
		format := ""
		if man, ok := harness.ManifestFor(r.Harness); ok {
			format = man.Stream.Format
		}
		dec := session.NewDecoder(format)
		line = func(b []byte) {
			if req.Line != nil {
				req.Line(r, b)
			}
			for _, ev := range dec.Line(b) {
				req.Events(r, ev)
			}
		}
	}
	if req.Line != nil && line == nil {
		line = func(b []byte) { req.Line(r, b) }
	}
	// A served call, and a one-shot run through a gateway, want a refused
	// request reported in seconds: a gateway that turns the key or the
	// model away (401) would otherwise be retried for minutes in silence.
	if req.Line != nil || r.IsGateway() {
		if man, ok := harness.ManifestFor(r.Harness); ok {
			keys := make([]string, 0, len(man.Stream.Env))
			for k := range man.Stream.Env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				env = append(env, k+"="+man.Stream.Env[k]) // the last value of a name wins
			}
		}
	}
	// Each line is passed on with the keys hidden, a key that streamed
	// text splits across lines included (launch.LineRedactor).
	lred := red.Lines()
	rawLine := line
	if line != nil && lred != nil {
		raw := line
		line = func(b []byte) {
			for _, l := range lred.Line(b) {
				raw(l)
			}
		}
	}
	// A local route's model is held for the run, its server started
	// first when AFK stopped it for being idle.
	release, lerr := c.leaseLocal(ctx, r, note)
	if lerr != nil {
		return oneshot.Output{Exit: 127, LaunchError: fmt.Sprintf("cannot launch %s / %s here: %v", r.Harness, r.Model, lerr)}, false
	}
	defer release()
	if req.hooks != nil {
		e := RouteEvent("run.start", r)
		e.Text = routeText(r) + " started"
		e.Mode = plan.Mode
		req.hooks(e)
	}
	if req.BeforeStart != nil {
		if err := req.BeforeStart(ctx); err != nil {
			return oneshot.Output{AdmissionDenied: true, Exit: 127, LaunchError: err.Error()}, false
		}
	}
	var stdout, stderr []byte
	var exit int
	// A stand-in runner always counts as run.
	started = true
	if c.Headless != nil {
		// A stand-in runner (tests) prints everything at once.
		stdout, stderr, exit = c.Headless(ctx, plan.Argv, env, plan.Cwd)
		if line != nil {
			for _, l := range bytes.Split(stdout, []byte("\n")) {
				if len(l) > 0 {
					line(l)
				}
			}
		}
	} else {
		stdout, stderr, exit, started = execHeadless(ctx, plan.Argv, env, plan.Cwd, line, req.Where == "pilot")
	}
	if rawLine != nil {
		for _, l := range lred.Flush() {
			rawLine(l)
		}
	}
	stdout, stderr = red.Stream(stdout), red.Tail(stderr)
	out = oneshot.Output{Stdout: stdout, Stderr: stderr, Exit: exit, Mode: plan.Mode, ModeNote: modeNote, ConfigNote: configNote, InstructionsNote: instrNote}
	if why := give.refused.Load(); why != nil {
		out.AdmissionDenied, out.LaunchError = true, *why
	}
	if answerFile != "" {
		if b, err := os.ReadFile(answerFile); err == nil {
			out.Answer = red.Tail(b)
		}
	}
	return out, started
}

func (c *Core) environ() []string {
	if c.Environ != nil {
		return c.Environ()
	}
	return os.Environ()
}

// Most a headless run's output is kept: the answer in full up to 64 MiB,
// and the start of stderr (only its first lines are ever shown).
const (
	maxStdout = 64 << 20
	maxStderr = 64 << 10
)

func defaultHeadless(ctx context.Context, argv []string) (*exec.Cmd, func() error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	return cmd, cmd.Run
}

// execHeadless runs argv with stdin on /dev/null and its output captured.
// Cancelling ctx (Ctrl-C) interrupts the CLI and waits a little for it.
// line, when set, is given each line of its output as it is printed.
// A feeder in ctx (feederKey) writes its stdin instead.
// started is whether the CLI's process was started at all: false for a
// binary that could not be run, or a run cancelled before it began.
func execHeadless(ctx context.Context, argv, env []string, dir string, line func([]byte), pilot bool) (out, errOut []byte, exit int, started bool) {
	command := defaultHeadless
	if pilot {
		command = pilotHeadless
	}
	cmd, run := command(ctx, argv)
	cmd.Env, cmd.Dir = env, dir
	var stdout, stderr capped
	stdout.max, stderr.max = maxStdout, maxStderr
	stdout.keepLines = true
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var tee *lineTee
	if line != nil {
		tee = &lineTee{w: &stdout, fn: line}
		cmd.Stdout = tee
		defer tee.flush()
	}
	if feed, _ := ctx.Value(feederKey{}).(feeder); feed != nil {
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, []byte(err.Error()), 127, false
		}
		stdout.sent = new(atomic.Bool)
		fctx, done := context.WithCancel(ctx)
		defer done()
		go feed(fctx, in, stdout.sent)
	}
	err := run()
	if err == nil {
		return stdout.Output(), stderr.Bytes(), 0, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			code = 128 + int(ws.Signal())
		}
		if code <= 0 {
			code = 1
		}
		return stdout.Output(), stderr.Bytes(), code, true
	}
	// It never started, or its output could not be read to the end.
	stderr.Write([]byte(err.Error()))
	return stdout.Output(), stderr.Bytes(), 127, cmd.Process != nil
}

// lineTee passes what is written on to w and hands each whole line to fn.
// A line longer than keptLineMax is passed on but not handed over.
type lineTee struct {
	w    io.Writer
	fn   func([]byte)
	buf  []byte
	skip bool
}

func (t *lineTee) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if !t.skip {
			if len(t.buf)+len(chunk) > keptLineMax {
				t.buf, t.skip = nil, true
			} else {
				t.buf = append(t.buf, chunk...)
			}
		}
		if i < 0 {
			break
		}
		if !t.skip && len(t.buf) > 0 {
			t.fn(t.buf)
		}
		t.buf, t.skip = t.buf[:0], false
		p = p[i+1:]
	}
	return n, err
}

// flush hands over a last line that had no newline.
func (t *lineTee) flush() {
	if !t.skip && len(t.buf) > 0 {
		t.fn(t.buf)
	}
	t.buf = nil
}

// capped keeps the first max bytes written to it and drops the rest.
//
// For stdout (keepLines) it also keeps, past the cap, the last result
// document and the last rate_limit_event of a JSON stream (claude's
// stream-json), so a long run's status events can't push its answer out.
// A JSON stream cut short with no result kept ends in an error document,
// so the run is not taken as having answered with a fragment.
type capped struct {
	bytes.Buffer
	max       int
	keepLines bool
	dropped   bool
	line      []byte // the line being written, once past the cap
	skipping  bool   // the current line is too long to keep
	result    []byte
	usage     []byte
	// sent is set as a run that stays open is sent another turn. Only the
	// last turn's output is kept, with the last plan usage of any.
	sent *atomic.Bool
}

func (w *capped) Write(p []byte) (int, error) {
	n := len(p)
	if w.sent != nil && w.sent.Swap(false) {
		w.nextTurn()
	}
	if !w.dropped {
		room := w.max - w.Len()
		if len(p) <= room {
			w.Buffer.Write(p)
			return n, nil
		}
		w.Buffer.Write(p[:max(room, 0)])
		p = p[max(room, 0):]
		w.dropped = true
		if !w.keepLines {
			return n, nil
		}
		// Finish the line the cap cut, without keeping it.
		w.skipping = true
	}
	if !w.keepLines {
		return n, nil
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if !w.skipping {
			if len(w.line)+len(chunk) > keptLineMax {
				w.line, w.skipping = nil, true
			} else {
				w.line = append(w.line, chunk...)
			}
		}
		if i < 0 {
			break
		}
		if !w.skipping {
			w.keep(w.line)
		}
		w.line, w.skipping = nil, false
		p = p[i+1:]
	}
	return n, nil
}

// keptLineMax is the longest line kept past the cap.
const keptLineMax = 4 << 20

func (w *capped) keep(line []byte) {
	switch {
	case bytes.Contains(line, []byte(`"type":"result"`)):
		w.result = append([]byte(nil), line...)
	case bytes.Contains(line, []byte(`"rate_limit_event"`)):
		w.usage = append([]byte(nil), line...)
	}
}

// Output is what was kept: everything, or the start up to its last whole
// line plus the documents kept past the cap.
func (w *capped) Output() []byte {
	if !w.dropped || !w.keepLines {
		return w.Bytes()
	}
	if len(w.line) > 0 && !w.skipping {
		w.keep(w.line) // a last line with no newline
		w.line = nil
	}
	b := w.Bytes()
	head := b
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		head = b[:i+1]
	}
	stream := bytes.HasPrefix(bytes.TrimSpace(b), []byte("{"))
	if !stream {
		return b
	}
	out := append([]byte(nil), head...)
	for _, d := range [][]byte{w.usage, w.result} {
		if len(d) > 0 {
			out = append(append(out, d...), '\n')
		}
	}
	if len(w.result) == 0 {
		out = append(out, []byte(`{"type":"result","is_error":true,"result":"afk: the CLI's output passed 64 MiB before its answer, which was lost"}`+"\n")...)
	}
	return out
}

// notePlanUsage keeps the plan usage a run's own output reported, so the
// next route card shows a measured figure. Only Claude on its plan login
// reports it (a gateway route's limits aren't the plan's).
func (c *Core) notePlanUsage(r engine.Route, stdout []byte) {
	if r.Harness != "claude" || strings.HasSuffix(r.LaunchClass, "-gateway") {
		return
	}
	pool := r.EntitlementPool
	if pool == "" {
		pool = "anthropic-max"
	}
	if pool != "anthropic-max" {
		return
	}
	u, ok := router.ParseClaudeUsage(stdout, c.now())
	if !ok {
		return
	}
	_ = router.RecordPlanUsage(router.ProbeEnv{Home: c.Home, Getenv: c.getenv}.UsagePath(), pool, u)
}

// KeyNote is the sentence said before a run that an API key or a plan's
// extra usage pays for
// ("claude runs on an API key, billed per token (ANTHROPIC_API_KEY is
// set)"), or "" for any other route. Every way of starting a run says it:
// it costs money the plan would not.
func KeyNote(r engine.Route) string {
	if r.ExtraUsage && r.PoolUsageNote != "" {
		return r.PoolUsageNote
	}
	if r.PoolQuotaSource != router.SourceAPIKey {
		return ""
	}
	if r.PoolUsageNote != "" {
		return r.PoolUsageNote
	}
	return router.APIKeyNote(r.Harness, "")
}
