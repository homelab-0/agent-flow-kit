package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

const poolsUsage = `afk pools — plan and gateway pools

  afk pools [--json]
      each pool's state, how much is left, and where a measured window is
      heading at the rate so far (resets with quota unused, or runs out
      before its reset)

  afk pools --line
      every plan on one line, for tmux, Starship or any status bar:
        claude 38% left ! · codex 71% left ↻4h · grok ? · agy 55% left
      "!" marks a plan heading to run out before its reset, "↻" one that
      resets soon, "?" one whose CLI reports no usage

  afk pools --waybar
      the same as JSON for a Waybar custom module: text, tooltip, class
      (ok, warning, critical, unknown) and percentage

  afk pools check [--json]
      print the limit alerts that are new since the last check, one per
      line, and nothing when there are none (so it suits a timer). An
      alert is raised once per window. See [alerts] in config.toml.

  afk pools clear [<pool>...] [--dry-run] [--json]
      forget recorded failures, so routing uses those pools again now:
      the named pools, or with none named, every pool and model mark

A failed run sets its pool aside for a while (sign-in 24 h, quota 1 h,
anything else 15 min). Clear a mark when it was wrong, or once you have
signed in again. afk --explain shows each pool's state.

The figures are the ones each CLI reports, reused for five minutes. No
prompt is ever sent to read usage.
`

func poolsCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) > 0 && (argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help") {
		fmt.Fprint(stdout, poolsUsage)
		return 0
	}
	if len(argv) == 0 || strings.HasPrefix(argv[0], "--") || argv[0] == "list" {
		if len(argv) > 0 && argv[0] == "list" {
			argv = argv[1:]
		}
		return poolsList(core.New(), argv, stdout, stderr)
	}
	if argv[0] == "check" {
		return poolsCheck(core.New(), argv[1:], stdout, stderr)
	}
	if argv[0] != "clear" {
		fmt.Fprintf(stderr, "afk pools: unknown command %q\n%s", argv[0], poolsUsage)
		return 2
	}
	f, err := parseConfigFlags(argv[1:])
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 2
	}
	home, _ := os.UserHomeDir()
	path := router.ProbeEnv{Home: home, Getenv: os.Getenv}.SignalsPath()
	removed, err := router.ClearSignals(path, f.args, f.dryRun)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	if removed == nil {
		removed = []string{}
	}
	if f.json {
		return printJSON(stdout, stderr, map[string]any{"cleared": removed, "dry_run": f.dryRun, "signals": path})
	}
	verb := "Cleared"
	if f.dryRun {
		verb = "Would clear"
	}
	if len(removed) == 0 {
		fmt.Fprintln(stdout, "Nothing to clear: no failure is recorded for", describe(f.args))
		return 0
	}
	fmt.Fprintf(stdout, "%s %s.\n", verb, strings.Join(removed, ", "))
	return 0
}

func describe(pools []string) string {
	if len(pools) == 0 {
		return "any pool."
	}
	return strings.Join(pools, ", ") + "."
}

