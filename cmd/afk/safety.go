package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/safety"
)

const safetyHelp = `Usage: afk safety [--days <n>] [--json]

Shows, for each subscription plan, how it was used through AFK and what
can reach it besides you, from AFK's own run records, its API keys and
where afk serve listens. The first three are patterns of use vendors
are known to look at; the last two are what AFK itself exposes:

  sessions at once     the most runs on the plan at the same moment
  hours with traffic   the most hours of one day with runs, and the most
                       hours in a row
  unattended runs      background runs and calls through AFK's keys
  keys                 which AFK keys can run the plan, and their limits
  network address      whether afk serve can be reached from other
                       machines while a key can run the plan

Each line reads "fine" or "worth a look", never "safe", or "nothing to
go on" where AFK can't tell. No vendor publishes the thresholds it acts
on, so the lines between "fine" and "worth a look" are AFK's own, and
the report prints them. Each plan links its vendor's own policy page:
that page, not AFK, says what the plan may be used for.

AFK counts only the runs it recorded. One-shot runs (afk -p) and anything
you start in a CLI outside AFK aren't in it. Nothing runs, nothing is
sent anywhere, and none of your settings, keys or run records change.

  --days <n>  look at the last n days of runs (default 30)
  --json      the report as afk-safety/1
`

type safetyDeps struct {
	now    func() time.Time
	loc    *time.Location
	gather func(since time.Time) (safety.Inputs, []string)
}

func safetyCmd(argv []string, stdout, stderr io.Writer) int {
	return runSafety(safetyDeps{now: time.Now, loc: time.Local, gather: gatherSafety}, argv, stdout, stderr)
}

func runSafety(d safetyDeps, argv []string, stdout, stderr io.Writer) int {
	asJSON, days := false, 30
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "-h" || a == "--help" || a == "help" && i == 0:
			fmt.Fprint(stdout, safetyHelp)
			return 0
		case a == "--json":
			asJSON = true
		case a == "--days" || strings.HasPrefix(a, "--days="):
			_, val, has := strings.Cut(a, "=")
			if !has {
				if i+1 >= len(argv) {
					fmt.Fprintln(stderr, "afk safety: --days needs a value")
					return 2
				}
				i++
				val = argv[i]
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 3650 {
				fmt.Fprintln(stderr, "afk safety: --days takes a number of days from 1 to 3650")
				return 2
			}
			days = n
		default:
			fmt.Fprintf(stderr, "afk safety: unknown argument %q\n\n%s", a, safetyHelp)
			return 2
		}
	}
	now := d.now()
	in, problems := d.gather(now.AddDate(0, 0, -days))
	in.Now, in.Days, in.Loc = now, days, d.loc
	r := safety.Build(in, safety.DefaultLines)
	r.Problems = append(r.Problems, problems...)
	out := renderSafety(r)
	if asJSON {
		b, err := json.Marshal(r)
		if err != nil {
			fmt.Fprintln(stderr, "afk safety: can't write the report as JSON:", err)
			return 1
		}
		out = string(b) + "\n"
	}
	// A script that reads the report must not take half of one for it.
	if _, err := io.WriteString(stdout, out); err != nil {
		fmt.Fprintln(stderr, "afk safety: can't write the report:", err)
		return 1
	}
	return 0
}

