package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"encoding/json"
	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

// Model is one model name a key can ask for.
type Model struct {
	ID    string
	Owner string
}

// Tool is one of the caller's own tools, offered to the model.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Schema is the JSON schema of its arguments.
	Schema json.RawMessage `json:"input_schema,omitempty"`
}

// ToolCall is a call the model made to one of the caller's tools.
type ToolCall struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Call is one request to run.
type Call struct {
	Key apikey.Key
	// Model is the model name the caller sent.
	Model  string
	Effort string
	Prompt string
	// Delta, when set, is given the answer's text as it is written.
	Delta func(string)
	// Avoid is a CLI the call never runs on (the CLI that asked, for
	// afk mcp serve).
	Avoid string
	// Started, when set, is told the route of each attempt as it starts.
	Started func(engine.Route)
	// Events, when set, is given the tool calls and file changes of the
	// turn as they happen (the answer's text goes to Delta).
	Events func(engine.Route, session.Event)
	// Continue, when set, makes the call a follow-up in a conversation
	// (see core.PrintRequest.Continue).
	Continue *core.Conversation
	// PickModel, on a harness key, lets AFK pick the model on the key's
	// CLI, as it does for a task pinned to a CLI and no model; Model is
	// then not read. afk acp sets it; nothing served over HTTP does.
	PickModel bool
	// Tools are the caller's tools. The CLI runs with its own tools off
	// and these offered; a call to one ends the run, and comes back in
	// Outcome.ToolCalls for the caller to answer.
	Tools []Tool
}

// Outcome is how a call ended.
type Outcome struct {
	OK   bool
	Text string
	// Streamed says Delta was given the answer as it was written; Text is
	// then what the CLI gave as its final answer, which Delta already
	// covered.
	Streamed bool
	// Route is the CLI and model that answered.
	Route engine.Route
	// Usage is what the CLI reported, nil when it reported none.
	Usage *Usage
	Run   string // the run record's id
	// Branch is where the call's changes wait, when it ran in a worktree
	// of its own and changed something.
	Branch string
	// Launched says a CLI was started for the call, whether or not it
	// answered.
	Launched bool
	// Session is the CLI's own id for the conversation, when it named
	// one, and Continued says the call carried on Call.Continue's.
	Session   string
	Continued bool
	// Stopped says the run was stopped before it ended (the caller went
	// away, or it ran past the timeout).
	Stopped bool
	// ToolCalls are the calls the model made to the caller's tools, when
	// it made any: the answer is then those calls, with Text any words
	// that came before them.
	ToolCalls []ToolCall

	// A failure: the HTTP status, the kind of error and what to say.
	Status     int
	Kind       string
	Error      string
	RetryAfter time.Duration
}

// The kinds of failure.
const (
	KindInvalid  = "invalid_request"
	KindNotFound = "not_found"
	// KindNoPath is a path AFK doesn't serve: not found, but not a model.
	KindNoPath = "no_path"
	// KindCancelled is a run stopped because its caller went away.
	KindCancelled  = "cancelled"
	KindPermission = "permission"
	KindRateLimit  = "rate_limit"
	KindOverloaded = "overloaded"
	KindUpstream   = "api_error"
	KindTooLarge   = "request_too_large"
	KindAuth       = "authentication"
)

func failure(status int, kind, format string, a ...any) Outcome {
	return Outcome{Status: status, Kind: kind, Error: fmt.Sprintf(format, a...)}
}

// Backend is what answers a call.
type Backend interface {
	// Models lists the model names the key can ask for.
	Models(ctx context.Context, k apikey.Key) ([]Model, error)
	// Run answers one call.
	Run(ctx context.Context, c Call) Outcome
}

// CoreBackend answers calls with AFK's own engine: a router key's call is
// routed the way afk -p routes a prompt, a harness key's call runs the
// model it names on that one CLI, and either way the CLI runs headless.
type CoreBackend struct {
	Core *core.Core
	// RunsDir is where run records go ("" keeps none).
	RunsDir string
	// TempDir is where the throwaway folders are made ("" is the
	// system's).
	TempDir string
	// Worktrees is where a call that may edit files in a key's git
	// checkout gets a worktree of its own ("" runs it in the folder).
	Worktrees string
	// Timeout ends a run that takes longer (0: DefaultTimeout).
	Timeout time.Duration
	// Where names the calls in run records and hooks ("" is "serve").
	Where string
	// OwnPlans lets your CLIs' own sign-ins answer whatever
	// serve.plan_runs says: afk mcp serve is you, on this machine, asking
	// from one of your CLIs.
	OwnPlans bool
	// Self is the afk binary, which a call with tools starts as its MCP
	// server ("" refuses such calls).
	Self string
	// LocalEngines, when set, lists the engines on this machine in place
	// of probing for them (tests).
	LocalEngines func(context.Context) ([]router.LocalEngine, error)
	engines      engineCache
}

