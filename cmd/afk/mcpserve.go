package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/mcpserve"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
	"github.com/homelab-0/agent-flow-kit/internal/worktree"
)

const mcpServeUsage = `afk mcp serve — AFK as an MCP server, for a CLI you are already in

  afk mcp serve [--mode <mode>] [--dir <folder>] [--from <cli>]
                [--per-minute N] [--per-day N] [--concurrent N]

It speaks MCP on stdin and stdout, so you register it with the CLI you
want to use it from, and the CLI starts it:

  claude mcp add afk -- afk mcp serve
  codex mcp add afk -- afk mcp serve

Its tools:
  route           which CLI and model AFK would pick for a task, and why
  run             run a task on the route AFK picks, and return the answer
                  (wait false: start it and return its id at once)
  run_result      the answer of a run started with wait false
  usage           your plans' usage, as each CLI reports it
  second_opinion  a read-only review of an answer or plan, by a model from
                  another vendor

A task never goes back to the CLI that asked, when AFK knows which CLI
that is (it reads the name the CLI gives when it connects; --from names
it when that name is one AFK doesn't know; without either, run and route
may pick it, and second_opinion refuses unless told whose model wrote
the answer). An afk mcp serve inside
a run it started hands nothing on, and a call that came through afk
serve gets nothing from it.

Its limits are set where you register it, like an API key's:
  --mode <mode>    read-only (default), edits, auto or yolo: what a run may
                   do in the folder. answer: no folder, no tools at all
  --dir <folder>   the folder runs work in (default: where the CLI started it)
  --per-minute N, --per-day N, --concurrent N
                   how many runs it lets through (0 is no limit; the
                   defaults are an AFK key's: 10 a minute, 500 a day, 2 at once;
                   each server the CLI starts counts on its own)

Runs use your CLIs' own sign-ins: it is you, asking from one of your CLIs.
Runs are recorded like afk -p runs (afk runs), as "mcp".
`

// mcpServeKey is the name a server's runs are counted and recorded under.
const mcpServeKey = "afk mcp serve"

// mcpNestedEnv is set for every CLI a run starts: an afk mcp serve that
// sees it is inside one of those runs, and hands no work on.
const mcpNestedEnv = "AFK_MCP_SERVE_RUN"

// mcpServedEnv is set for every CLI afk serve starts.
const mcpServedEnv = "AFK_SERVE_RUN"

// clientCLIs are the words in an MCP client's name that say which CLI it
// is ("claude-code", "codex-mcp-client", "gemini-cli-mcp-client").
var clientCLIs = []struct{ word, cli string }{
	{"claude", "claude"}, {"codex", "codex"}, {"gemini", "gemini"}, {"grok", "grok"}, {"cursor", "cursor"},
	{"copilot", "copilot"}, {"opencode", "opencode"}, {"qwen", "qwen"}, {"kimi", "kimi"}, {"devin", "devin"},
	{"antigravity", "agy"},
	// Hermes Agent says "hermes-agent". It isn't a CLI AFK routes to, and
	// it runs models from many makers, like OpenCode or pi.
	{"hermes", "hermes"},
}

// askerOf is the CLI that is calling: what its MCP client name says, and
// --from only when the name says nothing AFK knows. One registration can
// be synced into every CLI, so the name the CLI gives wins over a --from
// that was written for another.
func askerOf(from, client string) string {
	c := strings.ToLower(client)
	for _, w := range clientCLIs {
		if strings.Contains(c, w.word) {
			return w.cli
		}
	}
	if c == "pi" || strings.HasPrefix(c, "pi-") || strings.HasPrefix(c, "pi ") {
		return "pi"
	}
	return from
}

// askerMaker is whose models the asking CLI runs, for the CLIs that run
// one maker's models. A CLI not here (OpenCode, pi, Cursor, Copilot) runs
// several, so AFK can't tell from the CLI whose model asked.
var askerMaker = map[string]string{"claude": "anthropic", "codex": "openai", "gemini": "google", "agy": "google", "grok": "xai", "kimi": "moonshot", "qwen": "alibaba"}

// knownMakers are the makers not_vendor may name.
var knownMakers = []string{"alibaba", "anthropic", "google", "moonshot", "openai", "xai"}