// poolsList prints every pool, with its pacing line when it has one; or,
// with --line or --waybar, the plans on one line for a status bar.
func poolsList(c *core.Core, argv []string, stdout, stderr io.Writer) int {
	var asJSON, line, waybar bool
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		case "--line":
			line = true
		case "--waybar":
			waybar = true
		default:
			fmt.Fprintf(stderr, "afk pools: unknown argument %q (afk pools --help)\n", a)
			return 2
		}
	}
	if (asJSON && (line || waybar)) || (line && waybar) {
		fmt.Fprintln(stderr, "afk pools: --json, --line and --waybar are one at a time")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// A status bar runs these every minute or so. They use the sign-in
	// answers of the last five minutes and don't start every CLI's
	// status command each time.
	c.ReuseSignIn = c.ReuseSignIn || line || waybar
	p, err := c.Probe(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	if asJSON {
		return printJSON(stdout, stderr, p)
	}
	st, serr := c.LoadSettings(c.Cwd)
	pacing := true
	if serr == nil {
		pacing = st.Pacing
	}
	now := c.Now()
	report := poolsText(p, now, time.Local, pacing)
	if !line && !waybar {
		fmt.Fprint(stdout, report)
		return 0
	}
	if serr != nil {
		fmt.Fprintln(stderr, "afk pools:", serr)
		return 1
	}
	rs, err := probeReadings(p)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	res := alerts.Evaluate(rs, st.Alerts, now, time.Local)
	// A status bar already calls this every minute or so, which is all
	// the scheduling desktop alerts need.
	fireAlerts(c, st, res, now)
	if note := sendDesktop(ctx, c, st.Alerts, res, now, false); note != "" {
		fmt.Fprintln(stderr, "afk:", note)
	}
	if waybar {
		return printJSON(stdout, stderr, alerts.ForWaybar(rs, res, st.Alerts, report, now))
	}
	fmt.Fprintln(stdout, alerts.Line(rs, st.Alerts, now))
	return 0
}

// poolsCheck prints the limit alerts that are new since the last check.
func poolsCheck(c *core.Core, argv []string, stdout, stderr io.Writer) int {
	f, err := parseConfigFlags(argv)
	if err == nil && (len(f.args) > 0 || f.dryRun) {
		err = fmt.Errorf("afk pools check takes only --json")
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c.ReuseSignIn = true // a timer runs this; see poolsList
	p, err := c.Probe(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	st, err := c.LoadSettings(c.Cwd)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	rs, err := probeReadings(p)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools:", err)
		return 1
	}
	now := c.Now()
	res := alerts.Evaluate(rs, st.Alerts, now, time.Local)
	fresh, err := alerts.Fresh(alertsPath(c), alerts.ChannelCheck, res, now)
	if err != nil {
		fmt.Fprintln(stderr, "afk pools: can't record which alerts were shown:", err)
		return 1
	}
	fireAlerts(c, st, res, now)
	if note := sendDesktop(ctx, c, st.Alerts, res, now, false); note != "" {
		fmt.Fprintln(stderr, "afk:", note)
	}
	if f.json {
		none := func(a []alerts.Alert) []alerts.Alert {
			if a == nil {
				return []alerts.Alert{}
			}
			return a
		}
		return printJSON(stdout, stderr, map[string]any{"new": none(fresh), "active": none(res.Active)})
	}
	for _, a := range fresh {
		fmt.Fprintln(stdout, a.Text)
	}
	return 0
}

// planOrder is the order plans are listed in: the CLIs' routing order.
var planOrder = core.Routable

// planReadings are the plans in pools, one per CLI with a plan of its
// own. installed, when set, leaves out a CLI that isn't on this machine.
func planReadings(pools *engine.Pools, installed func(cli string) bool) []alerts.Reading {
	var out []alerts.Reading
	if pools == nil {
		return out
	}
	for _, h := range planOrder {
		pid := planPool[h]
		if router.PlanCLI(pid) != h || (installed != nil && !installed(h)) {
			continue
		}
		if pl, ok := pools.Pools[pid]; ok {
			pl.PoolID = pid
			out = append(out, alerts.FromPool(h, pl))
		}
	}
	return out
}

// probeReadings are the plans of the CLIs a probe found installed.
func probeReadings(p *router.Probe) ([]alerts.Reading, error) {
	ep, err := core.EnginePools(p)
	if err != nil {
		return nil, err
	}
	return planReadings(ep, func(h string) bool { return p.Harnesses[h].Installed }), nil
}

// tuiAlerts are the limit alerts the TUI hasn't shown yet, as lines for
// under the composer or the route card, and what to call once they are
// on screen, with the lines that are: only those are recorded as shown.
// With alerts.desktop on they go to the desktop too.
func tuiAlerts(ctx context.Context, c *core.Core, pools *engine.Pools) ([]string, func(drawn []string)) {
	st, err := c.LoadSettings(c.Cwd)
	if err != nil {
		return nil, nil
	}
	now := c.Now()
	path := alertsPath(c)
	res := alerts.Evaluate(planReadings(pools, nil), st.Alerts, now, time.Local)
	fresh, _ := alerts.Pending(path, alerts.ChannelTUI, res, now)
	var out []string
	for _, a := range fresh {
		out = append(out, a.Text)
	}
	trouble := ""
	fireAlerts(c, st, res, now)
	note := sendDesktop(ctx, c, st.Alerts, res, now, true)
	if note != "" {
		out = append(out, note)
		trouble, _ = alerts.NotifierUntold(path)
	}
	if len(fresh) == 0 && trouble == "" {
		return out, nil
	}
	return out, func(drawn []string) {
		// Only what was drawn, at the time it was drawn, not the time it
		// was asked for: a window that ended in between leaves nothing
		// to write.
		var seen []alerts.Alert
		for _, a := range fresh {
			if slices.Contains(drawn, a.Text) {
				seen = append(seen, a)
			}
		}
		_ = alerts.Mark(path, alerts.ChannelTUI, seen, c.Now())
		if trouble != "" && slices.Contains(drawn, note) {
			alerts.NotifierTold(path, trouble)
		}
	}
}

// alertsPath is where AFK keeps which alerts it has shown.
func alertsPath(c *core.Core) string {
	return filepath.Join(config.PathsFor(c.Home, c.Getenv).State, "alerts.json")
}

// fireAlerts runs the limit.alert hooks for each alert they haven't been
// run for. Like the desktop, a hook gets an alert once, whichever of the
// TUI, a status bar or afk pools check saw it first.
func fireAlerts(c *core.Core, st core.Settings, res alerts.Result, now time.Time) {
	if !slices.ContainsFunc(st.Hooks, func(h config.Hook) bool { return h.On == "limit.alert" && h.Problem() == "" }) && c.Hooks == nil {
		return
	}
	fresh, err := alerts.Fresh(alertsPath(c), alerts.ChannelHook, res, now)
	if err != nil {
		return
	}
	for _, a := range fresh {
		c.FireWith(st, hooks.Event{Event: "limit.alert", Pool: a.Pool, Text: a.Text,
			Alert: &hooks.Alert{ID: a.ID, Pool: a.Pool, Kind: a.Kind, Window: a.Window, Level: a.Level, Threshold: a.Threshold, ResetsAt: a.Resets}})
	}
}

// desktopNotify sends one desktop notification; tests replace it.
var desktopNotify alerts.Notifier = alerts.Desktop

// sendDesktop sends the alerts not yet sent to the desktop, when
// alerts.desktop is on. It returns something to tell the person, once on
// stderr and once in the TUI (a status bar's stderr is read by nobody):
// that this system has no notifier, or that the notifier is there and
// failed (under cron or ssh it has no session to show anything in). An
// alert is recorded before it is sent, so a notifier that fails drops it
// instead of trying again every minute; it still shows in AFK and in afk
// pools check.
func sendDesktop(ctx context.Context, c *core.Core, s config.AlertSettings, res alerts.Result, now time.Time, inTUI bool) string {
	if !s.Desktop {
		return ""
	}
	path := alertsPath(c)
	fresh, err := alerts.Fresh(path, alerts.ChannelDesktop, res, now)
	if err != nil {
		return ""
	}
	say := func(trouble, detail string) string {
		switch trouble {
		case alerts.NotifierMissing:
			return "alerts.desktop is on, but " + alerts.ErrNoNotifier.Error() + "; alerts still show in AFK and in afk pools check"
		case alerts.NotifierBroken:
			return fmt.Sprintf("alerts.desktop is on, but the desktop notifier failed (%s), so an alert was not shown there; alerts still show in AFK and in afk pools check", detail)
		}
		return ""
	}
	first, detail := "", ""
	var failed error
	sent := false
loop:
	for _, a := range fresh {
		switch err := desktopNotify(ctx, a); {
		case errors.Is(err, alerts.ErrNoNotifier):
			if alerts.NoteNotifier(path, alerts.NotifierMissing, "") {
				first = alerts.NotifierMissing
			}
			break loop
		case err != nil && failed == nil:
			failed = err
		case err == nil:
			sent = true
		}
	}
	switch {
	case failed != nil:
		if alerts.NoteNotifier(path, alerts.NotifierBroken, failed.Error()) {
			first, detail = alerts.NotifierBroken, failed.Error()
		}
	case sent:
		alerts.NotifierWorks(path)
	}
	if inTUI {
		// Whatever is wrong and hasn't been said here yet, found now or
		// by a status bar earlier. The caller records it once drawn.
		return say(alerts.NotifierUntold(path))
	}
	return say(first, detail)
}

// planOnlyFor is the CLI a plan pool belongs to when no installed CLI
// can draw on it (its own CLI isn't installed, and no installed CLI is
// signed in to it), or "" when the pool is reachable or isn't a plan.
func planOnlyFor(p *router.Probe, id string) string {
	cli := router.PlanCLI(id)
	if hs, known := p.Harnesses[cli]; cli == "" || !known || hs.Installed {
		return ""
	}
	for _, h := range p.Bindings[id] {
		if p.Harnesses[h].Installed {
			return ""
		}
	}
	return cli
}

// poolsText is the pools report for people.
// pacing says whether route.pacing is on, so the routing effect is shown
// only when it applies.
func poolsText(p *router.Probe, now time.Time, loc *time.Location, pacing bool) string {
	ids := make([]string, 0, len(p.Pools))
	for id := range p.Pools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	for _, id := range ids {
		pl := p.Pools[id]
		// A plan no installed CLI can reach isn't a route: "available"
		// beside it would read as if it were.
		if cli := planOnlyFor(p, id); cli != "" {
			fmt.Fprintf(&b, "%-17s %-13s %s\n", id, "-", cli+" isn't installed")
			continue
		}
		left := "usage unknown"
		switch pl.QuotaSource {
		case router.SourceSignedOut:
			left = "not signed in"
		case router.SourceAPIKey:
			left = "on an API key, pay-per-token"
		case "gateway_probe", "local_probe":
			left = "no quota" // a gateway or a local engine has none
		}
		if pl.HeadroomPct != nil {
			left = fmt.Sprintf("%.0f%% left", *pl.HeadroomPct)
		}
		basis := ""
		switch {
		case pl.QuotaSource == "codex_rate_limits", pl.QuotaSource == "codex_app_server":
			basis = ", reported by codex"
		case pl.QuotaSource == "agy_usage_command":
			basis = ", reported by agy"
		case pl.QuotaSource == "claude_usage_command":
			basis = ", reported by claude"
		case pl.QuotaSource == router.SourceVendor:
			basis = ", reported by the vendor's usage service"
		case pl.QuotaSource == router.SourceUnknown && pl.UsageNote != "":
			basis = " (" + pl.UsageNote + ")"
		case pl.QuotaSource == router.SourceAPIKey && p.APIKey[router.PlanCLI(id)] != "":
			basis = " (" + p.APIKey[router.PlanCLI(id)] + ")"
		case pl.QuotaSource == "claude_rate_limit_event":
			basis = ", reported by claude at the last afk -p run"
		case strings.HasPrefix(pl.QuotaSource, "runtime_signal:"):
			left, basis = "set aside", " by a failed run"
		}
		if pl.ObservedAt != nil && pl.HeadroomPct != nil {
			if a := engine.ReadAgo(*pl.ObservedAt, now); a != "" {
				basis += " " + a
			}
		}
		// The plan's own figure is still the plan's, and is shown. What
		// the CLI's runs are billed to is said beside it.
		if cli := router.PlanCLI(id); pl.QuotaSource != router.SourceAPIKey && p.APIKey[cli] != "" {
			basis += " · " + cli + " itself runs on an API key (" + p.APIKey[cli] + ")"
		}
		// A failed run on the key set the key aside, not the plan.
		if cli := router.PlanCLI(id); p.APIKey[cli] != "" {
			if kp, ok := p.KeySetAside[cli]; ok && kp.SetAside {
				basis += " · the key is set aside by a failed run (afk pools clear " + router.KeyedPool(cli) + ")"
			}
		}
		if pl.Plan != "" {
			basis += " · plan " + pl.Plan
		}
		if noLimit(pl.LimitWindows, "5h") {
			basis += " · no 5-hour limit"
		}
		if noLimit(pl.LimitWindows, "weekly") {
			basis += " · no weekly limit"
		}
		if x := extraText(pl.Extra); x != "" {
			basis += " · " + x
		}
		for _, m := range pl.ModelLimits {
			basis += " · " + modelLimitText(m, loc)
		}
		for _, w := range p.Harnesses[router.PlanCLI(id)].Windows {
			if w.Label != "" && w.Model == "" {
				basis += " · " + labelLimitText(w, now, loc)
			}
		}
		// A spent plan with extra usage left: billed beyond the plan,
		// so routing uses it only as a last resort.
		if router.OnExtra(pl) {
			basis += " · used only as a last resort, with route.allow_metered on"
		}
		fmt.Fprintf(&b, "%-17s %-13s %s%s\n", id, pl.State, left, basis)
		if t := router.PaceText(pl.Pacing, now, loc); t != "" {
			adj := ""
			if pacing && pl.Pacing.Adjustment != 0 {
				adj = fmt.Sprintf(" (routing %+.1f)", pl.Pacing.Adjustment)
			}
			fmt.Fprintf(&b, "%-17s %s%s\n", "", t, adj)
		}
	}
	return b.String()
}

// labelLimitText is a limit over the whole plan that the vendor names
// itself, for afk pools: "Monthly credit limit 12% used (120 of 1000
// credits, resets Tue Dec 1 00:00)".
func labelLimitText(w harness.Window, now time.Time, loc *time.Location) string {
	if w.ResetsAt != 0 && w.ResetsAt <= now.Unix() {
		return w.Label + " has reset since the reading"
	}
	t := fmt.Sprintf("%s %.0f%% used", w.Label, max(0, min(100, w.UsedPct)))
	var more []string
	if w.Amount != "" {
		more = append(more, w.Amount)
	}
	if w.ResetsAt != 0 {
		more = append(more, "resets "+time.Unix(w.ResetsAt, 0).In(loc).Format("Mon Jan 2 15:04"))
	}
	if len(more) > 0 {
		t += " (" + strings.Join(more, ", ") + ")"
	}
	return t
}

// modelLimitText is one of a plan's limits on some models alone, for afk
// pools: "Fable's own weekly limit 100% used".
func modelLimitText(m router.ModelLimit, loc *time.Location) string {
	win := "own limit"
	switch m.Window {
	case "weekly":
		win = "own weekly limit"
	case "5h":
		win = "own 5-hour limit"
	}
	if m.UsedPct == nil {
		return m.Model + "'s " + win + " has reset since the reading"
	}
	t := fmt.Sprintf("%s's %s %.0f%% used", m.Model, win, *m.UsedPct)
	if m.ResetsAt != nil {
		if at, err := time.Parse(time.RFC3339, *m.ResetsAt); err == nil {
			t += " (resets " + at.In(loc).Format("Mon Jan 2 15:04") + ")"
		}
	}
	if m.RoutedAround {
		t += ", so AFK doesn't route to " + m.Model + " for now"
	}
	return t
}
