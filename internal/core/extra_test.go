package core

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// With pay-per-token routes off, the hint for a spent plan says its extra
// usage is there and why AFK leaves it alone. With them on it says
// nothing of it: then it was tried.
func TestThePoolHintNamesExtraUsage(t *testing.T) {
	used := 100.0
	p := &router.Probe{Pools: map[string]router.Pool{"openai-plus": {
		PoolID: "openai-plus", State: "exhausted", UsedPct: &used, QuotaSource: "codex_rate_limits",
		Extra: &harness.Extra{Enabled: true, Balance: "56656.97"},
	}}}
	r := &router.Router{Catalog: router.DefaultCatalog(), Probe: p}
	got := poolHint(r, []string{"codex"}, false, false)
	if !strings.Contains(got, "its extra usage (credits 56656.97) is billed beyond the plan, so AFK uses it only as a last resort with route.allow_metered on") {
		t.Errorf("off: %q", got)
	}
	if got := poolHint(r, []string{"codex"}, false, true); strings.Contains(got, "extra usage") {
		t.Errorf("on: %q", got)
	}
}

func TestKeyNoteForExtraUsage(t *testing.T) {
	n := KeyNote(engine.Route{Harness: "codex", ExtraUsage: true, PoolUsageNote: "codex's plan is spent, so this run draws on its extra usage, billed beyond the plan (credits 56656.97)"})
	if !strings.HasPrefix(n, "codex's plan is spent") {
		t.Error(n)
	}
}

// End to end: Claude Code's plan is spent by its own report, with extra
// usage on. With pay-per-token routes off nothing runs and the error says
// why; with them on the run goes ahead as a last resort and says so
// first; a pin runs either way and says it draws on the extra usage.
func TestASpentPlanWithExtraUsageEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	spent := func(c *Core) {
		c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
			if h != "claude" {
				return harness.Account{}, false
			}
			return harness.Account{Windows: []harness.Window{{Minutes: 300, UsedPct: 100, ResetsAt: time.Now().Add(time.Hour).Unix()}},
				Extra: &harness.Extra{Enabled: true, Spent: "4.10", Limit: "50", Currency: "USD"}, At: time.Now().Unix(), UsageSource: "vendor"}, true
		}
	}
	c, ran := keyedCore(t, nil, "")
	spent(c)
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, nil)
	if err == nil || !strings.Contains(err.Error(), "its extra usage (4.10 of 50 USD used) is billed beyond the plan") || len(*ran) != 0 {
		t.Fatalf("off: %v (ran %v)", err, *ran)
	}
	c, ran = keyedCore(t, nil, "[route]\nallow_metered = true\n")
	spent(c)
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "fix the failing test"}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.OK || len(*ran) != 1 || !res.Route.ExtraUsage || res.Route.CostClass != router.MeteredPool {
		t.Fatalf("on: %+v, %v", res.Route, err)
	}
	if len(notes) == 0 || notes[0] != "afk: claude's plan is spent, so this run draws on its extra usage, billed beyond the plan (4.10 of 50 USD used)" {
		t.Errorf("notes: %q", notes)
	}
	c, ran = keyedCore(t, nil, "")
	spent(c)
	notes = nil
	res, err = c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, func(s string) { notes = append(notes, s) })
	if err != nil || !res.OK || len(*ran) != 1 || !res.Route.ExtraUsage {
		t.Fatalf("pinned: %+v, %v", res.Route, err)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "draws on its extra usage") {
		t.Errorf("pinned notes: %q", notes)
	}
}

func spentClaude(c *Core) {
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		if h != "claude" {
			return harness.Account{}, false
		}
		return harness.Account{Windows: []harness.Window{{Minutes: 300, UsedPct: 100, ResetsAt: time.Now().Add(time.Hour).Unix()}},
			Extra: &harness.Extra{Enabled: true, Spent: "4.10", Limit: "50", Currency: "USD"}, At: time.Now().Unix(), UsageSource: "vendor"}, true
	}
}