// notVendorMaker reads not_vendor: a maker AFK knows, or a model name whose
// maker AFK can tell ("claude-opus-5-5", "openai/gpt-6.2-sol").
func notVendorMaker(v string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if slices.Contains(knownMakers, v) {
		return v, true
	}
	if f := router.FamilyOf(v); f != "" {
		return f, true
	}
	m := v
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for prefix, maker := range notVendorPrefixes {
		if strings.HasPrefix(m, prefix) {
			return maker, true
		}
	}
	return "", false
}

// notVendorPrefixes are model names of knownMakers that router.FamilyOf
// doesn't tell apart.
var notVendorPrefixes = map[string]string{"qwen": "alibaba", "qwq": "alibaba", "kimi": "moonshot", "gemma": "google", "fable": "anthropic"}

type mcpServeFlags struct {
	mode, dir, from string
	limits          apikey.Limits
}

func knownCLI(name string) bool {
	_, ok := harness.ManifestFor(name)
	return ok
}

// errMCPServeHelp is parseMCPServe asking for the help text: only as an
// option, so --dir help is still a folder called help.
var errMCPServeHelp = errors.New("help")

func parseMCPServe(argv []string) (mcpServeFlags, error) {
	f := mcpServeFlags{mode: "read-only", limits: apikey.DefaultLimits(apikey.KindRouter)}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, val, inline := strings.Cut(a, "=")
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
			return f, errMCPServeHelp
		case "--mode":
			f.mode, err = next()
		case "--dir":
			f.dir, err = next()
		case "--from":
			f.from, err = next()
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
			return f, fmt.Errorf("unknown option %s (afk mcp serve --help)", a)
		}
		if err != nil {
			return f, err
		}
	}
	switch f.mode {
	case "answer", "read-only", "edits", "auto", "yolo":
	default:
		return f, fmt.Errorf("--mode is answer, read-only, edits, auto or yolo (not %q)", f.mode)
	}
	if f.from != "" && !knownCLI(f.from) {
		return f, fmt.Errorf("--from names a CLI AFK knows (not %q)", f.from)
	}
	if f.mode == "answer" {
		if f.dir != "" {
			return f, errors.New("--mode answer runs with no folder; leave --dir out")
		}
		return f, nil
	}
	if f.dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return f, err
		}
		if filepath.Dir(wd) == wd {
			// Claude Desktop starts its servers at the root: a run there
			// would read the whole disk.
			return f, fmt.Errorf("it was started in %s, the root of the disk; give runs a folder with --dir <folder>, or --mode answer for none", wd)
		}
		f.dir = wd
	}
	abs, err := filepath.Abs(f.dir)
	if err != nil {
		return f, err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return f, fmt.Errorf("--dir %s is not a folder", f.dir)
	}
	f.dir = abs
	return f, nil
}

// mcpServer is afk mcp serve's state: the key its runs go through, the
// backend that runs them and the limiter that counts them.
type mcpServer struct {
	c       *core.Core
	b       *serve.CoreBackend
	key     apikey.Key
	limiter *apikey.Limiter
	from    string
	guard   runGuard // whether this server may hand work on, and why not

	// life ends with the server: runs started with wait false are
	// stopped with it. jobs are those runs, by the id run gave back.
	life context.Context
	jobs *mcpJobs
}

func mcpServeCmd(argv []string, stdout, stderr io.Writer) int {
	// Usually started by another CLI: its session stays out of what runs here.
	harness.LeaveParentSessions()
	f, err := parseMCPServe(argv)
	if errors.Is(err, errMCPServeHelp) {
		fmt.Fprint(stdout, mcpServeUsage)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk mcp serve:", err)
		return 2
	}
	home, _ := os.UserHomeDir()
	c := core.New()
	c.NoTerminal = true
	runs := runrec.DirFor(home, os.Getenv)
	s := newMCPServer(c, f, runs, worktree.Root(home, os.Getenv), nestedRun(os.Getenv, afkAncestors))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The first signal stops the server and lets runs settle; the next
	// one ends the process as usual.
	go func() { <-ctx.Done(); stop() }()
	// Runs started with wait false end with the server: when the client
	// closes stdin or a signal comes, nobody is left to ask for their
	// answer, so they are stopped and waited for before the process ends.
	life, endRuns := context.WithCancel(ctx)
	s.life = life
	srv := s.server()
	srv.Log = func(format string, a ...any) { fmt.Fprintf(stderr, "afk mcp serve: "+format+"\n", a...) }
	err = srv.Run(ctx, os.Stdin, stdout)
	endRuns()
	if !s.jobs.wait(mcpStopWait) {
		fmt.Fprintf(stderr, "afk mcp serve: runs started without waiting still going after %s; leaving them\n", mcpStopWait)
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk mcp serve:", err)
		return 1
	}
	return 0
}

