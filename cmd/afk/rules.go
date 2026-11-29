package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

const rulesUsage = `afk rules — rules routing can't break

  afk rules [--json]
      your rules, and the ones the project you are in adds

  afk rules add <name> [--task <kinds>] [--repo <pattern>]
                       [--use <who>] [--never <who>]
      add a rule to config.toml

  afk rules set <name> [--name <new name>] [--task ...] [--repo ...]
                       [--use ...] [--never ...]
      change a rule; an empty value ("") takes that part out

  afk rules remove <name>
      take a rule out of config.toml

  afk rules test [--task <kind>] [--repo <dir>] <prompt>
      show which rules apply to a task, what each removes, and the route
      that is left. Nothing is started.

A rule has conditions and effects, each a list separated by commas.
  --task    the kinds of task it is for (coding, quick, complex, review,
            architecture, webdev, research, security); none means all
  --repo    a path pattern for the git repository the task runs in, such
            as ~/work/acme/** ; none means anywhere
  --use     only these may take the task
  --never   these may not
<who> is a CLI (claude, codex, opencode, grok, agy, pi: that CLI on its
own sign-in), a pool id (afk pools lists them), or a class: plan, free,
local, gateway, metered.

Rules only narrow routing. When they leave no route AFK says which rule
did it and starts nothing; it never sets a rule aside. A project adds its
own under route.rules in .afk/config.json, and those can only narrow too.

Examples:
  afk rules add "security work goes to Claude" --task security --use claude
  afk rules add "client code stays on paid plans" --repo "~/work/acme/**" --never free,local,gateway
`

// ruleFlags are a rule's parts as given on the command line; set says
// which were given at all.
type ruleFlags struct {
	rule config.RouteRule
	set  map[string]bool
	name string // --name: the rule's new name (set only)
	json bool
	rest []string
}

