package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/acp"
	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const acpUsage = `afk acp: AFK as an agent for an editor that speaks the Agent Client
Protocol (Zed, and others). The editor starts it and talks to it over
stdin and stdout; you don't run it by hand.

Register it as a custom agent in your editor, with the command
  afk acp

Each prompt is routed the way afk routes a task, and runs on the CLI and
model AFK picks, on that CLI's own sign-in, in the session's folder. A
follow-up carries on the same conversation with the same CLI. The answer,
the tools the CLI calls and the files it changes show in the editor as
they happen.

The editor's model picker lists AFK's routes: AFK picks (the default),
a kind of task for AFK to route as, or one of your installed CLIs, with
AFK picking its model or one of the models that CLI reports for your
account.

Options, set where you register it:
  --mode <mode>    the mode sessions start in, and the most a session can
                   be moved to from the editor: read-only, edits (the
                   default), auto or yolo
  --per-minute N, --per-day N, --concurrent N
                   how many turns it lets through (0 is no limit; the
                   defaults are an AFK key's: 10 a minute, 500 a day,
                   2 at once)
`

// acpKey names afk acp's turns in limits and run records.
const acpKey = "afk acp"

// acpModes are the modes a session can be in, least first.
var acpModes = []acp.Mode{
	{ID: "read-only", Name: "Read-only", Description: "Read and search; no edits, no commands that change anything"},
	{ID: "edits", Name: "Edits", Description: "Edit files in the project; commands that would need asking aren't run"},
	{ID: "auto", Name: "Auto", Description: "Edit and run commands inside the CLI's sandbox"},
	{ID: "yolo", Name: "Yolo", Description: "Anything, with no prompts and no sandbox (only in a folder AFK trusts)"},
}

type acpFlags struct {
	mode   string
	limits apikey.Limits
}

var errACPHelp = errors.New("help")

func parseACP(argv []string) (acpFlags, error) {
	f := acpFlags{mode: "edits", limits: apikey.DefaultLimits(apikey.KindRouter)}
	for i := 0; i < len(argv); i++ {
		name, val, inline := strings.Cut(argv[i], "=")
		next := func() (string, error) {
			if inline {
				return val, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return argv[i], nil
		}
		var err error
		switch name {
		case "-h", "--help", "help":
			return f, errACPHelp
		case "--mode":
			f.mode, err = next()
		case "--per-minute", "--per-day", "--concurrent":
			var v string
			if v, err = next(); err == nil {
				n, cerr := strconv.Atoi(v)
				if cerr != nil || n < 0 || n > apikey.MaxLimit {
					return f, fmt.Errorf("%s takes a count from 0 (no limit) to %d", name, apikey.MaxLimit)
				}
				switch name {
				case "--per-minute":
					f.limits.PerMinute = n
				case "--per-day":
					f.limits.PerDay = n
				default:
					f.limits.Concurrent = n
				}
			}
		default:
			return f, fmt.Errorf("unknown option %s (afk acp --help)", argv[i])
		}
		if err != nil {
			return f, err
		}
	}
	if acpModeRank(f.mode) < 0 {
		return f, fmt.Errorf("--mode is read-only, edits, auto or yolo (not %q)", f.mode)
	}
	return f, nil
}

func acpModeRank(mode string) int {
	for i, m := range acpModes {
		if m.ID == mode {
			return i
		}
	}
	return -1
}

func acpCmd(argv []string, stdout, stderr io.Writer) int {
	// Usually started by another CLI: its session stays out of what runs here.
	harness.LeaveParentSessions()
	f, err := parseACP(argv)
	if errors.Is(err, errACPHelp) {
		fmt.Fprint(stdout, acpUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk acp:", err)
		return 2
	}
	home, _ := os.UserHomeDir()
	c := core.New()
	c.NoTerminal = true
	a := newACPAgent(c, f, runrec.DirFor(home, os.Getenv), acpGuard(nestedRun(os.Getenv, afkAncestors)))
	// The route list is read while the editor starts up, so the first
	// session doesn't wait for every CLI to be asked.
	go a.routeChoices(context.Background())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); stop() }()
	v := afkVersion() // never empty: ACP requires a version
	srv := &acp.Server{Name: "afk", Title: "AFK", Version: v, Agent: a,
		Log: func(format string, args ...any) { fmt.Fprintf(stderr, "afk acp: "+format+"\n", args...) }}
	if err := srv.Run(ctx, os.Stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "afk acp:", err)
		return 1
	}
	return 0
}

