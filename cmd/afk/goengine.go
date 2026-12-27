package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/cli"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
)

const usage = `afk — run the best agent CLI on this machine for the task

  afk [options] [prompt...]          start an interactive session
  afk -p [options] prompt...         print one answer and exit
  afk --explain [options] [prompt]   show the choice and the alternatives
  afk harness [--all] [--json]       the agent CLIs found on this machine
  afk bench sync [--json]            refresh the benchmark catalog now
  afk bench mine [--json]            how each CLI and model did on your runs
  afk config get|set|edit|path|migrate   your settings (config.toml)
  afk trust add|list|remove [dir]    where yolo may run
  afk pools clear [pool...]          forget recorded pool failures
  afk rules [add|set|remove|test]    rules routing can't break
  afk advise --cli <cli> task        which of that CLI's models a sub-agent should use
  afk gateway models [--json]        what the gateway's models are, cost, and if routing can pick them
  afk state [move]                   where AFK keeps its state, and moving it into AFK_STATE_DIR
  afk instructions [sync|link|adopt] one set of project instructions for every CLI
  afk skills [status|sync|diff ...]  one copy of every skill, in every CLI
  afk mcp [status|sync|test ...]     one list of MCP servers, in every CLI
  afk status [--tab <tab>]           the control panel: plans, engines, runs
  afk keys [add|set|rotate|revoke]   AFK's own API keys, for afk serve
  afk serve [--listen host:port]     AFK as a model API for gateways
  afk host [start|stop|status ...]   AFK in the background: queued runs, usage readings
  afk pilot [--text|--print]         voice panel (Sway, Hyprland) or text companion in your browser
  afk web [open|status|signout]      the web UI, served by afk host
  afk secret [ls|set|rm|doctor ...]  AFK's secret store: keychain or vault
  afk acp [--mode edits]             AFK as an agent for an editor (ACP)
  afk worktrees                      runs whose changes wait in a worktree
  afk runs prove <run> --check cmd  compare the same check before and after
  afk runs recover <run>            continue a retained background patch
  afk runs diff|apply|discard <run>  look at, bring in or remove those changes
  afk race [--blind] [--check cmd] prompt   compare patches from two vendors
  afk autopilot --check cmd prompt          verify fixes within --max-starts 1..3
  afk race --adaptive --check cmd prompt    offer a challenger if checks fail twice
  afk race --consensus --check cmd prompt   use paired history or add --preview
  afk race inbox [--json]                   review pending blind races
  afk race compare <race> [--diff | --json] compare the two finished patches
  afk bg prompt                      send a task to the background, in its own worktree
  afk queue add prompt               hold a task until a plan has room (--when reset)
  afk sessions [--all] [--json]      the CLI sessions AFK started, to open again
  afk resume [run] [--preview]       resume a checkpoint in this checkout
  afk attach <session>               open one in its CLI's own screen, from the folder it ran in
  afk report [--month YYYY-MM]       a month on your plans: runs, windows used
  afk insights [checks|usage]        your setup against best practices, runs by task and model
  afk safety [--days n]              how each plan is being used: sessions at once, hours, keys
  afk assist [shorten <file>]        the optional assist model: its slots, a shorter instruction file
  afk hooks [add|remove|test]        your own commands on AFK's events
  afk pack [add|show|update|remove]  someone else's route rules and leaderboards
  afk version                        the version of this build
  afk logos [--no-ask]               how this terminal gets AFK's logos, with every CLI's logo drawn
  afk update [--check] [-y]          update afk itself, the way it was installed

Options:
  -p, --print            one-shot: run headless and print the answer
  --prompt <text>        the prompt (same as the words after --)
                         A one-word prompt runs only with -p, -- or --prompt
                         (--explain shows its route).
  --task <kind>          coding (default), quick, complex, review,
                         architecture, webdev, research, security.
                         Without it the kind is guessed from the prompt.
  --prefer <mode>        balanced (default), cheap (free and local first),
                         best (strongest model for the kind)
  --harness <name>       use this CLI (claude, codex, opencode, grok, agy, pi)
  --model <id>           use this model; without --harness, the CLI that
                         serves it is looked up in the catalog
  --effort <level>       low, medium, high (claude, codex, grok, agy)
  --repo <dir>           project whose .afk/config.json router settings apply
                         (default: the current directory)
  --explain, --dry-run   show the decision and do not start anything
  --json                 machine-readable output for --explain and -p
  --mode <mode>          permission mode: read-only, ask (default), edits,
                         auto or yolo, in each CLI's own flags
  --yolo                 the same as --mode yolo: the CLI acts without
                         asking; only in a trusted git repository
  --pass <arg>           pass one argument to the CLI unchanged (repeatable)
  -y, --yes              start the router's choice without the route card
  --                     everything after it is the prompt (it may start
                         with a dash)
  --launch-plan --route <json> [--mode interactive|print]
                         print the launch plan for a chosen route as JSON;
                         nothing is started. --route - reads it from stdin
  -h, --help             this help
  --version              same as afk version

On the route card: ↵ launch · ↑↓/jk pick · tab effort · e edit the prompt ·
y twice for yolo · ? why · esc cancel.

A prompt that starts with "harness", "bench", "config", "trust", "pools",
"rules", "instructions", "skills", "mcp", "acp", "status", "keys", "serve",
"worktrees", "runs", "race", "bg", "queue", "sessions", "resume", "attach" or "version" needs "--" before
it, and so do the prompts "update", "report", "insights" and "safety" on their own
(or with only their options), "host" alone or followed by one of its
commands (start, stop, restart, status, install, uninstall), "secret"
alone or followed by one of its commands (ls, set, rotate, rm, test), "hermes"
alone or followed by status, connect or an option, and "assist" alone or with "status";
"assist shorten ..." is always the command. "afk hooks add <event> ..." is always the command, and so
is "afk pack add" followed by a url, a path or a flag: a mistake in one is
an error, not a prompt (afk -- pack add ... sends it as a prompt).
"gateway" alone or followed by models, set, unset or an option is the
command.
`

