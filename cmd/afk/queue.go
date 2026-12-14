package main

import (
	"fmt"
	"io"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
)

const queueUsage = `afk queue — hold a task until a plan has room for it

  afk queue add [options] [--when now|reset] [--] "<prompt>"
  afk queue slots [--json]    active shared plan attempts and their AFK owners
  afk queue release <id> --confirmed-stopped
                              clear a dead owner's slot after checking the CLI
  afk queue [list] [--json]   the runs still waiting to start, and why

afk queue add takes afk bg's options (afk bg --help), and:
  --when now     start as soon as a plan has room (the default)
  --when reset   wait for a plan's window that is about to reset with
                 quota unused, and run there

A queued task is a background run like any other: afk bg show, stop and
remove work on it, and it runs in a worktree of its own.

Every background run (afk bg, afk queue) keeps to limits for each plan, set in
config.toml or the Config tab (0 turns one off):

  limits.plan.shared      also cap all headless AFK starts on this host (default off)
  limits.plan.concurrent  how many run on one plan at once (default 1);
                          with shared on, every headless start counts
  limits.plan.per_hour    how many start on one plan in an hour (default 30);
                          with shared on, every headless start counts
  limits.plan.reserve     the share of each window left for you, in
                          percent (default 30)

A plan with no room is left out of a run's route; when every route is
left out, the run waits and says why. The reserve is checked against the
figure the plan's own CLI reported: a plan with no reported figure keeps
only the other two limits. "About to reset" is alerts.unused_within before
a reset the CLI reported (for a named window, at most its last quarter).
A run that has started stays on its plan: a retry never moves it to
another plan.
`

func queueCmd(argv []string, stdout, stderr io.Writer) int {
	sub := "list"
	if len(argv) > 0 {
		sub, argv = argv[0], argv[1:]
	}
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, queueUsage)
		return 0
	case "list", "ls", "--json":
		if sub == "--json" {
			argv = append([]string{"--json"}, argv...)
		}
		return queueListCmd(argv, stdout, stderr)
	case "slots", "release":
		return queueSlots(sub, argv, stdout, stderr)
	case "add":
	default:
		fmt.Fprintf(stderr, "afk queue: unknown command %q (afk queue --help)\n", sub)
		return 2
	}
	j, err := parseBG(argv, true)
	if err != nil {
		fmt.Fprintln(stderr, "afk queue add:", err)
		return 2
	}
	if j.Prompt == "" {
		fmt.Fprintln(stderr, "afk queue add: needs a prompt (afk queue --help)")
		return 2
	}
	j, code := startBG("afk queue add", j, stderr)
	if code != 0 {
		return code
	}
	if j.When == "reset" {
		fmt.Fprintf(stdout, "%s is queued until a plan's window is about to reset with quota unused.\n", j.ID)
	} else {
		fmt.Fprintf(stdout, "%s is queued; it starts when a plan has room for it.\n", j.ID)
	}
	fmt.Fprintf(stdout, "afk queue shows what is waiting and why; afk bg show %s shows how it went.\n", j.ID)
	return 0
}

func queueListCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "afk queue list: unknown argument %q\n", a)
			return 2
		}
	}
	dir := bgDir()
	all, err := bg.List(dir)
	if err != nil {
		fmt.Fprintln(stderr, "afk queue:", err)
		return 1
	}
	wakeSupervisor(dir, all, stderr)
	jobs := []bg.Job{}
	for _, j := range all {
		if j = bg.Shown(dir, j); j.Status == bg.Queued {
			j.Answer = ""
			jobs = append(jobs, j)
		}
	}
	if asJSON {
		return printJSON(stdout, stderr, map[string]any{"schema": "afk-queue/1", "runs": jobs})
	}
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "Nothing is waiting. afk queue add \"<prompt>\" queues a task.")
		return 0
	}
	for _, j := range jobs {
		when := "when a plan has room"
		if j.When == "reset" {
			when = "at a reset"
		}
		fmt.Fprintf(stdout, "%s  %s  %s\n", j.ID, when, oneLine(j.Prompt, 60))
		switch {
		case j.Waiting != "":
			fmt.Fprintf(stdout, "  waiting: %s\n", j.Waiting)
		default:
			fmt.Fprintln(stdout, "  about to start")
		}
	}
	return 0
}

func queueSlots(sub string, argv []string, stdout, stderr io.Writer) int {
	env := configEnv()
	dir := config.PathsFor(env.Home, env.Getenv).State
	if sub == "release" {
		if len(argv) != 2 || argv[1] != "--confirmed-stopped" {
			fmt.Fprintln(stderr, "afk queue release <id> --confirmed-stopped requires checking that the CLI stopped first")
			return 2
		}
		if err := bg.ReleaseStopped(dir, argv[0], processAlive); err != nil {
			fmt.Fprintln(stderr, "afk queue release:", err)
			return 1
		}
		fmt.Fprintln(stdout, "Released the slot. The hourly start still counts.")
		return 0
	}
	if len(argv) > 1 || len(argv) == 1 && argv[0] != "--json" {
		fmt.Fprintln(stderr, "usage: afk queue slots [--json]")
		return 2
	}
	active, err := bg.ActiveSlots(dir)
	if err != nil {
		fmt.Fprintln(stderr, "afk queue slots:", err)
		return 1
	}
	if len(argv) > 0 {
		return printJSON(stdout, stderr, map[string]any{"schema": "afk-plan-slots/1", "slots": active})
	}
	if len(active) == 0 {
		fmt.Fprintln(stdout, "No active shared plan attempts.")
	}
	for _, a := range active {
		status := "running"
		if !bg.OwnerAlive(a, processAlive) {
			status = "owner gone, verify CLI stopped"
		}
		fmt.Fprintf(stdout, "%s  %s  %s  PID %d  %s\n", a.ID, a.Pool, a.At.Format(time.RFC3339), a.PID, status)
	}
	return 0
}
