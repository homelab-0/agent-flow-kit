package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
)

const hooksHelp = `Usage: afk hooks [--json]
       afk hooks add <event> -- <program> [argument...]
       afk hooks remove <n>
       afk hooks test <event>

A hook is a command of your own that AFK runs when something happens:
` + "  [[hook]]\n  on = \"run.end\"\n  run = [\"notify-send\", \"AFK\", \"{text}\"]" + `

Events: route.chosen, run.start, run.end, run.failed, needs.you,
limit.alert, conversation.switch. The event is JSON on the hook's stdin,
and an argument may hold {event} {text} {cli} {model} {pool} {task}
{mode} {where} {exit} {outcome} {duration} {dir}. A hook runs without a
shell, has 10 seconds, and never fails a run; what it prints goes to
hooks.log in AFK's state folder. Only config.toml holds hooks.

afk hooks lists them, add and remove change config.toml (the Config tab
does too), and test runs the hooks for an event now, with a test event,
and shows what each printed.
`

// isHooksCommand says whether argv is afk hooks: "hooks" alone or with one
// of its own words after it. A prompt that starts with "hooks" is a prompt.
func isHooksCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "hooks" {
		return false
	}
	if len(argv) == 1 {
		return true
	}
	switch argv[1] {
	case "--json", "list", "test", "remove":
		// A flag after one of these is a mistyped command, never a prompt:
		// taken for one, -y would start it unasked. afk hooks says what it
		// takes.
		if slices.ContainsFunc(argv[2:], isFlagOrURL) {
			return true
		}
	}
	switch argv[1] {
	case "--json", "-h", "--help", "help", "list":
		return len(argv) == 2
	case "test":
		return len(argv) == 3 && slices.Contains(config.HookEvents, argv[2])
	case "remove":
		n, err := strconv.Atoi(argv[len(argv)-1])
		return len(argv) == 3 && err == nil && n > 0
	case "add":
		// An event's name is no word of a prompt: "afk hooks add run.end
		// notify-send" without its "--" is a mistyped command, said as one.
		return len(argv) >= 3 && slices.Contains(config.HookEvents, argv[2])
	}
	return false
}

func hooksCmd(argv []string, stdout, stderr io.Writer) int {
	c := core.New()
	paths := config.PathsFor(c.Home, c.Getenv)
	sub := ""
	if len(argv) > 0 {
		sub = argv[0]
	}
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, hooksHelp)
		return 0
	case "--json", "list":
		if sub == "list" && len(argv) == 2 && argv[1] == "--json" {
			sub, argv = "--json", argv[1:]
		}
		if len(argv) != 1 {
			fmt.Fprintf(stderr, "afk hooks: unknown option %s (afk hooks --help; to send the line to a CLI as a prompt: afk -- hooks ...)\n", argv[1])
			return 2
		}
	case "test", "remove":
		if len(argv) != 2 || strings.HasPrefix(argv[1], "-") {
			fmt.Fprintf(stderr, "afk hooks %s takes one %s, nothing else (afk hooks --help; to send the line to a CLI as a prompt: afk -- hooks ...)\n", sub, map[string]string{"test": "event", "remove": "hook number"}[sub])
			return 2
		}
	}
	switch sub {
	case "add":
		if len(argv) < 4 || argv[2] != "--" {
			fmt.Fprintln(stderr, "afk hooks: add takes the event, then -- and the program: afk hooks add "+argv[1]+" -- notify-send AFK {text}")
			return 2
		}
		h := config.Hook{On: argv[1], Run: argv[3:]}
		if err := config.AddHook(paths, h); err != nil {
			fmt.Fprintln(stderr, "afk hooks:", err)
			return 1
		}
		fmt.Fprintf(stdout, "added: on %s run %s\n", h.On, config.JoinArgs(h.Run))
		return 0
	case "remove":
		n, err := strconv.Atoi(argv[1])
		if err != nil || n < 1 {
			fmt.Fprintln(stderr, "afk hooks: remove takes the hook's number, as afk hooks lists them")
			return 2
		}
		ok, err := config.RemoveHook(paths, n)
		if err != nil {
			fmt.Fprintln(stderr, "afk hooks:", err)
			return 1
		}
		if !ok {
			fmt.Fprintf(stderr, "afk hooks: there is no hook %d\n", n)
			return 1
		}
		fmt.Fprintf(stdout, "hook %d removed\n", n)
		return 0
	}
	st, err := c.LoadSettings(c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, "afk hooks:", err)
		return 1
	}
	logPath := filepath.Join(paths.State, hooks.LogFile)
	if sub == "test" {
		r := &hooks.Runner{Hooks: st.Hooks, StateDir: paths.State, Env: os.Environ()}
		dir, _ := os.Getwd()
		res := r.Test(hooks.Event{Event: argv[1], Where: "test", Dir: dir, Test: true, Text: "a test of your " + argv[1] + " hooks from afk hooks test"})
		if len(res) == 0 {
			fmt.Fprintf(stdout, "no hook is for %s\n", argv[1])
			return 0
		}
		failed := false
		for _, x := range res {
			how := "ok"
			if x.Err != "" {
				how, failed = x.Err, true
			}
			fmt.Fprintf(stdout, "%s: %s (%s)\n", config.JoinArgs(x.Argv), how, x.Took.Round(1e6))
			for _, l := range strings.Split(strings.TrimRight(x.Output, "\n"), "\n") {
				if l != "" {
					fmt.Fprintln(stdout, "    "+l)
				}
			}
		}
		if failed {
			return 1
		}
		return 0
	}
	if sub == "--json" {
		list := st.Hooks
		if list == nil {
			list = []config.Hook{}
		}
		type row struct {
			On      string   `json:"on"`
			Run     []string `json:"run"`
			Ignored string   `json:"ignored,omitempty"`
		}
		out := struct {
			Schema string `json:"schema"`
			Hooks  []row  `json:"hooks"`
			Log    string `json:"log"`
		}{"afk-hooks/1", []row{}, logPath}
		for _, h := range list {
			out.Hooks = append(out.Hooks, row{h.On, h.Run, h.Problem()})
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return 1
		}
		return 0
	}
	if len(st.Hooks) == 0 {
		fmt.Fprintln(stdout, "No hooks. Add one in the Config tab, or with afk hooks add run.end -- notify-send AFK \"{text}\"")
		return 0
	}
	for i, h := range st.Hooks {
		fmt.Fprintf(stdout, "%d  on %-19s run %s\n", i+1, h.On, config.JoinArgs(h.Run))
		if msg := h.Problem(); msg != "" {
			fmt.Fprintf(stdout, "   ignored: %s\n", msg)
		}
	}
	fmt.Fprintln(stdout, "\nlog: "+logPath)
	return 0
}
