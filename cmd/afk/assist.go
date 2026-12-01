package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/assist"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

const assistHelp = `Usage:
  afk assist [--json]                       what each assist slot uses and where its text goes
  afk assist shorten <file> [-y] [--json]   a shorter version of an instruction file, as a diff, written after a yes

The assist model is optional and off until you set a slot (the Config tab,
or afk config set assist.reasoning local). It advises; AFK's code decides.
Its answers always say which model gave them, nothing is written without
your yes, and no figure AFK shows as measured comes from it.

  assist.fast        off, local or gateway:<name>: jobs in the routing path
  assist.reasoning   off, local, gateway:<name> or plan:<cli>: jobs you start
  assist.fast_model, assist.reasoning_model   the model each slot asks
  assist.allow_metered, assist.monthly_tokens a gateway that may cost money

shorten sends the file to the reasoning slot and shows what it proposes.
AFK refuses a proposal that isn't shorter or keeps less than a fifth of the
file. With -y it is written without asking (a backup is kept first).
--json prints afk-assist/1 or afk-assist-shorten/1.
`

// AssistSchema and ShortenSchema are afk assist's JSON.
const (
	AssistSchema  = "afk-assist/1"
	ShortenSchema = "afk-assist-shorten/1"
)

type assistDeps struct {
	settings    func() (config.Settings, error)
	home        string
	state       string
	runs        string
	http        *http.Client
	getenv      func(string) string
	now         func() time.Time
	plan        assist.PlanFunc
	in          io.Reader
	interactive bool
}

func assistCmd(argv []string, stdout, stderr io.Writer) int {
	c := core.New()
	cwd, _ := os.Getwd()
	d := assistDeps{
		settings:    func() (config.Settings, error) { return c.LoadSettings(cwd) },
		home:        c.Home,
		state:       statedir.Dir(c.Home, os.Getenv),
		runs:        runrec.DirFor(c.Home, os.Getenv),
		getenv:      os.Getenv,
		now:         time.Now,
		in:          os.Stdin,
		plan:        planAssist(c),
		interactive: term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()),
	}
	return runAssist(d, argv, stdout, stderr)
}

// planRouteProblem says why a route is not the CLI on its plan.
func planRouteProblem(r engine.Route) string {
	switch {
	case r.CostClass == "api-metered":
		return r.Harness + " is signed in with an API key here, which bills per token; assist uses a plan only on its own sign-in (a metered source is a gateway, behind assist.allow_metered and assist.monthly_tokens)"
	case r.GatewayURL != "" || strings.HasSuffix(r.LaunchClass, "-gateway") || strings.HasSuffix(r.LaunchClass, "-local"):
		return r.Harness + " would run through a gateway or a local engine, not its plan; use assist." + "reasoning = local or gateway:<name> for that"
	}
	return ""
}

// planAssist runs an assist prompt on a CLI on its own sign-in: an
// ordinary AFK run in answer mode (no tools, no MCP servers, in an empty
// folder of its own), routing's pacing and limits applying, recorded in
// afk runs as an assist run.
func planAssist(c *core.Core) assist.PlanFunc {
	return func(ctx context.Context, cli, model, job, prompt string) (string, string, string, error) {
		dir, err := os.MkdirTemp("", "afk-assist-")
		if err != nil {
			return "", "", "", err
		}
		defer os.RemoveAll(dir)
		// The plan, and only the plan: never an API key the CLI is signed
		// in with (that would bill outside assist's switch and cap), nor
		// a gateway or local engine behind it.
		flags := engine.RouteFlags{Harness: cli, Model: model, Repo: dir, Perm: "answer", Task: "coding", NotYourPin: true}
		ex, err := c.In(dir).Explain(ctx, flags, "")
		if err != nil {
			return "", "", "", err
		}
		if why := planRouteProblem(ex.Choice); why != "" {
			return "", "", "", errors.New(why)
		}
		runs := runrec.DirFor(c.Home, c.Getenv)
		id, _ := runrec.Reserve(runs)
		began := time.Now()
		res, err := c.In(dir).Print(ctx, core.PrintRequest{Where: "assist", Prompt: prompt, Flags: flags,
			Stop: func() bool { return true }}, func(string) {})
		if id != "" {
			rec := runrec.Record{ID: id, Where: "assist", Route: res.Route.Redacted(), Exit: res.Exit,
				StartedAt: runrec.Stamp(began), EndedAt: runrec.Stamp(time.Now()), DurationS: int64(time.Since(began).Round(time.Second) / time.Second)}
			if _, werr := runrec.Write(runs, rec); werr != nil {
				_ = os.Remove(filepath.Join(runs, id+".json"))
				id = ""
			}
		}
		if err != nil {
			return "", "", id, err
		}
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = "the run failed"
			}
			return "", "", id, errors.New(msg)
		}
		return res.Output, res.Route.Model, id, nil
	}
}