// acpGuard is the guard mcp serve uses, in afk acp's words: inside a call
// through afk serve, or a run afk mcp serve started, or where AFK can't
// tell, it runs nothing.
func acpGuard(g runGuard) runGuard {
	switch g.kind {
	case guardServed:
		g.why = "this came through afk serve, so afk acp runs nothing for it: a served call reaches your plans only as serve.plan_runs allows"
	case guardNested:
		g.why = "this is inside a run AFK started for afk mcp serve, so afk acp runs nothing: a CLI asking itself through AFK would loop"
	case guardUnknown:
		g.why = "AFK can't read the processes above it, so it can't tell whether this came through afk serve, and runs nothing rather than risk it"
	}
	return g
}

// acpAgent is afk acp's sessions, and the backend and limits their turns
// go through.
type acpAgent struct {
	c       *core.Core
	b       *serve.CoreBackend
	limits  apikey.Limits
	limiter *apikey.Limiter
	top     string // the most a session can be moved to
	guard   runGuard

	mu       sync.Mutex
	n        int
	sessions map[string]*acpSession

	// routes are the route choices, as they were last read, and when.
	routes   []acp.ChoiceGroup
	routesAt time.Time
	// reading is open while the CLIs are being asked, so only one asks
	// at a time and the rest wait for its answer.
	reading chan struct{}
}

// acpAuto is the route that lets AFK pick, a session's first.
const acpAuto = "afk/auto"

// acpRoutesFor is how long the route choices are kept before the CLIs
// are asked again.
const acpRoutesFor = 5 * time.Minute

// acpSession is one session the editor opened.
type acpSession struct {
	cwd  string
	mode string
	// route is what answers the session's prompts: acpAuto, "afk/<task>",
	// "<cli>" (AFK picks the model) or "<cli>/<model>".
	route string
	conv  *core.Conversation
	// tools numbers the session's tool calls: ACP wants an id unique in
	// the session, across its turns.
	tools *acpTools
}

func newACPAgent(c *core.Core, f acpFlags, runsDir string, guard runGuard) *acpAgent {
	a := &acpAgent{c: c, limits: f.limits, limiter: &apikey.Limiter{}, top: f.mode, guard: guard, sessions: map[string]*acpSession{}}
	serve.SeedLimiterFrom(a.limiter, runsDir, time.Now(), "acp")
	// No worktrees: the editor shows the changes in the folder it opened,
	// as they are made. A turn may take as long as a turn in AFK does.
	a.b = &serve.CoreBackend{Core: c, RunsDir: runsDir, Where: "acp", OwnPlans: true, Timeout: 2 * time.Hour}
	return a
}

// modes are the modes a session may be in: up to the one afk acp was
// registered with.
func (a *acpAgent) modes() []acp.Mode {
	return acpModes[:acpModeRank(a.top)+1]
}

