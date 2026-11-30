package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

func TestPoolsClear(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sig := filepath.Join(home, "signals.json")
	t.Setenv("AFK_ROUTER_SIGNALS_FILE", sig)
	now := time.Now()
	for _, p := range []string{"anthropic-max", "openai-plus"} {
		if err := router.MarkPoolDegraded(sig, p, "429 Too Many Requests", now); err != nil {
			t.Fatal(err)
		}
	}
	if err := router.MarkModelUnavailable(sig, "old-model", "", now); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	if rc := poolsCmd([]string{"clear", "anthropic-max", "--dry-run"}, &out, &errb); rc != 0 {
		t.Fatalf("dry run rc %d: %s", rc, errb.String())
	}
	if !strings.Contains(out.String(), "Would clear anthropic-max.") {
		t.Errorf("dry run said %q", out.String())
	}
	if b, _ := os.ReadFile(sig); !strings.Contains(string(b), "anthropic-max") {
		t.Fatal("a dry run changed the file")
	}

	out.Reset()
	if rc := poolsCmd([]string{"clear", "anthropic-max", "--json"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	var got struct{ Cleared []string }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Cleared) != 1 || got.Cleared[0] != "anthropic-max" {
		t.Fatalf("json %q %v", out.String(), err)
	}
	b, _ := os.ReadFile(sig)
	if strings.Contains(string(b), "anthropic-max") || !strings.Contains(string(b), "openai-plus") {
		t.Fatalf("only the named pool should go: %s", b)
	}

	out.Reset()
	if rc := poolsCmd([]string{"clear"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d", rc)
	}
	if !strings.Contains(out.String(), "Cleared model:old-model, openai-plus.") {
		t.Errorf("clear all said %q", out.String())
	}
	out.Reset()
	poolsCmd([]string{"clear"}, &out, &errb)
	if !strings.Contains(out.String(), "Nothing to clear") {
		t.Errorf("second clear said %q", out.String())
	}
	if rc := poolsCmd([]string{"wipe"}, &out, &errb); rc != 2 {
		t.Errorf("unknown command rc %d", rc)
	}
}

func TestPoolsClearWithNoFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sig := filepath.Join(home, "none", "signals.json")
	t.Setenv("AFK_ROUTER_SIGNALS_FILE", sig)
	var out, errb bytes.Buffer
	if rc := poolsCmd([]string{"clear"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	if _, err := os.Stat(sig); err == nil {
		t.Error("clearing with no file should not create one")
	}
}

func TestPoolsTextShowsPacing(t *testing.T) {
	now := time.Unix(1795000000, 0)
	used, head := 40.0, 60.0
	reset := now.Add(9 * time.Hour).UTC().Format(time.RFC3339)
	unused := 58.0
	p := &router.Probe{Pools: map[string]router.Pool{
		"openai-plus": {State: "available", UsedPct: &used, HeadroomPct: &head, QuotaSource: "codex_rate_limits", ResetsAt: &reset, Window: "weekly",
			Pacing: &router.Pacing{Window: "weekly", ResetsAt: reset, ElapsedPct: 95, UnusedAtResetPct: &unused, Adjustment: 3.8}},
		"opencode-free": {State: "offline"},
	}}
	got := poolsText(p, now, time.UTC, true)
	// A reading taken a while ago says when.
	old := now.Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	op := p.Pools["openai-plus"]
	op.ObservedAt = &old
	p.Pools["openai-plus"] = op
	if aged := poolsText(p, now, time.UTC, true); !strings.Contains(aged, "60% left, reported by codex 3h ago") {
		t.Errorf("no reading age in\n%s", aged)
	}
	for _, want := range []string{"openai-plus", "60% left, reported by codex", "weekly window resets in 9h with ~58% unused at this rate (routing +3.8)", "opencode-free     offline"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(poolsText(p, now, time.UTC, false), "routing") {
		t.Error("with route.pacing off the routing effect is shown")
	}
}

func TestPoolsJSONIsThePoolsDocument(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	var out, errb bytes.Buffer
	if code := poolsCmd([]string{"--json"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var doc struct {
		Schema string                 `json:"schema"`
		Pools  map[string]router.Pool `json:"pools"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || doc.Schema != router.PoolsSchema || len(doc.Pools) == 0 {
		t.Fatalf("%v %q %d pools", err, doc.Schema, len(doc.Pools))
	}
}

// alertsCore is a machine with Claude Code installed whose last run
// reported its weekly window used percent full, resetting in 30 hours.
func alertsCore(t *testing.T, used float64, extra map[string]string) (*core.Core, time.Time) {
	t.Helper()
	c := panelCore(t)
	now := time.Unix(1795000000, 0)
	c.Now = func() time.Time { return now }
	usage := filepath.Join(c.Home, "plan-usage.json")
	wk := used
	if err := router.RecordPlanUsage(usage, "anthropic-max", router.PlanUsage{UsedPct: used, SevenDayPct: &wk, Window: "weekly", ResetsAt: now.Unix() + 30*3600, SevenDayResetsAt: now.Unix() + 30*3600, Observed: now.Unix() - 60, Source: "claude_rate_limit_event"}); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "AFK_PLAN_USAGE_FILE": usage,
		"AFK_ROUTER_SIGNALS_FILE": filepath.Join(c.Home, "sig.json"), "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	for k, v := range extra {
		env[k] = v
	}
	c.Getenv = func(k string) string { return env[k] }
	return c, now
}

func TestPoolsLineAndWaybar(t *testing.T) {
	c, _ := alertsCore(t, 82, nil)
	var out, errb bytes.Buffer
	if rc := poolsList(c, []string{"--line"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	// Only the CLIs on this machine are listed.
	if got := out.String(); got != "claude 18% left\n" {
		t.Errorf("line %q", got)
	}
	out.Reset()
	if rc := poolsList(c, []string{"--waybar"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	var w struct {
		Text, Tooltip, Class string
		Percentage           int
	}
	if err := json.Unmarshal(out.Bytes(), &w); err != nil {
		t.Fatalf("%v in %q", err, out.String())
	}
	if w.Text != "claude 18% left" || w.Class != "warning" || w.Percentage != 18 || !strings.Contains(w.Tooltip, "anthropic-max") || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("waybar %+v", w)
	}
	// Neither wrote anything: desktop alerts are off, and the status
	// line never uses up an alert meant for the TUI or for a script.
	if _, err := os.Stat(alertsPath(c)); err == nil {
		t.Error("a status line wrote the alerts state")
	}
	for _, bad := range [][]string{{"--line", "--waybar"}, {"--json", "--line"}, {"--wide"}} {
		if rc := poolsList(c, bad, &out, &errb); rc != 2 {
			t.Errorf("%v: rc %d", bad, rc)
		}
	}
}

func TestPoolsCheckRaisesEachAlertOnce(t *testing.T) {
	c, _ := alertsCore(t, 82, nil)
	var out, errb bytes.Buffer
	if rc := poolsCheck(c, nil, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	if got := out.String(); got != "claude: 82% of the weekly window used, resets in 30h\n" {
		t.Errorf("first check %q", got)
	}
	out.Reset()
	if rc := poolsCheck(c, nil, &out, &errb); rc != 0 || out.Len() != 0 {
		t.Errorf("second check rc %d said %q", rc, out.String())
	}
	// --json still lists what holds, with nothing new.
	if rc := poolsCheck(c, []string{"--json"}, &out, &errb); rc != 0 {
		t.Fatalf("rc %d: %s", rc, errb.String())
	}
	var doc struct {
		New, Active []alerts.Alert
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || len(doc.New) != 0 || len(doc.Active) != 1 || doc.Active[0].ID != "anthropic-max/weekly/used:80" {
		t.Errorf("json %q %v", out.String(), err)
	}
	// The TUI's line has its own record, so it still shows the alert.
	ep, err := c.Pools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, shown := tuiAlerts(t.Context(), c, ep)
	if len(got) != 1 || !strings.HasPrefix(got[0], "claude: 82%") || shown == nil {
		t.Fatalf("tui alerts %q, shown %v", got, shown != nil)
	}
	// Until the TUI says it drew the line, the alert is still new: a run
	// with --yes asks and never draws.
	if got, _ := tuiAlerts(t.Context(), c, ep); len(got) != 1 {
		t.Errorf("an alert nobody saw was used up: %q", got)
	}
	shown(got)
	if got, shown := tuiAlerts(t.Context(), c, ep); len(got) != 0 || shown != nil {
		t.Errorf("tui alerts again %q", got)
	}
	if rc := poolsCheck(c, []string{"now"}, &out, &errb); rc != 2 {
		t.Errorf("an argument: rc %d", rc)
	}
}

func TestDesktopAlertsAreSentOnce(t *testing.T) {
	c, _ := alertsCore(t, 96, nil)
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "alerts.desktop", "true", false); err != nil {
		t.Fatal(err)
	}
	var sent []string
	fail := error(nil)
	defer func(n alerts.Notifier) { desktopNotify = n }(desktopNotify)
	desktopNotify = func(_ context.Context, a alerts.Alert) error {
		sent = append(sent, a.Text)
		return fail
	}
	var out, errb bytes.Buffer
	for i := 0; i < 3; i++ {
		if rc := poolsList(c, []string{"--line"}, &out, &errb); rc != 0 {
			t.Fatalf("rc %d: %s", rc, errb.String())
		}
	}
	// Two things hold (95% crossed, and running out before the reset);
	// each is sent once, however often the status bar asks.
	if len(sent) != 2 || !strings.HasPrefix(sent[0], "claude: 96% of the weekly window used") || !strings.HasPrefix(sent[1], "claude: weekly window runs out") {
		t.Fatalf("sent %q", sent)
	}
	if errb.Len() != 0 {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestNoDesktopNotifierIsSaidOnce(t *testing.T) {
	c, _ := alertsCore(t, 96, nil)
	if _, err := config.SetKey(config.PathsFor(c.Home, c.Getenv), "alerts.desktop", "true", false); err != nil {
		t.Fatal(err)
	}
	defer func(n alerts.Notifier) { desktopNotify = n }(desktopNotify)
	desktopNotify = func(context.Context, alerts.Alert) error { return alerts.ErrNoNotifier }
	var out, errb bytes.Buffer
	poolsList(c, []string{"--line"}, &out, &errb)
	if !strings.Contains(errb.String(), "alerts.desktop is on, but this system has neither notify-send nor osascript") {
		t.Fatalf("stderr %q", errb.String())
	}
	errb.Reset()
	poolsList(c, []string{"--line"}, &out, &errb)
	if errb.Len() != 0 {
		t.Errorf("said again: %q", errb.String())
	}
}

// A plan whose CLI the probe found missing is not listed as available.
func TestPoolsTextSaysAPlansCLIIsNotInstalled(t *testing.T) {
	p := &router.Probe{
		Harnesses: map[string]router.HarnessState{"grok": {Installed: false}, "claude": {Installed: true}},
		Pools: map[string]router.Pool{
			"xai-grok":      {State: "available", QuotaSource: router.SourceUnknown},
			"anthropic-max": {State: "available", QuotaSource: router.SourceUnknown},
		},
	}
	out := poolsText(p, time.Now(), time.UTC, true)
	if !strings.Contains(out, "grok isn't installed") || strings.Contains(out, "xai-grok          available") {
		t.Errorf("grok's plan should say its CLI isn't installed:\n%s", out)
	}
	if !strings.Contains(out, "anthropic-max     available") {
		t.Errorf("claude's plan should still be listed:\n%s", out)
	}
	// Signed in from another installed CLI, the plan is still a route.
	p.Bindings = map[string][]string{"xai-grok": {"claude"}}
	if out := poolsText(p, time.Now(), time.UTC, true); strings.Contains(out, "isn't installed") {
		t.Errorf("a plan an installed CLI is signed in to is reachable:\n%s", out)
	}
}