func runAssist(d assistDeps, argv []string, stdout, stderr io.Writer) int {
	usage := func(msg string) int {
		fmt.Fprintf(stderr, "afk assist: %s\n\n%s", msg, assistHelp)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk assist:", err)
		return 1
	}
	asJSON, yes := false, false
	var pos []string
	for _, a := range argv {
		switch a {
		case "-h", "--help", "help":
			fmt.Fprint(stdout, assistHelp)
			return 0
		case "--json":
			asJSON = true
		case "-y", "--yes":
			yes = true
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				return usage(fmt.Sprintf("unknown option %q", a))
			}
			pos = append(pos, a)
		}
	}
	st, err := d.settings()
	if err != nil {
		return fail(err)
	}
	deps := assist.Deps{Settings: st.Assist, Gateways: st.Gateways, LocalURLs: st.LocalURLs, Getenv: d.getenv,
		Home: d.home, HTTP: d.http, State: d.state, Now: d.now, Plan: d.plan}
	switch {
	case len(pos) == 0 || len(pos) == 1 && pos[0] == "status":
		if yes {
			return usage("-y is for shorten")
		}
		return assistStatus(deps, asJSON, stdout, stderr)
	case pos[0] == "shorten":
		if len(pos) != 2 {
			return usage("shorten takes one file")
		}
		return assistShorten(d, deps, pos[1], yes, asJSON, stdout, stderr)
	}
	return usage(fmt.Sprintf("unknown argument %q", pos[0]))
}

type assistSlot struct {
	Slot   string `json:"slot"`
	Source string `json:"source"`
	Model  string `json:"model"`
	Where  string `json:"where"`
	// Cost is "free" or "metered" for a gateway slot, from its cost =.
	Cost string `json:"cost,omitempty"`
	// Problem is why the slot can't be used as set.
	Problem string `json:"problem,omitempty"`
}

type assistReport struct {
	Schema        string       `json:"schema"`
	Slots         []assistSlot `json:"slots"`
	AllowMetered  bool         `json:"allow_metered"`
	MonthlyTokens int          `json:"monthly_tokens"`
	// MeteredTokens is what metered gateways reported this month;
	// Unreported the answers that came back without their usage.
	MeteredTokens int `json:"metered_tokens"`
	Unreported    int `json:"unreported"`
	// MeterUnreadable is a count file AFK can't read (metered assist
	// is off until it is fixed or deleted).
	MeterUnreadable bool `json:"meter_unreadable,omitempty"`
}

func assistStatus(d assist.Deps, asJSON bool, stdout, stderr io.Writer) int {
	r := assistReport{Schema: AssistSchema, AllowMetered: d.Settings.AllowMetered, MonthlyTokens: d.Settings.MonthlyTokens}
	m := assist.ReadMeter(d.State, d.Now())
	r.MeteredTokens, r.Unreported, r.MeterUnreadable = m.Tokens, m.Unreported, m.Unreadable
	// One deadline for every engine check, so status waits 3s at most.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, slot := range []string{assist.Fast, assist.Reasoning} {
		s := assistSlot{Slot: slot}
		src, err := assist.SourceFor(d.Settings, slot)
		if err != nil {
			s.Source, s.Problem = "off", err.Error()
		} else {
			s.Source, s.Model, s.Where = src.String(), src.Model, src.Where(d.Gateways)
			if (src.Kind == "local" || src.Kind == "gateway") && src.Model == "" {
				s.Problem = "assist." + slot + "_model isn't set"
			} else if src.Kind == "local" {
				// Asked now, so status says what a call would find.
				if _, err := d.LocalEngine(ctx, src.Model); err != nil {
					s.Problem = err.Error()
				}
			} else if src.Kind == "gateway" {
				if g, ok := d.Gateways[src.Name]; ok {
					s.Cost = "metered"
					if g.Cost == "free" {
						s.Cost = "free"
					}
				}
				s.Problem = d.GatewayKeyProblem(src.Name)
			}
		}
		r.Slots = append(r.Slots, s)
	}
	if asJSON {
		return printJSON(stdout, stderr, r)
	}
	for _, s := range r.Slots {
		model := s.Model
		if model == "" && strings.HasPrefix(s.Source, "plan:") {
			model = "(AFK picks one for the job)"
		}
		fmt.Fprintf(stdout, "%-10s %s %s\n", s.Slot, s.Source, model)
		if s.Source != "off" {
			fmt.Fprintf(stdout, "           text goes to %s\n", s.Where)
		}
		switch s.Cost {
		case "free":
			fmt.Fprintln(stdout, "           free (the gateway's cost = \"free\")")
		case "metered":
			fmt.Fprintln(stdout, "           metered: counts toward assist.monthly_tokens, and needs assist.allow_metered")
		}
		if s.Problem != "" {
			fmt.Fprintf(stdout, "           ! %s\n", s.Problem)
		}
	}
	if r.AllowMetered {
		fmt.Fprintf(stdout, "metered    on, at most %d tokens a month; %d reported this month", r.MonthlyTokens, r.MeteredTokens)
		switch {
		case r.MeterUnreadable:
			fmt.Fprintf(stdout, "; AFK can't read its count in %s, so metered assist is off until that file is fixed or deleted", assist.MeterFile(d.State))
		case r.Unreported > 0:
			fmt.Fprintf(stdout, ", %d calls without their usage, or one in progress (metered assist is stopped for the month)", r.Unreported)
		}
		fmt.Fprintln(stdout)
	} else {
		fmt.Fprintln(stdout, "metered    off: a gateway that may cost money isn't used")
	}
	if r.Slots[0].Source == "off" && r.Slots[1].Source == "off" {
		fmt.Fprintln(stdout, "\nAssist is off; AFK works without it. Set a slot in the Config tab, or: afk config set assist.reasoning local")
	}
	return 0
}