// mcpStopWait is how long afk mcp serve waits, once it stops, for the
// stopped background runs to put their CLI and worktree away.
const mcpStopWait = time.Minute

func newMCPServer(c *core.Core, f mcpServeFlags, runsDir, worktrees string, guard runGuard) *mcpServer {
	s := &mcpServer{
		c:       c,
		key:     apikey.Key{Name: mcpServeKey, Kind: apikey.KindRouter, Limits: f.limits, Dir: f.dir, Mode: f.mode},
		limiter: &apikey.Limiter{},
		from:    f.from,
		life:    context.Background(),
		jobs:    newMCPJobs(),
	}
	if f.mode == "answer" {
		s.key.Dir, s.key.Mode = "", ""
	}
	serve.SeedLimiterFrom(s.limiter, runsDir, time.Now(), "mcp")
	s.guard = guard
	base := c.Environ
	c.Environ = func() []string {
		env := os.Environ()
		if base != nil {
			env = base()
		}
		return append(env, mcpNestedEnv+"=1")
	}
	s.b = &serve.CoreBackend{Core: c, RunsDir: runsDir, Worktrees: worktrees, Where: "mcp", OwnPlans: true}
	return s
}

// runMode is the mode runs ask for: answer when the server has no folder.
func (s *mcpServer) runMode() string {
	if s.key.Dir == "" {
		return "answer"
	}
	return s.key.RunMode()
}