// DefaultTimeout is the longest a served run may take.
const DefaultTimeout = 30 * time.Minute

// RouterModels are the names a router key answers to.
func RouterModels() []string {
	out := []string{"afk/auto"}
	for _, t := range router.Tasks {
		out = append(out, "afk/"+t)
	}
	return out
}

var modelNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@\[\]-]{0,127}$`)

// Models lists what the key reaches. For a harness key these are the
// models that CLI reported for this account, never a catalog's guess: a
// CLI that reports no list has only the key's own model list, if any.
func (b *CoreBackend) Models(ctx context.Context, k apikey.Key) ([]Model, error) {
	if k.Kind == apikey.KindAgent {
		if _, _, err := b.agentTarget(); err != nil {
			return nil, nil
		}
		return []Model{{ID: AgentModel, Owner: "afk"}}, nil
	}
	if k.Kind == apikey.KindRouter {
		var out []Model
		for _, id := range RouterModels() {
			out = append(out, Model{ID: id, Owner: "afk"})
		}
		// And the embedding models /v1/embeddings takes, so a client
		// can find them; none when no engine answers.
		if engines, err := b.localEngines(ctx); err == nil {
			seen := map[string]bool{}
			for _, e := range engines {
				if !router.IsLoopbackURL(e.URL) {
					continue
				}
				for _, m := range e.Embedding {
					if id := LocalPrefix + m; !seen[id] {
						seen[id] = true
						owner := e.Engine
						if owner == "" {
							owner = "local"
						}
						out = append(out, Model{ID: id, Owner: owner})
					}
				}
			}
		}
		return out, nil
	}
	st, err := b.harnessState(ctx, k.Harness)
	if err != nil {
		return nil, err
	}
	return HarnessModels(k, st), nil
}

// HarnessModels are the models a harness key reaches on a CLI in state
// st, as Models lists them, for a caller that already has the probe.
func HarnessModels(k apikey.Key, st router.HarnessState) []Model {
	names := st.Models
	if len(k.Models) > 0 {
		names = allowed(k.Models, st)
	}
	var out []Model
	if _, ok := defaultModel(k, st); ok {
		out = append(out, Model{ID: k.Harness + "/default", Owner: k.Harness})
	}
	seen := map[string]bool{}
	for _, m := range names {
		if !seen[m] && modelNameRE.MatchString(m) {
			seen[m] = true
			out = append(out, Model{ID: k.Harness + "/" + m, Owner: k.Harness})
		}
	}
	return out
}

// allowed are the key's models, less any the CLI's own list says this
// account doesn't have.
func allowed(keyModels []string, st router.HarnessState) []string {
	if !st.ModelsKnown {
		return keyModels
	}
	var out []string
	for _, m := range keyModels {
		if contains(st.Models, m) {
			out = append(out, m)
		}
	}
	return out
}

// defaultModel is what "default" means for a harness key: the CLI's own
// default model when it reported one the key may use, else the key's only
// model.
func defaultModel(k apikey.Key, st router.HarnessState) (string, bool) {
	if d := st.DefaultModel; d != "" && (len(k.Models) == 0 || contains(k.Models, d)) {
		return d, true
	}
	if len(k.Models) == 1 {
		return k.Models[0], true
	}
	return "", false
}

func (b *CoreBackend) harnessState(ctx context.Context, h string) (router.HarnessState, error) {
	p, err := b.Core.Probe(ctx)
	if err != nil {
		return router.HarnessState{}, err
	}
	return p.Harnesses[h], nil
}

// resolve turns the model name a caller sent into what to run: a task
// kind for a router key ("" lets AFK guess it from the prompt), a model
// for a harness key.
func (b *CoreBackend) resolve(ctx context.Context, k apikey.Key, name string) (task, model string, fail *Outcome) {
	no := func(o Outcome) (string, string, *Outcome) { return "", "", &o }
	if k.Kind == apikey.KindRouter {
		n := strings.TrimPrefix(name, "afk/")
		if n == "auto" || n == "afk" || n == "" {
			return "", "", nil
		}
		if contains(router.Tasks, n) {
			return n, "", nil
		}
		if strings.HasPrefix(name, LocalPrefix) {
			return no(failure(404, KindNotFound, "%s is for POST /v1/embeddings; chat on this key routes by task: the model is one of %s", name, strings.Join(RouterModels(), ", ")))
		}
		return no(failure(404, KindNotFound, "this key routes by task: the model is one of %s (not %q)", strings.Join(RouterModels(), ", "), name))
	}
	n := strings.TrimPrefix(name, k.Harness+"/")
	st, err := b.harnessState(ctx, k.Harness)
	if err != nil {
		return no(failure(500, KindUpstream, "%v", err))
	}
	if !st.Installed {
		return no(failure(503, KindOverloaded, "%s is not installed on this machine", k.Harness))
	}
	if n == "" || n == "default" || n == k.Harness {
		d, ok := defaultModel(k, st)
		if !ok {
			return no(failure(400, KindInvalid, "%s doesn't say which model is its default; name one %s", k.Harness, b.listHint()))
		}
		return "", d, nil
	}
	if !modelNameRE.MatchString(n) {
		return no(failure(400, KindInvalid, "%q is not a model name", name))
	}
	// A model named for AFK's router or another CLI ("claude/opus" on a
	// codex key) is a call meant for somewhere else. Passed on, the CLI
	// would be started with a model it can't have, or the call would
	// look answered by a model that never ran.
	// A model the key or the CLI lists by that name is the CLI's own
	// (opencode's providers can share a CLI's name), so it isn't refused.
	listed := contains(k.Models, n) || (st.ModelsKnown && contains(st.Models, n))
	if other, _, ok := strings.Cut(strings.ToLower(n), "/"); ok && !listed && other != k.Harness && (other == "afk" || slices.Contains(harness.Names(), other)) {
		return no(failure(404, KindNotFound, "this key reaches %s only, not %s %s", k.Harness, other, b.listHint()))
	}
	if len(k.Models) > 0 && !contains(k.Models, n) {
		return no(failure(404, KindNotFound, "this key is limited to %s on %s", strings.Join(k.Models, ", "), k.Harness))
	}
	if st.ModelsKnown && !contains(st.Models, n) {
		return no(failure(404, KindNotFound, "%s doesn't list %s for this account %s", k.Harness, n, b.listHint()))
	}
	return "", n, nil
}

// resolveCLI is resolve for a call that leaves the model to AFK: the
// CLI only has to be there.
func (b *CoreBackend) resolveCLI(ctx context.Context, k apikey.Key) (task, model string, fail *Outcome) {
	st, err := b.harnessState(ctx, k.Harness)
	if err != nil {
		o := failure(500, KindUpstream, "%v", err)
		return "", "", &o
	}
	if !st.Installed {
		o := failure(503, KindOverloaded, "%s is not installed on this machine", k.Harness)
		return "", "", &o
	}
	return "", "", nil
}

// Run answers one call.
func (b *CoreBackend) Run(ctx context.Context, call Call) (o Outcome) {
	if call.Key.Kind == apikey.KindAgent {
		return failure(403, KindPermission, "agent keys cannot launch a CLI")
	}
	// A call that failed after changing files says where its changes
	// wait, in the error itself: a failure has no afk object, and a
	// stream's headers are long gone by then.
	defer func() {
		if !o.OK && o.Branch != "" {
			o.Error = strings.TrimRight(o.Error, ". ") + ". What it changed so far waits on " + o.Branch + " (afk runs diff " + strings.TrimPrefix(o.Branch, worktree.BranchPrefix) + ")"
		}
	}()
	k := call.Key
	var task, model string
	var fail *Outcome
	if call.PickModel && k.Kind == apikey.KindHarness {
		task, model, fail = b.resolveCLI(ctx, k)
	} else {
		task, model, fail = b.resolve(ctx, k, call.Model)
	}
	if fail != nil {
		return *fail
	}
	settings, err := b.Core.LoadSettings("")
	if err != nil {
		return failure(500, KindUpstream, "AFK's settings can't be read: %v", err)
	}

	// Where the CLI works. A key with no folder of its own gets a new
	// empty one for each call, removed afterwards, and runs in answer
	// mode: no tools, no MCP servers, no skills, so the call can only
	// answer and reads none of your files, wherever they are.
	// A call with tools has the CLI's own tools off: it only answers or
	// calls the caller's, so it runs as a key with no folder does.
	toolCall := len(call.Tools) > 0
	var tools *toolFiles
	if toolCall {
		if b.Self == "" {
			return failure(400, KindInvalid, "this afk serve can't offer your tools to a CLI")
		}
		t, err := writeToolFiles(b.TempDir, b.Self, call.Tools)
		if err != nil {
			return failure(500, KindUpstream, "the tools can't be set up for the run: %v", err)
		}
		defer os.RemoveAll(t.dir)
		tools = t
	}
	dir, mode := k.Dir, k.RunMode()
	if dir == "" || toolCall {
		mode = "answer"
		d, err := os.MkdirTemp(b.TempDir, "afk-serve-")
		if err != nil {
			return failure(500, KindUpstream, "no working folder for the run: %v", err)
		}
		real, _ := filepath.EvalSymlinks(d)
		defer func() {
			os.RemoveAll(d)
			if b.Core != nil {
				dropClaudeLeftovers(b.Core.Home, b.Core.Getenv, d, real)
			}
		}()
		dir = d
	} else if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		if b.where() == "mcp" {
			return failure(500, KindUpstream, "the folder afk mcp serve runs in (%s) is not there any more; register it again with --dir", dir)
		}
		if b.where() == "acp" {
			return failure(500, KindUpstream, "the session's folder (%s) is not there any more; start a new session", dir)
		}
		return failure(500, KindUpstream, "this key's folder is not there any more; set it again in AFK")
	}

	timeout := b.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := ""
	if b.RunsDir != "" {
		if rid, err := runrec.Reserve(b.RunsDir); err == nil {
			id = rid
		}
	}
	unreserve := func() {
		if id != "" {
			_ = os.Remove(filepath.Join(b.RunsDir, id+".json"))
			id = ""
		}
	}

	// A call that may edit a key's git checkout works in a worktree of
	// its own, on the branch afk/<run>: nobody is watching it, and its
	// changes wait there until you apply or discard them.
	trustDir := ""
	var wt *worktree.Tree
	if k.Dir != "" && mode != "read-only" && mode != "answer" && settings.ServeWorktrees && b.Worktrees != "" {
		wid := id
		if wid == "" {
			wid = worktree.NewID()
		}
		t, err := worktree.Create(ctx, b.Worktrees, dir, wid, b.where())
		switch {
		case err == nil:
			wt, trustDir, dir = &t, dir, t.Dir()
		case errors.Is(err, worktree.ErrNotRepo), errors.Is(err, worktree.ErrNoCommit):
			// No commit to start a worktree from: the call runs in the
			// folder itself, as it did before worktrees.
		case errors.Is(err, worktree.ErrNotCommitted):
			unreserve()
			who := "this key's folder"
			if b.where() == "mcp" {
				who = "the folder afk mcp serve runs in"
			}
			return failure(409, KindInvalid, "%s isn't in its repository's last commit, so a worktree of it wouldn't have the folder. Commit it, or turn serve.worktrees off in AFK", who)
		default:
			unreserve()
			return failure(500, KindUpstream, "no worktree for the run: %v", err)
		}
	}
	branch := ""
	settled := false
	settle := func() {
		if wt == nil || settled {
			return
		}
		settled = true
		sctx, scancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer scancel()
		if kept, _, err := worktree.Settle(sctx, b.Worktrees, wt); kept || err != nil {
			branch = wt.Branch
		}
	}

	// Whatever happens to the run, even a panic, its worktree is settled.
	defer settle()

	c := b.Core.In(dir)
	c.NoTerminal = true
	c.TrustDir = trustDir
	flags := engine.RouteFlags{Repo: dir, Perm: mode, Effort: call.Effort, Task: task, NoPlan: !settings.ServePlanRuns && !b.OwnPlans, Avoid: call.Avoid}
	if tools != nil {
		flags.Tools = tools.config
	}
	if k.Kind == apikey.KindHarness {
		flags.Harness, flags.Model = k.Harness, model
		flags.NotYourPin = true
	}

	// The answer as it is written, from whichever attempt is running. A
	// failed attempt that had already written part of an answer ends the
	// call: another route can't take back what the caller has read.
	var mu sync.Mutex
	var dec *decoder
	var decFor string
	var usage *Usage
	var said strings.Builder // the answer's text so far, for words before a tool call
	streamed := false
	shown := false // the caller was shown a tool call or a file change
	req := core.PrintRequest{Where: b.where(), Flags: flags, Prompt: call.Prompt, Continue: call.Continue}
	var named string    // the session the running attempt named, from its events
	var at engine.Route // the attempt running, for a run stopped before it says
	req.Started = func(r engine.Route) {
		mu.Lock()
		named, at = "", r
		// Words from an attempt that failed aren't this one's.
		said.Reset()
		mu.Unlock()
		if call.Started != nil {
			call.Started(r)
		}
	}
	req.Events = func(r engine.Route, ev session.Event) {
		if ev.Kind == session.Started {
			mu.Lock()
			named = ev.Session
			mu.Unlock()
		}
		if call.Events != nil && (ev.Kind == session.Tool || ev.Kind == session.File) {
			// The caller has seen what this attempt did, so, as with
			// text, no other route takes over from it.
			mu.Lock()
			shown = true
			mu.Unlock()
			call.Events(r, ev)
		}
	}
	req.Line = func(r engine.Route, line []byte) {
		mu.Lock()
		defer mu.Unlock()
		if at := r.Harness + "/" + r.Model; dec == nil || decFor != at {
			format := ""
			if man, ok := harness.ManifestFor(r.Harness); ok {
				format = man.Stream.Format
			}
			dec, decFor = &decoder{format: format}, at
		}
		text := dec.line(line)
		said.WriteString(text)
		usage = dec.usage
		if text != "" && call.Delta != nil {
			streamed = true
			call.Delta(text)
		}
	}
	req.Stop = func() bool {
		mu.Lock()
		defer mu.Unlock()
		// A model that called one of the caller's tools has answered:
		// the call goes back to the caller, not to another route.
		return streamed || shown || (tools != nil && tools.called())
	}
	if tools != nil {
		// Stopped for a call to the caller's tool, and not because the
		// caller went away or the time ran out: that is an answer.
		req.Answered = func() bool { return ctx.Err() == nil && tools.called() }
	}

	started := time.Now()
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	watched := make(chan struct{})
	if tools != nil {
		go func() { defer close(watched); tools.watch(runCtx, stopRun) }()
	} else {
		close(watched)
	}
	res, err := c.Print(runCtx, req, nil)
	stopRun()
	<-watched
	var calls []ToolCall
	if tools != nil {
		// Read once the CLI is gone, so the file is final: a call written
		// as the run was stopped counts too.
		calls = tools.read()
	}
	ended := time.Now()
	settle()
	if err == nil && tools != nil && res.OK && tools.called() && (len(calls) == 0 || ctx.Err() != nil) {
		// Print counted the stop as the answer, but there is no answer to
		// give: the caller went away or the time ran out as the run was
		// stopped, or the call written can't be read. The record and
		// the caller get the failure (run.end has already fired).
		res.OK, res.Output = false, ""
		if ctx.Err() != nil {
			res.Interrupted, res.Exit, res.Error = true, 130, "interrupted"
		} else {
			res.Exit, res.Error = 1, "the model called a tool, but AFK couldn't read the call"
		}
	}
	if err != nil {
		out := printError(err)
		if branch != "" {
			// The record's id names the worktree; keeping it reserved
			// keeps the id from being handed out again.
			out.Branch, out.Run = branch, id
		} else {
			unreserve()
		}
		return out
	}
	mu.Lock()
	out := Outcome{Route: res.Route, Usage: usage, Streamed: streamed, Run: id, Branch: branch, Launched: res.Launched,
		Session: res.Session, Continued: res.Continued, Stopped: res.Interrupted}
	if !session.ValidID(out.Session) {
		out.Session = named
	}
	if out.Route.Harness == "" {
		out.Route = at
	}
	mu.Unlock()
	if id != "" {
		exit := res.Exit
		// A run stopped by AFK's time limit failed; 130 is kept for one
		// whose caller went away. 124 is what timeout(1) exits with.
		if res.Interrupted && ctx.Err() == context.DeadlineExceeded {
			exit = 124
		}
		// An answer-only run was in a folder that is gone now, and its
		// CLI was told to save nothing: there is no session to reopen.
		reopen := out.Session
		if mode == "answer" {
			reopen = ""
		}
		rec := runrec.Record{
			ID: id, Where: b.where(), Key: k.Name, Route: out.Route.Redacted(), Exit: exit, Session: reopen, Worktree: branch,
			StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(ended),
			DurationS: int64(ended.Sub(started).Round(time.Second) / time.Second),
		}
		if usage != nil {
			rec.Tokens = &runrec.Tokens{Input: usage.Input, Output: usage.Output}
		}
		if _, err := runrec.Write(b.RunsDir, rec); err != nil {
			unreserve()
			out.Run = ""
		}
	}
	if len(calls) > 0 && ctx.Err() == nil {
		mu.Lock()
		out.OK, out.Text, out.ToolCalls, out.Stopped = true, said.String(), calls, false
		mu.Unlock()
		if out.Streamed {
			out.Text = ""
		}
		return out
	}
	if res.OK {
		out.OK, out.Text = true, res.Output
		return out
	}
	tried := strings.Join(res.Tried, ", ")
	switch {
	case res.AdmissionDenied:
		out.Status, out.Kind, out.Error = 429, KindRateLimit, res.Error
	case res.Interrupted && ctx.Err() == context.DeadlineExceeded:
		out.Status, out.Kind, out.Error = 504, KindUpstream, fmt.Sprintf("the run on %s passed AFK's limit of %s and was stopped", tried, timeout)
	case res.Interrupted:
		out.Status, out.Kind, out.Error = 499, KindCancelled, "the caller went away and the run was stopped"
	default:
		why := strings.TrimSpace(res.Error)
		switch oneshot.Classify(why) {
		case oneshot.KindPool:
			// A plan's own limit, or its sign-in: nothing a retry right
			// now fixes, so a gateway should move to its next provider.
			out.Status, out.Kind, out.RetryAfter = 429, KindRateLimit, time.Minute
		case oneshot.KindModel:
			out.Status, out.Kind = 404, KindNotFound
		default:
			out.Status, out.Kind = 502, KindUpstream
		}
		out.Error = fmt.Sprintf("no answer from %s: %s", tried, cutText(why, 400))
	}
	return out
}

// listHint says where the caller sees the models a key reaches.
func (b *CoreBackend) listHint() string {
	if b.where() == "acp" {
		return "(the editor's model picker lists what it has)"
	}
	return "(GET /v1/models lists what it has)"
}

func (b *CoreBackend) where() string {
	if b.Where == "" {
		return "serve"
	}
	return b.Where
}

// printError is a call that never reached a CLI.
func printError(err error) Outcome {
	var plan *core.PlanRunsError
	var usage *core.UsageError
	var missing *core.NotInstalledError
	var noRoute *core.NoRouteError
	var answer *core.AnswerModeError
	switch {
	case errors.As(err, &answer):
		return failure(403, KindPermission, "%s", answer.Error())
	case errors.As(err, &plan):
		who := "a CLI"
		if plan.Harness != "" {
			who = plan.Harness
		}
		return failure(403, KindPermission, "this call would run %s on its own sign-in, and that is switched off on this AFK. Its owner can turn it on in AFK's API tab, or with: afk config set serve.plan_runs true", who)
	case errors.As(err, &usage):
		return failure(400, KindInvalid, "%s", usage.Msg)
	case errors.As(err, &missing):
		return failure(503, KindOverloaded, "%s", missing.Msg)
	case errors.As(err, &noRoute):
		o := failure(503, KindOverloaded, "%s", noRoute.Msg)
		o.RetryAfter = time.Minute
		return o
	}
	return failure(500, KindUpstream, "%v", err)
}

// SeedLimiter gives the limiter the served runs of the last 24 hours, by
// key, so restarting afk serve doesn't give each key a fresh day.
func SeedLimiter(l *apikey.Limiter, runsDir string, now time.Time) {
	SeedLimiterFrom(l, runsDir, now, "serve")
}

// SeedLimiterFrom is SeedLimiter for the runs recorded as where.
func SeedLimiterFrom(l *apikey.Limiter, runsDir string, now time.Time, where string) {
	by := map[string][]time.Time{}
	for _, r := range runrec.Load(runsDir, now.Add(-24*time.Hour)) {
		if r.Where != where || r.Key == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, r.StartedAt); err == nil {
			by[r.Key] = append(by[r.Key], t)
		}
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		l.Seed(n, by[n])
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}