type shortenReport struct {
	Schema string `json:"schema"`
	assist.Proposal
	Written bool   `json:"written"`
	Backup  string `json:"backup,omitempty"`
}

func assistShorten(d assistDeps, deps assist.Deps, path string, yes, asJSON bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "afk assist:", err)
		return 1
	}
	if src, err := assist.SourceFor(deps.Settings, assist.Reasoning); err == nil && src.Kind == "off" {
		return fail(errors.New("assist.reasoning is off, so nothing can propose a shorter file. Set it in the Config tab or with afk config set assist.reasoning local; afk insights still says which files are over budget"))
	}
	if asJSON && !yes {
		// --json alone proposes and writes nothing.
	} else if !yes && !d.interactive {
		fmt.Fprintln(stderr, "afk assist: shorten asks before it writes; run it in a terminal, or add -y (--json alone only shows the proposal)")
		return 2
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !asJSON {
		src, _ := assist.SourceFor(deps.Settings, assist.Reasoning)
		if src.Kind != "off" {
			fmt.Fprintf(stdout, "Asking %s for a shorter %s (text goes to %s)...\n", src, filepath.Base(abs), src.Where(deps.Gateways))
		}
	}
	p, err := assist.Shorten(ctx, deps, abs)
	if errors.Is(err, assist.ErrOff) {
		return fail(errors.New("assist.reasoning is off, so nothing can propose a shorter file. Set it in the Config tab or with afk config set assist.reasoning local; afk insights still says which files are over budget"))
	}
	if err != nil {
		return fail(err)
	}
	out := shortenReport{Schema: ShortenSchema, Proposal: p}
	if !asJSON {
		fmt.Fprintf(stdout, "\nSuggested by %s. AFK hasn't checked that it keeps every rule: read it before you say yes.\n\n", p.By)
		fmt.Fprint(stdout, p.Diff)
		fmt.Fprintf(stdout, "\n%s: %d bytes, %d lines now; %d bytes, %d lines proposed (counted by AFK).\n", path, p.Before.Bytes, p.Before.Lines, p.After.Bytes, p.After.Lines)
	}
	if !yes {
		if asJSON {
			return printJSON(stdout, stderr, out)
		}
		fmt.Fprint(stdout, "Write it? A backup is kept first. [y/N] ")
		line, _ := bufio.NewReader(d.in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "Nothing changed.")
			return 0
		}
	}
	backup, err := assist.Apply(p, d.state, d.now())
	if err != nil {
		if asJSON {
			fmt.Fprintln(stderr, "afk assist:", err)
			printJSON(stdout, stderr, out)
			return 1
		}
		return fail(err)
	}
	out.Written, out.Backup = true, backup
	if asJSON {
		return printJSON(stdout, stderr, out)
	}
	fmt.Fprintf(stdout, "Written. The old file is in %s.\n", backup)
	return 0
}

// isAssistCommand says argv is afk assist: the word alone, with status
// or with shorten and one file, and its own options only, so a prompt
// such as "assist me with the parser" is still routed as a prompt.
func isAssistCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "assist" {
		return false
	}
	var pos []string
	flagsOK := true
	for _, a := range argv[1:] {
		switch a {
		case "--json", "-y", "--yes", "-h", "--help":
		default:
			if strings.HasPrefix(a, "-") {
				flagsOK = false
				continue
			}
			pos = append(pos, a)
		}
	}
	// shorten is always the command, so a missing file or a flag it
	// doesn't know is a usage error, never a prompt sent to a CLI.
	if len(pos) > 0 && pos[0] == "shorten" {
		return true
	}
	if !flagsOK {
		return false
	}
	switch {
	case len(pos) == 0:
		return true
	case len(pos) == 1:
		return pos[0] == "status" || pos[0] == "help"
	}
	return false
}
