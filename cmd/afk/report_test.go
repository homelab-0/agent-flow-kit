package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/usagehist"
)

func TestReportMonth(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, utc)
	from, to, err := monthBounds("2026-11", now, utc)
	if err != nil || from.Day() != 1 || to.Month() != 12 {
		t.Fatalf("%v %v %v", from, to, err)
	}
	rec := func(h, pool, cost, ended string, secs int64, tok *runrec.Tokens) runrec.Record {
		return runrec.Record{Route: engine.Route{Harness: h, EntitlementPool: pool, CostClass: cost}, EndedAt: ended, DurationS: secs, Tokens: tok}
	}
	extra := rec("claude", "anthropic-max", "subscription", "2026-11-13T10:00:00Z", 100, nil)
	extra.Route.ExtraUsage = true
	recs := []runrec.Record{
		rec("claude", "anthropic-max", "subscription", "2026-11-10T10:00:00Z", 600, &runrec.Tokens{Input: 12000, Output: 800}),
		rec("claude", "anthropic-max", "subscription", "2026-11-11T10:00:00Z", 3000, nil),
		rec("claude", "anthropic-max", "subscription", "2026-10-30T10:00:00Z", 999, nil), // last month
		rec("codex", "openai-plus", "subscription", "2026-11-12T10:00:00Z", 60, nil),
		// Not on a plan: an API key, a gateway, a local model, extra usage.
		rec("claude", "api-metered", "api-metered", "2026-11-12T10:00:00Z", 10, nil),
		rec("opencode", "litellm-local", "local", "2026-11-12T10:00:00Z", 10, nil),
		rec("claude", "", "", "2026-11-12T10:00:00Z", 10, nil),
		extra,
	}
	r := func(pool, window string, used float64, resets, at string) usagehist.Reading {
		return usagehist.Reading{Pool: pool, Window: window, UsedPct: used, ResetsAt: resets, ObservedAt: at}
	}
	readings := []usagehist.Reading{
		// One week, its reset given a second apart by two sources; read
		// two hours before it: known.
		r("anthropic-max", "weekly", 50, "2026-11-08T08:59:59Z", "2026-11-05T09:00:00Z"),
		r("anthropic-max", "weekly", 71, "2026-11-08T09:00:00Z", "2026-11-08T07:00:00Z"),
		// Last read three days before: unknown.
		r("anthropic-max", "weekly", 20, "2026-11-15T09:00:00Z", "2026-11-12T09:00:00Z"),
		// Not reset yet: left out.
		r("anthropic-max", "weekly", 30, "2026-12-06T09:00:00Z", "2026-11-29T11:00:00Z"),
		// A limit on one model alone: its own line, never the plan's week.
		{Pool: "anthropic-max", Window: "weekly", Limit: "Fable", UsedPct: 100, ResetsAt: "2026-11-08T09:00:00Z", ObservedAt: "2026-11-08T07:30:00Z"},
		r("anthropic-max", "5h", 90, "2026-11-10T15:00:00Z", "2026-11-10T14:30:00Z"),
		r("anthropic-max", "5h", 10, "2026-11-11T15:00:00Z", "2026-11-11T14:50:00Z"),
		r("anthropic-max", "5h", 40, "2026-11-12T15:00:00Z", "2026-11-12T10:00:00Z"),
		// A plan with readings, no runs, and a barely used week.
		r("xai-grok", "weekly", 8, "2026-11-20T00:00:00Z", "2026-11-19T20:00:00Z"),
		// A plan with no recorded runs but a busy week is not barely touched.
		r("openai-plus", "weekly", 60, "2026-11-21T00:00:00Z", "2026-11-20T20:00:00Z"),
	}
	rep := buildReport(recs, readings, from, to, now)
	if len(rep.Plans) != 3 || rep.Plans[0].Pool != "anthropic-max" {
		t.Fatalf("%+v", rep.Plans)
	}
	c := rep.Plans[0]
	if c.Runs != 2 || c.Seconds != 3600 || c.Tokens == nil || c.Tokens.Input != 12000 || c.TokenRun != 1 || len(c.Windows) != 6 {
		t.Fatalf("claude %+v", c)
	}
	if w := c.Windows[0]; w.Window != "weekly" || w.UsedPct == nil || *w.UsedPct != 71 || w.ResetsAt != "2026-11-08T09:00:00Z" {
		t.Errorf("first week %+v", w)
	}
	if w := c.Windows[1]; w.UsedPct != nil || w.BeforeResetS != 3*24*3600 {
		t.Errorf("unread week %+v", w)
	}
	if rep.Outside.Runs != 4 || rep.Outside.Seconds != 130 {
		t.Errorf("outside plans %+v", rep.Outside)
	}
	var b bytes.Buffer
	printReport(&b, rep, utc)
	s := b.String()
	for _, want := range []string{"Your plans in November 2026", "anthropic-max\n", "  runs      2, 1h 0m", "  weekly    Nov 8 09:00 71% used", "  model     Fable (weekly) Nov 8 09:00 100% used", "            Nov 15 09:00 unknown (last reading 3d 0h before)",
		"  5-hour    3 seen to reset this month; 2 read within an hour of the reset: 50% used on average, 1 under 20%; 1 unknown", "12k in, 800 out, reported for 1 of 2 runs",
		"openai-plus", "xai-grok", "Not on a plan (API key, extra usage, gateway, local or free model, or a CLI with no plan of its own)\n", "  runs      4, 2m", "Barely touched", "xai-grok: its weekly windows were 8% used on average", "No price comparison"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	for _, not := range []string{"Dec 6", "openai-plus: ", "api-metered", "litellm-local", "Nov 8 08:59", "\nclaude\n"} {
		if strings.Contains(s, not) {
			t.Errorf("%q in\n%s", not, s)
		}
	}
}

