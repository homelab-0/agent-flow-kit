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
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/sessions"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const sessionsUsage = `afk sessions — the CLI sessions AFK started, to open again

  afk sessions [--all] [--json]   the sessions, the most recent first (20 without --all)
  afk attach <session>            open one in its CLI's own screen

A session is one a CLI named: turns run in AFK, background runs and race
sides. <session> is its number in the list, its id, the id of any of its
runs, or the CLI's own session id (or the start of it).

afk attach opens the session in the folder it ran in, as /open does in
AFK: exit the CLI to come back. A background run still queued or running
is waited for first, and opened when it ends; ctrl+c stops waiting and
leaves the run going.
`

// loadSessions is the list of sessions, from the run records and the
// background jobs.
func loadSessions() ([]sessions.Session, error) {
	dir, err := runrec.Dir()
	if err != nil {
		return nil, err
	}
	recs := runrec.LoadAll(dir, time.Time{})
	bd := bgDir()
	jobs, _ := bg.List(bd)
	for i, j := range jobs {
		// A run whose supervisor is gone is shown as failed, as afk bg
		// list shows it, never as running for ever.
		jobs[i] = bg.Shown(bd, j)
	}
	return sessions.Build(recs, jobs), nil
}

// sessionContext is a record's context as the meter reads it.
func sessionContext(c *runrec.Context) *session.Context {
	if c == nil {
		return nil
	}
	out := &session.Context{Used: c.Used, Source: c.Source}
	if c.Window != nil {
		out.Window = *c.Window
	}
	return out
}

// sessionRows are the list as lines of text, numbered from 1.
func sessionRows(list []sessions.Session, now time.Time, home string) []string {
	var out []string
	out = append(out, fmt.Sprintf("  %-3s %-8s %-24s %-8s %-5s %-5s %-18s %s", "#", "ID", "CLI / MODEL", "STATE", "LAST", "TURNS", "CONTEXT", "FOLDER"))
	for i, s := range list {
		label := s.CLI
		if s.Route.Model != "" {
			label += " / " + s.Route.Model
		}
		if r := []rune(label); len(r) > 24 {
			label = string(r[:23]) + "…"
		}
		ctx := "unknown"
		if s.Context != nil {
			c := sessionContext(s.Context)
			if p, ok := c.Percent(); ok {
				ctx = fmt.Sprintf("%d%% of %s", p, tui.TokenText(c.Window))
			} else {
				ctx = tui.TokenText(c.Used) + " used"
			}
		}
		if s.Context == nil && s.State != sessions.Idle {
			ctx = "–"
		}
		dir := s.Dir
		if home != "" && (dir == home || strings.HasPrefix(dir, home+string(filepath.Separator))) {
			dir = "~" + dir[len(home):]
		}
		if dir == "" {
			dir = "–"
		}
		line := fmt.Sprintf("  %-3d %-8s %-24s %-8s %-5s %-5d %-18s %s", i+1, s.ID, label, s.State, sessions.Age(s.Last, now), s.Turns, ctx, dir)
		if s.Link > 1 {
			line += fmt.Sprintf("  (fresh session %d, from %s)", s.Link, s.RolledFrom)
		}
		if s.Prompt != "" {
			line += "  · " + s.Prompt
		}
		out = append(out, line)
	}
	return out
}

func sessionsCmd(argv []string, stdout, stderr io.Writer) int {
	all, asJSON := false, false
	for _, a := range argv {
		switch a {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, sessionsUsage)
			return 0
		case "--all":
			all = true
		case "--json":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "afk sessions: unknown argument %q (afk sessions --help)\n", a)
			return 2
		}
	}
	list, err := loadSessions()
	if err != nil {
		fmt.Fprintln(stderr, "afk sessions:", err)
		return 1
	}
	if !all && len(list) > 20 {
		list = list[:20]
	}
	if asJSON {
		if list == nil {
			list = []sessions.Session{}
		}
		return printJSON(stdout, stderr, map[string]any{"schema": "afk-sessions/1", "sessions": list})
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No sessions yet: a task run in AFK, a background run or a race starts one.")
		return 0
	}
	home, _ := os.UserHomeDir()
	for _, l := range sessionRows(list, time.Now(), home) {
		fmt.Fprintln(stdout, l)
	}
	fmt.Fprintln(stdout, "\nafk attach <#> opens one in its CLI's own screen.")
	return 0
}

// canAttach says why a session can't be opened in its CLI's screen, ""
// when it can.
func canAttach(s sessions.Session) string {
	a, ok := harness.Lookup(s.CLI)
	switch {
	case !ok:
		return "AFK doesn't know the CLI " + s.CLI
	case s.Route.IsGateway() || s.Route.IsLocal():
		return "a gateway or local session can't be reopened from AFK yet"
	case s.Session == "":
		return s.CLI + " named no session for " + s.ID + ", so AFK can't reopen it"
	case a.Manifest.ResumeArgv(s.Session) == nil:
		return "AFK doesn't know how to reopen a " + s.CLI + " session"
	}
	return ""
}

func attachCmd(argv []string, stdout, stderr io.Writer) int {
	var which string
	for _, a := range argv {
		switch {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(stdout, sessionsUsage)
			return 0
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk attach: unknown option %q (afk attach --help)\n", a)
			return 2
		case which != "":
			fmt.Fprintln(stderr, "afk attach: one session at a time (afk attach <session>)")
			return 2
		default:
			which = a
		}
	}
	if which == "" {
		fmt.Fprintln(stderr, "afk attach: which session? afk sessions lists them")
		return 2
	}
	list, err := loadSessions()
	if err != nil {
		fmt.Fprintln(stderr, "afk attach:", err)
		return 1
	}
	s, err := sessions.Find(list, which)
	if err != nil {
		fmt.Fprintf(stderr, "afk attach: %s: %v (afk sessions lists them)\n", which, err)
		return 1
	}
	if s.State == sessions.Idle {
		if why := canAttach(s); why != "" {
			fmt.Fprintln(stderr, "afk attach:", why)
			return 1
		}
	}
	if !term.IsTerminal(os.Stdin.Fd()) {
		fmt.Fprintln(stderr, "afk attach: needs a terminal to hand to", s.CLI)
		return 2
	}
	if s.State == sessions.Queued || s.State == sessions.Running {
		run := s.Runs[len(s.Runs)-1]
		if code := waitForRun(run, stdout, stderr); code != 0 {
			return code
		}
		if list, err = loadSessions(); err == nil {
			s, err = sessions.Find(list, run)
		}
		if err != nil || s.Session == "" {
			fmt.Fprintf(stderr, "afk attach: %s ended without a session to open (afk bg show %s says how it went)\n", run, run)
			return 1
		}
	}
	if why := canAttach(s); why != "" {
		fmt.Fprintln(stderr, "afk attach:", why)
		return 1
	}
	c := core.New()
	dark := lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	return openIn(c, c.Harness, s.Route, s.Session, s.Dir, s.Repo, tui.NewTheme(dark))
}

// waitForRun waits for a background run to end. ctrl+c stops waiting and
// leaves the run going (exit 130).
func waitForRun(id string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir := bgDir()
	said := ""
	if j, err := bg.Load(dir, id); err == nil {
		// A queued run needs a supervisor to start it.
		wakeSupervisor(dir, []bg.Job{j}, stderr)
	}
	for {
		j, err := bg.Load(dir, id)
		if err != nil {
			fmt.Fprintln(stderr, "afk attach:", err)
			return 1
		}
		j = bg.Shown(dir, j)
		if j.Status.Ended() {
			fmt.Fprintf(stdout, "%s %s\n", id, j.Status)
			return 0
		}
		if now := string(j.Status); now != said {
			said = now
			fmt.Fprintf(stdout, "%s is %s; AFK opens its session when it ends (ctrl+c stops waiting, the run keeps going)\n", id, now)
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(stdout, "stopped waiting; "+id+" keeps going (afk attach "+id+" again later)")
			return 130
		case <-time.After(2 * time.Second):
		}
	}
}

// errNoSessions is what /open <n> says before any list was shown.
var errNoSessions = errors.New("no such number in the list /sessions showed: type /sessions, then /open <#>")

// printSessions prints the list into the transcript, for /sessions, and
// returns the composer's notice and the list as shown: /open <#> goes by
// its numbers, whatever has run since.
func printSessions() (string, []sessions.Session) {
	list, err := loadSessions()
	if err != nil {
		return "no sessions: " + err.Error(), nil
	}
	if len(list) == 0 {
		return "no sessions yet: a task run here, a background run or a race starts one", nil
	}
	if len(list) > 20 {
		list = list[:20]
	}
	home, _ := os.UserHomeDir()
	fmt.Println()
	for _, l := range sessionRows(list, time.Now(), home) {
		fmt.Println(l)
	}
	fmt.Println()
	return "/open <#> opens one in its CLI's own screen; exit the CLI to come back here", list
}

// sessionToOpen is the session /open <session> names, or why it can't be
// opened from here.
// A number is one in shown, the list /sessions last printed; an id is
// looked up afresh.
func sessionToOpen(which string, shown []sessions.Session) (sessions.Session, string) {
	list, err := loadSessions()
	if err != nil {
		return sessions.Session{}, "can't list the sessions: " + err.Error()
	}
	if n, err := strconv.Atoi(which); err == nil && len(which) < 4 {
		if n < 1 || n > len(shown) {
			return sessions.Session{}, errNoSessions.Error()
		}
		// The row you saw, as it is now.
		which = shown[n-1].ID
	}
	s, err := sessions.Find(list, which)
	if err != nil {
		return sessions.Session{}, which + ": " + err.Error() + " (/sessions shows them)"
	}
	if s.State == sessions.Queued || s.State == sessions.Running {
		return sessions.Session{}, s.ID + " is still " + s.State + ": afk attach " + s.ID + " in another terminal opens it when it ends"
	}
	if why := canAttach(s); why != "" {
		return sessions.Session{}, why
	}
	return s, ""
}

// sessionRow is a row of the list, for code where "sessions" is a count.
type sessionRow = sessions.Session
