package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/pilot"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

var pilotHelp = pilotHelpOn("linux", `afk pilot — ask AFK from a desktop companion

  afk pilot            open the ESC panel on Sway or Hyprland, to search and read
                       the web by voice. Elsewhere, or without Quickshell or
                       Chromium, open the text companion
  afk pilot drive ["GOAL"]
                       do a goal on this desktop with your mouse and keyboard
                       (Linux, Wayland, shows its terms and asks first)
  afk pilot stop       stop what drive is doing, or the ESC panel (Linux), which
                       needs a desktop shortcut to this command
  afk pilot mute       turn the microphone of drive off, or on again
  afk pilot --text     open the text companion in the default browser
  afk pilot talk       keep a conversation in this terminal (Linux)
                       type or use /voice, /speak for optional local readback
  afk pilot inspect    list Linux windows and check controls in one (read-only)
  afk pilot stop-test  test a global Stop shortcut on Linux (asks first)
  afk pilot writer     insert and preview exact text without a model
                       (temporary LibreOffice Writer, Linux Wayland, terminal approvals)
  afk pilot writer --compose
                       choose auto for one reviewed AFK turn or a local Ollama tag
  afk pilot voice      transcribe one short recording on this computer's CPU
                       (Linux, whisper.cpp, asks before recording)
  afk pilot voice bench  compare local speech models for voice --auto
  afk pilot --print    print a private, single-use link to the text companion
                       instead (valid 2 minutes)

The ESC panel shows its terms and opens no microphone or website before you
press Start and test your Stop key. Recognition stays on this computer.
Google gets a search only after you allow its exact words. A session lasts
up to 30 minutes.

In the text companion, choose Float in a browser with Document
Picture-in-Picture to keep Pilot above other windows. Keep the original tab
open. Review the model and cost before each send. Local only restricts the
model to a local engine. One text answer per approval, in an empty folder
with tools and MCP off. The browser companion has no screen or microphone
access. Stop with Quit or Ctrl+C. Idle sessions expire after 30 minutes. No
afk host or web.enabled setting is needed.
`)

// pilotHelpOn is a help text with what is different on Windows.
func pilotHelpOn(system, help string) string {
	if system != "windows" {
		return help
	}
	return strings.ReplaceAll(help, "(Linux, Wayland", "(Windows")
}