// runGo is afk on the Go engine.
func runGo(args cli.Args) int {
	if args.Help {
		fmt.Print(usage)
		return 0
	}
	if args.Unknown != "" {
		fmt.Fprintf(os.Stderr, "afk: unknown option %s (see afk --help; a prompt that starts with a dash goes in --prompt)\n", args.Unknown)
		return 2
	}
	if args.HasBadMode() || (args.Mode != "" && !args.LaunchPlan) {
		v := args.BadMode
		if v == "" {
			v = args.Mode
		}
		fmt.Fprintf(os.Stderr, "afk: --mode %q is not a permission mode (read-only, ask, edits, auto or yolo); interactive and print go with --launch-plan\n", v)
		return 2
	}
	if msg := oneWordRefused(args); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		return 2
	}
	c := core.New()
	if !args.LaunchPlan {
		repo := args.Flags.Repo
		if repo == "" {
			repo = c.Cwd
		}
		s, err := c.LoadSettings(repo)
		if err != nil {
			fmt.Fprintln(os.Stderr, "afk:", err)
			return 1
		}
		for _, w := range s.Warnings {
			fmt.Fprintln(os.Stderr, "afk: warning:", w)
		}
		if w := c.DiscoveredWarning(); w != "" {
			fmt.Fprintln(os.Stderr, "afk: note:", w)
		}
		if s.BenchAutosync {
			refreshBenchmarks(c.Home, s.BenchSourceOn("modelsdev"))
		}
	}
	switch {
	case args.LaunchPlan:
		return launchPlanCmd(c, args, os.Stdin, os.Stdout, os.Stderr)
	case args.Explain:
		// Before -p: --dry-run with -p shows the choice and runs nothing.
		return explainCmd(c, args, os.Stdout, os.Stderr)
	case args.Print:
		return printCmd(c, args, os.Stdin, os.Stdout, os.Stderr)
	case args.JSON:
		fmt.Fprintln(os.Stderr, "afk: --json goes with --explain or -p")
		return 2
	}
	tty := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	if !tty {
		c.NoTerminal = true
		return plainRun(c, args, false)
	}
	return interactive(c, args, termWidth())
}

func explainCmd(c *core.Core, args cli.Args, stdout, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ex, err := c.Explain(ctx, args.Flags, args.Prompt)
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return core.ExitCode(err)
	}
	if args.JSON {
		b, err := json.Marshal(ex)
		if err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	fmt.Fprint(stdout, explainText(ex))
	return 0
}

// ruleLine is one applied rule and what it did:
// `"client code stays on paid plans" (never free, local): removed 4 routes`.
func ruleLine(ru engine.RuleInfo) string {
	whose := ""
	switch ru.Source {
	case "project":
		whose = ", this project's"
	case "pack":
		whose = ", the " + ru.Pack + " pack's"
	}
	did := "removed nothing"
	switch {
	case ru.Removed == 1:
		did = "removed 1 route"
	case ru.Removed > 1:
		did = fmt.Sprintf("removed %d routes", ru.Removed)
	}
	switch {
	case ru.Unsure > 0 && ru.Removed == 1:
		did += ", because AFK can't tell which sign-in it runs on"
	case ru.Unsure > 0 && ru.Unsure == ru.Removed:
		did += ", because AFK can't tell which sign-in they run on"
	case ru.Unsure > 0:
		did += fmt.Sprintf(", %d of them because AFK can't tell which sign-in they run on", ru.Unsure)
	}
	line := fmt.Sprintf("%q (%s%s): %s", ru.Name, ru.Effect(), whose, did)
	if ru.Note != "" {
		line += "\n    " + ru.Note
	}
	return line
}