func (a *acpAgent) NewSession(_ context.Context, cwd string) (string, []acp.Mode, string, error) {
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return "", nil, "", &acp.Error{Code: acp.CodeInvalidParams, Message: cwd + " is not a folder"}
	}
	if filepath.Dir(cwd) == cwd {
		return "", nil, "", &acp.Error{Code: acp.CodeInvalidParams, Message: "a session at the root of the disk would let a CLI read all of it; open a project folder"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.n++
	id := fmt.Sprintf("afk-%d-%d", os.Getpid(), a.n)
	a.sessions[id] = &acpSession{cwd: cwd, mode: a.top, route: acpAuto, tools: &acpTools{cwd: cwd}}
	return id, a.modes(), a.top, nil
}

func (a *acpAgent) SetMode(id, mode string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return &acp.Error{Code: acp.CodeNoSession, Message: "no session " + id}
	}
	if r := acpModeRank(mode); r < 0 || r > acpModeRank(a.top) {
		return &acp.Error{Code: acp.CodeInvalidParams, Message: fmt.Sprintf("this afk acp offers modes up to %s (set with --mode where it is registered)", a.top)}
	}
	s.mode = mode
	return nil
}

// routeChoices are the routes a session can be set to: AFK's own, then
// each installed CLI with the models it reports for this account. Never a
// catalog's guess: a CLI that reports no models has only "AFK picks the
// model".
func (a *acpAgent) routeChoices(ctx context.Context) []acp.ChoiceGroup {
	a.mu.Lock()
	if a.routes != nil {
		// A list that has aged is read again in the background; the
		// editor gets the one there is now, without waiting.
		r := a.routes
		if time.Since(a.routesAt) >= acpRoutesFor && a.reading == nil {
			a.reading = make(chan struct{})
			go a.readRoutes(a.reading)
		}
		a.mu.Unlock()
		return r
	}
	wait := a.reading
	if wait == nil {
		wait = make(chan struct{})
		a.reading = wait
		go a.readRoutes(wait)
	}
	a.mu.Unlock()
	select {
	case <-wait:
	case <-ctx.Done():
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.routes != nil {
		return a.routes
	}
	return []acp.ChoiceGroup{acpAFKRoutes()}
}

// acpAFKRoutes are AFK's own routes, which need no CLI to be asked.
func acpAFKRoutes() acp.ChoiceGroup {
	afk := acp.ChoiceGroup{Group: "afk", Name: "AFK", Options: []acp.Choice{
		{Value: acpAuto, Name: "AFK picks", Description: "AFK routes each prompt to the CLI and model that fit it"}}}
	for _, t := range router.Tasks {
		afk.Options = append(afk.Options, acp.Choice{Value: "afk/" + t, Name: "AFK picks, for " + t, Description: "AFK routes each prompt as a " + t + " task"})
	}
	return afk
}

// readRoutes asks the CLIs, once, for the route list, and closes done.
// A probe that fails isn't kept: the next session asks again.
func (a *acpAgent) readRoutes(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	groups, err := a.buildRoutes(ctx)
	a.mu.Lock()
	if err == nil {
		a.routes, a.routesAt = groups, time.Now()
	}
	a.reading = nil
	a.mu.Unlock()
	close(done)
}

// buildRoutes is AFK's routes, then one group for each installed CLI with
// the models it reports for this account. Never a catalog's guess: a CLI
// that reports no models has only "AFK picks the model".
func (a *acpAgent) buildRoutes(ctx context.Context) ([]acp.ChoiceGroup, error) {
	p, err := a.c.Probe(ctx)
	if err != nil {
		return nil, err
	}
	groups := []acp.ChoiceGroup{acpAFKRoutes()}
	for _, ad := range harness.All() {
		st := p.Harnesses[ad.Name]
		if !st.Installed {
			continue
		}
		g := acp.ChoiceGroup{Group: ad.Name, Name: ad.Display, Options: []acp.Choice{
			{Value: ad.Name, Name: ad.Display + ", AFK picks the model", Description: "Every prompt runs on " + ad.Display + "; AFK picks the model"}}}
		for _, m := range serve.HarnessModels(apikey.Key{Kind: apikey.KindHarness, Harness: ad.Name}, st) {
			name := strings.TrimPrefix(m.ID, ad.Name+"/")
			c := acp.Choice{Value: m.ID, Name: ad.Display + " / " + name}
			if name == "default" {
				c.Name = ad.Display + ", its default model"
				if st.DefaultModel != "" {
					c.Name += " (" + st.DefaultModel + ")"
				}
			}
			g.Options = append(g.Options, c)
		}
		groups = append(groups, g)
	}
	return groups, nil
}

func acpHasRoute(groups []acp.ChoiceGroup, v string) bool {
	for _, g := range groups {
		for _, c := range g.Options {
			if c.Value == v {
				return true
			}
		}
	}
	return false
}

// acpRouteOption is the route option, set to current.
func acpRouteOption(groups []acp.ChoiceGroup, current string) []acp.ConfigOption {
	return []acp.ConfigOption{{ID: "route", Name: "Route", Description: "Which CLI and model answer: AFK's pick, or one you choose",
		Category: "model", Type: "select", CurrentValue: current, Options: groups}}
}

func (a *acpAgent) ConfigOptions(ctx context.Context, id string) ([]acp.ConfigOption, error) {
	a.mu.Lock()
	s := a.sessions[id]
	a.mu.Unlock()
	if s == nil {
		return nil, &acp.Error{Code: acp.CodeNoSession, Message: "no session " + id}
	}
	groups := a.routeChoices(ctx)
	a.mu.Lock()
	cur := s.route
	a.mu.Unlock()
	return acpRouteOption(groups, cur), nil
}

func (a *acpAgent) SetConfigOption(ctx context.Context, id, configID, value string) ([]acp.ConfigOption, error) {
	if configID != "route" {
		return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: "afk acp has no option " + configID}
	}
	a.mu.Lock()
	known := a.sessions[id] != nil
	a.mu.Unlock()
	if !known {
		return nil, &acp.Error{Code: acp.CodeNoSession, Message: "no session " + id}
	}
	groups := a.routeChoices(ctx)
	if !acpHasRoute(groups, value) {
		return nil, &acp.Error{Code: acp.CodeInvalidParams, Message: value + " is not one of the routes afk acp offers here"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[id]
	if s == nil {
		return nil, &acp.Error{Code: acp.CodeNoSession, Message: "no session " + id}
	}
	s.route = value
	return acpRouteOption(groups, value), nil
}

// acpPin is what a session's route asks of a call: the key it runs under
// and the model it names. pinned is the CLI the route holds to, "" when
// AFK picks it.
func acpPin(key apikey.Key, route string, call *serve.Call) (k apikey.Key, pinned string) {
	switch {
	case route == "" || route == acpAuto:
	case strings.HasPrefix(route, "afk/"):
		call.Model = route
	default:
		h, _, hasModel := strings.Cut(route, "/")
		key.Kind, key.Harness = apikey.KindHarness, h
		if hasModel {
			call.Model = route
		} else {
			call.PickModel = true
		}
		pinned = h
	}
	return key, pinned
}

func (a *acpAgent) Prompt(ctx context.Context, id, prompt string, send func(acp.Update)) (acp.Turn, error) {
	a.mu.Lock()
	s := a.sessions[id]
	var sess acpSession
	if s != nil {
		sess = *s
	}
	a.mu.Unlock()
	if s == nil {
		return acp.Turn{}, &acp.Error{Code: acp.CodeNoSession, Message: "no session " + id}
	}
	if a.guard.kind != guardNone {
		return acp.Turn{}, &acp.Error{Code: acp.CodeInternal, Message: a.guard.why}
	}
	key := apikey.Key{Name: acpKey, Kind: apikey.KindRouter, Limits: a.limits, Dir: sess.cwd, Mode: sess.mode}
	release, denied := a.limiter.AcquireRefundable(key)
	if denied != nil {
		return acp.Turn{}, &acp.Error{Code: acp.CodeInternal, Message: acpDeniedText(denied)}
	}
	follow := true
	if st, err := a.c.In(sess.cwd).LoadSettings(sess.cwd); err == nil {
		follow = st.SessionFollow
	}
	text := func(t string) {
		send(acp.Update{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": t}})
	}
	// One prompt at a time runs in a session, so its tools are this
	// turn's alone.
	tools := sess.tools
	tools.send = send
	var at engine.Route // the attempt running, for a turn stopped before it ends
	call := serve.Call{Prompt: prompt, Delta: text,
		Events: func(_ engine.Route, ev session.Event) { tools.event(ev) },
	}
	var pinned string
	call.Key, pinned = acpPin(key, sess.route, &call)
	said := "AFK picked "
	if pinned != "" {
		said = "On "
	}
	call.Started = func(r engine.Route) {
		at = r
		tools.attempt()
		send(acp.Update{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": said + tui.RouteLabel(r) + "\n"}})
	}
	if follow && (pinned == "" || sess.conv == nil || sess.conv.Route.Harness == pinned) {
		// A route set to another CLI starts a new conversation there: a
		// CLI can't carry on another's.
		call.Continue = sess.conv
	}
	o := a.b.Run(ctx, call)
	release(!(o.OK || o.Launched))
	if o.Route.Harness == "" {
		// A run that was stopped has no route of its own: it was on the
		// attempt that started last, as the TUI keeps it.
		o.Route = at
	}
	a.mu.Lock()
	if cur := a.sessions[id]; cur != nil && follow {
		next := acpNext(call.Continue, o)
		// A turn that left the conversation for another CLI, and failed
		// or was stopped there before it had one of its own, keeps the
		// old one, for when the route is set back.
		if next != nil || o.OK || call.Continue != nil {
			cur.conv = next
		}
	}
	a.mu.Unlock()
	if ctx.Err() != nil {
		return acp.Turn{StopReason: "cancelled"}, nil
	}
	if !o.OK {
		return acp.Turn{}, &acp.Error{Code: acp.CodeInternal, Message: o.Error}
	}
	if !o.Streamed && o.Text != "" {
		text(o.Text)
	}
	end := acp.Turn{StopReason: "end_turn"}
	if o.Usage != nil {
		end.Usage = &acp.Usage{Input: o.Usage.Input, Output: o.Usage.Output}
	}
	return end, nil
}

// acpNext is the conversation after a turn, as the TUI keeps it: a turn
// that failed leaves it as it was, one that carried it on keeps it (with
// the session the CLI named), and a new one starts on a CLI AFK can carry
// on with.
func acpNext(conv *core.Conversation, o serve.Outcome) *core.Conversation {
	if !o.OK && !o.Stopped {
		return conv
	}
	if o.Continued && conv != nil {
		n := *conv
		n.Reroute = false
		if session.ValidID(o.Session) {
			n.Session = o.Session
		}
		if o.OK {
			n.Route = o.Route
		}
		return &n
	}
	if o.Route.Harness != "" && core.CanContinue(o.Route.Harness) && session.ValidID(o.Session) {
		return &core.Conversation{Route: o.Route, Session: o.Session}
	}
	if o.OK {
		return nil
	}
	return conv
}

func acpDeniedText(d *apikey.Denied) string {
	var msg string
	switch d.Limit {
	case "per_minute":
		msg = fmt.Sprintf("afk acp's limit of %d turns a minute is used up", d.Max)
	case "per_day":
		msg = fmt.Sprintf("afk acp's limit of %d turns a day is used up", d.Max)
	default:
		msg = fmt.Sprintf("afk acp already has %d %s going, its limit; wait for one to end", d.Max, plural1(d.Max, "turn", "turns"))
	}
	if d.RetryAfter > 0 && d.Limit != "concurrent" {
		msg += fmt.Sprintf("; try again in %s", d.RetryAfter.Round(time.Second))
	}
	return msg + ". The limits are set where afk acp is registered (afk acp --help)"
}

// acpTools turns a turn's tool calls and file changes into ACP tool
// calls.
type acpTools struct {
	cwd  string
	send func(acp.Update)
	// n numbers the calls sent, across the session, so an id is never
	// sent twice; a CLI numbers its own calls afresh in each run (codex's
	// item_0).
	n int
	// seen maps the CLI's ids in this run to the ids sent, and edits the
	// calls that edit a file, by path, so the change joins its call.
	seen  map[string]string
	edits map[string]string
}

// attempt starts a new run: the CLI's ids from here on are new ones.
func (t *acpTools) attempt() {
	t.seen, t.edits = map[string]string{}, map[string]string{}
}

func (t *acpTools) newID() string {
	t.n++
	return "afk-tool-" + strconv.Itoa(t.n)
}

func (t *acpTools) event(ev session.Event) {
	st := ev.Step
	if st == nil {
		return
	}
	if t.seen == nil {
		t.attempt()
	}
	status := map[string]string{session.StepStarted: "in_progress", session.StepDone: "completed", session.StepFailed: "failed"}[st.Status]
	if status == "" {
		status = "in_progress"
	}
	switch ev.Kind {
	case session.Tool:
		if sent, ok := t.seen[st.ID]; ok && st.ID != "" {
			t.send(acp.Update{"sessionUpdate": "tool_call_update", "toolCallId": sent, "status": status})
			return
		}
		id := t.newID()
		if st.ID != "" {
			t.seen[st.ID] = id
		}
		kind := acpToolKind(st.Name)
		if kind == "edit" && st.Detail != "" {
			t.edits[st.Detail] = id
		}
		t.send(acp.Update{"sessionUpdate": "tool_call", "toolCallId": id, "title": strings.TrimSpace(st.Name + " " + st.Detail),
			"kind": kind, "status": status})
	case session.File:
		loc := t.location(st.Detail)
		// The call that made the change: by its id when the CLI gives
		// the change one (Claude Code does), else by the file's path.
		id, ok := t.seen[st.ID]
		if !ok || st.ID == "" {
			id, ok = t.edits[st.Detail]
		}
		if ok {
			// The change a call made: it joins that call, which the
			// editor already shows.
			if loc != nil {
				t.send(acp.Update{"sessionUpdate": "tool_call_update", "toolCallId": id, "locations": loc})
			}
			return
		}
		u := acp.Update{"sessionUpdate": "tool_call", "toolCallId": t.newID(), "title": strings.TrimSpace(st.Op + " " + st.Detail),
			"kind": "edit", "status": "completed"}
		if st.Op == "delete" {
			u["kind"] = "delete"
		}
		if loc != nil {
			u["locations"] = loc
		}
		t.send(u)
	}
}

// location is a changed file's place for the editor, when its path as
// shown is one that is there: what is shown is cut and cleaned, and a
// path it no longer matches would point the editor nowhere. A deleted
// file has no place.
func (t *acpTools) location(p string) []map[string]any {
	if p == "" {
		return nil
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(t.cwd, p)
	}
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	return []map[string]any{{"path": p}}
}

// acpToolKind is ACP's kind for a CLI's tool, by its name.
func acpToolKind(name string) string {
	n := strings.ToLower(name)
	switch {
	case n == "bash" || n == "shell" || strings.Contains(n, "exec") || strings.Contains(n, "command"):
		return "execute"
	case n == "read" || n == "view" || n == "notebookread":
		return "read"
	case n == "edit" || n == "write" || n == "multiedit" || n == "notebookedit" || strings.Contains(n, "patch"):
		return "edit"
	case n == "grep" || n == "glob" || n == "ls" || n == "find" || n == "websearch" || strings.Contains(n, "search"):
		return "search"
	case n == "webfetch" || n == "fetch":
		return "fetch"
	case n == "think" || n == "todowrite" || n == "update_plan":
		return "think"
	}
	return "other"
}