// What didn't name the route by hand doesn't draw on extra usage with
// pay-per-token routes off: a served call, --model alone, a follow-up.
func TestExtraUsageNeedsAllowMeteredUnlessYouPin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	held := engine.Route{Harness: "claude", Model: "sonnet", LaunchClass: "claude-native", EntitlementPool: "anthropic-max", CostClass: "subscription"}
	for name, req := range map[string]PrintRequest{
		"served":     {Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet", NotYourPin: true}},
		"model only": {Prompt: "hi", Flags: engine.RouteFlags{Model: "sonnet"}},
		"follow-up":  {Prompt: "and now", Continue: &Conversation{Route: held, Session: "11111111-1111-1111-1111-111111111111"}},
	} {
		c, ran := keyedCore(t, nil, "")
		spentClaude(c)
		_, err := c.Print(context.Background(), req, nil)
		if err == nil || len(*ran) != 0 {
			t.Errorf("%s: ran %v, err %v", name, *ran, err)
		}
	}
	// With them on, a follow-up runs and says it draws on extra usage.
	c, ran := keyedCore(t, nil, "[route]\nallow_metered = true\n")
	spentClaude(c)
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "and now", Continue: &Conversation{Route: held, Session: "11111111-1111-1111-1111-111111111111"}}, func(s string) { notes = append(notes, s) })
	if err != nil || len(*ran) != 1 || !res.Route.ExtraUsage || res.Route.CostClass != router.MeteredPool {
		t.Fatalf("follow-up on: %+v, %v", res.Route, err)
	}
	if !strings.Contains(strings.Join(notes, "|"), "draws on its extra usage") {
		t.Errorf("notes: %q", notes)
	}
}

// A follow-up after the plan refilled drops the extra-usage note.
func TestAFollowUpAfterTheRefillIsOnThePlan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, _ := keyedCore(t, nil, "")
	held := engine.Route{Harness: "claude", Model: "sonnet", LaunchClass: "claude-native", EntitlementPool: "anthropic-max", CostClass: router.MeteredPool, ExtraUsage: true,
		PoolUsageNote: "claude's plan is spent, so this run draws on its extra usage, billed beyond the plan (4.10 of 50 USD used)"}
	var notes []string
	res, err := c.Print(context.Background(), PrintRequest{Prompt: "and now", Continue: &Conversation{Route: held, Session: "11111111-1111-1111-1111-111111111111"}}, func(s string) { notes = append(notes, s) })
	if err != nil || res.Route.ExtraUsage || res.Route.CostClass == router.MeteredPool || res.Route.PoolUsageNote != "" {
		t.Fatalf("%+v, %v", res.Route, err)
	}
	if strings.Contains(strings.Join(notes, "|"), "extra usage") {
		t.Errorf("notes: %q", notes)
	}
}

// A rule against pay-per-token routes stops a pin on extra usage.
func TestANeverMeteredRuleStopsAPinOnExtraUsage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran := keyedCore(t, nil, "[[route.rule]]\nname = \"no per-token\"\nnever = [\"metered\"]\n")
	spentClaude(c)
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Harness: "claude", Model: "sonnet"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "no per-token") || len(*ran) != 0 {
		t.Fatalf("ran %v, err %v", *ran, err)
	}
}

// --model alone on a spent plan says why nothing serves it, and what a
// pin would cost.
func TestModelAloneOnASpentPlanSaysWhy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran := keyedCore(t, nil, "")
	spentClaude(c)
	_, err := c.Print(context.Background(), PrintRequest{Prompt: "hi", Flags: engine.RouteFlags{Model: "sonnet"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "claude serves sonnet, but its plan is spent and a run would draw on its extra usage") || len(*ran) != 0 {
		t.Fatalf("ran %v, err %v", *ran, err)
	}
}