func parseRuleFlags(argv []string) (ruleFlags, error) {
	f := ruleFlags{set: map[string]bool{}}
	list := func(s string) []string {
		var out []string
		for _, x := range strings.Split(s, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
		return out
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		name, val, hasVal := strings.Cut(a, "=")
		switch name {
		case "--json":
			f.json = true
			continue
		case "--name", "--task", "--repo", "--use", "--never":
			if !hasVal {
				if i+1 >= len(argv) {
					return f, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = argv[i]
			}
			f.set[name[2:]] = true
			switch name {
			case "--name":
				f.name = strings.TrimSpace(val)
			case "--task":
				f.rule.Task = list(val)
			case "--repo":
				f.rule.Repo = strings.TrimSpace(val)
			case "--use":
				f.rule.Use = list(val)
			case "--never":
				f.rule.Never = list(val)
			}
			continue
		case "--":
			f.rest = append(f.rest, argv[i+1:]...)
			return f, nil
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			return f, fmt.Errorf("unknown option %s", a)
		}
		f.rest = append(f.rest, a)
	}
	return f, nil
}

func rulesCmd(argv []string, stdout, stderr io.Writer) int {
	return rulesRun(core.New(), argv, stdout, stderr)
}

func rulesRun(c *core.Core, argv []string, stdout, stderr io.Writer) int {
	if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help") {
		fmt.Fprint(stdout, rulesUsage)
		return 0
	}
	cmd := "list"
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		cmd, argv = argv[0], argv[1:]
	}
	f, err := parseRuleFlags(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk rules:", err)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk rules:", err)
		return 1
	}
	paths := config.PathsFor(c.Home, c.Getenv)
	switch cmd {
	case "list":
		if len(f.rest) > 0 || len(f.set) > 0 {
			fmt.Fprintln(stderr, "afk rules: list takes only --json")
			return 2
		}
		return rulesList(c, f.json, stdout, stderr)
	case "add":
		if len(f.rest) != 1 || f.set["name"] {
			fmt.Fprintln(stderr, `afk rules add: needs one name, in quotes when it has spaces (afk rules add "no free tiers here" --never free)`)
			return 2
		}
		f.rule.Name = f.rest[0]
		if !f.rule.Does() {
			fmt.Fprintln(stderr, "afk rules add: a rule needs --use or --never to do anything")
			return 2
		}
		if err := config.AddRule(paths, f.rule); err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "Added the rule %q: %s.\n", f.rule.Name, ruleSummary(f.rule))
		ruleNotes(c, f.rule, stderr)
		return 0
	case "set":
		if len(f.rest) != 1 || len(f.set) == 0 {
			fmt.Fprintln(stderr, `afk rules set: needs the rule's name and what to change (afk rules set "no free tiers here" --never free,local)`)
			return 2
		}
		vals := map[string]string{"task": strings.Join(f.rule.Task, ","), "repo": f.rule.Repo, "use": strings.Join(f.rule.Use, ","), "never": strings.Join(f.rule.Never, ","), "name": f.name}
		// One write: when any change is refused, none is made.
		var fields []config.RuleField
		for _, field := range []string{"task", "repo", "use", "never", "name"} {
			if f.set[field] {
				fields = append(fields, config.RuleField{Field: field, Value: vals[field]})
			}
		}
		name := f.rest[0]
		if err := config.SetRuleFields(paths, name, fields); err != nil {
			return fail(err)
		}
		if f.set["name"] {
			fmt.Fprintf(stdout, "Changed the rule %q, now called %q.\n", name, f.name)
		} else {
			fmt.Fprintf(stdout, "Changed the rule %q.\n", name)
		}
		ruleNotes(c, f.rule, stderr)
		return 0
	case "remove", "rm":
		if len(f.rest) != 1 || len(f.set) > 0 {
			fmt.Fprintln(stderr, "afk rules remove: needs the rule's name")
			return 2
		}
		ok, err := config.RemoveRule(paths, f.rest[0])
		if err != nil {
			return fail(err)
		}
		if !ok {
			fmt.Fprintf(stderr, "afk rules: config.toml has no rule called %q (afk rules lists them)\n", f.rest[0])
			return 1
		}
		fmt.Fprintf(stdout, "Removed the rule %q.\n", f.rest[0])
		return 0
	case "test":
		if f.set["use"] || f.set["never"] || f.set["name"] || len(f.rule.Task) > 1 {
			fmt.Fprintln(stderr, "afk rules test: takes --task <kind>, --repo <dir> and a prompt")
			return 2
		}
		return rulesTest(c, f, stdout, stderr)
	}
	fmt.Fprintf(stderr, "afk rules: unknown command %q\n%s", cmd, rulesUsage)
	return 2
}

// ruleSummary is a rule's conditions and effects on one line:
// "for security tasks, use claude".
func ruleSummary(r config.RouteRule) string {
	return ruleWhen(r.Task, r.Repo) + engine.RuleInfo{Use: r.Use, Never: r.Never}.Effect()
}

