package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// Codex wrote one rate-limit record into a session file, for its 5-hour
// window, with no reset time (older Codex versions write
// resets_in_seconds, which AFK doesn't read). Nothing is run on Codex
// after that. A timer runs afk pools check every ten minutes for two
// days. The one reading is of one 5-hour window, so one alert is due.
func TestOneCodexReadingIsRaisedOnce(t *testing.T) {
	c := panelCore(t)
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	sess := filepath.Join(c.Home, "sessions")
	if err := os.MkdirAll(sess, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":85.0,"window_minutes":299,"resets_in_seconds":9000},"secondary":{"used_percent":20.0,"window_minutes":10079,"resets_in_seconds":400000}}}}`+"\n", t0.Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(sess, "rollout-2026-11-28T12-00-00-abc.jsonl"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Home, "codex-auth.json"), []byte(`{"placeholder":"not a login"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "AFK_CODEX_SESSIONS_DIR": sess, "AFK_CODEX_AUTH_FILE": filepath.Join(c.Home, "codex-auth.json"),
		"AFK_PLAN_USAGE_FILE":     filepath.Join(c.Home, "plan-usage.json"),
		"AFK_ROUTER_SIGNALS_FILE": filepath.Join(c.Home, "sig.json"), "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	c.Getenv = func(k string) string { return env[k] }
	c.Installed = func(h string) bool { return h == "codex" }
	c.CodexLogin = func(context.Context) string { return "chatgpt" }
	now := t0
	c.Now = func() time.Time { return now }
	var fired []string
	for i := 0; i <= 48*6; i++ {
		now = t0.Add(time.Duration(i) * 10 * time.Minute)
		if got := check(t, c); got != "" {
			fired = append(fired, fmt.Sprintf("+%-7s %s", now.Sub(t0), strings.TrimSpace(got)))
		}
	}
	for _, s := range fired {
		t.Log(s)
	}
	if len(fired) != 1 {
		t.Errorf("one reading of one 5-hour window was raised %d times in two days, want once", len(fired))
	}
}

// The same for Claude: a reading whose 5-hour figure has no reset (a
// plan-usage.json written before this change has none, and stands for 12
// hours). Weekly is the fuller window.
func TestAFiveHourFigureWithoutAResetIsRaisedOnce(t *testing.T) {
	t0 := time.Unix(1795000000, 0)
	fh, wk := 90.0, 91.0
	u := router.PlanUsage{UsedPct: 91, FiveHourPct: &fh, SevenDayPct: &wk, Window: "weekly", ResetsAt: t0.Unix() + 100*3600, Observed: t0.Unix(), Source: "claude_rate_limit_event"}
	c := usageCore(t, t0, u)
	var fired []string
	for i := 0; i <= 11*6; i++ {
		now := t0.Add(time.Duration(i) * 10 * time.Minute)
		c.Now = func() time.Time { return now }
		for _, l := range strings.Split(strings.TrimSpace(check(t, c)), "\n") {
			if strings.Contains(l, "5-hour") {
				fired = append(fired, fmt.Sprintf("+%-7s %s", now.Sub(t0), l))
			}
		}
	}
	for _, s := range fired {
		t.Log(s)
	}
	if len(fired) != 1 {
		t.Errorf("the 5-hour figure of one reading was raised %d times in 11 hours, want once", len(fired))
	}
}

// A run fails with "429 Too Many Requests". Nothing in that says the
// plan's limit was reached, and the Usage tab is careful to call it "a
// rate-limit or quota error ... not a usage reading". The alert states
// the plan's limit as a fact, at critical.
func TestA429IsNotCalledThePlansLimit(t *testing.T) {
	now := time.Unix(1795000000, 0)
	c := usageCore(t, now, router.PlanUsage{})
	if err := router.MarkPoolDegraded(c.Getenv("AFK_ROUTER_SIGNALS_FILE"), "anthropic-max", "HTTP 429 Too Many Requests", now); err != nil {
		t.Fatal(err)
	}
	got := check(t, c)
	t.Logf("afk pools check: %q", got)
	if strings.Contains(got, "refused for the plan's limit") {
		t.Errorf("a 429 was reported as the plan's limit: %q", got)
	}
	if !strings.Contains(got, "a run failed with a rate-limit or quota error") {
		t.Errorf("a 429 that set the plan aside raised no alert that says so: %q", got)
	}
}

// Antigravity's plan is split into groups, each with its own 5-hour
// window and reset. Two groups' 5-hour windows round to the same figure.
// The pool's reset and its five_hour_resets_at then name different
// groups' windows, and the 5-hour alert is raised a second time when the
// weekly window becomes the main figure.
func TestGroupsRaiseTheFiveHourAlertOnce(t *testing.T) {
	c := panelCore(t)
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	if err := os.MkdirAll(filepath.Join(c.Home, ".gemini", "antigravity-cli", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "AFK_PLAN_USAGE_FILE": filepath.Join(c.Home, "plan-usage.json"),
		"AFK_ROUTER_SIGNALS_FILE": filepath.Join(c.Home, "sig.json"), "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	c.Getenv = func(k string) string { return env[k] }
	c.Installed = func(h string) bool { return h == "agy" }
	rA, rB := t0.Add(1*time.Hour).Unix(), t0.Add(4*time.Hour).Unix()
	weekly := 10.0
	now := t0
	c.Now = func() time.Time { return now }
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		if h != "agy" {
			return harness.Account{}, false
		}
		return harness.Account{At: now.Unix(), Windows: []harness.Window{
			{Minutes: 300, UsedPct: 79.6, ResetsAt: rB, Scope: "Gemini Models"},
			{Minutes: 300, UsedPct: 80.4, ResetsAt: rA, Scope: "Claude Models"},
			{Minutes: 10080, UsedPct: weekly, ResetsAt: t0.Add(100 * time.Hour).Unix(), Scope: "Gemini Models"},
		}}, true
	}
	first := check(t, c)
	t.Logf("12:00  %q", first)
	p, _ := c.Probe(context.Background())
	pool := p.Pools["antigravity-pool"]
	t.Logf("window %q resets_at %s five_hour_resets_at %s", pool.Window, *pool.ResetsAt, *pool.FiveHourResetsAt)
	if *pool.ResetsAt != *pool.FiveHourResetsAt {
		t.Errorf("the 5-hour figure is the main figure, and its two resets differ: resets_at %s, five_hour_resets_at %s", *pool.ResetsAt, *pool.FiveHourResetsAt)
	}
	// A minute later the weekly window is the fuller one. Nothing about
	// the 5-hour windows changed.
	now, weekly = t0.Add(time.Minute), 81
	second := check(t, c)
	t.Logf("12:01  %q", second)
	if strings.Contains(second, "5-hour") {
		t.Errorf("the 5-hour alert was raised twice in one window: %q then %q", first, second)
	}
}