func (s *mcpServer) server() *mcpserve.Server {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	tasks := map[string]any{"type": "string", "enum": router.Tasks,
		"description": "the kind of task, when you know it; AFK guesses it from the prompt otherwise"}
	// The tools are listed before AFK can know the CLI's name, so unless
	// --from names it, the promise says what it depends on.
	never, backNote := "never the CLI you are in", ""
	if s.from == "" {
		never = "never the CLI you are in, when AFK knows which CLI that is"
		backNote = ", when AFK knows which CLI that is (route and run say when it doesn't)"
	}
	where := "in " + s.key.Dir + ", " + s.runMode()
	if s.key.Dir == "" {
		where = "with no folder and no tools (answer mode)"
	}
	return &mcpserve.Server{
		Name: "afk", Version: afkVersion(),
		Instructions: "AFK routes a task to the best CLI and model on your other plans (Claude Code, Codex, Gemini and others, each on its own sign-in). " +
			"Before you start a sub-agent, pick_model says which of your own models it should run on (for the CLIs AFK routes to). " +
			"Use run to hand a task to another model, second_opinion to have another vendor's model check an answer or plan, route to see what AFK would pick, and usage to see how much of each plan is left. " +
			"A run never comes back to the CLI you are in" + backNote + ". Runs work " + where + ".",
		Tools: []mcpserve.Tool{
			{Name: "route", Title: "What AFK would pick", ReadOnly: true,
				Description: "Which CLI and model AFK would route a task to, and why, without running anything.",
				Schema:      map[string]any{"type": "object", "properties": map[string]any{"prompt": str("the task"), "task": tasks}, "required": []string{"prompt"}},
				Call:        s.route},
			{Name: "pick_model", Title: "Model for a sub-agent", ReadOnly: true,
				Description: "Which of your own CLI's models a sub-agent should run on for a task, from AFK's benchmarks and your plan's usage, without running anything. Answers with the model name to give the sub-agent, and what cheap or best would pick.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"prompt": str("what the sub-agent will do"), "task": tasks,
					"prefer": map[string]any{"type": "string", "enum": router.Prefers, "description": "balanced (default), cheap to save the plan, best for the strongest model"},
					"cli":    str("the CLI the sub-agent runs in, when AFK can't tell which CLI is asking"),
				}, "required": []string{"prompt"}},
				Call: s.pickModel},
			// run and second_opinion aren't marked read-only even when
			// their runs are: each starts a CLI and spends a plan, which a
			// client shouldn't take as safe to call without asking.
			{Name: "run", Title: "Run on another model",
				Description: "Run a task on the CLI and model AFK picks (" + never + ") and return its answer. Runs " + where + ". Give the whole task: the model that runs it sees none of this conversation.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"prompt": str("the whole task, with what it needs to know"), "task": tasks,
					"cli":   str("run on this CLI instead of the one AFK picks"),
					"model": str("with cli: the model to run, else the CLI's default"),
					"wait":  map[string]any{"type": "boolean", "description": "true (default): wait for the answer. false: start the run and answer at once with its id, for a task that may take longer than your tool calls may wait; then call run_result with that id"},
				}, "required": []string{"prompt"}},
				Call: s.run},
			{Name: "run_result", Title: "Result of a run", ReadOnly: true,
				Description: "The answer of a run started with wait false: whether it is still going, on which CLI, and its answer once it ends. wait_s waits up to that many seconds for it to end.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"id":     str("the id run gave back"),
					"wait_s": map[string]any{"type": "integer", "minimum": 0, "maximum": mcpMaxWait, "description": "how long to wait for the run to end, in seconds (default 0, at most " + strconv.Itoa(mcpMaxWait) + ")"},
				}, "required": []string{"id"}},
				Call: s.runResult},
			{Name: "usage", Title: "Plan usage", ReadOnly: true,
				Description: "How much of each plan is used and left, as each CLI reports it (unknown when a CLI doesn't say).",
				Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
				Call:        s.usage},
			{Name: "second_opinion", Title: "Second opinion",
				Description: "Have a model from another vendor review an answer, plan or change, read-only, and return its review. Give the question and the answer to check.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"question": str("what was asked"), "answer": str("the answer, plan or change to review"),
					"focus":      str("what to look at most, if anything"),
					"not_vendor": str("who made the model that wrote the answer (" + strings.Join(knownMakers, ", ") + "), or its model name (claude, gpt, gemini, grok, kimi or qwen models): the review goes to another maker. Needed when you run models from more than one maker"),
				}, "required": []string{"question", "answer"}},
				Call: s.second},
		},
	}
}

