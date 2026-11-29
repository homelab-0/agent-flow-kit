package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/config"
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
  usage           your plans' usage, as each CLI reports it
  second_opinion  a read-only review of an answer or plan, by a model from
                  another vendor

A task never goes back to the CLI that asked (AFK reads its name when it
connects; --from names it when it doesn't say), and a run AFK started
this way can't hand work on again.

Its limits are set where you register it, like an API key's:
  --mode <mode>    read-only (default), edits, auto or yolo: what a run may
                   do in the folder. answer: no folder, no tools at all
  --dir <folder>   the folder runs work in (default: where the CLI started it)
  --per-minute N, --per-day N, --concurrent N
                   how many runs it lets through (0 is no limit; the
                   defaults are an AFK key's: 10 a minute, 500 a day, 2 at once)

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
}

// askerOf is the CLI that is calling: --from when given, else what its
// MCP client name says ("" when it says nothing AFK knows).
func askerOf(from, client string) string {
	if from != "" {
		return from
	}
	c := strings.ToLower(client)
	for _, w := range clientCLIs {
		if strings.Contains(c, w.word) {
			return w.cli
		}
	}
	return ""
}

// askerMaker is whose models the asking CLI runs, when its maker is the
// only one it runs.
var askerMaker = map[string]string{"claude": "anthropic", "codex": "openai", "gemini": "google", "grok": "xai"}

type mcpServeFlags struct {
	mode, dir, from string
	limits          apikey.Limits
}

func knownCLI(name string) bool {
	_, ok := harness.ManifestFor(name)
	return ok
}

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
	nested  string // why this server hands no work on, when it is inside a run
	marker  *runMarker
}

func mcpServeCmd(argv []string, stdout, stderr io.Writer) int {
	for _, a := range argv {
		if a == "-h" || a == "--help" || a == "help" {
			fmt.Fprint(stdout, mcpServeUsage)
			return 0
		}
	}
	f, err := parseMCPServe(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk mcp serve:", err)
		return 2
	}
	home, _ := os.UserHomeDir()
	c := core.New()
	c.NoTerminal = true
	paths := config.PathsFor(home, os.Getenv)
	runs := runrec.DirFor(home, os.Getenv)
	st, _ := readServeState(paths)
	s := newMCPServer(c, f, runs, worktree.Root(home, os.Getenv), filepath.Join(paths.State, "mcp-serve"), st.PID)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := s.server()
	srv.Log = func(format string, a ...any) { fmt.Fprintf(stderr, "afk mcp serve: "+format+"\n", a...) }
	if err := srv.Run(ctx, os.Stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "afk mcp serve:", err)
		return 1
	}
	return 0
}