func pilotCmd(args []string, out, errs io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprint(out, pilotHelp)
		return 0
	}
	if len(args) > 0 && args[0] == "talk" {
		return pilotTalk(args[1:], out, errs)
	}
	if len(args) > 0 && args[0] == "drive" {
		return pilotDriveCmd(args[1:], out, errs)
	}
	if len(args) == 1 && args[0] == "mute" {
		if err := mutePilot(); err != nil {
			fmt.Fprintln(errs, "afk pilot mute:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "writer" {
		switch {
		case len(args) == 1:
			return pilotWriter(out, errs, false)
		case len(args) == 2 && args[1] == "--compose":
			return pilotWriter(out, errs, true)
		}
	}
	if len(args) > 0 && args[0] == "voice" {
		return pilotVoice(args[1:], out, errs)
	}
	if len(args) == 1 && args[0] == "inspect" {
		if err := inspectPilot(context.Background(), os.Stdin, out, desktop.Discover); err != nil {
			fmt.Fprintln(errs, "afk pilot inspect:", err)
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "stop-test" {
		if runtime.GOOS != "linux" {
			fmt.Fprintln(errs, "The Pilot Stop test requires Linux.")
			return 1
		}
		if err := pilotStopTest(os.Stdin, out, desktop.TestStop); err != nil {
			fmt.Fprintln(errs, "afk pilot stop-test:", err)
			return 1
		}
		return 0
	}
	return pilotWays{check: checkNativePilot, native: openNativePilot, stop: stopPilot, text: pilotText}.open(args, out, errs)
}

// pilotAbsent says what native Pilot lacks on this computer, or nothing if this is no
// desktop for it at all. Only this very error, not one around it, lets a bare afk pilot
// open the text companion instead.
type pilotAbsent string

func (a pilotAbsent) Error() string { return string(a) }

// pilotWays are the ways to open Pilot. Tests replace them.
type pilotWays struct {
	check  func() error // whether native Pilot can open. It starts nothing
	native func(out, errs io.Writer) int
	stop   func() error
	text   func(link bool, out, errs io.Writer) int
}

func (w pilotWays) open(args []string, out, errs io.Writer) int {
	mode := strings.Join(args, " ")
	if len(args) > 1 || len(args) == 1 && !slices.Contains([]string{"stop", "--text", "--print"}, mode) {
		fmt.Fprint(errs, pilotHelp)
		return 2
	}
	switch mode {
	case "stop":
		if err := w.stop(); err != nil {
			fmt.Fprintln(errs, "afk pilot stop:", err)
			return 1
		}
		return 0
	case "":
		err := w.check()
		if err == nil {
			return w.native(out, errs) // whatever comes of it, there is no second try
		}
		absent, ok := err.(pilotAbsent)
		if !ok {
			fmt.Fprintln(errs, "afk pilot:", err, "Or run afk pilot --text for the text companion.")
			return 1
		}
		if absent != "" { // not on out, where a line means that Pilot is open
			fmt.Fprintf(errs, "afk pilot: %s. Opening the text companion instead.\n", absent)
		}
	}
	return w.text(mode == "--print", out, errs)
}

var pilotDriveHelp = pilotHelpOn("linux", `afk pilot drive — say what you want done and watch it happen (Linux, Wayland)

  afk pilot drive [--monitor NAME] [--local] [--no-voice] ["GOAL"]

A model that AFK's router picks sees pictures of one monitor and uses your
mouse and keyboard. First you see which model gets the pictures and what that
costs, and nothing starts before you type yes.

  --monitor  use this monitor. Without it, AFK asks if you have more than one
  --local    send pictures only to a model on this computer
  --no-voice neither listen nor speak

With a microphone and a speech model you can also talk with AFK, from your yes
on. It starts a goal that it heard only after a second yes. The first screen
says what it hears, and Ctrl+T in its window mutes it. In the settings (afk,
Config, Pilot) you choose keys that stop it or mute it from any window.

While it works, any line you type corrects it. Type stop, press Ctrl+C or
your Stop key to stop at once. After a goal, type the next one
or end. Pilot saves no goals or pictures. Your model's CLI has its own rules.
`)

func pilotDriveCmd(args []string, out, errs io.Writer) int {
	if len(args) == 1 && args[0] == "help" {
		args = []string{"--help"}
	}
	fs := flag.NewFlagSet("drive", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	monitor, local := fs.String("monitor", "", ""), fs.Bool("local", false, "")
	quiet := fs.Bool("no-voice", false, "")
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(out, pilotDriveHelp)
		return 0
	case err != nil:
		fmt.Fprint(errs, pilotDriveHelp)
		return 2
	}
	return pilotDriveOn(strings.TrimSpace(strings.Join(fs.Args(), " ")), *monitor, *local, !*quiet, errs)
}

func pilotText(link bool, out, errs io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := core.New()
	c.NoTerminal = true
	var dir string
	defer func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}()
	err := pilot.Serve(ctx, pilotReview(c), func(address string) error {
		if link {
			_, err := fmt.Fprintln(out, address)
			return err
		}
		// Each invocation gets its own private redirect, even if afk web is
		// opening at the same time. Never put the secret in the opener's argv.
		var err error
		dir, err = os.MkdirTemp("", "afk-pilot-link-")
		if err != nil {
			return err
		}
		if err := openBrowser(config.Paths{State: dir}, address); err != nil {
			return fmt.Errorf("%w. Run afk pilot --print to open the link yourself", err)
		}
		fmt.Fprintln(out, "Pilot opened in your browser. Keep this terminal open or press Ctrl+C to quit.")
		return nil
	})
	if err != nil {
		fmt.Fprintln(errs, "afk pilot:", err)
		return 1
	}
	return 0
}

func pilotStopTest(in io.Reader, out io.Writer, run func(context.Context, chan<- string) error) error {
	fmt.Fprintln(out, "Pilot · Global Stop test · Linux")
	fmt.Fprintln(out, "This asks your desktop for one global shortcut. It may remember your choice.")
	fmt.Fprintln(out, "Only this test can be stopped. No app control, screen access or model calls.")
	fmt.Fprint(out, "Type test to continue or press Enter to cancel › ")
	line, err := bufio.NewReader(io.LimitReader(in, 32)).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "test" {
		fmt.Fprintln(out, "Cancelled.")
		return nil
	}
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	fmt.Fprintln(out, "If prompted, choose a shortcut for Stop AFK Pilot. 90 seconds total. Ctrl+C cancels.")
	ready := make(chan string, 1)
	// Closing ready publishes the result after any queued instruction.
	// Even an immediate activation must not overtake the prompt.
	var result error
	go func() {
		result = run(ctx, ready)
		close(ready)
	}()
	for trigger := range ready {
		if trigger != "" {
			fmt.Fprintf(out, "Press %s to stop the test.\n", trigger)
		} else {
			fmt.Fprintln(out, "Press the shortcut assigned to Stop AFK Pilot.")
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("test timed out without a verified Stop")
	}
	if ctx.Err() != nil {
		return errors.New("test cancelled")
	}
	if result != nil {
		return result
	}
	fmt.Fprintln(out, "Stop received. Test session closed. No active shortcut in Pilot.")
	return nil
}

func inspectPilot(ctx context.Context, in io.Reader, out io.Writer, discover func(context.Context) (desktop.Inventory, error)) error {
	fmt.Fprintln(out, "Pilot · Linux desktop inspection · read-only")
	fmt.Fprintln(out, "Local only. No screenshots, field values, model calls or desktop actions.")
	list, err := discover(ctx)
	if err != nil {
		return err
	}
	portal := "unconfirmed"
	if list.ShortcutPortal {
		portal = "advertised"
	}
	fmt.Fprintf(out, "Global shortcut portal %s · test separately with afk pilot stop-test\n", portal)
	if list.Partial {
		fmt.Fprintln(out, "Partial list. Some apps did not respond or could not be identified.")
	}
	if len(list.Windows) == 0 {
		fmt.Fprintln(out, "No visible windows found through AT-SPI. Open an accessible app and try again.")
		return nil
	}
	fmt.Fprintln(out, "\nChoose a window. App names are process hints. Titles stay private.")
	seen := make(map[uint32]bool)
	for _, w := range list.Windows {
		if seen[w.PID] {
			fmt.Fprintln(out, "Some windows share a process. Press Enter to cancel if unsure.")
			break
		}
		seen[w.PID] = true
	}
	for i, w := range list.Windows {
		state := ""
		if w.Active {
			state = "  · active"
		}
		fmt.Fprintf(out, "%3d  %-20s  PID %d%s\n", i+1, w.App, w.PID, state)
	}
	fmt.Fprint(out, "Window number (Enter to cancel) › ")
	line, err := bufio.NewReader(io.LimitReader(in, 33)).ReadString('\n')
	if len(line) > 32 {
		return errors.New("window selection too long")
	}
	if err != nil && err != io.EOF {
		return errors.New("could not read selection")
	}
	if err == io.EOF || strings.TrimSpace(line) == "" {
		fmt.Fprintln(out, "Cancelled.")
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(list.Windows) {
		return errors.New("choose a listed window number")
	}
	w := list.Windows[n-1]
	controls, err := w.Inspect(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nWindow %d · %s · reported controls\n", n, w.App)
	show := func(label string, counts desktop.Counts) {
		fmt.Fprintln(out, label)
		fmt.Fprintf(out, "  Editable fields  %d\n  Buttons          %d\n  Toggles          %d\n", counts.Fields, counts.Buttons, counts.Toggles)
	}
	if controls.Enabled != (desktop.Counts{}) || controls.Unconfirmed == (desktop.Counts{}) {
		show("Reported enabled", controls.Enabled)
	}
	if controls.Unconfirmed != (desktop.Counts{}) {
		show("Enabled state unconfirmed", controls.Unconfirmed)
	}
	fmt.Fprintln(out, "Limited to supported controls. Pilot has no permission to act.")
	return nil
}

const pilotOpenKey = "pilot.open"

// pilotWindow is what the control panel starts. Its question and description are about the
// text companion in a browser, without a microphone, so it must not open native Pilot.
func pilotWindow(exe string) *exec.Cmd { return exec.Command(exe, "pilot", "--text") }

// Run separately so leaving the TUI doesn't tear down the user's window.
// Wait for the opener's acknowledgement instead of claiming success when
// only the process started.
func openPilot(ctx context.Context) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := pilotWindow(exe)
	detach(cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	ready := make(chan bool, 1)
	go func() {
		ready <- bufio.NewScanner(pipe).Scan()
		_ = cmd.Wait()
	}()
	select {
	case ok := <-ready:
		if !ok {
			return "", errors.New("could not open Pilot. Try afk pilot --print in a terminal")
		}
		return "Pilot opened in your browser. Choose Quit to close it.", nil
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return "", ctx.Err()
	}
}

func pilotReview(parent *core.Core) pilot.Review {
	return pilotTaskReview(parent, "")
}

func pilotTaskReview(parent *core.Core, task string) pilot.Review {
	return pilotReviewWith(parent, task, pilotRun)
}

type pilotRunner func(context.Context, *core.Core, engine.RouteFlags, string, engine.Route) (string, error)

func pilotReviewWith(parent *core.Core, task string, run pilotRunner) pilot.Review {
	return pilotReviewFlags(parent, engine.RouteFlags{Task: task}, run)
}

// pilotReviewFlags is pilotReviewWith for a caller that says more about
// the route it needs. The answer mode and cost limits are always Pilot's.
func pilotReviewFlags(parent *core.Core, want engine.RouteFlags, run pilotRunner) pilot.Review {
	// Apply the existing config override only to this Core. Both the
	// review and the fresh launch decision must rank eligible routes
	// without a metered model crowding out an available plan.
	c := parent.In(parent.Cwd)
	c.NoVendorUsage = true
	c.Getenv = func(name string) string {
		if name == "AFK_ROUTER_ALLOW_METERED_API" {
			return "off"
		}
		if parent.Getenv == nil {
			return ""
		}
		return parent.Getenv(name)
	}
	return func(ctx context.Context, text string, local bool) (pilot.Offer, error) {
		flags := want
		flags.Perm, flags.NotYourPin = "answer", true
		var rejected []string
		if want.Pools != nil {
			rejected = slices.Clone(want.Pools.Avoid)
		}
		if local {
			flags.Pools = &engine.PoolLimits{Only: []string{router.LocalPool}}
		}
		dir, err := os.MkdirTemp("", "afk-pilot-")
		if err != nil {
			return pilot.Offer{}, err
		}
		defer os.RemoveAll(dir)
		picker := c.In(dir)
		pick, _, err := picker.PickRoute(ctx, flags, text)
		if err != nil {
			if local {
				return pilot.Offer{}, errors.New("No local model available. Check afk local engines and Claude Code, or turn off Local only to review other routes.")
			}
			return pilot.Offer{}, err
		}
		for {
			why := pilotPlanCheck(ctx, picker, pick)
			if why == nil && want.Pictures {
				adapter, _ := harness.Lookup(pick.Harness)
				why = pilotScriptCheck(pick.Harness, harness.Locate(picker.Harness, adapter))
			}
			if why == nil {
				break
			}
			// Leave ambiguous native plans out of this review while keeping
			// other plans and separately configured endpoints eligible.
			if local || ctx.Err() != nil || pick.EntitlementPool == "" || slices.Contains(rejected, pick.EntitlementPool) {
				return pilot.Offer{}, why
			}
			rejected = append(rejected, pick.EntitlementPool)
			flags.Pools = &engine.PoolLimits{Avoid: rejected}
			pick, _, err = picker.PickRoute(ctx, flags, text)
			if err != nil {
				return pilot.Offer{}, why
			}
		}
		offer, err := pilotDestination(pick, local)
		if err != nil {
			return pilot.Offer{}, err
		}
		offer.Run = func(ctx context.Context) (string, error) {
			return run(ctx, c, flags, text, pick)
		}
		return offer, nil
	}
}

// A catalog price is insufficient when the native CLI may be pointed
// elsewhere. Check both the preview and the final pre-spawn boundary.
// Local and gateway routes have their own scrubbed environment.
func pilotPlanCheck(ctx context.Context, c *core.Core, r engine.Route) error {
	if r.IsLocal() || r.IsGateway() {
		return nil
	}
	var names []string
	switch r.Harness {
	case "claude":
		names = []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_IDENTITY_TOKEN", "ANTHROPIC_IDENTITY_TOKEN_FILE", "CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}
	case "codex":
		names = []string{"CODEX_API_KEY", "OPENAI_BASE_URL", "CODEX_BASE_URL"}
	}
	for _, name := range names {
		if c.Getenv != nil && c.Getenv(name) != "" {
			return fmt.Errorf("Pilot cannot verify the %s plan while %s is set. Check the provider settings or try Local only.", r.Harness, name)
		}
	}
	if r.Harness == "codex" {
		// A stale plan probe or unrecognized output could hide an API-key
		// login. Ask the CLI itself, never the contents of its auth file.
		var confirmed bool
		if c.CodexLogin != nil {
			confirmed = c.CodexLogin(ctx) == "chatgpt"
		} else if c.Live {
			mode, answered := harness.CodexLogin(ctx, c.Harness)
			confirmed = answered && mode == "chatgpt"
		}
		if !confirmed {
			return errors.New("Pilot could not confirm a ChatGPT plan. Check codex login status or try Local only.")
		}
	}
	return ctx.Err()
}

// pilotScriptCheck refuses a CLI that is a batch file and is given the prompt on its
// command line. cmd.exe reads that line again: it drops all after the first line, and what
// follows a quote and an & would run as a command. Such text can come from the screen.
func pilotScriptCheck(cli, path string) error {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".cmd" && ext != ".bat" || core.CanStayOpen(cli) {
		return nil
	}
	return fmt.Errorf("Pilot can't use %s here, because it is installed as a %s file and Windows could run parts of a prompt as commands. Install it as an .exe.", cli, ext)
}

func pilotDestination(r engine.Route, local bool) (pilot.Offer, error) {
	blocked := errors.New("Pilot needs an eligible plan, verified free model or local engine. Metered and extra usage are off.")
	if r.Harness == "" || r.Model == "" || r.ExtraUsage || r.MeteredByYou || r.PoolQuotaSource == router.SourceAPIKey || local && !r.IsLocal() {
		return pilot.Offer{}, blocked
	}
	o := pilot.Offer{Harness: r.Harness, Model: r.Model, Effort: r.Effort}
	switch {
	case r.IsLocal():
		if r.Engine == "" || r.CostClass != "local" || !router.IsLoopbackURL(r.EngineURL) {
			return pilot.Offer{}, blocked
		}
		o.Destination, o.Cost = "Local engine · "+r.EngineURL, "Local"
	case r.IsGateway():
		u, err := url.Parse(r.GatewayURL)
		if err != nil || u.Hostname() == "" || !r.CanRestartEndpoint() {
			return pilot.Offer{}, blocked
		}
		o.Destination, o.Cost = "Gateway · "+u.Host, "Free"
		if r.CostClass == "gateway-subscription" {
			o.Cost = "Gateway plan"
		}
	case r.CostClass == "subscription":
		o.Destination, o.Cost = r.Harness+" · own sign-in", "Plan"
	case r.CostClass == "free":
		o.Destination, o.Cost = r.Harness+" · remote provider", "Free"
	default:
		return pilot.Offer{}, blocked
	}
	return o, nil
}

func pilotRun(ctx context.Context, c *core.Core, flags engine.RouteFlags, text string, pick engine.Route) (string, error) {
	return pilotRunTurn(ctx, c, flags, text, text, pick, nil)
}

func pilotRunTurn(ctx context.Context, c *core.Core, flags engine.RouteFlags, current, prompt string, pick engine.Route, emit func(string)) (string, error) {
	return pilotPrint(ctx, c, pick, core.PrintRequest{Flags: flags, Prompt: prompt, CurrentTask: &current, Line: pilotAnswerLines(ctx, pick, emit)})
}

// pilotPrint runs turn on the reviewed route only, and records the run.
func pilotPrint(ctx context.Context, c *core.Core, pick engine.Route, turn core.PrintRequest) (string, error) {
	dir, err := os.MkdirTemp("", "afk-pilot-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	began := time.Now()
	req := core.PrintRequest{
		Where: "pilot", Flags: turn.Flags, Prompt: turn.Prompt, CurrentTask: turn.CurrentTask,
		Pictures: turn.Pictures, Turns: turn.Turns, Line: turn.Line, Stop: func() bool { return true },
		BeforeAttempt: func(ctx context.Context, r engine.Route) error {
			if _, err := pilotDestination(r, false); err != nil {
				return err
			}
			if !pick.SameAs(r) || !pick.SameLaunch(r) || pick.GatewayIdentity != r.GatewayIdentity || pick.CostClass != r.CostClass || pick.EntitlementPool != r.EntitlementPool || pick.Effort != r.Effort {
				return errors.New("The route changed. Review the new destination before sending.")
			}
			return ctx.Err()
		},
		BeforeStart: func(ctx context.Context) error {
			if pick.IsLocal() && pick.Engine == "ollama" && !router.ConfirmLocalOllama(ctx, pick.EngineURL, pick.Model) {
				return errors.New("Pilot could not confirm that the reviewed Ollama tag still runs locally. No prompt sent.")
			}
			return pilotPlanCheck(ctx, c, pick)
		},
	}
	// Force a fresh gateway listing and verify endpoint identity and price.
	if pick.CanRestartEndpoint() {
		req.Flags.Harness, req.Flags.Model = pick.Harness, pick.Model
		req.RestartOn = &pick
	}
	result, err := c.In(dir).Print(ctx, req, nil)
	if err != nil {
		return "", err
	}
	if result.Launched {
		runs := runrec.DirFor(c.Home, c.Getenv)
		if id, err := runrec.Reserve(runs); err == nil {
			record := runrec.Record{ID: id, Where: "pilot", Route: pick.Redacted(), Exit: result.Exit,
				StartedAt: runrec.Stamp(began), EndedAt: runrec.Stamp(time.Now()), DurationS: int64(time.Since(began).Round(time.Second) / time.Second)}
			if _, err := runrec.Write(runs, record); err != nil {
				_ = os.Remove(filepath.Join(runs, id+".json"))
			}
		}
	}
	if !result.OK && result.Error != "" {
		return "", errors.New(result.Error)
	}
	if !result.OK || strings.TrimSpace(result.Output) == "" {
		return "", errors.New("The harness returned no answer. Check afk harness and review again.")
	}
	return result.Output, nil
}
