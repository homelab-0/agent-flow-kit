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

// Review finding (item 5): Antigravity's plan is split into groups, each
// with its own 5-hour window and reset. Gemini's is at 85% and resets in
// four hours: one alert. Ten minutes later the Claude group's 5-hour
// window passes it (86%) and resets in one hour. From then on afk pools
// check prints the 5-hour alert on every run, because record() will not
// replace a record whose reset is later than the alert's.
func TestAnotherGroupsWindowIsRaisedOnceNotEveryRun(t *testing.T) {
	c := panelCore(t)
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	if err := os.MkdirAll(filepath.Join(c.Home, ".gemini", "antigravity-cli", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "AFK_PLAN_USAGE_FILE": filepath.Join(c.Home, "plan-usage.json"),
		"AFK_ROUTER_SIGNALS_FILE": filepath.Join(c.Home, "sig.json"), "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	c.Getenv = func(k string) string { return env[k] }
	c.Installed = func(h string) bool { return h == "agy" }
	rGemini, rClaude := t0.Add(4*time.Hour).Unix(), t0.Add(1*time.Hour).Unix()
	claudeGroup := 70.0
	now := t0
	c.Now = func() time.Time { return now }
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		if h != "agy" {
			return harness.Account{}, false
		}
		return harness.Account{At: now.Unix(), Windows: []harness.Window{
			{Minutes: 300, UsedPct: 85, ResetsAt: rGemini, Scope: "Gemini Models"},
			{Minutes: 300, UsedPct: claudeGroup, ResetsAt: rClaude, Scope: "Claude Models"},
		}}, true
	}
	first := check(t, c)
	if !strings.Contains(first, "5-hour") {
		t.Fatalf("first: %q", first)
	}
	claudeGroup = 86
	var fired []string
	for i := 10; i < 40; i++ {
		now = t0.Add(time.Duration(i) * time.Minute)
		if got := check(t, c); got != "" {
			fired = append(fired, fmt.Sprintf("+%-6s %s", now.Sub(t0), strings.TrimSpace(got)))
		}
	}
	for _, s := range fired {
		t.Log(s)
	}
	if len(fired) > 1 {
		t.Errorf("afk pools check printed the 5-hour alert on %d of 30 runs a minute apart, want at most one", len(fired))
	}
}

// Review finding (item 4): a 5-hour window 80% used two hours in, by a
// reading 40 minutes old. afk pools says "was heading to run out" and
// routing leans away by four points; the Usage tab's pace line for the
// same plan, from the same projection, says "on track".
func TestTheUsageTabDoesNotCallAPlanHeadingToRunOutOnTrack(t *testing.T) {
	obs := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := obs.Add(40 * time.Minute)
	fh := 80.0
	u := router.PlanUsage{UsedPct: 80, FiveHourPct: &fh, Window: "5h", ResetsAt: obs.Add(3 * time.Hour).Unix(), FiveHourResetsAt: obs.Add(3 * time.Hour).Unix(), Observed: obs.Unix(), Source: "claude_rate_limit_event"}
	c := usageCore(t, now, u)
	p, err := c.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pc := p.Pools["anthropic-max"].Pacing
	if pc == nil || pc.RunsOutAt != nil || pc.Adjustment >= 0 {
		t.Fatalf("pacing %+v", pc)
	}
	report := poolsText(p, now, time.UTC, true)
	t.Logf("afk pools:\n%s", report)
	if !strings.Contains(report, "was heading to run out") {
		t.Fatalf("afk pools: %s", report)
	}
	tab, leans := paceText(pc, now, true)
	t.Logf("Usage tab pace line: %q (leans %v), adjustment %.1f", tab, leans, pc.Adjustment)
	if tab == "on track" {
		t.Errorf("the Usage tab says %q for a plan afk pools says was heading to run out, with routing at %.1f", tab, pc.Adjustment)
	}
}

// Review finding (item 1, the upper bound put on an unnamed limit).
//
// Evaluate takes a named main figure as an upper bound for any limit the
// CLI didn't name ("the main figure is the fullest window's"). That does
// not hold for Claude's kept reading once its fullest window has reset:
// readPlanUsage then promotes the other named window to main figure, and
// the unnamed window's figure was never kept. A limit Claude doesn't name
// (here seven_day_omelette, reported without a reset time) is at 90% all
// along. Its alert is raised at 12:00, its record is dropped at 14:01 when
// the 5-hour window resets and the weekly 51% becomes the "upper bound",
// and the same 90% of the same window is raised again at 15:00.
func TestAnUnnamedLimitIsRaisedOnceInItsWindow(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := t0
	c := usageCore(t, now, router.PlanUsage{})
	c.Now = func() time.Time { return now }
	usage := c.Getenv("AFK_PLAN_USAGE_FILE")
	run := func(fiveHour float64, fiveReset time.Time) {
		t.Helper()
		ev := fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":%.2f,"resetsAt":%d},"seven_day":{"utilization":0.51,"resetsAt":%d},"seven_day_omelette":{"utilization":0.90}}}}`,
			fiveHour, fiveReset.Unix(), t0.Add(100*time.Hour).Unix())
		u, ok := router.ParseClaudeUsage([]byte(ev), now)
		if !ok {
			t.Fatal("no reading")
		}
		if err := router.RecordPlanUsage(usage, "anthropic-max", u); err != nil {
			t.Fatal(err)
		}
	}
	var limit []string
	look := func() {
		got := check(t, c)
		t.Logf("%s  %q", now.Format("15:04"), got)
		for _, l := range strings.Split(got, "\n") {
			if strings.Contains(l, "of the plan's limit") {
				limit = append(limit, now.Format("15:04")+" "+l)
			}
		}
	}
	run(0.30, t0.Add(2*time.Hour)) // 12:00, an afk -p run
	look()
	now = t0.Add(time.Hour) // 13:00, another run: the 5-hour window is the fullest
	run(0.92, t0.Add(2*time.Hour))
	look()
	now = t0.Add(2*time.Hour + time.Minute) // 14:01, the 5-hour window has reset; no run
	look()
	now = t0.Add(3 * time.Hour) // 15:00, another run
	run(0.02, t0.Add(7*time.Hour))
	look()
	if len(limit) != 1 {
		t.Errorf("the unnamed limit stayed at 90%% in one window and was raised %d times: %q", len(limit), limit)
	}
}

// afk harness login couldn't drop the sign-in answers AFK had kept
// (another AFK holds the file). It says so, and how to have the CLIs
// asked again: a kept "signed out" would otherwise go on being given.
func TestLoginSaysWhenKeptAnswersCouldNotBeDropped(t *testing.T) {
	f := newFake(t, map[string]string{"codex": ""})
	f.home = t.TempDir()
	f.answer["codex login"] = func([]string) ([]byte, int) { return []byte("Logged in using ChatGPT"), 0 }
	held := filepath.Join(f.home, ".local", "state", "afk", "signin.json.lock")
	if err := os.MkdirAll(held, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errs := hrun(t, f.ops(), "login", "codex")
	if code != 0 || !strings.Contains(out, "codex is signed in") {
		t.Fatalf("%d %s", code, out)
	}
	if !strings.Contains(errs, "could not drop the sign-in answers") || !strings.Contains(errs, "afk harness scan") {
		t.Errorf("stderr doesn't say the kept answers stand: %q", errs)
	}
	// With the file free, nothing is said.
	if err := os.Remove(held); err != nil {
		t.Fatal(err)
	}
	if _, _, errs := hrun(t, f.ops(), "login", "codex"); errs != "" {
		t.Errorf("stderr after a clean login: %q", errs)
	}
}