func TestReportCommandWords(t *testing.T) {
	for argv, want := range map[string]bool{"report": true, "report --json": true, "report --month 2026-11": true, "report --month=2026-11 --json": true,
		"report the flaky test": false, "fix the report": false} {
		if got := isReportCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"--month", "nov"}, {"--month"}, {"--nope"}} {
		if rc := reportCmd(args, &out, &errb); rc != 2 {
			t.Errorf("%v: rc %d", args, rc)
		}
	}
}

func TestReportFiveHourOnlyAndAntigravity(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, utc)
	from, to, _ := monthBounds("2026-11", now, utc)
	recs := []runrec.Record{{Route: engine.Route{Harness: "agy", EntitlementPool: "antigravity-pool", CostClass: "subscription"}, EndedAt: "2026-11-10T10:00:00Z", DurationS: 60}}
	readings := []usagehist.Reading{
		// Used straight from its CLI, 5-hour figures only, half used: not barely touched.
		{Pool: "openai-plus", Window: "5h", UsedPct: 50, ResetsAt: "2026-11-10T15:00:00Z", ObservedAt: "2026-11-10T14:30:00Z"},
		// Only low 5-hour figures: barely touched.
		{Pool: "xai-grok", Window: "5h", UsedPct: 5, ResetsAt: "2026-11-10T15:00:00Z", ObservedAt: "2026-11-10T14:30:00Z"},
	}
	var b bytes.Buffer
	printReport(&b, buildReport(recs, readings, from, to, now), utc)
	s := b.String()
	for _, want := range []string{"xai-grok: no recorded runs", "windows   not kept: Antigravity"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if strings.Contains(s, "openai-plus: ") {
		t.Errorf("busy 5-hour plan listed as barely touched:\n%s", s)
	}
}

// Early in a month no window has reset yet, but the days AFK read are
// in the report, as the web's chart draws them: a model's limit used up
// on one day is in the JSON and the text too.
func TestReportDaysBeforeAnyReset(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, utc)
	from, to, _ := monthBounds("2026-12", now, utc)
	readings := []usagehist.Reading{
		{Pool: "anthropic-max", Window: "weekly", Limit: "Fable", UsedPct: 80, ResetsAt: "2026-12-08T00:00:00Z", ObservedAt: "2026-12-03T09:00:00Z"},
		{Pool: "anthropic-max", Window: "weekly", Limit: "Fable", UsedPct: 100, ResetsAt: "2026-12-08T00:00:00Z", ObservedAt: "2026-12-03T20:00:00Z"},
		{Pool: "anthropic-max", Window: "weekly", UsedPct: 40, ResetsAt: "2026-12-08T00:00:00Z", ObservedAt: "2026-12-04T10:00:00Z"},
		// Last month's: not this month's day.
		{Pool: "anthropic-max", Window: "weekly", UsedPct: 10, ResetsAt: "2026-12-08T00:00:00Z", ObservedAt: "2026-11-30T10:00:00Z"},
	}
	rep := buildReport(nil, readings, from, to, now)
	if len(rep.Plans) != 1 || len(rep.Plans[0].Windows) != 0 {
		t.Fatalf("plans %+v", rep.Plans)
	}
	want := []reportDay{
		{Date: "2026-12-04", Window: "weekly", UsedPct: 40, LastReading: "2026-12-04T10:00:00Z"},
		{Date: "2026-12-03", Window: "weekly", Limit: "Fable", UsedPct: 100, LastReading: "2026-12-03T20:00:00Z"},
	}
	if got := rep.Plans[0].Days; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("days %+v", got)
	}
	var b bytes.Buffer
	printReport(&b, rep, utc)
	s := b.String()
	for _, w := range []string{"windows   none reset yet this month", "days      weekly: read on 1, never at the limit", "days      Fable weekly: read on 1, at the limit on 1"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in\n%s", w, s)
		}
	}
	if strings.Contains(s, "no usage reading") {
		t.Errorf("says no reading:\n%s", s)
	}
}

// A run on a model you named carries no plan in its record. It ran the
// CLI on its own sign-in, so it is one of that plan's runs, not one
// that wasn't on a plan.
func TestReportCountsARunOnAModelYouNamed(t *testing.T) {
	utc := time.UTC
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, utc)
	from, to, _ := monthBounds("2026-11", now, utc)
	pin := func(h string, secs int64) runrec.Record {
		return runrec.Record{Route: engine.Route{Harness: h, Pinned: true}, EndedAt: "2026-11-10T10:00:00Z", DurationS: secs}
	}
	keyed := pin("claude", 7)
	keyed.Route.CostClass, keyed.Route.EntitlementPool = "api-metered", "api-metered"
	gateway := pin("claude", 11)
	gateway.Route.LaunchClass = "claude-gateway"
	rep := buildReport([]runrec.Record{
		{Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}, EndedAt: "2026-11-09T10:00:00Z", DurationS: 60},
		pin("claude", 30), pin("codex", 40), pin("opencode", 5), keyed, gateway,
	}, nil, from, to, now)
	if len(rep.Plans) != 2 || rep.Plans[0].Pool != "anthropic-max" || rep.Plans[0].Runs != 2 || rep.Plans[0].Seconds != 90 ||
		rep.Plans[1].Pool != "openai-plus" || rep.Plans[1].Runs != 1 || rep.Plans[1].Seconds != 40 {
		t.Errorf("%+v", rep.Plans)
	}
	if rep.Outside.Runs != 3 || rep.Outside.Seconds != 23 {
		t.Errorf("outside plans %+v", rep.Outside)
	}
}
