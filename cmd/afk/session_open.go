package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// canOpen says why the last run's session can't be reopened in its CLI,
// or "" when it can.
func (r *ranHere) canOpen() string {
	if r == nil {
		return "nothing to open yet: run a task first"
	}
	name := r.route.Harness
	a, ok := harness.Lookup(name)
	switch {
	case !ok:
		return "nothing to open: the last run has no CLI"
	case r.route.IsGateway() || r.route.IsLocal():
		return "a gateway or local run can't be reopened from AFK yet"
	case r.rec.Session == "":
		return name + " didn't report a session id for the last run, so AFK can't reopen it"
	case a.Manifest.ResumeArgv(r.rec.Session) == nil:
		return "AFK doesn't know how to reopen a " + name + " session"
	}
	return ""
}

// openSession gives the terminal to the CLI of the last run, reopened on
// that run's session, and takes it back when the CLI exits. It returns
// the CLI's exit code.
func openSession(eng tui.Backend, he harness.Env, r *ranHere, theme tui.Theme) int {
	return openIn(eng, he, r.route, r.rec.Session, r.rec.Dir, "", theme)
}

// openIn gives the terminal to the CLI of route, reopened on its session
// sess in the folder dir (the one it ran in, where the CLI keeps it; ""
// for the folder AFK runs in), and takes it back when the CLI exits. The
// CLI runs with the environment a normal launch of that route gets. It
// returns the CLI's exit code.
//
// A run's worktree goes once its changes are applied or discarded (or at
// once, when it changed nothing). The CLI then opens it from fallback (the
// checkout the run started from), or the folder AFK runs in: Claude Code
// and Codex find a session by its id from any folder (checked on Claude
// Code 2.1.334 and Codex 0.173.0).
func openIn(eng tui.Backend, he harness.Env, route engine.Route, sess, dir, fallback string, theme tui.Theme) int {
	a, ok := harness.Lookup(route.Harness)
	if !ok || a.Manifest.ResumeArgv(sess) == nil {
		fmt.Fprintln(os.Stderr, "afk: AFK doesn't know how to reopen a", route.Harness, "session")
		return 4
	}
	bin := harness.Locate(he, a)
	if bin == "" {
		fmt.Fprintln(os.Stderr, "afk:", route.Harness, "is not installed any more")
		return 127
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	plan, err := eng.LaunchPlan(ctx, route, "interactive", "", nil, "")
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "afk: not opening", route.Harness+":", err)
		return 4
	}
	env, err := launch.BuildEnv(os.Environ(), plan.EnvSet, plan.EnvFrom, plan.EnvUnset)
	if err == nil {
		env, err = launch.ResolveRefs(context.Background(), env, plan.EnvRef, homeDir())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "afk: not opening", route.Harness+":", err)
		return 4
	}
	cwd := dir
	if cwd == "" {
		cwd = plan.Cwd
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		gone := cwd
		cwd = fallback
		if fi, err := os.Stat(cwd); cwd == "" || err != nil || !fi.IsDir() {
			cwd, _ = os.Getwd()
		}
		lipgloss.Println(theme.NoteText("the folder it ran in is gone (" + gone + "): a run's worktree goes once its changes are applied or discarded, so " + route.Harness + " opens it from " + cwd))
	}
	lipgloss.Println(theme.NoteText("opening " + route.Harness + " session " + sess + " · exit the CLI to come back"))
	lipgloss.Println(theme.SessionRuleText(route))
	release, lerr := core.New().In(cwd).LeaseLocal(context.Background(), route, func(s string) { fmt.Fprintln(os.Stderr, s) })
	if lerr != nil {
		fmt.Fprintln(os.Stderr, "afk: not opening", route.Harness+":", lerr)
		return 4
	}
	defer release()
	spec := launch.Spec{Argv: append([]string{bin}, a.Manifest.ResumeArgv(sess)...), Env: env, Dir: cwd, TTY: os.Stdin}
	saved, _ := term.GetState(os.Stdin.Fd())
	res, runErr := launch.Run(spec)
	spec.Env, env = nil, nil
	if saved != nil {
		_ = term.Restore(os.Stdin.Fd(), saved)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "afk:", runErr)
		return 127
	}
	lipgloss.Println(theme.EndRuleText())
	lipgloss.Println()
	return res.ExitCode
}

// homeDir is the home folder a file:~/ key reference is read from.
func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}
