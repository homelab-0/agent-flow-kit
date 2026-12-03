package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// usageCore is a machine with Claude Code installed and one recorded
// plan reading.
func usageCore(t *testing.T, now time.Time, u router.PlanUsage) *core.Core {
	t.Helper()
	c := panelCore(t)
	c.Now = func() time.Time { return now }
	usage := filepath.Join(c.Home, "plan-usage.json")
	if err := router.RecordPlanUsage(usage, "anthropic-max", u); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "AFK_PLAN_USAGE_FILE": usage,
		"AFK_ROUTER_SIGNALS_FILE": filepath.Join(c.Home, "sig.json"), "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	c.Getenv = func(k string) string { return env[k] }
	return c
}

func check(t *testing.T, c *core.Core) string {
	t.Helper()
	var out, errb bytes.Buffer
	if rc := poolsCheck(c, nil, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	return out.String()
}

// Claude's stream reports a third window (not five_hour, not seven_day)
// as the fullest. Its figure and reset are not put on the weekly window,
// which is at 50%.
func TestAnAlertNamesOnlyAWindowTheCLINamed(t *testing.T) {
	now := time.Unix(1795000000, 0)
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.30,"resetsAt":%d},"seven_day":{"utilization":0.50,"resetsAt":%d},"seven_day_omelette":{"utilization":0.90,"resetsAt":%d}}}}`,
		now.Unix()+2*3600, now.Unix()+100*3600, now.Unix()+20*3600)
	u, ok := router.ParseClaudeUsage([]byte(ev), now)
	if !ok {
		t.Fatal("no reading")
	}
	t.Logf("reading: used %.0f window %q 5h %.0f weekly %.0f", u.UsedPct, u.Window, *u.FiveHourPct, *u.SevenDayPct)
	got := check(t, usageCore(t, now, u))
	t.Logf("afk pools check:\n%s", got)
	if got != "claude: 90% of the plan's limit used, resets in 20h\n" {
		t.Errorf("the weekly window is at 50%%, and the alert says: %q", got)
	}
}

// A reading three hours old says so in the status line, and raises no
// projection for a time already past.
func TestAnOldReadingSaysItsAge(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	obs := now.Add(-3 * time.Hour)
	fh := 70.0
	u := router.PlanUsage{UsedPct: 70, FiveHourPct: &fh, Window: "5h", ResetsAt: now.Add(30 * time.Minute).Unix(), Observed: obs.Unix(), Source: "claude_rate_limit_event"}
	c := usageCore(t, now, u)
	var out, errb bytes.Buffer
	poolsList(c, []string{"--line"}, &out, &errb)
	line := out.String()
	out.Reset()
	poolsList(c, nil, &out, &errb)
	t.Logf("afk pools:\n%s", out.String())
	t.Logf("afk pools --line: %s", line)
	got := check(t, c)
	t.Logf("afk pools check (now is %s):\n%s", now.In(time.Local).Format("15:04"), got)
	if !strings.Contains(out.String(), "3h ago") {
		t.Fatal("the full report no longer says how old the reading is")
	}
	if !strings.Contains(line, "ago") {
		t.Errorf("the status line shows a 3-hour-old figure with no age: %q", line)
	}
	if strings.Contains(got, "runs out 09:") {
		t.Errorf("an alert raised at 12:00 projects a run-out in the past: %s", got)
	}
}

// With the defaults, the "about to reset with a lot unused" alert is not
// raised 40 minutes into a 5-hour window.
func TestNoUnusedAlertAtTheStartOfAFiveHourWindow(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	fh, wk := 5.0, 2.0
	// The window began 40 minutes ago and resets in 4h20m; 5% is used.
	u := router.PlanUsage{UsedPct: 5, FiveHourPct: &fh, SevenDayPct: &wk, Window: "5h", ResetsAt: now.Add(4*time.Hour + 20*time.Minute).Unix(), Observed: now.Add(-time.Minute).Unix(), Source: "claude_rate_limit_event"}
	got := check(t, usageCore(t, now, u))
	t.Logf("afk pools check, 40 minutes into the window:\n%s", got)
	if got != "" {
		t.Errorf("an alert 40 minutes into a 5-hour window: %s", got)
	}
}

// Weekly is the fuller window. An hour after the 5-hour window reset,
// the figure read for it raises nothing.
func TestAFiveHourFigureEndsWithItsWindow(t *testing.T) {
	t0 := time.Unix(1795000000, 0)
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.88,"resetsAt":%d},"seven_day":{"utilization":0.89,"resetsAt":%d}}}}`,
		t0.Unix()+3600, t0.Unix()+60*3600)
	u, ok := router.ParseClaudeUsage([]byte(ev), t0)
	if !ok {
		t.Fatal("no reading")
	}
	// Two hours on: the 5-hour window reset an hour ago.
	c := usageCore(t, t0.Add(2*time.Hour), u)
	got := check(t, c)
	t.Logf("afk pools check, an hour after the 5-hour window reset:\n%s", got)
	if strings.Contains(got, "5-hour window used") {
		t.Errorf("an alert for a 5-hour window that has already reset: %s", got)
	}
}