// ruleWhen is a rule's conditions as the start of a sentence ("" for a
// rule that always applies).
func ruleWhen(task []string, repo string) string {
	var parts []string
	if len(task) > 0 {
		parts = append(parts, "for "+strings.Join(task, ", ")+" tasks")
	}
	if repo != "" {
		parts = append(parts, "in "+repo)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ") + ": "
}

// knownRuleNames are the CLIs, classes and pools a rule can name here.
func knownRuleNames(c *core.Core) map[string]bool {
	// api-metered is what a CLI signed in with an API key draws on.
	known := map[string]bool{router.LocalPool: true, "opencode-free": true, "api-metered": true}
	for _, n := range core.Routable {
		known[n] = true
	}
	for _, n := range router.RuleClasses {
		known[n] = true
	}
	if cat, err := router.LoadCatalog(c.Home, c.Getenv); err == nil {
		for id := range cat.Pools {
			known[id] = true
		}
	}
	return known
}

// ruleNotes says when a rule names something AFK doesn't know: such a
// name matches no route, which for use means the rule leaves nothing.
func ruleNotes(c *core.Core, r config.RouteRule, stderr io.Writer) {
	known := knownRuleNames(c)
	var odd []string
	for _, t := range append(append([]string(nil), r.Use...), r.Never...) {
		if !known[t] {
			odd = append(odd, t)
		}
	}
	if len(odd) > 0 {
		sort.Strings(odd)
		fmt.Fprintf(stderr, "afk: note: %s is not a CLI, a class or a pool AFK knows here, so it matches no route (afk pools lists the pools)\n", strings.Join(odd, ", "))
	}
}

func rulesList(c *core.Core, asJSON bool, stdout, stderr io.Writer) int {
	st, err := c.LoadSettings(c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, "afk rules:", err)
		return 1
	}
	for _, w := range st.Warnings {
		fmt.Fprintln(stderr, "afk: warning:", w)
	}
	if asJSON {
		rules := st.Rules
		if rules == nil {
			rules = []config.Rule{}
		}
		return printJSON(stdout, stderr, map[string]any{"rules": rules})
	}
	if len(st.Rules) == 0 {
		fmt.Fprintln(stdout, `No rules yet. Add one with: afk rules add "<name>" --use <who> or --never <who> (afk rules --help)`)
		return 0
	}
	fmt.Fprint(stdout, rulesText(st.Rules))
	for _, ru := range st.Rules {
		ruleNotes(c, ru.RouteRule, stderr)
	}
	return 0
}

// rulesText lists the rules for people: yours, then the project's.
func rulesText(rules []config.Rule) string {
	var b strings.Builder
	from := ""
	for _, ru := range rules {
		where := ""
		switch {
		case ru.Project:
			where = "From this project (.afk/config.json):"
		case ru.Pack != "":
			where = "From the " + ru.Pack + " pack (afk pack show " + ru.Pack + "):"
		}
		if where != from {
			from = where
			b.WriteString(where + "\n")
		}
		fmt.Fprintf(&b, "%s\n    %s\n", ru.Name, ruleSummary(ru.RouteRule))
	}
	return b.String()
}

// rulesTest shows what the rules do to one task, and the route left.
func rulesTest(c *core.Core, f ruleFlags, stdout, stderr io.Writer) int {
	flags := engine.RouteFlags{Repo: f.rule.Repo}
	if len(f.rule.Task) == 1 {
		flags.Task = f.rule.Task[0]
	}
	prompt := strings.Join(f.rest, " ")
	if prompt == "" && flags.Task == "" {
		fmt.Fprintln(stderr, `afk rules test: needs a prompt or --task (afk rules test "audit the login flow")`)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ex, err := c.Explain(ctx, flags, prompt)
	if err != nil {
		// With no route left the error names the rule that did it.
		fmt.Fprintln(stderr, "afk:", err)
		return core.ExitCode(err)
	}
	if f.json {
		return printJSON(stdout, stderr, map[string]any{"task": ex.Task, "task_guessed": ex.TaskGuessed, "rules": ex.Rules, "choice": ex.Choice})
	}
	fmt.Fprint(stdout, rulesTestText(ex))
	return 0
}

func rulesTestText(ex *engine.Explain) string {
	var b strings.Builder
	guessed := ""
	if ex.TaskGuessed {
		guessed = " (guessed from the prompt)"
	}
	fmt.Fprintf(&b, "task: %s%s\n", ex.Task, guessed)
	if len(ex.Rules) == 0 {
		b.WriteString("no rules\n")
	}
	for _, ru := range ex.Rules {
		if ru.Applies {
			fmt.Fprintf(&b, "applies: %s\n", ruleLine(ru))
			continue
		}
		why := strings.TrimSuffix(ruleWhen(ru.Task, ru.Repo), ": ")
		if why == "" {
			why = "it does nothing yet"
		} else {
			why = "it is " + why
		}
		fmt.Fprintf(&b, "doesn't apply: %q (%s)\n", ru.Name, why)
	}
	r := ex.Choice
	effort := r.Effort
	if effort == "" {
		effort = "default"
	}
	fmt.Fprintf(&b, "route: %s / %s [effort %s]\n", r.Harness, r.Model, effort)
	return b.String()
}