type toolArgs struct {
	Prompt   string `json:"prompt"`
	Task     string `json:"task"`
	CLI      string `json:"cli"`
	Model    string `json:"model"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Focus    string `json:"focus"`
	Prefer   string `json:"prefer"`
	// NotVendor is whose model wrote the answer, for a second opinion
	// asked by a CLI or agent that runs several makers' models.
	NotVendor string `json:"not_vendor"`
	// Wait is run's wait: absent or true waits for the answer.
	Wait *bool `json:"wait"`
	// ID and WaitS are run_result's.
	ID    string `json:"id"`
	WaitS int    `json:"wait_s"`
}

func readArgs(raw json.RawMessage) (toolArgs, string) {
	var a toolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, "the arguments are not what this tool takes: " + err.Error()
	}
	if a.Task != "" && !slices.Contains(router.Tasks, a.Task) {
		return a, "task is one of " + strings.Join(router.Tasks, ", ")
	}
	if a.Prefer != "" && !slices.Contains(router.Prefers, a.Prefer) {
		return a, "prefer is one of " + strings.Join(router.Prefers, ", ")
	}
	return a, ""
}

func (s *mcpServer) flags(task, asker string) engine.RouteFlags {
	return engine.RouteFlags{Repo: s.key.Dir, Perm: s.runMode(), Task: task, Avoid: asker}
}

// servedRun says this server is inside a call that came through afk
// serve: it answers nothing then, not even what your plans look like.
func (s *mcpServer) servedRun() bool { return s.guard.kind == guardServed }

func (s *mcpServer) route(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	if s.servedRun() {
		return s.guard.why, true
	}
	a, bad := readArgs(raw)
	if bad != "" {
		return bad, true
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return "route needs the task as prompt", true
	}
	asker := askerOf(s.from, ci.Client)
	ex, err := s.c.In(s.dirOrHome()).Explain(ctx, s.flags(a.Task, asker), a.Prompt)
	if err != nil {
		return err.Error(), true
	}
	text := explainText(ex)
	if asker != "" {
		if knownCLI(asker) {
			text += "(" + asker + " asked, so AFK leaves it out.)\n"
		}
	} else {
		text += askerUnknown(ci.Client)
	}
	return text, false
}

// pickModel is afk advise for the CLI that asks: which of its own
// models a sub-agent should run on.
func (s *mcpServer) pickModel(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	if s.servedRun() {
		return s.guard.why, true
	}
	a, bad := readArgs(raw)
	if bad != "" {
		return bad, true
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return "pick_model needs what the sub-agent will do as prompt", true
	}
	cli := askerOf(s.from, ci.Client)
	agent := cli != "" && !knownCLI(cli)
	// Claude Desktop and claude.ai are Claude too, but they aren't
	// Claude Code and have no Agent tool: only a client that says it is
	// Claude Code is answered for claude's sub-agents unasked, and --from
	// doesn't stand in for it: the caller names the CLI.
	if cli == "claude" && !strings.Contains(strings.ToLower(ci.Client), "claude-code") {
		cli = ""
	}
	// An agent that isn't one of AFK's CLIs (Hermes) has no models of
	// its own for AFK to pick from: it names the CLI a sub-agent runs in.
	if cli != "" && !knownCLI(cli) {
		cli = ""
	}
	if cli == "" {
		cli = a.CLI
	} else if a.CLI != "" && a.CLI != cli {
		return fmt.Sprintf("you are %s, so pick_model answers for %s's own models; use route for another CLI", cli, cli), true
	}
	if cli == "" && agent {
		return fmt.Sprintf("%s isn't one of AFK's CLIs: pass cli, the CLI the sub-agent runs in", ci.Client), true
	}
	if cli == "" {
		return fmt.Sprintf("AFK can't tell which CLI is asking (it says it is %q): pass cli, or register the server with --from <cli>", ci.Client), true
	}
	adv, err := s.c.In(s.dirOrHome()).Advise(ctx, engine.RouteFlags{Harness: cli, Task: a.Task, Prefer: a.Prefer, Repo: s.key.Dir}, a.Prompt)
	if err != nil {
		return err.Error(), true
	}
	return adviceText(adv), false
}

func askerUnknown(client string) string {
	return fmt.Sprintf("(AFK can't tell which CLI is asking (it says it is %q), so it may route back to it; register the server with --from <cli>.)\n", client)
}

func (s *mcpServer) dirOrHome() string {
	if s.key.Dir != "" {
		return s.key.Dir
	}
	return s.c.Cwd
}

func (s *mcpServer) usage(ctx context.Context, _ mcpserve.CallInfo, _ json.RawMessage) (string, bool) {
	if s.servedRun() {
		return s.guard.why, true
	}
	p, err := s.c.Probe(ctx)
	if err != nil {
		return err.Error(), true
	}
	pacing := true
	if st, err := s.c.LoadSettings(s.dirOrHome()); err == nil {
		pacing = st.Pacing
	}
	return poolsText(p, s.c.Now(), time.Local, pacing), false
}

// begin is the start of a run: refused inside a run AFK started, and
// counted against the limits.
func (s *mcpServer) begin() (func(refund bool), string) {
	if s.guard.kind != guardNone {
		return nil, s.guard.why
	}
	release, denied := s.limiter.AcquireRefundable(s.key)
	if denied != nil {
		var msg string
		switch denied.Limit {
		case "per_minute":
			msg = fmt.Sprintf("afk mcp serve's limit of %d runs a minute is used up", denied.Max)
		case "per_day":
			msg = fmt.Sprintf("afk mcp serve's limit of %d runs a day is used up", denied.Max)
		default:
			msg = fmt.Sprintf("afk mcp serve already has %d %s going, its limit; wait for one to end", denied.Max, plural1(denied.Max, "run", "runs"))
		}
		if denied.RetryAfter > 0 && denied.Limit != "concurrent" {
			msg += fmt.Sprintf("; try again in %s", denied.RetryAfter.Round(time.Second))
		}
		return nil, msg + ". The limits are set where the server is registered (afk mcp serve --help)"
	}
	return release, ""
}

func plural1(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ran says a call reached a CLI, so it counts against the limits; one
// that never did gives its limit back.
func ran(o serve.Outcome) bool { return o.OK || o.Launched || o.Branch != "" }

func (s *mcpServer) run(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	a, bad := readArgs(raw)
	if bad != "" {
		return bad, true
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return "run needs the task as prompt", true
	}
	asker := askerOf(s.from, ci.Client)
	if a.CLI != "" && a.CLI == asker {
		return a.CLI + " is the CLI asking, so AFK doesn't run it there; leave cli out, or name another", true
	}
	if a.Model != "" && a.CLI == "" {
		return "model needs cli: name the CLI that runs it", true
	}
	if a.CLI != "" && !knownCLI(a.CLI) {
		return fmt.Sprintf("AFK doesn't know a CLI called %q", a.CLI), true
	}
	release, why := s.begin()
	if why != "" {
		return why, true
	}
	reached := false
	defer func() { release(!reached) }()
	call := serve.Call{Key: s.key, Model: "afk/auto", Prompt: a.Prompt, Avoid: asker}
	if a.Task != "" {
		call.Model = "afk/" + a.Task
	}
	if a.CLI != "" {
		k := s.key
		k.Kind, k.Harness = apikey.KindHarness, a.CLI
		call.Key, call.Model = k, a.CLI+"/"+a.Model
		if a.Model == "" {
			call.Model = a.CLI + "/default"
		}
	}
	if a.Wait != nil && !*a.Wait {
		// The run outlives this call: the job releases the limit's slot
		// when the run ends.
		id := s.jobs.start(s.life, func(ctx context.Context, j *mcpJob) (serve.Outcome, bool) {
			call.Started = j.started
			o := s.b.Run(ctx, call)
			return o, ran(o)
		}, release, asker, ci.Client)
		reached = true
		release = func(bool) {}
		return "Started run " + id + ". Call run_result with id " + id + " for its answer (wait_s waits up to " + strconv.Itoa(mcpMaxWait) + " seconds a call). It stops if this server stops.\n", false
	}
	ci.Progress("running")
	o := s.b.Run(ctx, call)
	reached = ran(o)
	return outcomeText(o, asker, ci.Client), !o.OK
}

// runResult answers for a run started with wait false.
func (s *mcpServer) runResult(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	a, bad := readArgs(raw)
	if bad != "" {
		return bad, true
	}
	if a.WaitS < 0 || a.WaitS > mcpMaxWait {
		return "wait_s is 0 to " + strconv.Itoa(mcpMaxWait), true
	}
	j, ok := s.jobs.get(strings.TrimSpace(a.ID))
	if !ok {
		return "no run " + strconv.Quote(a.ID) + " was started by this server with wait false (its runs are kept while it runs, the last " + strconv.Itoa(mcpKeepJobs) + " that ended)", true
	}
	if a.WaitS > 0 {
		ci.Progress("waiting for " + j.id)
		t := time.NewTimer(time.Duration(a.WaitS) * time.Second)
		defer t.Stop()
		select {
		case <-j.done:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return j.text(time.Now()), j.failed()
}

// httpHint is the part of a served call's error that points at the HTTP
// API, which an MCP caller doesn't have.
var httpHint = regexp.MustCompile(` \((GET|POST) /v1/[^)]*\)`)

func outcomeText(o serve.Outcome, asker, client string) string {
	if !o.OK {
		return httpHint.ReplaceAllString(o.Error, "")
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(o.Text, "\n"))
	b.WriteString("\n\n— " + routeName(o.Route))
	if o.Run != "" {
		b.WriteString(", run " + o.Run)
	}
	if o.Branch != "" {
		b.WriteString(". Its changes wait on " + o.Branch + " (afk runs diff " + strings.TrimPrefix(o.Branch, worktree.BranchPrefix) + ")")
	}
	b.WriteString("\n")
	if asker == "" {
		b.WriteString(askerUnknown(client))
	}
	return b.String()
}

func (s *mcpServer) second(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	a, bad := readArgs(raw)
	if bad != "" {
		return bad, true
	}
	if strings.TrimSpace(a.Question) == "" || strings.TrimSpace(a.Answer) == "" {
		return "second_opinion needs the question and the answer to review", true
	}
	asker := askerOf(s.from, ci.Client)
	// The review goes to a maker other than the asking CLI's and other
	// than the one not_vendor names.
	var not []string
	if m := askerMaker[asker]; m != "" {
		not = append(not, m)
	}
	if a.NotVendor != "" {
		m, ok := notVendorMaker(a.NotVendor)
		if !ok {
			return "not_vendor is one of " + strings.Join(knownMakers, ", ") + ", or a model name AFK can tell the maker of", true
		}
		if !slices.Contains(not, m) {
			not = append(not, m)
		}
	}
	if len(not) == 0 {
		if asker == "" {
			return "AFK can't tell which CLI is asking (it says it is " + strconv.Quote(ci.Client) + "), so it can't be sure the review goes to another vendor; pass not_vendor (who made the model that wrote the answer), or register the server with --from <cli>", true
		}
		return strings.ToUpper(asker[:1]) + asker[1:] + " runs models from more than one maker, so AFK can't tell whose model is asking or be sure the review goes to another vendor; pass not_vendor (who made the model that wrote the answer)", true
	}
	if s.guard.kind != guardNone {
		return s.guard.why, true
	}
	mode := "read-only"
	if s.key.Dir == "" {
		mode = "answer"
	}
	prompt := secondPrompt(a.Question, a.Answer, a.Focus, mode == "answer")
	f := s.flags("review", asker)
	f.Perm = mode
	ex, err := s.c.In(s.dirOrHome()).Explain(ctx, f, prompt)
	if err != nil {
		return err.Error(), true
	}
	var pick engine.Route
	for _, r := range ex.ByHarness {
		m, known := makerKnown(r)
		if r.Harness == asker || !onPlan(r) || ex.ModeByHarness[r.Harness].Mode == "" {
			continue
		}
		if !known || slices.Contains(not, m) {
			continue
		}
		pick = r
		break
	}
	if pick.Harness == "" {
		return "no CLI from a vendor other than " + strings.Join(not, " or ") + " can review here, " + mode + " and on its own plan", true
	}
	release, why := s.begin()
	if why != "" {
		return why, true
	}
	reached := false
	defer func() { release(!reached) }()
	k := s.key
	k.Kind, k.Harness, k.Mode = apikey.KindHarness, pick.Harness, mode
	if mode == "answer" {
		k.Mode = ""
	}
	ci.Progress("asking " + routeName(pick))
	o := s.b.Run(ctx, serve.Call{Key: k, Model: pick.Harness + "/" + pick.Model, Prompt: prompt, Avoid: asker, Effort: pick.Effort})
	reached = ran(o)
	return outcomeText(o, asker, ci.Client), !o.OK
}

func secondPrompt(question, answer, focus string, noFiles bool) string {
	var b strings.Builder
	b.WriteString("You are reviewing another AI assistant's work. Check it; don't redo it.\n\n")
	b.WriteString("What it was asked:\n<question>\n" + strings.TrimSpace(question) + "\n</question>\n\n")
	b.WriteString("What it answered:\n<answer>\n" + strings.TrimSpace(answer) + "\n</answer>\n\n")
	if f := strings.TrimSpace(focus); f != "" {
		b.WriteString("Look most at: " + f + "\n\n")
	}
	if noFiles {
		b.WriteString("You have no files or tools; judge from what is here.\n")
	} else {
		b.WriteString("You may read the files in this folder to check claims, but change nothing.\n")
	}
	b.WriteString("Say what is wrong, risky or missing, most important first, and what you would change. If it is right, say so in a line. Be brief.\n")
	return b.String()
}

// nestedRun says why this server must hand no work on, or "" when it
// may: it is inside a run an afk mcp serve started (a CLI asking itself
// through AFK would loop), or inside a call that came through afk serve
// (whose caller isn't you, and would reach your plans whatever
// serve.plan_runs says).
//
// A CLI passes its environment on to its MCP servers, mostly. When it
// doesn't (Codex keeps only a few variables), the processes above this
// one say it: one of them is afk serve or afk mcp serve. When they can't
// be read, runs are refused rather than risked.
func nestedRun(getenv func(string) string, up func() ([]afkAncestor, error)) runGuard {
	if getenv(mcpServedEnv) != "" {
		return runGuard{guardServed, mcpServedWhy}
	}
	if getenv(mcpNestedEnv) != "" {
		return runGuard{guardNested, mcpNestedWhy}
	}
	list, err := up()
	if err != nil {
		return runGuard{guardUnknown, "AFK can't see the processes above it (" + err.Error() + "), so it can't be sure this isn't a run it started or a call through afk serve; it hands no work on"}
	}
	for _, a := range list {
		switch a {
		case ancestorServe:
			return runGuard{guardServed, mcpServedWhy}
		case ancestorMCPServe:
			return runGuard{guardNested, mcpNestedWhy}
		case ancestorAFK:
			return runGuard{guardUnknown, "on Windows AFK can't tell an afk serve or afk mcp serve above it from AFK itself, so inside any afk it hands no work on"}
		}
	}
	return runGuard{}
}

// runGuard is whether this server may hand work on: guardNone, or why
// not. Only guardServed refuses route and usage too.
type runGuard struct {
	kind guardKind
	why  string
}

type guardKind int

const (
	guardNone    guardKind = iota
	guardNested            // inside a run an afk mcp serve started
	guardServed            // inside a call that came through afk serve
	guardUnknown           // AFK can't tell, so it doesn't risk it
)

const (
	mcpNestedWhy = "this is a run AFK started for afk mcp serve, so it hands no work on: a CLI asking itself through AFK would loop"
	mcpServedWhy = "this run came through afk serve, so afk mcp serve hands it no work: a served call reaches your plans only as serve.plan_runs allows"
)

// afkAncestor is what an afk process above this one is doing.
type afkAncestor int

const (
	ancestorServe    afkAncestor = iota + 1 // afk serve
	ancestorMCPServe                        // afk mcp serve
	ancestorAFK                             // afk, doing what can't be seen (Windows)
)

// classifyArgv says what a process with this argv is, when it is afk
// serve or afk mcp serve. afk may be started through a wrapper (node, a
// shell shim), so the word that is afk is looked for in the first two.
func classifyArgv(argv []string, self string) (afkAncestor, bool) {
	at := 0
	if len(argv) > 1 && isWrapper(argv[0]) {
		at = 1
	}
	if at >= len(argv) {
		return 0, false
	}
	w := argv[at]
	if strings.TrimSuffix(filepath.Base(w), ".exe") != "afk" && (self == "" || w != self) {
		return 0, false
	}
	return subcommand(argv[at+1:])
}

func subcommand(rest []string) (afkAncestor, bool) {
	switch {
	case len(rest) > 0 && rest[0] == "serve":
		return ancestorServe, true
	case len(rest) > 1 && rest[0] == "mcp" && rest[1] == "serve":
		return ancestorMCPServe, true
	}
	return 0, false
}

// classifyAFK is classifyArgv for a command line as ps prints it: the
// arguments joined by spaces, so a path with a space in it can't be told
// from two words. The line is afk when its first word that is afk (or
// ends in /afk) is the start of the line, or ends one path that starts it
// (spaces and all), maybe after a wrapper; the words after it name the
// subcommand.
func classifyAFK(args string, self string) (afkAncestor, bool) {
	if self != "" && strings.HasPrefix(args, self+" ") {
		return subcommand(strings.Fields(args[len(self):]))
	}
	for _, loc := range afkWord.FindAllStringIndex(args, -1) {
		head := strings.TrimRight(args[:loc[1]], " \t")
		if !strings.ContainsAny(head, " \t") {
			return subcommand(strings.Fields(args[loc[1]:]))
		}
		// Words before it: one path with spaces, maybe after a wrapper,
		// is afk only if that file is there. Anything else is some other
		// program with afk among its arguments.
		path := head
		if first, after, _ := strings.Cut(head, " "); isWrapper(first) {
			path = strings.TrimLeft(after, " ")
		}
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			return subcommand(strings.Fields(args[loc[1]:]))
		}
	}
	return 0, false
}

func isWrapper(word string) bool {
	switch strings.TrimSuffix(filepath.Base(word), ".exe") {
	case "node", "nodejs", "bun", "deno", "sh", "bash":
		return true
	}
	return false
}

// afkWord is afk as a word or the end of a path.
var afkWord = regexp.MustCompile(`(^|/)afk(\.exe)?(\s|$)`)
