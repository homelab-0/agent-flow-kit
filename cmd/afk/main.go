// afk is AFK's command: it shows the route card for a task, lets the user
// change the pick, starts the chosen CLI as a foreground child, and prints
// a receipt when the CLI exits. Routing, launch plans, one-shot answers
// (-p) and the benchmark sync run in internal/core, internal/oneshot and
// internal/bench.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/cli"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/failsig"
	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
	"github.com/homelab-0/agent-flow-kit/internal/handoff"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/oneshot"
	"github.com/homelab-0/agent-flow-kit/internal/progstat"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func main() {
	os.Exit(start(os.Args[1:]))
}

func start(argv []string) int {
	// A stop or mute waits for nothing: not for an old state folder to be moved, nor
	// for a file of the person's to be read, which could fail.
	if slices.Equal(argv, []string{"pilot", "stop"}) || slices.Equal(argv, []string{"pilot", "mute"}) {
		return pilotCmd(argv[1:], os.Stdout, os.Stderr)
	}
	// afk state says itself where the state is.
	if home, err := os.UserHomeDir(); err == nil && !isStateCommand(argv) {
		migrateState(home, os.Getenv, os.Stderr)
	}
	code := run(argv)
	// A hook still running gets the rest of its time before AFK exits.
	hooks.Wait(hooks.ExitWait)
	return code
}