func renderSafety(r safety.Report) string {
	var b strings.Builder
	day := "days"
	if r.Days == 1 {
		day = "day"
	}
	fmt.Fprintf(&b, "Account safety: AFK's own runs over the last %d %s\n", r.Days, day)
	if len(r.Plans) == 0 {
		b.WriteString("\nNo CLI with a subscription plan of its own is installed, and AFK recorded no runs on one.\n")
	}
	for _, p := range r.Plans {
		name := p.Display
		if name == "" {
			name = orUnknown(p.CLI)
		}
		runs := "no runs"
		if p.Runs == 1 {
			runs = "1 run"
		} else if p.Runs > 1 {
			runs = fmt.Sprintf("%d runs", p.Runs)
		}
		if p.Incomplete {
			// Not "no runs": only none that AFK could read.
			runs += " AFK could read"
		}
		fmt.Fprintf(&b, "\n%s (%s), %s\n", name, p.Pool, runs)
		switch {
		case p.Policy == "":
			b.WriteString("  policy: AFK has no link to this plan's policy page\n")
		case p.PolicyChecked == "":
			fmt.Fprintf(&b, "  policy: %s\n", p.Policy)
		default:
			fmt.Fprintf(&b, "  policy: %s (link checked %s)\n", p.Policy, p.PolicyChecked)
		}
		for _, l := range p.Lines {
			fmt.Fprintf(&b, "  %-18s  %-16s  %s\n", l.Title, l.Verdict, l.What)
			for _, e := range l.Evidence {
				fmt.Fprintf(&b, "  %-18s  %-16s    %s\n", "", "", e)
			}
		}
	}
	t := r.Thresholds
	fmt.Fprintf(&b, "\n\"worth a look\" is over one of AFK's own lines: more than %d sessions at once, traffic in more\nthan %d hours of one day or in a row, more than %d unattended runs in a day, a key with a limit\nturned off, or a key that other machines can reach. No vendor publishes the thresholds it acts\non, so \"fine\" means at or under AFK's lines and nothing more. \"nothing to go on\" means AFK can't tell.\n", t.AtOnce, t.Hours, t.UnattendedDay)
	if len(r.Unseen) > 0 {
		b.WriteString("\nWhat this can't see:\n")
	}
	for _, u := range r.Unseen {
		fmt.Fprintf(&b, "  %s\n", u)
	}
	for _, p := range r.Problems {
		fmt.Fprintf(&b, "! %s\n", p)
	}
	return b.String()
}

// gatherSafety reads what the report rests on from this machine: the
// plans' CLIs, AFK's run records since the given time, its API keys and
// where afk serve listens.
func gatherSafety(since time.Time) (safety.Inputs, []string) {
	var in safety.Inputs
	var problems []string
	c := core.New()
	st, err := c.LoadSettings("")
	if err != nil {
		// What the settings would have said is not known: the lines
		// that rest on them say so, rather than read as the defaults.
		in.SettingsErr = err.Error()
	}
	in.PlanRuns, in.Listen = st.ServePlanRuns, st.ServeListen
	if in.Listen == "" {
		in.Listen = config.DefaultServeListen
	}
	paths := config.PathsFor(c.Home, os.Getenv)
	in.Running, in.RunningErr = runningServe(paths)
	store := &apikey.Store{Path: apikey.PathFor(paths.State, os.Getenv)}
	if in.Keys, err = store.List(); err != nil {
		in.KeysErr = err.Error()
	}
	installed := map[string]bool{}
	for _, h := range harness.Discover(context.Background(), harness.HostEnv(), harness.Options{SkipVersion: true}).Installed() {
		installed[h.Name] = true
	}
	for _, pool := range router.PlanPools() {
		p := safety.Plan{Pool: pool, CLI: router.PlanCLI(pool)}
		p.Installed = installed[p.CLI] && !st.Disabled[p.CLI]
		if m, ok := harness.ManifestFor(p.CLI); ok {
			p.Display, p.Vendor, p.Policy, p.PolicyChecked, p.Answers = m.Display, m.Vendor, m.PolicyURL, m.PolicyChecked, m.CanAnswer(true)
		}
		in.Plans = append(in.Plans, p)
	}
	if dir, err := runrec.Dir(); err == nil {
		// A run is filed when it ends, so one that began before the
		// window and ended in it is among these.
		if in.Runs, in.RunsSkipped, err = runrec.LoadAllCounted(dir, since); err != nil {
			in.RunsErr = err.Error()
		}
	} else {
		in.RunsErr = err.Error()
	}
	return in, problems
}

// runningServe is the address a running afk serve left in its state
// file, or "" when none is running. problem says the file is there and
// AFK couldn't read it, which is not the same as none running. Unlike
// readServeState it leaves a dead server's file where it is: this
// report changes nothing.
func runningServe(paths config.Paths) (listen, problem string) {
	b, err := os.ReadFile(serveStatePath(paths))
	if errors.Is(err, fs.ErrNotExist) {
		return "", ""
	}
	if err != nil {
		return "", err.Error()
	}
	var st serveState
	if err := json.Unmarshal(b, &st); err != nil {
		return "", "not a state file AFK can read: " + err.Error()
	}
	if st.PID <= 0 || !processAlive(st.PID) {
		return "", ""
	}
	return st.Listen, ""
}

// isSafetyCommand says argv is afk safety: the word on its own or with
// its own options only, so a prompt such as "safety review of the
// parser" is still routed as a prompt.
func isSafetyCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "safety" {
		return false
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json", a == "-h", a == "--help", a == "help" && i == 1, strings.HasPrefix(a, "--days="):
		case a == "--days":
			i++
		default:
			return false
		}
	}
	return true
}