func newMCPServer(c *core.Core, f mcpServeFlags, runsDir, worktrees, markers string, servePID int) *mcpServer {
	s := &mcpServer{
		c:       c,
		key:     apikey.Key{Name: mcpServeKey, Kind: apikey.KindRouter, Limits: f.limits, Dir: f.dir, Mode: f.mode},
		limiter: &apikey.Limiter{},
		from:    f.from,
		marker:  &runMarker{dir: markers},
	}
	if f.mode == "answer" {
		s.key.Dir, s.key.Mode = "", ""
	}
	serve.SeedLimiterFrom(s.limiter, runsDir, time.Now(), "mcp")
	s.nested = nestedRun(os.Getenv, markers, servePID)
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
	where := "in " + s.key.Dir + ", " + s.runMode()
	if s.key.Dir == "" {
		where = "with no folder and no tools (answer mode)"
	}
	return &mcpserve.Server{
		Name: "afk", Version: version,
		Instructions: "AFK routes a task to the best CLI and model on your other plans (Claude Code, Codex, Gemini and others, each on its own sign-in). " +
			"Use run to hand a task to another model, second_opinion to have another vendor's model check an answer or plan, route to see what AFK would pick, and usage to see how much of each plan is left. " +
			"A run never comes back to the CLI you are in. Runs work " + where + ".",
		Tools: []mcpserve.Tool{
			{Name: "route", Title: "What AFK would pick", ReadOnly: true,
				Description: "Which CLI and model AFK would route a task to, and why, without running anything.",
				Schema:      map[string]any{"type": "object", "properties": map[string]any{"prompt": str("the task"), "task": tasks}, "required": []string{"prompt"}},
				Call:        s.route},
			{Name: "run", Title: "Run on another model", ReadOnly: s.runMode() == "read-only" || s.runMode() == "answer",
				Description: "Run a task on the CLI and model AFK picks (never the CLI you are in) and return its answer. Runs " + where + ". Give the whole task: the model that runs it sees none of this conversation.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"prompt": str("the whole task, with what it needs to know"), "task": tasks,
					"cli":   str("run on this CLI instead of the one AFK picks"),
					"model": str("with cli: the model to run, else the CLI's default"),
				}, "required": []string{"prompt"}},
				Call: s.run},
			{Name: "usage", Title: "Plan usage", ReadOnly: true,
				Description: "How much of each plan is used and left, as each CLI reports it (unknown when a CLI doesn't say).",
				Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
				Call:        s.usage},
			{Name: "second_opinion", Title: "Second opinion", ReadOnly: true,
				Description: "Have a model from another vendor review an answer, plan or change, read-only, and return its review. Give the question and the answer to check.",
				Schema: map[string]any{"type": "object", "properties": map[string]any{
					"question": str("what was asked"), "answer": str("the answer, plan or change to review"),
					"focus": str("what to look at most, if anything"),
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
}

func readArgs(raw json.RawMessage) (toolArgs, string) {
	var a toolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, "the arguments are not what this tool takes: " + err.Error()
	}
	if a.Task != "" && !slices.Contains(router.Tasks, a.Task) {
		return a, "task is one of " + strings.Join(router.Tasks, ", ")
	}
	return a, ""
}

func (s *mcpServer) flags(task, asker string) engine.RouteFlags {
	return engine.RouteFlags{Repo: s.key.Dir, Perm: s.runMode(), Task: task, Avoid: asker}
}

// servedRun says this server is inside a call that came through afk
// serve: it answers nothing then, not even what your plans look like.
func (s *mcpServer) servedRun() bool { return strings.Contains(s.nested, "afk serve") }

func (s *mcpServer) route(ctx context.Context, ci mcpserve.CallInfo, raw json.RawMessage) (string, bool) {
	if s.servedRun() {
		return s.nested, true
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
		text += "(" + asker + " asked, so AFK leaves it out.)\n"
	} else {
		text += askerUnknown(ci.Client)
	}
	return text, false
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
		return s.nested, true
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
func (s *mcpServer) begin() (func(), string) {
	if s.nested != "" {
		return nil, s.nested
	}
	release, denied := s.limiter.Acquire(s.key)
	if denied != nil {
		msg := strings.Replace(denied.Error(), "this key's", "afk mcp serve's", 1)
		if denied.RetryAfter > 0 && denied.Limit != "concurrent" {
			msg += fmt.Sprintf("; try again in %s", denied.RetryAfter.Round(time.Second))
		}
		return nil, msg + ". The limits are set where the server is registered (afk mcp serve --help)"
	}
	s.marker.add()
	return func() { s.marker.done(); release() }, ""
}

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
	release, why := s.begin()
	if why != "" {
		return why, true
	}
	defer release()
	call := serve.Call{Key: s.key, Model: "afk/auto", Prompt: a.Prompt, Avoid: asker}
	if a.Task != "" {
		call.Model = "afk/" + a.Task
	}
	if a.CLI != "" {
		if !knownCLI(a.CLI) {
			return fmt.Sprintf("AFK doesn't know a CLI called %q", a.CLI), true
		}
		k := s.key
		k.Kind, k.Harness = apikey.KindHarness, a.CLI
		call.Key, call.Model = k, a.CLI+"/"+a.Model
		if a.Model == "" {
			call.Model = a.CLI + "/default"
		}
	}
	ci.Progress("running")
	o := s.b.Run(ctx, call)
	return outcomeText(o, asker, ci.Client), !o.OK
}

func outcomeText(o serve.Outcome, asker, client string) string {
	if !o.OK {
		return o.Error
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
	maker := askerMaker[asker]
	if asker == "" {
		return "AFK can't tell which CLI is asking (it says it is " + strconv.Quote(ci.Client) + "), so it can't be sure the review goes to another vendor; register the server with --from <cli>", true
	}
	release, why := s.begin()
	if why != "" {
		return why, true
	}
	defer release()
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
		if maker != "" && (!known || m == maker) {
			continue
		}
		pick = r
		break
	}
	if pick.Harness == "" {
		who := maker
		if who == "" {
			who = asker
		}
		return "no CLI from a vendor other than " + who + " can review here, " + mode + " and on its own plan", true
	}
	k := s.key
	k.Kind, k.Harness, k.Mode = apikey.KindHarness, pick.Harness, mode
	if mode == "answer" {
		k.Mode = ""
	}
	ci.Progress("asking " + routeName(pick))
	o := s.b.Run(ctx, serve.Call{Key: k, Model: pick.Harness + "/" + pick.Model, Prompt: prompt, Avoid: asker, Effort: pick.Effort})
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

// nestedRun says why this server is inside a run an afk mcp serve
// started, or "" when it isn't. A CLI passes its environment on to its
// MCP servers, mostly: when it doesn't (Codex keeps only a few
// variables), an ancestor process that is an afk mcp serve with a run
// going says it too.
//
// A run that came through afk serve is refused too: the caller of a
// served call isn't you, and afk mcp serve would give it your plans
// whatever serve.plan_runs says. servePID is the running afk serve's
// process (0 for none).
func nestedRun(getenv func(string) string, markers string, servePID int) string {
	const why = "this is a run AFK started for afk mcp serve, so it hands no work on: a CLI asking itself through AFK would loop"
	const served = "this run came through afk serve, so afk mcp serve hands it no work: a served call reaches your plans only as serve.plan_runs allows"
	if getenv(mcpServedEnv) != "" {
		return served
	}
	if getenv(mcpNestedEnv) != "" {
		return why
	}
	for _, pid := range ancestors() {
		if servePID > 0 && pid == servePID {
			return served
		}
		if _, err := os.Stat(filepath.Join(markers, strconv.Itoa(pid))); err == nil {
			return why
		}
	}
	return ""
}

// ancestors are this process's parent, its parent and so on, from ps
// (none on Windows, or when ps can't say).
func ancestors() []int {
	if runtime.GOOS == "windows" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		return nil
	}
	parent := map[int]int{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 {
			continue
		}
		p, e1 := strconv.Atoi(f[0])
		pp, e2 := strconv.Atoi(f[1])
		if e1 == nil && e2 == nil {
			parent[p] = pp
		}
	}
	var chain []int
	seen := map[int]bool{}
	for p := os.Getppid(); p > 1 && !seen[p] && len(chain) < 64; p = parent[p] {
		seen[p] = true
		chain = append(chain, p)
	}
	return chain
}

// runMarker is the file that says this process has a run going: a file
// named by its pid in the markers folder, there while any run is.
type runMarker struct {
	dir string
	mu  sync.Mutex
	n   int
}

func (m *runMarker) path() string { return filepath.Join(m.dir, strconv.Itoa(os.Getpid())) }

func (m *runMarker) add() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n++; m.n == 1 && m.dir != "" {
		if os.MkdirAll(m.dir, 0o700) == nil {
			_ = os.WriteFile(m.path(), nil, 0o600)
		}
	}
}

func (m *runMarker) done() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.n--; m.n == 0 && m.dir != "" {
		_ = os.Remove(m.path())
	}
}