// explainText is the --explain report for people, as the bash engine
// prints it.
func explainText(ex *engine.Explain) string {
	var b strings.Builder
	guessed := ""
	if ex.TaskGuessed {
		guessed = " (guessed from the prompt)"
	}
	fmt.Fprintf(&b, "task: %s%s  prefer: %s\n", ex.Task, guessed, ex.Prefer)
	r := ex.Choice
	effort := r.Effort
	if effort == "" {
		effort = "default"
	}
	fmt.Fprintf(&b, "choice: %s / %s [effort %s]\n", r.Harness, r.Model, effort)
	if ex.Mode != "" {
		mode := ex.Mode
		if mi, ok := ex.ModeByHarness[r.Harness]; ok && mi.Note != "" {
			mode += " (" + mi.Note + ")"
		}
		fmt.Fprintf(&b, "  mode: %s [from %s]\n", mode, ex.ModeSource)
	}
	pool := r.EntitlementPool
	if pool == "" {
		pool = "-"
	}
	head := "(usage unknown, " + r.PoolState + ")"
	if r.PoolState == "" {
		head = "(usage unknown)" // a model you named: no pool was looked up
	}
	if r.PoolHeadroomPct != nil {
		head = fmt.Sprintf("(%s%% left, %s)", num(r.PoolHeadroomPct), r.PoolState)
		if b := r.PoolBasis(); b != "" {
			head = fmt.Sprintf("(%s%% left, %s, %s)", num(r.PoolHeadroomPct), r.PoolState, b)
		}
	}
	fmt.Fprintf(&b, "  pool: %s %s\n", pool, head)
	if st := r.ModelStateText(); r.IsLocal() && st != "" {
		fmt.Fprintf(&b, "  model: %s\n", st)
	}
	if r.LocalBusy != "" {
		fmt.Fprintf(&b, "  gpu: %s; it runs here as nothing else could take it\n", r.LocalBusy)
	}
	if r.LocalPassedOver != "" {
		fmt.Fprintf(&b, "  local models passed over: %s\n", r.LocalPassedOver)
	}
	score := "-"
	if r.EffectiveScore != nil && r.BenchmarkBasis != engine.BasisUnrated {
		score = num(r.EffectiveScore)
	}
	basis := ""
	if r.BenchmarkBasis != "" {
		basis = "[" + r.BenchmarkBasis + "]"
	}
	fmt.Fprintf(&b, "  score: %s %s %s\n", score, r.BenchmarkName, basis)
	reason := r.Reason
	if reason == "" {
		reason = "-"
	}
	fmt.Fprintf(&b, "  why: %s\n", reason)
	if p := r.ProjectRating; p != nil && p.Area != nil {
		fmt.Fprintf(&b, "  area: %s\n", p.Area.Text())
	}
	for _, ru := range ex.Applied() {
		fmt.Fprintf(&b, "  rule: %s\n", ruleLine(ru))
	}
	if w := ex.InstructionsWarning(r.Harness); w != "" {
		fmt.Fprintf(&b, "  instructions: %s\n", w)
	}
	if len(ex.ByHarness) > 0 {
		b.WriteString("best per installed CLI:\n")
		for _, a := range ex.ByHarness {
			name, where := a.Harness, ""
			if a.IsLocal() {
				name, where = a.Engine, ", on this PC ("+a.EngineURL+") through claude"
				if st := a.ModelStateText(); st != "" {
					where += ", " + st
				}
				if name == "" {
					name = "local"
				}
			}
			h := (name + "         ")[:max(9, len(name))]
			state := a.PoolState
			if pb := a.PoolBasis(); pb != "" {
				state += ", " + pb
			}
			mode := ""
			if mi, ok := ex.ModeByHarness[a.Harness]; ok && mi.Mode != "" && mi.Mode != ex.Mode {
				mode = ", runs in " + mi.Mode
			}
			left := "usage unknown"
			if a.PoolHeadroomPct != nil {
				left = num(a.PoolHeadroomPct) + "% left"
			}
			score := "score " + num(a.EffectiveScore)
			if a.BenchmarkBasis == engine.BasisUnrated || a.EffectiveScore == nil {
				score = "no benchmark"
			}
			fmt.Fprintf(&b, "  %s %s — %s, pool %s %s (%s), %s%s%s\n",
				h, a.Model, score, a.EntitlementPool, left, state, a.CostClass, where, mode)
		}
	}
	return b.String()
}

func num(v *float64) string {
	if v == nil {
		return "null"
	}
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.4f", *v), "0"), ".")
}