func run(argv []string) int {
	// Harness manifest overrides (~/.config/afk/harnesses/*.toml).
	if home, err := os.UserHomeDir(); err == nil {
		dir := filepath.Join(config.PathsFor(home, os.Getenv).Dir, "harnesses")
		warns, err := harness.LoadOverrides(dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "afk:", err)
			return 1
		}
		for _, w := range warns {
			fmt.Fprintln(os.Stderr, "afk: warning:", w)
		}
	}
	argv = helpArgs(argv)
	// Subcommands the Go front end answers itself, without the engine.
	// A prompt that starts with one of these words needs "--" first.
	if meant := nearMiss(argv); meant != "" {
		nearMissMsg(argv, meant, os.Stderr)
		return 2
	}
	if isHostCommand(argv) {
		return hostCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isWebCommand(argv) {
		return webCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isUpdateCommand(argv) {
		return updateCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isReportCommand(argv) {
		return reportCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isInsightsCommand(argv) {
		return insightsCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isSafetyCommand(argv) {
		return safetyCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isAssistCommand(argv) {
		return assistCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isHooksCommand(argv) {
		return hooksCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isPackCommand(argv) {
		return packCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isSecretCommand(argv) {
		return secretCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isAdviseCommand(argv) {
		return adviseCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isGatewayCommand(argv) {
		return gatewayCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isHermesCommand(argv) {
		return hermesCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isLocalCommand(argv) {
		return localCmd(argv[1:], os.Stdout, os.Stderr)
	}
	if isStateCommand(argv) {
		home, _ := os.UserHomeDir()
		return stateCmd(home, os.Getenv, argv[1:], os.Stdout, os.Stderr)
	}
	if len(argv) > 0 {
		switch argv[0] {
		case "harness", "harnesses":
			return harnessCmd(argv[1:], os.Stdout, os.Stderr)
		case "bench":
			return benchCmd(argv[1:], os.Stdout, os.Stderr)
		case "config":
			return configCmd(argv[1:], os.Stdout, os.Stderr)
		case "trust":
			return trustCmd(argv[1:], os.Stdout, os.Stderr)
		case "pools":
			return poolsCmd(argv[1:], os.Stdout, os.Stderr)
		case "rules":
			return rulesCmd(argv[1:], os.Stdout, os.Stderr)
		case "instructions":
			return instructionsCmd(argv[1:], os.Stdout, os.Stderr)
		case "mcp":
			return mcpCmd(argv[1:], os.Stdout, os.Stderr)
		case "acp":
			return acpCmd(argv[1:], os.Stdout, os.Stderr)
		case "skills":
			return skillsCmd(argv[1:], os.Stdout, os.Stderr)
		case "status":
			return statusCmd(argv[1:], os.Stdout, os.Stderr)
		case "keys":
			return keysCmd(argv[1:], os.Stdout, os.Stderr)
		case "serve":
			return serveCmd(argv[1:], os.Stdout, os.Stderr)
		case "worktrees":
			return worktreesCmd(argv[1:], os.Stdout, os.Stderr)
		case "runs":
			return runsCmd(argv[1:], os.Stdout, os.Stderr)
		case "race":
			return raceCmd(argv[1:], os.Stdin, os.Stdout, os.Stderr)
		case "pilot":
			return pilotCmd(argv[1:], os.Stdout, os.Stderr)
		case "autopilot":
			return autopilotCmd(argv[1:], os.Stdin, os.Stdout, os.Stderr)
		case "bg":
			return bgCmd(argv[1:], os.Stdout, os.Stderr)
		case "queue":
			return queueCmd(argv[1:], os.Stdout, os.Stderr)
		case "resume":
			return resumeCmd(argv[1:], os.Stdin, os.Stdout, os.Stderr)
		case "sessions":
			return sessionsCmd(argv[1:], os.Stdout, os.Stderr)
		case "attach":
			return attachCmd(argv[1:], os.Stdout, os.Stderr)
		case "version", "--version":
			return versionCmd(argv[1:], os.Stdout, os.Stderr)
		case "logos":
			return logosCmd(argv[1:], os.Stdout, os.Stderr)
		}
	}
	return runGo(cli.Parse(argv))
}

func termWidth() int {
	width, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil || width <= 0 {
		width = 80
	}
	return width
}

func interactive(eng tui.Backend, args cli.Args, width int) int {
	return interactiveFrom(eng, args, width, nil)
}

func interactiveFrom(eng tui.Backend, args cli.Args, width int, resume *resumePlan) int {
	// Below 40 columns, or on a dumb terminal, there is no card and no
	// Bubble Tea program: plain lines, the way the bash afk prints.
	if width < 40 || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return plainRun(eng, args, true)
	}
	motion := !tui.MotionOff(os.Getenv)
	dark := true
	if os.Getenv("NO_COLOR") == "" {
		dark = lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	}
	logos, overlay := setupLogos()
	opt := tui.Options{
		Flags: args.Flags, Prompt: args.Prompt, Pass: args.Pass, Yolo: args.Yolo,
		Yes: args.Yes, Width: width, Motion: motion, FPS: tui.FPS(os.Getenv), Dark: dark,
		YoloCheck: func() string { return yoloBlock(eng, args.Flags.Repo) },
		Header:    headerInfo(),
		Logos:     logos,
		// Plain `afk` opens the composer; with a prompt it routes at once.
		Compose: args.Prompt == "" && !args.Yes,
	}
	if c, ok := eng.(*core.Core); ok {
		opt.Panel = newPanelSource(c, args.Flags.Repo)
	}
	if opt.Header != nil {
		opt.Version = opt.Header.Version
	}
	// AFK is the place you work from: when a CLI session ends, the
	// composer comes back for the next prompt. It ends only when asked to
	// (ctrl+c twice or ctrl+d in the composer). --yes is the exception: it
	// runs the one prompt and reports the CLI's exit code, for scripts.
	sessions, last := 0, 0
	hdr := opt.Header
	c, isCore := eng.(*core.Core)
	// Enter runs the task inside AFK; ctrl+o is the route card and the
	// CLI's own screen.
	opt.RunHere = isCore
	if isCore {
		opt.Alerts = func(p *engine.Pools) ([]string, func([]string)) { return tuiAlerts(context.Background(), c, p) }
		opt.ContextPolicy = func(warnOnly bool) string {
			repo := opt.Flags.Repo
			if repo == "" {
				repo = c.Cwd
			}
			s, err := c.LoadSettings(repo)
			if err != nil {
				return "Unable to read conversation settings"
			}
			return contextPolicy(s, warnOnly)
		}
		opt.Follows = func() bool { return follows(c, opt.Flags.Repo) }
	}
	var ran *ranHere
	// AFK's state, for a terminal that shows it on AFK's tab (Orca reads
	// it): idle at the prompt, working on a task, done or error after it.
	// A CLI handed the tab reports for itself, so AFK clears its own.
	statusOn := func() bool {
		return progstat.Enabled(terminalStatus(c, isCore, args.Flags.Repo), os.Getenv, term.IsTerminal(os.Stdout.Fd()))
	}
	status := progstat.New(statusOn(), os.Stdout)
	defer status.Report(progstat.Clear, "")
	status.Report(progstat.Idle, "")
	// The conversation a task run here carries on, and whether /route was
	// asked for the next one.
	var conv *conversation
	reroute := false
	// A handoff note /switch wrote, waiting for the next task.
	var pend *tui.Handoff
	// The list /sessions last printed, which /open <#> numbers by.
	var shownSessions []sessionRow
	if resume != nil {
		pend = resume.handoff()
		opt.Resumed = true
		opt.Notice = "Nothing has run yet. Enter your next instruction to continue."
	}
	opt.Checkpoint = func() string {
		if err := ran.saveCheckpoint(conv); err != nil {
			return "Checkpoint unavailable · " + tui.CleanOutput(err.Error())
		}
		return "Saved a private local checkpoint · afk resume " + ran.rec.ID
	}
	runner := &here{c: c, resume: resume, pass: args.Pass, dark: dark, motion: motion, width: width, status: status}
	if isCore {
		opt.Project = inspectProject
		opt.Memory = runner.memory
		opt.ChatMode = c.ChatMode
		opt.ProjectCheck = runner.checkProject
		opt.CanVerify = func() bool { cwd, err := os.Getwd(); return err == nil && runner.trustedRoot(cwd) != "" }
	}
	opt.Rate = func(outcome string) string {
		if ran == nil {
			return "nothing to rate yet"
		}
		if err := ran.rate(outcome); err != nil {
			return "rating not saved: " + err.Error()
		}
		return "rated " + ran.rec.ID + ": " + outcome
	}
	opt.CanOpen = func() string { return ran.canOpen() }
	opt.CanSecond = func() string { return canSecond(runner.last) }
	for {
		opt.Conversation, opt.Handoff = nil, pend
		if isCore && follows(c, opt.Flags.Repo) {
			opt.Conversation = conv.info(reroute)
		} else {
			conv, reroute = nil, false
		}
		// Each turn owns a new Bubble Tea program. An answer, a CLI or
		// a session listing may have scrolled the old prompt anywhere.
		if opt.Resumed && overlay != nil {
			overlay = tui.NewOverlay(os.Getenv)
		}
		opt.LastWhy = runner.lastWhy
		opt.LastEvidence, opt.RecheckDraft, opt.CheckAgain = "", "", false
		if last := runner.last; last != nil && last.rec.Evidence != nil {
			report := last.rec.Evidence
			opt.LastEvidence = "Last answer " + last.rec.ID + " · " + report.Summary(last.rec.FilesChanged)
			if report.Verdict != "incomplete" && opt.Conversation != nil && conv.last == last.rec.ID && !reroute && (pend == nil || pend.Automatic) &&
				(opt.Flags.Harness == "" || opt.Flags.Harness == opt.Conversation.Harness) {
				opt.RecheckDraft = report.FollowUp()
				opt.CheckAgain = len(report.Gaps(last.rec.FilesChanged)) > 0
			}
		}
		typed := opt.Draft // what the composer opens with: a failed task, say
		model := tui.New(eng, opt)
		p := tea.NewProgram(tui.WithKittyLogos(tui.WithOverlay(model, overlay), logos), tea.WithFPS(opt.FPS))
		_, err := p.Run()
		model.Close()
		if err != nil {
			fmt.Fprintln(os.Stderr, "afk:", err)
			return 1
		}
		// terminal.status may have been changed on the Config tab.
		status.SetOn(statusOn())
		transcript := tui.NewTheme(dark).WithLogos(logos).WithTranscript(overlay)
		runner.theme = transcript
		dec := model.Decision()
		draft := ""
		next, done, code := afterCard(dec, opt.Compose, sessions, last)
		if done {
			if dec.Err != nil {
				return engineFailure(dec.Err)
			}
			return code
		}
		if dec.Fresh {
			conv, pend = nil, nil
		}
		if dec.DropHandoff {
			pend = nil // the composer put the pins back
		}
		if dec.Switch != "" && isCore {
			// The conversation is kept until the next task takes the
			// note: if that fails, /switch can pick another CLI, or the
			// conversation can go on where it was.
			// A new target for a waiting note starts from the pins as
			// they were before the first /switch. They change only when
			// the switch is made.
			base := dec.Flags
			if pend != nil {
				base.Harness, base.Model = pend.PinHarness, pend.PinModel
			}
			status.Report(progstat.Working, "writing a handoff note")
			h, note := runner.switchTo(dec, conv)
			status.Report(progstat.Done, "handoff note")
			if h != nil {
				dec.Flags = base
				h.PinHarness, h.PinModel = dec.Flags.Harness, dec.Flags.Model
				pend = h
				note += switchPins(&dec.Flags, h.To)
			}
			next = note
			opt.Header = nil
		}
		if dec.Rollover && isCore && conv != nil && pend == nil {
			status.Report(progstat.Working, "writing a note for a fresh session")
			s := sessionSettings(c, dec.Flags.Repo)
			if h, note := runner.rollover(dec, conv, "", s.RolloverSummary, true); h != nil {
				h.PinHarness, h.PinModel = dec.Flags.Harness, dec.Flags.Model
				pend, next = h, note
			} else {
				next = note
			}
			status.Report(progstat.Done, "note written")
			opt.Header = nil
		}
		if dec.Second && isCore {
			status.Report(progstat.Working, "second opinion")
			next = runner.second(dec, runner.last)
			status.Report(progstat.Done, "second opinion")
			opt.Header = nil
		}
		reroute = conv != nil && dec.Reroute
		if dec.RunHere && isCore {
			runner.handoff = pend
			r, cv, again := runner.run(dec, conv)
			if runner.handoff == nil {
				pend = nil // the note went with the task
			}
			if r != nil {
				ran = r
			}
			conv, reroute, draft = cv, false, again
			sessions++
			s := sessionSettings(c, dec.Flags.Repo)
			if h, note, r, cv, back, rolled := runner.afterTurn(dec, conv, draft, pend, s); rolled {
				pend, next = h, note
				if r != nil {
					ran = r
				}
				if cv != conv || back != draft {
					sessions++
				}
				conv, draft = cv, back
			} else if note != "" {
				next = note
			}
			// The transcript carries on under the header already printed.
			opt.Header = nil
		}
		if dec.Sessions && isCore {
			next, shownSessions = printSessions()
			opt.Header = nil
		}
		if dec.Open && dec.OpenWhich != "" {
			theme := transcript
			s, why := sessionToOpen(dec.OpenWhich, shownSessions)
			if why != "" {
				next = why
			} else {
				status.Report(progstat.Clear, "")
				code := openIn(eng, c.Harness, s.Route, s.Session, s.Dir, s.Repo, theme)
				status.Report(progstat.Idle, "")
				if conv != nil && s.Session == conv.session {
					conv.reopened(c.Home, c.Getenv)
				}
				sessions++
				opt.Header = hdr
				next = resumeNote(s.Route, code)
			}
		}
		if dec.Open && dec.OpenWhich == "" && ran != nil {
			status.Report(progstat.Clear, "")
			code := openSession(eng, c.Harness, ran, transcript)
			status.Report(progstat.Idle, "")
			if conv != nil && ran.rec.Session != "" && ran.rec.Session == conv.session {
				conv.reopened(c.Home, c.Getenv)
			}
			sessions++
			opt.Header = hdr
			next = resumeNote(ran.route, code)
		}
		if dec.Launch {
			opt.Header = hdr
			status.Report(progstat.Clear, "")
			last = openCLI(eng, dec, opt, dark, motion, width, transcript)
			status.Report(progstat.Idle, "")
			sessions++
			if args.Yes {
				return last
			}
			next = resumeNote(dec.Route, last)
		}
		// Back to the composer, keeping what the slash commands pinned.
		// The task kind is per prompt, so it goes back to what afk was
		// started with.
		task := opt.Flags.Task
		opt.Flags = dec.Flags
		opt.Flags.Task = task
		opt.Compose, opt.Resumed, opt.Prompt = true, true, ""
		opt.Draft, opt.Notice = draft, next
		if dec.Cancelled {
			opt.Draft = dec.Prompt
		}
		if dec.Switch != "" || dec.Second {
			// What was typed before /switch or /second stays in the input.
			opt.Draft = typed
		}
	}
}

// afterCard says what follows a finished card: leave afk with code (done),
// or go back to the composer with a notice. A launch is neither: the
// caller opens the CLI first. composer is whether this card came from the
// composer; sessions and last are the CLI sessions so far and the last
// one's exit code.
func afterCard(dec tui.Decision, composer bool, sessions, last int) (notice string, done bool, code int) {
	switch {
	case dec.Err != nil:
		return "", true, 4
	case dec.Launch, dec.RunHere, dec.Open, dec.Switch != "", dec.Second, dec.Rollover, dec.Sessions:
		return "", false, 0
	case !dec.Cancelled:
		return "", true, 1
	case dec.Exit, !composer:
		// Asked to leave, or `afk "prompt"` cancelled on its card.
		if sessions > 0 && dec.Exit {
			return "", true, 0
		}
		return "", true, 130
	}
	return "cancelled; nothing was started", false, 0
}

// resumeNote is the composer's notice after a CLI session.
func resumeNote(r engine.Route, code int) string {
	name := r.Harness
	if name == "" {
		name = "the CLI"
	}
	switch code {
	case 0:
		return "back in AFK · " + name + " session ended"
	case 4, 127:
		return "back in AFK · " + name + " did not start (see above)"
	}
	return fmt.Sprintf("back in AFK · %s session ended (exit %d)", name, code)
}

// ranHere is the record of the last turn run inside AFK, kept so /rate can
// rate it.
type ranHere struct {
	reservation os.FileInfo // only until the first successful write
	dir         string
	rec         runrec.Record
	// route is the route that answered, as it ran (the record keeps a
	// redacted copy).
	route engine.Route
	// prompt and answer are the task and the answer as AFK showed them
	// ("" when it gave none), and snap the repository as it was before
	// the run: what /second sends for review.
	prompt, answer string
	snap           gitstat.Snapshot
	// tried is every route the run went to, as harness/model: changes may
	// be any of theirs.
	tried []string
}

func (r *ranHere) save() error {
	if r.dir == "" {
		return errors.New("no place for run records")
	}
	_, err := runrec.Write(r.dir, r.rec)
	if err == nil {
		r.reservation = nil
	}
	return err
}

func (r *ranHere) rate(outcome string) error {
	if r.dir == "" {
		return errors.New("no place for run records")
	}
	rec, err := runrec.RateReserved(r.dir, r.rec, r.reservation, outcome)
	if err == nil {
		r.reservation = nil
		r.rec = rec
	}
	return err
}

// conversation is the conversation AFK is holding with one CLI: a task
// run here goes on with it, on the CLI's own session.
type conversation struct {
	route   engine.Route
	session string
	// first is the run id of its first turn; turns is how many it has had.
	first string
	turns int
	// task survives a new CLI session started from a handoff. Its root
	// is the first successfully persisted run, never a reserved ID.
	task string
	// log is its turns as AFK showed them, and base the repository as it
	// was when it began: what a handoff note is built from.
	log  []handoff.Turn
	base gitstat.Snapshot
	// earlier is the handoff note it began with, as it was sent (your
	// edits and any summary in it), for a conversation /switch started.
	earlier string
	// offset keeps the visible turn count continuous across session IDs.
	offset int
	goal   string
	growth int // last measured increase within one model and window
	// ctx is how full its session's window was after the last turn, as
	// the CLI reported it (nil when it reported nothing), and compactions
	// how often the CLI said it compacted the session.
	ctx         *session.Context
	ctxModel    string // model of this reading, even on failed follow-ups
	compactions int
	// link is its place in a chain of sessions rolled over one into the
	// next (0 or 1 for the first), rolledFrom the last run of the session
	// before it, and last its own last run with a record.
	link       int
	rolledFrom string
	last       string
	// start is how full the session was after its first turn.
	start *session.Context
	// saved is how many of its turns have a record. A record is numbered
	// after the ones written before it, so a record that could not be
	// written leaves no gap, and no later record names a first run that
	// isn't there.
	saved int
}

// info is the conversation as the composer shows it (nil for none).
func (cv *conversation) info(reroute bool) *tui.Conversation {
	if cv == nil {
		return nil
	}
	return &tui.Conversation{Harness: cv.route.Harness, Label: tui.RouteLabel(cv.route), Route: cv.route, Turn: cv.offset + cv.turns + 1, Reroute: reroute,
		Context: cv.ctx, Compactions: cv.compactions}
}

// runTitle is the title a run's record keeps for its task: its first
// line, unless runs.titles is off ("" then). Settings that can't be read
// leave it on, its default.
func runTitle(c interface {
	LoadSettings(string) (config.Settings, error)
}, repo, prompt string) string {
	// Settings that can't be read may be the ones that turned titles
	// off: nothing is kept then.
	if s, err := c.LoadSettings(repo); err != nil || !s.RunTitles {
		return ""
	}
	return runrec.TitleOf(prompt)
}

// follows reports whether a task run here carries on the conversation
// (session.follow). Settings that can't be read leave it on, its default.
func follows(c *core.Core, repo string) bool {
	if repo == "" {
		repo = c.Cwd
	}
	s, err := c.LoadSettings(repo)
	return err != nil || s.SessionFollow
}

// terminalStatus is terminal.status: whether AFK tells the terminal what
// it is doing. Settings that can't be read leave it at auto, its default.
func terminalStatus(c *core.Core, isCore bool, repo string) string {
	if !isCore {
		return progstat.ModeAuto
	}
	if repo == "" {
		repo = c.Cwd
	}
	s, err := c.LoadSettings(repo)
	if err != nil {
		return progstat.ModeAuto
	}
	return s.TerminalStatus
}

// stepsShown is the most steps of a finished turn the transcript lists.
const stepsShown = 12

// here is what running turns inside AFK needs from one turn to the next.
type here struct {
	c      *core.Core
	pass   []string
	theme  tui.Theme
	dark   bool
	motion bool
	width  int
	// said are the notes about a CLI already given, so each is given once.
	said map[string]bool
	// play, when set, runs a turn's program in place of the terminal
	// (tests).
	play func(*tui.RunModel) error
	// handoff is a /switch note for the next turn: it is sent ahead of
	// the task, to its CLI, and set to nil once it has been.
	handoff *tui.Handoff
	resume  *resumePlan
	// last is the last turn that started a CLI, what /second reviews. It
	// is set even for a turn that failed and left no record.
	last *ranHere
	// lastWhy follows completed answers, independent of failed attempts.
	lastWhy string
	// status tells the terminal what AFK is doing (nil: nothing).
	status *progstat.Reporter
	// overflow is set when the last turn was a follow-up its CLI refused
	// because the session's context window is full; answered when it
	// ran to an answer (not stopped, not failed).
	overflow, answered bool
}

// once prints a note the first time it is asked to under key.
func (h *here) once(key, note string) {
	if h.said[key] {
		return
	}
	if h.said == nil {
		h.said = map[string]bool{}
	}
	h.said[key] = true
	lipgloss.Println(h.theme.NoteText(note))
}

// turn runs one prompt inside AFK: the router picks, the CLI runs headless
// (as afk -p runs it, with failover), and what it did, its answer and a
// receipt are printed under the prompt. With a conversation, the prompt is
// a follow-up in it: it goes to the conversation's CLI on its session, and
// is never moved to another route. It returns the run's record (nil when
// nothing ran), the conversation the next prompt carries on (nil for
// none), and the prompt when it should go back in the input: a follow-up
// that got no answer.
func (h *here) turn(dec tui.Decision, conv *conversation, check *chatCheck) (ran *ranHere, next *conversation, draft string) {
	c, theme, width := h.c, h.theme, h.width
	// session.follow as it is now: it can be switched off on the Config
	// tab of the composer this prompt was typed in.
	following := follows(c, dec.Flags.Repo)
	if !following {
		conv = nil
	}
	dir, err := runrec.Dir()
	id := ""
	var reservation os.FileInfo
	if err == nil {
		id, reservation, err = runrec.ReserveTracked(dir)
	}
	if err != nil {
		dir, id = "", runrec.Fallback()
	}
	// What the turn does, as it does it, for afk runs follow and the web
	// UI. A turn that keeps no record keeps no events either.
	var evs *runevents.Writer
	if dir != "" {
		evs = openRunEvents(id, "here")
	}
	unreserve := func() {
		if dir != "" {
			_ = os.Remove(filepath.Join(dir, id+".json"))
		}
		dropRunEvents(evs, id)
	}
	cwd, _ := os.Getwd()
	pendingMemory := h.beginMemory()
	snap := gitstat.Take(cwd)
	started := time.Now()

	h.overflow, h.answered = false, false
	// A note for a local engine or gateway cannot be redirected by
	// a sticky pin, a new agent, a changed model or a lost conversation.
	if ho := h.handoff; ho != nil && ho.Endpoint != nil {
		old := ho.Endpoint
		if conv == nil || !ho.Rollover || ho.To != old.Harness || ho.Model != old.Model ||
			!old.SameLaunch(conv.route) || old.Model != conv.route.Model || ho.FromRun != conv.last ||
			dec.Reroute || (dec.Flags.Harness != "" && dec.Flags.Harness != ho.To) ||
			(dec.Flags.Model != "" && dec.Flags.Model != ho.PinModel && dec.Flags.Model != ho.Model) {
			unreserve()
			lipgloss.Println(theme.WarnText("Nothing sent. The pending note belongs to the original endpoint. Restore the original selection or use /new to drop the note."))
			return nil, conv, dec.Prompt
		}
	}
	// Explicit routing or leaving the conversation overrides a pending
	// automatic note. Never send it to a newly pinned CLI.
	if ho := h.handoff; ho != nil && ho.Automatic && (conv == nil || dec.Reroute || (dec.Flags.Harness != "" && dec.Flags.Harness != ho.To)) {
		h.handoff = nil
	}
	// Check a new model pin as the composer previews it, before reading
	// the note. A different CLI, gateway or engine starts with no history.
	if ho := h.handoff; ho != nil && ho.Endpoint == nil && ho.Automatic && dec.Flags.Model != "" && dec.Flags.Model != ho.PinModel {
		pin := dec.Flags
		if pin.Harness == "" {
			pin.Stay = ho.To
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		pick, _, pickErr := c.PickRoute(ctx, pin, dec.Prompt)
		cancel()
		if pickErr != nil {
			unreserve()
			lipgloss.Println(theme.WarnText("cannot resolve the pinned model. The draft and conversation are kept. " + tui.CleanOutput(pickErr.Error())))
			return nil, conv, dec.Prompt
		}
		if !pick.SameLaunch(conv.route) {
			h.handoff = nil
		} else {
			// A model-only pin can be a catalog name. Use the CLI's
			// spelling when the note turns it into a complete pin.
			dec.Flags.Model = pick.Model
		}
	}
	follow := conv
	if follow != nil && dec.Flags.Harness != "" && dec.Flags.Harness != follow.route.Harness {
		follow = nil // pinned to another CLI: a new conversation, there
	}
	// A /switch note goes ahead of the task, to its CLI, in a new
	// conversation. It is read now, so an edit made after it was shown is
	// what is sent.
	prompt, flags, notePath, sentNote := dec.Prompt, dec.Flags, "", ""
	if h.handoff != nil {
		var text string
		var err error
		if ho := h.handoff; ho.Resume {
			p := h.resume
			if p == nil || p.cp.Run != ho.FromRun || !following || (flags.Harness != "" && flags.Harness != ho.To) || (flags.Model != "" && flags.Model != ho.Model) {
				unreserve()
				lipgloss.Println(theme.WarnText("resume needs session.follow and the selected route. /clear resets pins, /new cancels resume"))
				return nil, conv, dec.Prompt
			}
			text = p.cp.Note
			if p.changes() != "" {
				text += "\nThe checkout changed after this checkpoint. Inspect current files first. Treat the note as historical context.\n"
			}
			flags.Harness, flags.Model = ho.To, ho.Model
			flags.NotYourPin, flags.OwnSignIn = true, true
			if flags.Effort == "" {
				flags.Effort = pinnable(p.route.Effort)
			}
		} else {
			text, err = handoff.Read(h.handoff.Path)
		}
		if err != nil {
			unreserve()
			lipgloss.Println(theme.WarnText("the handoff note can't be read: " + err.Error()))
			lipgloss.Println(theme.NoteText("the task is back in the input: fix the note, or /new to drop it"))
			return nil, conv, dec.Prompt
		}
		if len(handoff.Prompt(text, dec.Prompt)) > handoff.MaxSend {
			unreserve()
			lipgloss.Println(theme.WarnText(fmt.Sprintf("the handoff note and the task come to %d KB, over the %d KB a CLI can be sent in one prompt: shorten %s, or /new to drop it", len(handoff.Prompt(text, dec.Prompt))>>10, handoff.MaxSend>>10, h.handoff.Path)))
			return nil, conv, dec.Prompt
		}
		if flags.Harness != h.handoff.To {
			if flags.Harness != "" {
				lipgloss.Println(theme.NoteText("the handoff note goes to " + h.handoff.To + ", not " + flags.Harness + " as pinned: /switch " + flags.Harness + " sends it there instead"))
			}
			if !h.handoff.Rollover || flags.Harness != "" {
				flags.Model = ""
			}
			flags.Harness = h.handoff.To
		}
		if ho := h.handoff; ho.Rollover {
			// A fresh session of the same CLI goes on with the model and
			// effort the conversation had, unless you pinned another
			// model since. AFK chose them, not you: a CLI that would bill
			// an API key is not started for them while
			// route.allow_metered is off.
			flags.Harness = ho.To
			if ho.Endpoint != nil || flags.Model == "" || flags.Model == ho.PinModel {
				flags.Model = ho.Model
			} else {
				lipgloss.Println(theme.NoteText("the fresh session runs " + flags.Model + ", as pinned, not " + ho.Model))
			}
			if ho.Effort != "" && flags.Effort == "" {
				flags.Effort = ho.Effort
			}
			flags.NotYourPin = true
			flags.OwnSignIn = ho.Endpoint == nil // native notes stay on the native login
		}
		// Permissions can depend on the task. Never let historical
		// instructions or filenames classify the new request.
		if flags.Task == "" {
			flags.Task = router.GuessTask(dec.Prompt)
		}
		// conv stays: a turn that fails leaves it as it was.
		prompt, notePath, sentNote, follow = handoff.Prompt(text, dec.Prompt), h.handoff.Path, text, nil
	}
	ho := h.handoff
	var res oneshot.Result
	var runErr error
	// The terminal hears the turn's end once its transcript is printed:
	// done with the route that answered, error with no answer, idle when
	// the person stopped it.
	h.status.Report(progstat.Working, "routing")
	endState, endMsg := progstat.Error, "no answer"
	defer func() { h.status.Report(endState, endMsg) }()
	// What the attempt now running has done, and its route: a turn that is
	// stopped has no result to read them from.
	var log session.Log
	var observed evidence.Tracker
	var at engine.Route
	done := make(chan struct{})
	rm := tui.NewRun(h.dark, h.motion, func(ctx context.Context, ev func(tui.RunEvent)) {
		defer close(done)
		req := core.PrintRequest{Where: "here", Flags: flags, Prompt: prompt, CurrentTask: &dec.Prompt, Pass: h.pass,
			Started: eventsStarted(evs, func(r engine.Route) {
				at = r
				log.Reset()
				observed = evidence.Tracker{Dir: c.Cwd}
				if observed.Dir == "" {
					observed.Dir = cwd
				}
				ev(tui.RunEvent{Label: tui.RouteLabel(r), Reset: true})
			}),
			Events: eventsOf(evs, func(_ engine.Route, e session.Event) {
				log.Add(e)
				observed.Add(e)
				ev(tui.RunEvent{Event: &e})
			})}
		if ho != nil && ho.Endpoint != nil {
			req.RestartOn = ho.Endpoint
		}
		if ho != nil && ho.Resume {
			req.BeforeAttempt = h.resume.admit
		}
		if follow != nil {
			req.Continue = &core.Conversation{Route: follow.route, Session: follow.session, Reroute: dec.Reroute}
		}
		if check != nil && check.repair {
			if follow == nil || ho != nil || h.trustedRoot(cwd) != check.root {
				runErr = errors.New("repair session or trust changed")
				return
			}
			req.BeforeAttempt = check.admit
			req.RequireContinuationMode = "edits"
			req.BeforeStart = func(ctx context.Context) error {
				if h.trustedRoot(cwd) != check.root || !follows(c, dec.Flags.Repo) {
					return errors.New("repair session or trust changed")
				}
				return check.unchanged(ctx)
			}
		}
		res, runErr = c.Print(ctx, req, func(line string) { ev(tui.RunEvent{Note: strings.TrimPrefix(line, "afk: ")}) })
	})
	rm.Status = func(label string) string { return h.status.Seq(progstat.Working, label) }
	play := h.play
	if play == nil {
		play = func(rm *tui.RunModel) error {
			_, err := tea.NewProgram(rm).Run()
			return err
		}
	}
	if err := play(rm); err != nil {
		fmt.Fprintln(os.Stderr, "afk:", err)
		rm.Cancel()
	}
	defer fmt.Println() // a line between this turn and the next prompt
	if rm.Abandon() {
		// The turn's program ended before it ran anything (no terminal
		// to draw on), so there is no turn to wait for.
		unreserve()
		lipgloss.Println(theme.WarnText("nothing was run: the turn could not be shown"))
		return nil, conv, dec.Prompt
	}
	<-done // the turn is over, so nothing else writes res, log or at
	ended := time.Now()
	for _, n := range rm.Notes() {
		lipgloss.Println(theme.NoteText(n))
	}
	if runErr != nil {
		// Nothing ran: a usage problem, or no route for this task.
		unreserve()
		lipgloss.Println(theme.WarnText(strings.TrimSpace(runErr.Error())))
		if follow != nil {
			// A follow-up is held to its conversation, so nothing else
			// took it. The prompt goes back in the input.
			note := "this was a follow-up in the conversation with " + follow.route.Harness + ", which is still open: /new starts a fresh one, and the task is then routed as a new one"
			if pin := pinned(dec.Flags); pin != "" {
				// What is pinned goes with the task into a new
				// conversation too, so /new alone changes nothing.
				note = "this was a follow-up in the conversation with " + follow.route.Harness + ", which is still open. " + pin + " is pinned, and a pin holds in a new conversation too: /clear lifts it"
			}
			lipgloss.Println(theme.NoteText(note))
			return nil, conv, dec.Prompt
		}
		if ho != nil && ho.Resume {
			return nil, conv, dec.Prompt
		}
		if ho != nil {
			lipgloss.Println(theme.NoteText("the handoff note is kept and the task is back in the input: /switch picks another CLI, or /new drops the note"))
			return nil, conv, dec.Prompt
		}
		if conv == nil {
			lipgloss.Println(theme.NoteText("Nothing ran. Your request is back in the prompt. Edit it or press Ctrl+G to check installed agents."))
			return nil, conv, dec.Prompt
		}
		return nil, conv, ""
	}
	stopped := res.Interrupted || (rm.Stopped && !res.OK)
	h.answered = res.OK && !stopped
	incompleteRepair := check != nil && check.repair && res.Launched && !h.answered
	switch {
	case stopped:
		endState, endMsg = progstat.Idle, ""
	case res.OK:
		endState, endMsg = progstat.Done, tui.RouteLabel(res.Route)
	}
	route := res.Route
	if route.Harness == "" {
		route = at
	}
	sess := res.Session
	if !session.ValidID(sess) {
		sess = log.Session
	}
	if !session.ValidID(sess) && res.Continued && follow != nil {
		// A follow-up that ended before its CLI named the session is
		// still a turn of the conversation's: /open reopens that one.
		sess = follow.session
	}
	next = nextConversation(conv, res, stopped, route, sess, id)
	// How full the session is now, from the CLI's own figures.
	cx, comp, total := turnContext(c.Home, c.Getenv, route, sess, &log)
	// The session this turn ran in is the conversation's when it carried
	// it on, also when the follow-up failed: what it reported then counts.
	same := conv != nil && next != nil && next.first == conv.first
	if !same && conv != nil && res.Continued && session.ValidID(sess) && sess == conv.session {
		same = true
	}
	prev := 0
	var prevCtx *session.Context
	if same {
		prev, prevCtx = conv.compactions, conv.ctx
	}
	if same {
		retainTurnWindow(route, cx, prevCtx, conv.ctxModel)
	}
	// compactions is the session's count so far; fresh the ones this
	// turn made.
	compactions, fresh := prev+comp, comp
	if total {
		compactions, fresh = comp, max(comp-prev, 0)
	}
	readingModel := route.Model
	if total && (!res.OK || stopped || (prevCtx != nil && cx != nil && *prevCtx == *cx && conv.ctxModel != route.Model)) {
		// A Codex session file can still end at a previous turn's
		// usage. Keep it visible but never relabel it for prediction.
		readingModel = ""
	}
	switch {
	case next != nil && next != conv:
		next.ctx, next.compactions, next.ctxModel = cx, compactions, readingModel
		next.growth = 0
		if fresh == 0 && prevCtx != nil && cx != nil && cx.Source == prevCtx.Source && cx.Window == prevCtx.Window && readingModel != "" && readingModel == conv.ctxModel {
			next.growth = max(0, cx.Used-prevCtx.Used)
		}
		if next.turns == 1 {
			next.start = cx
		}
	case same && next == conv && (cx != nil || compactions != prev):
		// A follow-up that failed: the conversation stays, and so does
		// what its session reported.
		if cx != nil || fresh > 0 {
			conv.ctx, conv.ctxModel, conv.growth = cx, readingModel, 0
		}
		conv.compactions = compactions
	}
	if !following {
		// session.follow is off: a run is on its own, whatever it named.
		next = nil
	}
	// A follow-up the CLI refused outright, by a continue command AFK has
	// only read about: the command may be wrong for this version, so the
	// conversation is closed and the next task is routed as a new one.
	// A failure the CLI reported itself (a limit, a dropped connection),
	// with words or without, is not that: it took the command and ran.
	// A CLI that exits cleanly having said and done nothing did not take
	// it either.
	unchecked := res.Continued && !stopped && !core.ContinueChecked(conv.route.Harness) &&
		log.Session == "" && len(log.Steps) == 0 && log.Text() == "" && !log.Errored &&
		(!res.OK || (strings.TrimSpace(res.Output) == "" && !session.ValidID(res.Session)))
	if unchecked {
		next = nil
		endState, endMsg = progstat.Error, "no answer"
	}
	if ho != nil && (res.OK || (next != nil && next != conv)) {
		h.handoff = nil // the note was taken; a turn that failed keeps it for the next try
	}
	if next != nil && next != conv && (conv == nil || next.first != conv.first) {
		// A new conversation: the repository as it was when it began. One
		// a note started carries on the one the note was from, so a
		// second /switch hands over all of it.
		next.base, next.log = snap, nil
		if ho != nil {
			// Built on the note as sent, edits and all, not on what it
			// was made from.
			next.earlier = sentNote
			if ho.Resume {
				next.goal = h.resume.cp.Goal
				next.offset = h.resume.cp.Turns
			}
			next.task, next.last = ho.Task, ho.FromRun
			if conv != nil {
				next.base = conv.base
			}
			if ho.Rollover {
				next.link, next.rolledFrom = ho.Link, ho.FromRun
				if conv != nil {
					next.offset = conv.offset + conv.turns
					// An edit can remove sensitive context. Never restore
					// the old goal after the user changes the note.
					if sentNote == ho.Original {
						next.goal = conv.goal
					}
				}
			}
		}
	}
	if next != nil && next != conv && next.goal == "" {
		next.goal = dec.Prompt
	}
	switch {
	case next != nil && res.OK:
		next.log = append(slices.Clip(next.log), handoff.Turn{Prompt: dec.Prompt, Answer: tui.CleanOutput(res.Output)})
	case next != nil && next != conv && stopped:
		// A stopped turn that started or carried on a conversation; one
		// that never got going is no part of the one it was given.
		part := strings.TrimSpace(tui.CleanOutput(log.Text()))
		next.log = append(slices.Clip(next.log), handoff.Turn{Prompt: dec.Prompt, Answer: strings.TrimSpace(part + "\n\n(stopped before it finished)")})
	}
	steps := func() {
		if st := theme.StepsText(log, stepsShown, width); st != "" {
			lipgloss.Println(st)
		}
	}
	switch {
	case stopped:
		steps()
		if part := strings.TrimSpace(tui.CleanOutput(log.Text())); part != "" {
			fmt.Println()
			fmt.Println(part)
			fmt.Println()
		}
		lipgloss.Println(theme.WarnText("stopped; " + strings.Join(res.Tried, ", ") + " was interrupted"))
		if next != nil && next != conv {
			lipgloss.Println(theme.NoteText("the conversation is kept: the next task carries on from here (/new for a fresh one)"))
		}
	case unchecked:
		lipgloss.Println(theme.WarnText("no answer: tried " + strings.Join(res.Tried, ", ")))
		if e := strings.TrimSpace(tui.CleanOutput(res.Error)); e != "" {
			lipgloss.Println(theme.NoteText(e))
		}
		lipgloss.Println(theme.NoteText(conv.route.Harness + " did not take the follow-up. How AFK carries on a " + conv.route.Harness + " conversation has not been checked against an install yet, so this one is closed: send the task again and it is routed as a new one"))
		if !incompleteRepair {
			unreserve()
			return nil, nil, dec.Prompt
		}
	case res.OK:
		where := "ran here"
		switch {
		case next != nil && (res.Continued || (ho != nil && ho.Automatic)):
			where = fmt.Sprintf("same conversation · turn %d", next.offset+next.turns)
		case ho != nil && ho.Resume:
			where = fmt.Sprintf("resumed %s · turn %d", ho.FromRun, h.resume.cp.Turns+1)
		case ho != nil && ho.Rollover:
			where = "fresh session after the note"
		}
		lipgloss.Println(theme.LaunchText(res.Route, where, id, false, width))
		steps()
		fmt.Println()
		fmt.Println(strings.TrimRight(tui.CleanOutput(res.Output), "\n"))
		fmt.Println()
	default:
		lipgloss.Println(theme.WarnText("no answer: tried " + strings.Join(res.Tried, ", ")))
		if e := strings.TrimSpace(tui.CleanOutput(res.Error)); e != "" {
			lipgloss.Println(theme.NoteText(e))
		}
		if res.Continued || (follow != nil && next == conv) {
			// A follow-up that failed, or that no CLI was run for.
			// An overflow after tools ran is not a refused prompt.
			// Replaying it automatically could repeat a side effect.
			h.overflow = res.Continued && len(log.Steps) == 0 && failsig.Overflow(res.ErrorText)
			if res.Continued && len(log.Steps) > 0 && failsig.Overflow(res.ErrorText) {
				lipgloss.Println(theme.WarnText("context ran out after tool activity. Review the work before retrying or using /rollover"))
			}
			lipgloss.Println(theme.NoteText("the conversation is still open: send the task again, or /new for a fresh one"))
			if offer := h.switchOffer(dec.Flags.Repo, follow, res.Error); offer != "" {
				lipgloss.Println(theme.NoteText(offer))
			}
			draft = dec.Prompt
		} else if ho != nil && ho.Resume {
			lipgloss.Println(theme.NoteText("Checkpoint retained. Retry the draft or use /new to cancel resume."))
			draft = dec.Prompt
		} else if ho != nil {
			lipgloss.Println(theme.NoteText("the handoff note is kept for the next try: send the task again, /switch to pick another CLI, or /new to drop the note"))
			draft = dec.Prompt
		}
	}
	if fresh > 0 && route.Harness != "" {
		lipgloss.Println(theme.WarnText(compactedNote(route.Harness, fresh)))
	}
	// The route the record is for: the one that answered, or the one a
	// stopped turn was on. A stopped turn is part of its conversation, so
	// it has a record like any other turn of it.
	ranOn := res.Route
	if incompleteRepair {
		ranOn = check.route
	}
	if stopped && next != nil && next != conv {
		ranOn = route
	}
	if ranOn.Harness == "" {
		unreserve()
		if res.Launched {
			// A failed turn has no record, but it may have changed files:
			// /second reviews it, not an earlier one.
			h.last = &ranHere{prompt: dec.Prompt, snap: snap, tried: res.Tried, rec: runrec.Record{Exit: res.Exit}}
		}
		return nil, next, draft
	}
	if next == nil && res.Route.Harness != "" && following {
		// Say once why the next task won't be a follow-up.
		name := res.Route.Harness
		if !core.CanContinue(name) {
			h.once(name, "AFK can't carry on a conversation with "+name+" yet: each task there starts fresh")
		} else {
			h.once(name+"/id", name+" named no session for this run, so the next task starts fresh")
		}
	}
	exit := res.Exit
	if stopped {
		exit = 130
	}
	endRunEvents(evs, res.OK, stopped, exit, res.ErrorText)
	pre := dec.Pools.Headroom(ranOn.EntitlementPool)
	rc := tui.Receipt{Route: ranOn, ExitCode: exit, Duration: ended.Sub(started), PoolBefore: pre, InRepo: snap.OK()}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if pools, err := c.Pools(ctx); err == nil {
		rc.PoolAfter = pools.Headroom(ranOn.EntitlementPool)
	}
	cancel()
	ch := snap.Since()
	rc.Files, rc.Commits = ch.Files, ch.Commits
	rc.NoToolsReported = res.OK && !stopped && log.Done && !log.Errored && len(log.Steps) == 0
	lipgloss.Println(theme.ReceiptText(rc))
	if res.OK && !stopped && res.Attempts == 1 && follow == nil && ho == nil && ranOn.ProjectPick != "" {
		lipgloss.Println(theme.NoteText(strings.Join(strings.Fields(tui.CleanOutput(ranOn.ProjectPick)), " ")))
	}
	out := &ranHere{dir: dir, reservation: reservation, route: ranOn, rec: runrec.Record{
		ID: id, Where: "here", Route: ranOn.Redacted(), Exit: exit, Session: sess,
		StartedAt: runrec.Stamp(started), EndedAt: runrec.Stamp(ended),
		DurationS:  int64(ended.Sub(started).Round(time.Second) / time.Second),
		PoolBefore: tui.PctInt(pre), PoolAfter: tui.PctInt(rc.PoolAfter), FilesChanged: ch.Files, Commits: ch.Commits,
		Handoff: notePath, PromptHash: runrec.HashPrompt(dec.Prompt), Title: runTitle(c, dec.Flags.Repo, dec.Prompt), Headless: true,
		Dir: cwd, Context: recordContext(cx, compactions),
	}, prompt: dec.Prompt, snap: snap, tried: res.Tried}
	if res.OK {
		out.answer = tui.CleanOutput(res.Output)
		if !stopped {
			choice := tui.TurnChoice{
				Route: ranOn, Fallback: res.Attempts > 1, Continued: res.Continued, Rerouted: dec.Reroute, Handoff: ho != nil,
				HarnessSet: dec.Flags.Harness != "", ModelSet: dec.Flags.Model != "",
			}
			h.lastWhy = choice.Explanation()
			if alert := choice.CostAlert(); alert != "" && !res.Continued {
				lipgloss.Println(theme.WarnText(alert))
			}
			report := observed.Finish(dec.Prompt, out.answer, log.Done && !log.Errored)
			out.rec.Evidence = &report
			if pendingMemory != nil && res.Attempts == 1 {
				prompt := dec.Prompt
				if check != nil && check.repair {
					prompt = ""
				}
				pendingMemory.Area = observed.TaskArea(prompt)
			}
			if check != nil && rm.Stopped {
				report.Preset, report.Repair, report.Verdict = check.plan.Preset, check.repair, "cancelled"
				lipgloss.Println(theme.WarnText(report.CheckSummary()))
			} else if check != nil {
				h.verifyTurn(check, &report, res.Mode)
			}
			if gaps := report.Gaps(ch.Files); len(gaps) > 0 {
				label := "Check again"
				if check != nil {
					label = "Agent activity"
				}
				lipgloss.Println(theme.WarnText(label + " · " + strings.Join(gaps, ", ") + " · /evidence"))
			}
		}
	}
	if incompleteRepair {
		out.rec.Evidence = &evidence.Report{Preset: check.plan.Preset, Repair: true, Verdict: "incomplete"}
		out.rec.Task, out.rec.Previous = conv.task, conv.last
		lipgloss.Println(theme.WarnText("Repair stopped before verification · afk runs flight " + id))
	}
	if ho != nil && ho.Resume && (res.OK || (next != nil && next != conv)) {
		out.rec.ResumedFrom = ho.FromRun
	}
	h.last = out
	save := func() error {
		if err := out.save(); err != nil {
			return err
		}
		if err := h.remember(pendingMemory, out.rec); err != nil {
			lipgloss.Println(theme.NoteText("Project memory not saved."))
		}
		return nil
	}
	if next == nil {
		// A destination can answer without returning a resumable session.
		if ho != nil && ho.Task != "" {
			out.rec.Task, out.rec.Previous = ho.Task, ho.FromRun
		}
		if err := save(); err != nil && dir != "" {
			lipgloss.Println(theme.NoteText("run not saved: " + err.Error()))
		}
		return out, nil, draft
	}
	// The record's place in the conversation, among the records written.
	n := *next
	if n.saved == 0 {
		n.first = id
	}
	if n.task == "" {
		n.task = id
	}
	out.rec.Task, out.rec.Previous = n.task, n.last
	out.rec.Conversation, out.rec.Turn = n.first, n.saved+1
	if n.link > 1 {
		out.rec.Link = n.link
		if n.saved == 0 {
			out.rec.RolledFrom = n.rolledFrom
		}
	}
	if err := save(); err != nil {
		if dir != "" {
			lipgloss.Println(theme.NoteText("run not saved: " + err.Error()))
		}
		return out, next, draft
	}
	n.saved++
	n.last = id
	if res.OK && checkpointSource(out.rec) && sessionSettings(c, dec.Flags.Repo).SessionCheckpoints {
		if err := out.saveCheckpoint(&n); err != nil {
			lipgloss.Println(theme.WarnText("checkpoint not saved · " + tui.CleanOutput(err.Error())))
		}
	}
	return out, &n, draft
}

// pinned names what the flags pin a task to ("" for nothing): "the model
// opus", "grok", "grok / grok-5".
func pinned(f engine.RouteFlags) string {
	switch {
	case f.Harness != "" && f.Model != "":
		return f.Harness + " / " + f.Model
	case f.Model != "":
		return "the model " + f.Model
	}
	return f.Harness
}

// nextConversation is the conversation once a turn has ended. conv is the
// one the turn was given (nil for none), route and sess the route and the
// session id of its last attempt, id the run's id. A follow-up that failed
// leaves the conversation as it was, and so does a new one that never got
// going; a turn that was stopped is still part of it.
func nextConversation(conv *conversation, res oneshot.Result, stopped bool, route engine.Route, sess, id string) *conversation {
	if !res.OK && !stopped {
		return conv
	}
	if res.Continued && conv != nil {
		n := *conv
		n.turns++
		if session.ValidID(sess) {
			n.session = sess
		}
		if res.OK {
			n.route = res.Route
		}
		return &n
	}
	switch {
	case route.Harness != "" && core.CanContinue(route.Harness) && session.ValidID(sess):
		return &conversation{route: route, session: sess, first: id, turns: 1}
	case res.OK:
		// Answered by a CLI AFK can't carry on with.
		return nil
	}
	return conv
}

// openCLI gives the terminal to the chosen CLI, then prints the receipt
// and asks for a rating. It returns the CLI's exit code.
func openCLI(eng tui.Backend, dec tui.Decision, opt tui.Options, dark, motion bool, width int, theme tui.Theme) int {
	art := opt.Header != nil && opt.Header.Art
	s := sessionInfo{eng: eng, route: dec.Route, plan: dec.Plan, before: dec.Pools.Headroom(dec.Route.EntitlementPool), prompt: dec.Prompt, pick: dec.Pick}
	if p := dec.PassedOver; p != nil {
		s.passedOver = &runrec.RouteRef{Harness: p.Harness, Model: router.OutcomeKeyFor(p.Harness, p.CanonicalModel, p.Model, "").Model}
	}
	return s.run(func(id string) {
		lipgloss.Println(theme.LaunchText(dec.Route, "here", id, dec.Yolo, width))
		if n := core.KeyNote(dec.Route); n != "" {
			lipgloss.Println(theme.Warn.Render("  " + n))
		}
		if dec.Plan != nil && dec.Plan.ModeNote != "" {
			lipgloss.Println(theme.Dim.Render("  " + dec.Plan.ModeNote))
		}
		lipgloss.Println()
		lipgloss.Println(theme.HandoffText(dec.Route, art, width))
		lipgloss.Println()
		lipgloss.Println(theme.SessionRuleText(dec.Route))
	}, func() {
		lipgloss.Println(theme.EndRuleText())
		lipgloss.Println()
	}, func(receipt tui.Receipt, fill func() tui.Receipt, save func(string) error) {
		rm := tui.NewRating(receipt, fill, save, dark, motion).WithEsc(art, width, nil)
		if _, err := tea.NewProgram(rm).Run(); err != nil {
			fmt.Fprintln(os.Stderr, "afk:", err)
		}
	})
}

// engineFailure prints err and returns its exit code: 2 for a usage
// error (such as yolo in an untrusted directory), 3 for a CLI that is
// not installed, else 4.
func engineFailure(err error) int {
	fmt.Fprintln(os.Stderr, "afk:", strings.TrimSpace(err.Error()))
	switch code := core.ExitCode(err); code {
	case 2, 3:
		return code
	}
	return 4
}

// plainRun is the session without a card: a narrow or dumb terminal, or
// no terminal at all. ask is whether a person is there to rate the run;
// without one, the receipt goes to stderr and nothing reads stdin, so a
// script or a redirected afk never waits.
func plainRun(eng tui.Backend, args cli.Args, ask bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	ex, err := eng.Explain(ctx, args.Flags, args.Prompt)
	cancel()
	if err != nil {
		return engineFailure(err)
	}
	r := ex.Choice
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
	plan, err := eng.LaunchPlan(ctx, r, "interactive", ex.Mode, args.Pass, args.Prompt)
	cancel()
	var pe *engine.PlanError
	if errors.As(err, &pe) {
		fmt.Fprintf(os.Stderr, "afk: cannot start %s / %s: %s\n", r.Harness, r.Model, pe.Reason)
		return 4
	}
	if err != nil {
		return engineFailure(err)
	}
	if _, err := launch.BuildEnv(os.Environ(), plan.EnvSet, plan.EnvFrom, plan.EnvUnset); err != nil {
		fmt.Fprintf(os.Stderr, "afk: cannot start %s / %s: %s\n", r.Harness, r.Model, err)
		return 4
	}
	s := sessionInfo{eng: eng, route: r, plan: plan, before: r.PoolHeadroomPct, prompt: args.Prompt}
	return s.run(func(id string) {
		e := ""
		if r.Effort != "" {
			e = " (" + r.Effort + ")"
		}
		reason := r.Reason
		if len(reason) > 160 {
			reason = reason[:160]
		}
		fmt.Fprintf(os.Stderr, "afk: %s / %s%s — %s (run %s)\n", r.Harness, r.Model, e, reason, id)
		if n := core.KeyNote(r); n != "" {
			fmt.Fprintln(os.Stderr, "afk: "+n)
		}
		if plan.ModeNote != "" {
			fmt.Fprintln(os.Stderr, "afk: "+plan.ModeNote)
		}
		if plan.ConfigNote != "" {
			fmt.Fprintln(os.Stderr, "afk: "+plan.ConfigNote)
		}
		if plan.InstructionsNote != "" {
			fmt.Fprintln(os.Stderr, "afk: note: "+plan.InstructionsNote)
		}
	}, func() {}, func(receipt tui.Receipt, fill func() tui.Receipt, save func(string) error) {
		if !ask {
			fmt.Fprintln(os.Stderr, tui.ReceiptPlain(fill()))
			if err := save(""); err != nil {
				fmt.Fprintln(os.Stderr, "afk: run not saved:", err)
			}
			return
		}
		fmt.Println(tui.ReceiptPlain(fill()))
		if err := save(""); err != nil {
			fmt.Fprintln(os.Stderr, "afk: run not saved:", err)
		}
		fmt.Print(tui.RatingPlain() + " ")
		ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		outcome := tui.Ratings[strings.TrimSpace(ans)]
		if err := save(outcome); err != nil {
			fmt.Fprintln(os.Stderr, "afk: run not saved:", err)
		} else if outcome != "" {
			fmt.Println("    Saved.")
		}
	})
}

// sessionInfo is one launch: what to start and what to measure.
type sessionInfo struct {
	eng    tui.Backend
	route  engine.Route
	plan   *engine.LaunchPlan
	before *float64 // pool headroom when the card opened
	// prompt is the task the CLI starts with ("" for none), for the
	// record's hash of it. pick and passedOver are what the route card
	// says about AFK's pick (see runrec.Record.Pick).
	prompt     string
	pick       string
	passedOver *runrec.RouteRef
}

// run starts the CLI, then measures and records the session. The three
// hooks print around it: before (with the run id), after, and the receipt.
func (s sessionInfo) run(before func(id string), after func(), receipt func(tui.Receipt, func() tui.Receipt, func(string) error)) int {
	r, plan := s.route, s.plan
	dir, err := runrec.Dir()
	id := ""
	if err == nil {
		id, err = runrec.Reserve(dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "afk: this run will not be saved:", err)
		dir, id = "", runrec.Fallback()
	}
	unreserve := func() {
		if dir != "" {
			_ = os.Remove(filepath.Join(dir, id+".json"))
		}
	}

	env, err := launch.BuildEnv(os.Environ(), plan.EnvSet, plan.EnvFrom, plan.EnvUnset)
	if err == nil {
		env, err = launch.ResolveRefs(context.Background(), env, plan.EnvRef, homeDir())
	}
	if err != nil {
		unreserve()
		fmt.Fprintln(os.Stderr, "afk: not starting", r.Harness+":", err)
		return 4
	}
	cwd := plan.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	argv0, err := lookArgv0(plan.Argv[0], env)
	if err != nil {
		unreserve()
		fmt.Fprintln(os.Stderr, "afk:", err)
		return 127
	}
	before(id)
	hc := core.New().In(cwd)
	// A local model is held for the session (its server started first
	// when AFK stopped it for being idle).
	release, lerr := hc.LeaseLocal(context.Background(), r, func(s string) { fmt.Fprintln(os.Stderr, s) })
	if lerr != nil {
		unreserve()
		fmt.Fprintln(os.Stderr, "afk: not starting", r.Harness+":", lerr)
		return 4
	}
	defer release()
	chosen := core.RouteEvent("route.chosen", r)
	chosen.Where, chosen.Dir, chosen.Text = "open", cwd, "AFK opens "+routeLabel(r)
	hc.Fire(chosen)
	started := chosen
	started.Event, started.Text = "run.start", routeLabel(r)+" started"
	hc.Fire(started)
	snap := gitstat.Take(cwd)
	pre := s.before
	if pre == nil {
		pre = r.PoolHeadroomPct
	}
	launch.PrepareDirs(plan.EnvSet)
	spec := launch.Spec{Argv: append([]string{argv0}, plan.Argv[1:]...), Env: env, Dir: cwd, TTY: os.Stdin}
	saved, _ := term.GetState(os.Stdin.Fd())
	res, runErr := launch.Run(spec)
	spec.Env, env = nil, nil
	if saved != nil {
		_ = term.Restore(os.Stdin.Fd(), saved)
	}
	if runErr != nil {
		unreserve()
		fmt.Fprintln(os.Stderr, "afk:", runErr)
		failed := res
		if failed.ExitCode == 0 {
			failed.ExitCode = 127
		}
		fireOpenEnd(hc, chosen, failed, runErr)
		return 127
	}
	after()
	fireOpenEnd(hc, chosen, res, nil)

	rec := runrec.Record{
		ID: id, Where: "here", Route: r.Redacted(), Exit: res.ExitCode,
		StartedAt: runrec.Stamp(res.Started), EndedAt: runrec.Stamp(res.Ended),
		DurationS:  int64(res.Duration().Round(time.Second) / time.Second),
		PoolBefore: tui.PctInt(pre),
		PromptHash: runrec.HashPrompt(s.prompt), Pick: s.pick, PassedOver: s.passedOver,
	}
	rc := tui.Receipt{Route: r, ExitCode: res.ExitCode, Signal: res.Signal, Duration: res.Duration(), PoolBefore: pre, InRepo: snap.OK()}
	fill := func() tui.Receipt {
		out := rc
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if pools, err := s.eng.Pools(ctx); err == nil {
			out.PoolAfter = pools.Headroom(r.EntitlementPool)
		}
		ch := snap.Since()
		out.Files, out.Commits = ch.Files, ch.Commits
		rec.PoolAfter, rec.FilesChanged, rec.Commits = tui.PctInt(out.PoolAfter), ch.Files, ch.Commits
		return out
	}
	save := func(outcome string) error {
		if dir == "" {
			return errors.New("no place for run records")
		}
		rec.Outcome = nil
		if outcome != "" {
			o := outcome
			rec.Outcome = &o
		}
		_, err := runrec.Write(dir, rec)
		return err
	}
	receipt(rc, fill, save)
	return res.ExitCode
}

// fireOpenEnd fires run.end (and run.failed) for a CLI AFK opened for
// you. Ending it with Ctrl-C or a signal is stopping it, not a failure.
func fireOpenEnd(c *core.Core, e hooks.Event, res launch.Result, runErr error) {
	secs := int64(res.Duration().Round(time.Second) / time.Second)
	exit := res.ExitCode
	name := routeLabel(engine.Route{Harness: e.CLI, Model: e.Model})
	e.Event, e.Exit, e.DurationS = "run.end", &exit, &secs
	switch {
	case exit == 0:
		e.Outcome, e.Text = "ok", name+" finished in "+hooks.Duration(secs)
	case exit == 130 || res.Signal != "":
		e.Outcome, e.Text = "stopped", name+" was stopped after "+hooks.Duration(secs)
	default:
		e.Outcome, e.Text = "failed", fmt.Sprintf("%s exited with %d after %s", name, exit, hooks.Duration(secs))
	}
	if runErr != nil {
		e.Outcome, e.Error = "failed", runErr.Error()
		e.Text = name + " couldn't be run: " + runErr.Error()
	}
	c.Fire(e)
	if e.Outcome == "failed" {
		e.Event = "run.failed"
		c.Fire(e)
	}
}

func routeLabel(r engine.Route) string {
	if r.Model == "" {
		return r.Harness
	}
	return r.Harness + " / " + r.Model
}

// lookArgv0 resolves a bare command name on the child's PATH; the engine
// normally gives an absolute path already.
func lookArgv0(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, d := range filepath.SplitList(v) {
				// Never the current directory: see harness.Locate.
				if !filepath.IsAbs(d) {
					continue
				}
				p := filepath.Join(d, name)
				if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return p, nil
				}
			}
		}
	}
	return "", fmt.Errorf("cannot find %s on PATH", name)
}

// yoloBlock is why yolo can't be turned on in this directory, or "".
func yoloBlock(eng tui.Backend, repo string) string {
	c, ok := eng.(*core.Core)
	if !ok {
		return ""
	}
	if repo == "" {
		repo = c.Cwd
	}
	s, err := c.LoadSettings(repo)
	if err != nil {
		return err.Error()
	}
	if err := config.CheckYolo(s, c.Home, c.Cwd); err != nil {
		return err.Error()
	}
	return ""
}

// helpCommands are the commands afk help <command> and <command> ...
// --help show the help of.
var helpCommands = []string{"harness", "harnesses", "bench", "config", "trust", "pools", "rules", "instructions",
	"skills", "mcp", "acp", "status", "keys", "serve", "host", "web", "worktrees", "runs", "race", "pilot", "autopilot", "bg", "queue", "sessions", "resume", "attach", "logos",
	"update", "report", "insights", "safety", "assist", "hooks", "pack", "packs", "secret", "secrets", "advise", "gateway", "state", "local", "hermes"}

// flatHelp are the commands whose subcommands have no help of their own:
// a --help after one of their subcommands shows the command's. Others
// (bench mine, harness adopt, mcp serve, ...) print their own, more
// specific help, and are left to.
var flatHelp = []string{"keys", "secret", "secrets", "queue", "instructions", "runs", "pools", "trust",
	"rules", "config", "pack", "packs", "hooks", "mcp", "host", "web"}

// helpArgs turns "afk help <command>", and a -h or --help anywhere after a
// command's subcommand ("afk keys add --help"), into "afk <command>
// --help". Without this, "help keys" was a prompt of two words and started
// a run, and a subcommand's --help was an unknown option. A --help after
// "--" is left alone, and so is one after the server's name in "afk mcp
// add" or after the event in "afk hooks add": it belongs to the command
// they run.
func helpArgs(argv []string) []string {
	if len(argv) >= 2 && argv[0] == "help" && slices.Contains(helpCommands, argv[1]) {
		return []string{argv[1], "--help"}
	}
	if len(argv) < 3 || !slices.Contains(flatHelp, argv[0]) {
		return argv
	}
	if argv[0] == "mcp" && argv[1] != "add" {
		return argv // mcp serve and mcp tools have help of their own
	}
	limit := len(argv)
	if (argv[0] == "mcp" || argv[0] == "hooks") && argv[1] == "add" {
		limit = 3 // afk mcp add --help, afk hooks add --help
	}
	for _, a := range argv[1:limit] {
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" {
			return []string{argv[0], "--help"}
		}
	}
	return argv
}
