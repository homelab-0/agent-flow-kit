package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

const adviseUsage = `afk advise — which of a CLI's own models a sub-agent should use

  afk advise --cli <cli> [--task <kind>] [--prefer <mode>] [--repo <dir>]
             [--json] <what the sub-agent will do>

Answers for the CLI you are working in, from AFK's benchmarks and that
CLI's plan usage as it reports it. Only that CLI's own models on its own
sign-in are considered, kept to the ones its sub-agents can be put on.
Nothing runs and no plan is spent.

  --cli <cli>       the CLI the sub-agent runs in (claude, codex, ...)
  --task <kind>     coding, quick, complex, review, architecture, webdev,
                    research, security; guessed from the text without it
  --prefer <mode>   balanced (default), cheap or best
  --repo <dir>      the project whose route rules and settings apply
  --json            afk-advice/1

The same answer is the pick_model tool of afk mcp serve, which a CLI's
model can call itself before it starts a sub-agent.
`

type adviseFlags struct {
	cli, task, prefer, repo string
	json, help              bool
	rest                    []string
}

// adviseFlagNames are the options that make "advise" the command and
// not the first word of a prompt: afk advise's own, and the routing
// options someone asking for advice is likely to type instead of --cli.
// A mistyped advice is then a usage error, never a run that starts a CLI
// and spends a plan.
var adviseFlagNames = []string{"--cli", "--task", "--prefer", "--repo", "--json",
	"--harness", "--model", "-p", "--print", "--effort", "--mode", "--yolo", "-y", "--pass",
	"--prompt", "--explain", "--dry-run", "--launch-plan"}

// isAdviseCommand says argv is afk advise rather than a prompt that
// starts with the word "advise": it is when -h or --help comes right
// after it, or one of adviseFlagNames comes before any "--".
func isAdviseCommand(argv []string) bool {
	if len(argv) < 2 || argv[0] != "advise" {
		return false
	}
	if argv[1] == "-h" || argv[1] == "--help" {
		return true
	}
	for _, a := range argv[1:] {
		if a == "--" {
			return false
		}
		name, _, _ := strings.Cut(a, "=")
		for _, f := range adviseFlagNames {
			if name == f {
				return true
			}
		}
	}
	return false
}

func parseAdvise(argv []string) (adviseFlags, error) {
	var f adviseFlags
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, val, hasVal := strings.Cut(a, "=")
		value := func() (string, error) {
			if hasVal {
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
		case "-h", "--help":
			f.help = true
		case "--json":
			f.json = true
		case "--cli":
			f.cli, err = value()
		case "--task":
			f.task, err = value()
		case "--prefer":
			f.prefer, err = value()
		case "--repo":
			f.repo, err = value()
		case "--harness", "--model", "-p", "--print", "--effort", "--mode", "--yolo", "-y", "--pass",
			"--prompt", "--explain", "--dry-run", "--launch-plan":
			return f, fmt.Errorf("%s is not an afk advise option: name the CLI with --cli (afk advise --cli claude \"...\"); afk advise never runs anything. For a prompt that starts with \"advise\", put the options first: afk -p advise ...", name)
		case "--":
			f.rest = append(f.rest, argv[i+1:]...)
			return f, nil
		default:
			if strings.HasPrefix(a, "-") {
				return f, fmt.Errorf("unknown option %s", a)
			}
			f.rest = append(f.rest, a)
		}
		if err != nil {
			return f, err
		}
	}
	return f, nil
}

func adviseCmd(argv []string, stdout, stderr io.Writer) int {
	f, err := parseAdvise(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk advise:", err)
		return 2
	}
	if f.help {
		fmt.Fprint(stdout, adviseUsage)
		return 0
	}
	prompt := strings.TrimSpace(strings.Join(f.rest, " "))
	if f.cli == "" || (prompt == "" && f.task == "") {
		fmt.Fprintln(stderr, `afk advise: needs --cli and what the sub-agent will do (afk advise --cli claude "review the auth module")`)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	a, err := core.New().Advise(ctx, engine.RouteFlags{Harness: f.cli, Task: f.task, Prefer: f.prefer, Repo: f.repo}, prompt)
	if err != nil {
		fmt.Fprintln(stderr, "afk advise:", err)
		return core.ExitCode(err)
	}
	if f.json {
		return printJSON(stdout, stderr, a)
	}
	fmt.Fprint(stdout, adviceText(a))
	return 0
}

// adviceText is the advice in words: the name to give, why, the plan it
// draws on, where the name goes, and what cheap or best would pick.
func adviceText(a *engine.Advice) string {
	var b strings.Builder
	effort := a.Effort
	if effort == "" {
		effort = "default"
	}
	fmt.Fprintf(&b, "%s sub-agent: %s", a.CLI, a.SubagentModel)
	if a.SubagentModel != a.Model {
		fmt.Fprintf(&b, " (%s)", a.Model)
	}
	fmt.Fprintf(&b, ", effort %s\n", effort)
	guessed := ""
	if a.TaskGuessed {
		guessed = " (guessed from the text)"
	}
	fmt.Fprintf(&b, "task: %s%s  prefer: %s\n", a.Task, guessed, a.Prefer)
	r := a.Route
	if r.Reason != "" {
		fmt.Fprintf(&b, "why: %s\n", r.Reason)
	}
	if r.EntitlementPool != "" {
		left := "usage unknown"
		if r.PoolHeadroomPct != nil {
			left = num(r.PoolHeadroomPct) + "% left"
		}
		state := r.PoolState
		if state == "" {
			state = "state unknown"
		}
		fmt.Fprintf(&b, "plan: %s, %s, %s\n", r.EntitlementPool, left, state)
	}
	// A sub-agent on this route is billed beyond the plan: say so
	// plainly, not only as a cost class inside the reason.
	if r.ExtraUsage || r.PoolQuotaSource == router.SourceAPIKey || r.CostClass == router.MeteredPool {
		note := r.PoolUsageNote
		if note == "" {
			note = "this route is billed per token, beyond the plan"
		}
		fmt.Fprintf(&b, "billed: %s\n", note)
	}
	for _, alt := range a.Alternatives {
		fmt.Fprintf(&b, "with --prefer %s: %s\n", alt.Prefer, alt.SubagentModel)
	}
	if a.Note != "" {
		fmt.Fprintf(&b, "%s\n", a.Note)
	}
	return b.String()
}