func launchPlanCmd(c *core.Core, args cli.Args, stdin io.Reader, stdout, stderr io.Writer) int {
	raw := args.Route
	if raw == "-" {
		// From stdin, so a gateway address with user info stays off the
		// command line.
		b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		raw = string(b)
	}
	var r engine.Route
	if raw == "" || json.Unmarshal([]byte(raw), &r) != nil || r.Harness == "" {
		fmt.Fprintln(stderr, "afk: --launch-plan needs --route with the chosen route JSON")
		return 2
	}
	mode := args.Mode
	if mode == "" {
		mode = "interactive"
	}
	if mode != "interactive" && mode != "print" {
		fmt.Fprintln(stderr, "afk: --mode must be interactive or print")
		return 2
	}
	if mode == "print" && args.Prompt == "" {
		fmt.Fprintln(stderr, "afk: a print plan needs a prompt")
		return 2
	}
	perm := args.Flags.Perm
	if perm == "yolo" {
		if s, err := c.LoadSettings(c.Cwd); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		} else if err := config.CheckYolo(s, c.Home, c.Cwd); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 2
		}
	}
	p, err := c.LaunchPlan(context.Background(), r, mode, perm, args.Pass, args.Prompt)
	var pe *engine.PlanError
	if errors.As(err, &pe) {
		b, _ := json.Marshal(map[string]any{"schema": engine.SchemaLaunchPlan, "ok": false, "error": pe.Reason})
		fmt.Fprintln(stdout, string(b))
		return 4
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return core.ExitCode(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	fmt.Fprintln(stdout, string(b))
	return 0
}

// printCmd is afk -p: one answer on stdout, with failover.
func printCmd(c *core.Core, args cli.Args, stdin *os.File, stdout, stderr io.Writer) int {
	prompt := args.Prompt
	if prompt == "" && !term.IsTerminal(stdin.Fd()) {
		b, err := io.ReadAll(io.LimitReader(stdin, 16<<20))
		if err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		prompt = strings.TrimRight(string(b), "\n")
	}
	if prompt == "" {
		fmt.Fprintln(stderr, "afk: -p needs a prompt")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := c.Print(ctx, core.PrintRequest{Where: "print", Flags: args.Flags, Prompt: prompt, Pass: args.Pass},
		func(line string) { fmt.Fprintln(stderr, line) })
	if err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return core.ExitCode(err)
	}
	return printResult(res, args.JSON, stdout, stderr)
}

// printOK and printFailed are afk -p --json's one line.
type printOK struct {
	OK       bool    `json:"ok"`
	Harness  string  `json:"harness"`
	Model    *string `json:"model"`
	Effort   *string `json:"effort"`
	Attempts int     `json:"attempts"`
	Output   string  `json:"output"`
	// Session is the CLI's own id for the run, when it printed one; the
	// CLI can reopen the session with it.
	Session string `json:"session,omitempty"`
}

type printFailed struct {
	OK    bool   `json:"ok"`
	Tried string `json:"tried"`
	Exit  int    `json:"exit"`
	Error string `json:"error"`
}

func printResult(res oneshot.Result, asJSON bool, stdout, stderr io.Writer) int {
	tried := strings.Join(res.Tried, ", ")
	switch {
	case res.Interrupted:
		fmt.Fprintln(stderr, "afk: interrupted")
		return 130
	case res.OK && asJSON:
		b, _ := json.Marshal(printOK{OK: true, Harness: res.Route.Harness, Model: strPtr(res.Route.Model),
			Effort: strPtr(res.Route.Effort), Attempts: res.Attempts, Output: res.Output, Session: res.Session})
		fmt.Fprintln(stdout, string(b))
		return 0
	case res.OK:
		fmt.Fprintln(stdout, res.Output)
		return 0
	case asJSON:
		b, _ := json.Marshal(printFailed{OK: false, Tried: tried, Exit: res.Exit, Error: res.Error})
		fmt.Fprintln(stdout, string(b))
	case res.NoOther:
		fmt.Fprintf(stderr, "afk: %s failed and no other model is usable: %s\n", tried, res.Error)
	default:
		fmt.Fprintf(stderr, "afk: %s failed (exit %d): %s\n", tried, res.Exit, res.Error)
	}
	return 5
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// oneWordRefused is the error for a prompt of one bare word run without
// -p (afk gateway): most likely a mistyped command. "" lets it through.
func oneWordRefused(args cli.Args) string {
	if !args.OneWord || args.Print || args.Explain || args.LaunchPlan || args.Route != "" {
		return ""
	}
	w := args.Prompt
	if !regexp.MustCompile(`^[A-Za-z0-9._/:@+=,-]+$`).MatchString(w) {
		w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return fmt.Sprintf("afk: %q is not an afk command (see afk --help). To send it as a prompt: afk -p %s, or afk -- %s", args.Prompt, w, w)
}