// A notifier that exists but fails (no session bus under cron or ssh)
// is said on stderr, once, and said again after it has worked.
func TestAFailingNotifierIsSaidOnce(t *testing.T) {
	c, _ := alertsCore(t, 96, nil)
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "alerts.desktop", "true", false); err != nil {
		t.Fatal(err)
	}
	defer func(n alerts.Notifier) { desktopNotify = n }(desktopNotify)
	calls := 0
	desktopNotify = func(context.Context, alerts.Alert) error {
		calls++
		return errors.New("exit status 1") // notify-send: cannot autolaunch D-Bus without X11 $DISPLAY
	}
	var out, errb bytes.Buffer
	for i := 0; i < 3; i++ {
		poolsCheck(c, nil, &out, &errb)
	}
	if n := strings.Count(errb.String(), "the desktop notifier failed (exit status 1)"); n != 1 {
		t.Errorf("%d notifications failed; stderr said so %d times, want once: %q", calls, n, errb.String())
	}
	if calls == 0 {
		t.Error("the notifier was never tried")
	}
	// A status bar's stderr is read by nobody, so the TUI says it once
	// too, and only once it has drawn it.
	lines, shown := tuiAlerts(context.Background(), c, nil)
	if !strings.Contains(strings.Join(lines, "\n"), "the desktop notifier failed (exit status 1)") || shown == nil {
		t.Fatalf("the TUI after a status bar's notifier failed: %q", lines)
	}
	if again, _ := tuiAlerts(context.Background(), c, nil); !strings.Contains(strings.Join(again, "\n"), "the desktop notifier failed") {
		t.Error("a line no frame drew was used up")
	}
	shown(lines)
	if again, _ := tuiAlerts(context.Background(), c, nil); strings.Contains(strings.Join(again, "\n"), "the desktop notifier failed") {
		t.Errorf("said twice in the TUI: %q", again)
	}
}

// A run on the plan has just failed with a rate-limit or quota error. The failed run sets the pool aside
// for an hour, which hides the reported 100%: the alert says what
// happened, and Waybar's class is critical.
func TestAPlanThatRefusedARunIsCritical(t *testing.T) {
	now := time.Unix(1795000000, 0)
	ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":%d,"unifiedWindows":{"five_hour":{"utilization":1,"resetsAt":%d,"status":"rejected"},"seven_day":{"utilization":0.6,"resetsAt":%d,"status":"allowed"}}}}`,
		now.Unix()+3*3600, now.Unix()+3*3600, now.Unix()+100*3600)
	u, ok := router.ParseClaudeUsage([]byte(ev), now)
	if !ok {
		t.Fatal("no reading")
	}
	c := usageCore(t, now.Add(time.Minute), u)
	if err := router.MarkPoolDegraded(c.Getenv("AFK_ROUTER_SIGNALS_FILE"), "anthropic-max", "429 rate_limit_error: usage limit reached", now); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	poolsList(c, []string{"--waybar"}, &out, &errb)
	wb := out.String()
	got := check(t, c)
	if !strings.Contains(wb, `"class":"critical"`) || !strings.HasPrefix(got, "claude: a run failed with a rate-limit or quota error; set aside for 59m") {
		t.Errorf("a plan whose run just failed on a limit:\nwaybar %.80s\ncheck %q", wb, got)
	}
	// An hour and a minute later the set-aside has lapsed, and the
	// figure the CLI reported counts again.
	c.Now = func() time.Time { return now.Add(61 * time.Minute) }
	if got := check(t, c); !strings.HasPrefix(got, "claude: 100% of the 5-hour window used, resets in 2h (read 1h ago)") {
		t.Errorf("61 minutes later: %q", got)
	}
}

// A look brings two lines and the window draws one: only that one is
// recorded as shown. The other, and a notifier's failure that was not
// drawn, are still new the next time.
func TestOnlyTheLinesDrawnAreRecorded(t *testing.T) {
	c, now := alertsCore(t, 96, nil)
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "alerts.desktop", "true", false); err != nil {
		t.Fatal(err)
	}
	defer func(n alerts.Notifier) { desktopNotify = n }(desktopNotify)
	desktopNotify = func(context.Context, alerts.Alert) error { return errors.New("exit status 1") }
	// A second pool over its threshold, so the look has two alerts.
	used := 91.0
	pools := func() *engine.Pools {
		ep, err := c.Pools(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ep.Pools["openai-plus"] = engine.Pool{UsedPct: &used, FiveHourUsedPct: &used, UsageWindow: "5h", QuotaSource: "codex_rate_limits",
			ObservedAt: now.Format(time.RFC3339), ResetsAt: now.Add(time.Hour).Format(time.RFC3339), FiveHourResetsAt: now.Add(time.Hour).Format(time.RFC3339)}
		return ep
	}
	lines, shown := tuiAlerts(context.Background(), c, pools())
	n := len(lines)
	if n < 3 || shown == nil || !strings.Contains(lines[n-1], "the desktop notifier failed") {
		t.Fatalf("the look: %q", lines)
	}
	// The window drew the first line only.
	shown(lines[:1])
	again, shownAgain := tuiAlerts(context.Background(), c, pools())
	if !slices.Equal(again, lines[1:]) || shownAgain == nil {
		t.Fatalf("after the first line was drawn: %q, want the ones that were not", again)
	}
	// Then the other alerts, and not the notifier's line.
	shownAgain(again[:len(again)-1])
	last, shownLast := tuiAlerts(context.Background(), c, pools())
	if len(last) != 1 || !strings.Contains(last[0], "the desktop notifier failed") || shownLast == nil {
		t.Fatalf("after the alerts were drawn: %q", last)
	}
	shownLast(last)
	if rest, _ := tuiAlerts(context.Background(), c, pools()); len(rest) != 0 {
		t.Errorf("after everything was drawn: %q", rest)
	}
}
