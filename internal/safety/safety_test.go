package safety

import (
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

var now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

const max = "anthropic-max"

// run is a run on a plan: start and end as "12-02 14:05".
func run(where, pool, start, end string) runrec.Record {
	at := func(s string) string {
		t, err := time.Parse("2006-01-02 15:04", "2026-"+s)
		if err != nil {
			panic(err)
		}
		return runrec.Stamp(t)
	}
	return runrec.Record{Where: where, Headless: where == "here", StartedAt: at(start), EndedAt: at(end),
		Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: pool}}
}

func claude() Plan {
	return Plan{Pool: max, CLI: "claude", Display: "Claude Code", Vendor: "Anthropic", Policy: "https://example.com/policy", PolicyChecked: "2026-12-04", Answers: true, Installed: true}
}

func inputs(runs ...runrec.Record) Inputs {
	return Inputs{Now: now, Days: 30, Loc: time.UTC, Plans: []Plan{claude()}, Runs: runs, Listen: "127.0.0.1:8484"}
}

func line(t *testing.T, r Report, pool, id string) Line {
	t.Helper()
	for _, p := range r.Plans {
		if p.Pool != pool {
			continue
		}
		for _, l := range p.Lines {
			if l.ID == id {
				return l
			}
		}
	}
	t.Fatalf("no %s line for %s in %+v", id, pool, r.Plans)
	return Line{}
}

func TestSessionsAtOnceIsThePeakOverlap(t *testing.T) {
	r := Build(inputs(
		run("here", max, "12-02 14:00", "12-02 14:30"),
		run("bg", max, "12-02 14:05", "12-02 14:20"),
		run("bg", max, "12-02 14:10", "12-02 14:15"),
		// Starts the instant another ends: no overlap with it.
		run("here", max, "12-02 14:15", "12-02 14:16"),
		run("here", max, "12-03 09:00", "12-03 09:10"),
	), DefaultLines)
	l := line(t, r, max, "at-once")
	if l.Verdict != Fine || !strings.HasPrefix(l.What, "3 at most, on 2026-12-02 14:10") {
		t.Errorf("%+v", l)
	}
	if r.Plans[0].Runs != 5 {
		t.Errorf("runs: %d", r.Plans[0].Runs)
	}
}

func TestSessionsAtOnceOverAFKsLineIsWorthALook(t *testing.T) {
	var runs []runrec.Record
	for i := 0; i < DefaultLines.AtOnce; i++ {
		runs = append(runs, run("bg", max, "12-02 14:00", "12-02 14:30"))
	}
	if l := line(t, Build(inputs(runs...), DefaultLines), max, "at-once"); l.Verdict != Fine {
		t.Errorf("at the line: %+v", l)
	}
	runs = append(runs, run("bg", max, "12-02 14:29", "12-02 14:40"))
	l := line(t, Build(inputs(runs...), DefaultLines), max, "at-once")
	if l.Verdict != Look || !strings.HasPrefix(l.What, "5 at most") || len(l.Evidence) != 1 || !strings.Contains(l.Evidence[0], "AFK's line is 4") {
		t.Errorf("over the line: %+v", l)
	}
}

// Times are kept to the second, so only an overlap the records are sure
// of counts: quick calls one after another in the same second are not
// "at once".
func TestOnlyACertainOverlapCountsAsAtOnce(t *testing.T) {
	quick := func(at string) runrec.Record { return run("serve", max, at, at) }
	for _, c := range []struct {
		name string
		runs []runrec.Record
		want string
	}{
		{"one quick run", []runrec.Record{quick("12-02 14:00")}, "1 at most, on 2026-12-02 14:00"},
		{"quick runs in the same second", []runrec.Record{quick("12-02 14:00"), quick("12-02 14:00"), quick("12-02 14:00")}, "1 at most"},
		{"a quick run inside a long one", []runrec.Record{run("bg", max, "12-02 13:00", "12-02 15:00"), quick("12-02 14:00"), quick("12-02 14:00")}, "2 at most, on 2026-12-02 14:00"},
		{"a quick run in the second a long one began", []runrec.Record{run("bg", max, "12-02 14:00", "12-02 15:00"), quick("12-02 14:00")}, "1 at most"},
		{"a quick run in the second a long one ended", []runrec.Record{run("bg", max, "12-02 13:00", "12-02 14:00"), quick("12-02 14:00")}, "1 at most"},
		{"one ends as the next begins", []runrec.Record{run("bg", max, "12-02 13:00", "12-02 14:00"), run("bg", max, "12-02 14:00", "12-02 15:00")}, "1 at most"},
	} {
		if l := line(t, Build(inputs(c.runs...), DefaultLines), max, "at-once"); !strings.HasPrefix(l.What, c.want) {
			t.Errorf("%s: %+v", c.name, l)
		}
	}
	// A record with no end AFK can read counts as a run with no length.
	a, b := run("bg", max, "12-02 13:00", "12-02 15:00"), run("bg", max, "12-02 14:00", "12-02 14:30")
	b.EndedAt = ""
	if l := line(t, Build(inputs(a, b), DefaultLines), max, "at-once"); !strings.HasPrefix(l.What, "2 at most, on 2026-12-02 14:00") {
		t.Errorf("%+v", l)
	}
}

func TestHoursWithTrafficCountsADayAndARow(t *testing.T) {
	r := Build(inputs(
		// 09, 10 and 11 on the 2nd.
		run("bg", max, "12-02 09:10", "12-02 11:05"),
		run("here", max, "12-02 15:00", "12-02 15:01"),
		// 23 on the 2nd through 01 on the 3rd: three in a row, over midnight.
		run("serve", max, "12-02 23:30", "12-03 01:10"),
	), DefaultLines)
	l := line(t, r, max, "hours")
	if l.Verdict != Fine || l.What != "5 hours of a day's 24 at most (2026-12-02), 3 hours in a row at most" {
		t.Errorf("%+v", l)
	}
	if len(l.Evidence) != 1 || l.Evidence[0] != "hours of the day with runs: 00-01, 09-11, 15, 23" {
		t.Errorf("%v", l.Evidence)
	}
	// A record's times are whole seconds, so a run that ended at 10:00
	// was still going in the first second of hour 10.
	l = line(t, Build(inputs(run("bg", max, "12-02 09:00", "12-02 10:00")), DefaultLines), max, "hours")
	if l.What != "2 hours of a day's 24 at most (2026-12-02), 2 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 09-10" {
		t.Errorf("%+v", l)
	}
	l = line(t, Build(inputs(run("bg", max, "12-02 09:00", "12-02 09:59")), DefaultLines), max, "hours")
	if l.What != "1 hour of a day's 24 at most (2026-12-02), 1 hour in a row at most" {
		t.Errorf("%+v", l)
	}
}

func TestHoursAreCountedInTheLocalDay(t *testing.T) {
	in := inputs(run("bg", max, "12-02 23:10", "12-03 00:50"))
	in.Loc = time.FixedZone("west", -5*3600)
	l := line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "2 hours of a day's 24 at most (2026-12-02), 2 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 18-19" {
		t.Errorf("%+v", l)
	}
}

func TestASessionYouWorkedInCountsForTheHourItBegan(t *testing.T) {
	// Left open for a day: AFK can't see when anything was sent in it.
	s := run("here", max, "12-01 08:30", "12-02 08:30")
	s.Headless = false
	l := line(t, Build(inputs(s), DefaultLines), max, "hours")
	if l.Verdict != Fine || !strings.HasPrefix(l.What, "1 hour of a day's 24 at most (2026-12-01), 1 hour in a row") {
		t.Errorf("%+v", l)
	}
	// A run in AFK that AFK ran itself is traffic in every hour of it.
	s.Headless = true
	if l := line(t, Build(inputs(s), DefaultLines), max, "hours"); l.Verdict != Look || !strings.Contains(l.What, "25 hours in a row at most") {
		t.Errorf("%+v", l)
	}
	// So is a background run.
	s.Where, s.Headless = "bg", false
	l = line(t, Build(inputs(s), DefaultLines), max, "hours")
	if l.Verdict != Look || !strings.Contains(l.What, "25 hours in a row at most") || !strings.Contains(l.What, "16 hours of a day's 24 at most (2026-12-01)") {
		t.Errorf("%+v", l)
	}
	if len(l.Evidence) != 2 || !strings.Contains(l.Evidence[1], "AFK's line is 16 hours") {
		t.Errorf("%v", l.Evidence)
	}
}

func TestHoursOfOneDayOverTheLineWithNoLongRow(t *testing.T) {
	// Every hour but 03, 07, 11, 15, 19 and 23: 18 hours, 3 in a row.
	var runs []runrec.Record
	for h := 0; h < 24; h++ {
		if h%4 == 3 {
			continue
		}
		hh := time.Date(2026, 12, 2, h, 5, 0, 0, time.UTC).Format("01-02 15:04")
		runs = append(runs, run("serve", max, hh, hh))
	}
	l := line(t, Build(inputs(runs...), DefaultLines), max, "hours")
	if l.Verdict != Look || l.What != "18 hours of a day's 24 at most (2026-12-02), 3 hours in a row at most" {
		t.Errorf("%+v", l)
	}
}

func TestSixteenHoursIsAtTheLine(t *testing.T) {
	l := line(t, Build(inputs(run("bg", max, "12-02 00:05", "12-02 15:55")), DefaultLines), max, "hours")
	if l.Verdict != Fine || !strings.HasPrefix(l.What, "16 hours of a day's 24 at most") {
		t.Errorf("%+v", l)
	}
}

func TestUnattendedRunsAreBackgroundAndKeyCalls(t *testing.T) {
	k := run("serve", max, "12-02 10:00", "12-02 10:01")
	k.Key = "gateway"
	k2 := run("serve", max, "12-02 11:00", "12-02 11:01")
	k2.Key = "gateway"
	r := Build(inputs(
		run("here", max, "12-01 09:00", "12-01 09:05"),
		run("race", max, "12-01 09:10", "12-01 09:15"),
		run("second", max, "12-01 09:20", "12-01 09:25"),
		run("mcp", max, "12-01 10:00", "12-01 10:05"),
		run("acp", max, "12-01 11:00", "12-01 11:05"),
		run("acp", max, "12-01 11:10", "12-01 11:15"),
		run("bg", max, "12-02 09:00", "12-02 09:05"),
		run("bg", max, "12-03 09:00", "12-03 09:05"),
		k, k2,
	), DefaultLines)
	l := line(t, r, max, "unattended")
	if l.Verdict != Fine || l.What != "4 of 10 runs (2 in the background, 2 through keys), 3 in a day at most (2026-12-02)" {
		t.Errorf("%+v", l)
	}
	want := []string{"3 runs from another tool with AFK inside it (1 over MCP, 2 over ACP), not counted as unattended", "key gateway: 2 runs"}
	if strings.Join(l.Evidence, "|") != strings.Join(want, "|") {
		t.Errorf("%v", l.Evidence)
	}
}

func TestNoUnattendedRunsSaysSo(t *testing.T) {
	l := line(t, Build(inputs(run("here", max, "12-01 09:00", "12-01 09:05")), DefaultLines), max, "unattended")
	if l.Verdict != Fine || l.What != "0 of 1 run" || len(l.Evidence) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestUnattendedRunsOverAFKsLineInOneDay(t *testing.T) {
	lines := Lines{AtOnce: 4, Hours: 16, UnattendedDay: 3}
	var runs []runrec.Record
	for i := 0; i < 3; i++ {
		runs = append(runs, run("bg", max, "12-02 09:00", "12-02 09:01"))
	}
	// Another day's don't add to the busiest day.
	runs = append(runs, run("bg", max, "12-03 09:00", "12-03 09:01"))
	if l := line(t, Build(inputs(runs...), lines), max, "unattended"); l.Verdict != Fine {
		t.Errorf("at the line: %+v", l)
	}
	runs = append(runs, run("serve", max, "12-02 19:00", "12-02 19:01"))
	l := line(t, Build(inputs(runs...), lines), max, "unattended")
	if l.Verdict != Look || !strings.Contains(l.What, "4 in a day at most (2026-12-02)") || !strings.Contains(strings.Join(l.Evidence, "|"), "AFK's line is 3 unattended runs in a day") {
		t.Errorf("over: %+v", l)
	}
}

func TestUnattendedRunsAreCountedInTheLocalDay(t *testing.T) {
	// 23:00 on the 2nd and 02:00 on the 3rd, UTC: the same evening five
	// hours west.
	in := inputs(run("bg", max, "12-02 23:00", "12-02 23:05"), run("bg", max, "12-03 02:00", "12-03 02:05"))
	in.Loc = time.FixedZone("west", -5*3600)
	if l := line(t, Build(in, DefaultLines), max, "unattended"); !strings.HasSuffix(l.What, "2 in a day at most (2026-12-02)") {
		t.Errorf("%+v", l)
	}
	in.Loc = time.UTC
	if l := line(t, Build(in, DefaultLines), max, "unattended"); !strings.HasSuffix(l.What, "1 in a day at most (2026-12-02)") {
		t.Errorf("%+v", l)
	}
}

// A run on a model you named is recorded with no pool or price when it
// ran on the CLI's own sign-in. It still drew on that CLI's plan.
func TestARunOnAModelYouNamedCountsOnTheCLIsPlan(t *testing.T) {
	pinned := func(where, cli string) runrec.Record {
		r := run(where, "", "12-02 09:00", "12-02 09:05")
		r.Route = engine.Route{Harness: cli, Model: "m", Pinned: true}
		return r
	}
	served := pinned("serve", "claude")
	served.Key = "claude-key"
	keyed := pinned("serve", "claude") // the CLI was on an API key
	keyed.Route.CostClass, keyed.Route.EntitlementPool = "api-metered", "api-metered"
	extra := pinned("bg", "claude") // the plan was spent
	extra.Route.CostClass, extra.Route.EntitlementPool, extra.Route.ExtraUsage = "api-metered", max, true
	gateway := pinned("bg", "claude")
	gateway.Route.LaunchClass = "claude-gateway"
	local := pinned("bg", "claude")
	local.Route.LaunchClass = "claude-local"
	notPinned := pinned("bg", "claude") // no pool and not a pin: not known
	notPinned.Route.Pinned = false
	r := Build(inputs(served, pinned("acp", "claude"), pinned("assist", "claude"), pinned("bg", "opencode"), keyed, extra, gateway, local, notPinned), DefaultLines)
	if len(r.Plans) != 1 || r.Plans[0].Runs != 3 {
		t.Fatalf("%+v", r.Plans)
	}
	l := line(t, r, max, "unattended")
	if l.What != "1 of 3 runs (0 in the background, 1 through keys), 1 in a day at most (2026-12-02)" || strings.Join(l.Evidence, "|") != "1 run from another tool with AFK inside it (0 over MCP, 1 over ACP), not counted as unattended|key claude-key: 1 run" {
		t.Errorf("%+v", l)
	}
}

// Hours are clock hours of the time zone, where the zone's hours don't
// begin on UTC's too.
func TestHoursAreClockHoursInAHalfHourZone(t *testing.T) {
	// 11:10 to 11:20 on the 2nd and 00:10 to 00:12 on the 3rd, at +05:30.
	in := inputs(run("bg", max, "12-02 05:40", "12-02 05:50"), run("bg", max, "12-02 18:40", "12-02 18:42"))
	in.Loc = time.FixedZone("ist", 5*3600+1800)
	l := line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "1 hour of a day's 24 at most (2026-12-02), 1 hour in a row at most" || l.Evidence[0] != "hours of the day with runs: 00, 11" {
		t.Errorf("%+v", l)
	}
	// 10:40 to 11:20 there is two clock hours, in a row.
	in = inputs(run("bg", max, "12-02 05:10", "12-02 05:50"))
	in.Loc = time.FixedZone("ist", 5*3600+1800)
	if l := line(t, Build(in, DefaultLines), max, "hours"); l.What != "2 hours of a day's 24 at most (2026-12-02), 2 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 10-11" {
		t.Errorf("%+v", l)
	}
	// And west of UTC by a half hour.
	in = inputs(run("bg", max, "12-02 05:10", "12-02 05:50"))
	in.Loc = time.FixedZone("nst", -(3*3600 + 1800))
	if l := line(t, Build(in, DefaultLines), max, "hours"); l.What != "2 hours of a day's 24 at most (2026-12-02), 2 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 01-02" {
		t.Errorf("%+v", l)
	}
}

// The day the clocks go back has 25 hours; a day's clock still has 24.
func TestADayTheClocksGoBackHasTwentyFourClockHours(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no time zone database here")
	}
	// The whole of 2026-11-01 in New York: 04:00 UTC to 05:00 UTC the next day.
	in := inputs(run("bg", max, "11-01 04:00", "11-02 04:59"))
	in.Now, in.Loc = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC), ny
	l := line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "24 hours of a day's 24 at most (2026-11-01), 25 hours in a row at most" {
		t.Errorf("%+v", l)
	}
}

// What began before the period is counted from the period's start.
func TestRunsThatBeganBeforeThePeriod(t *testing.T) {
	// The period is the last day: from 12-03 12:00.
	handed := run("here", max, "12-01 09:00", "12-04 10:00")
	handed.Headless = false
	in := inputs(handed)
	in.Days = 1
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "hours"); l.Verdict != NoData || !strings.HasPrefix(l.What, "the runs in this period are sessions you worked in yourself that began before it") || len(l.Evidence) != 0 {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, max, "at-once"); l.What != "1 at most, on 2026-12-03 12:00" {
		t.Errorf("%+v", l)
	}
	// Nor in the hour the period begins in, when it began earlier in that hour.
	handed = run("here", max, "12-03 12:10", "12-04 10:00")
	handed.Headless = false
	in = inputs(handed)
	in.Now, in.Days = now.Add(30*time.Minute), 1
	if l := line(t, Build(in, DefaultLines), max, "hours"); l.Verdict != NoData || len(l.Evidence) != 0 {
		t.Errorf("%+v", l)
	}
	in = inputs(run("bg", max, "12-01 09:00", "12-03 13:10"), run("bg", max, "12-03 13:00", "12-03 13:30"))
	in.Days = 1
	r = Build(in, DefaultLines)
	if l := line(t, r, max, "at-once"); l.What != "2 at most, on 2026-12-03 13:00" {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, max, "unattended"); l.What != "2 of 2 runs (2 in the background, 0 through keys), 2 in a day at most (2026-12-03)" {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, max, "hours"); l.What != "2 hours of a day's 24 at most (2026-12-03), 2 hours in a row at most" {
		t.Errorf("%+v", l)
	}
}

func TestOnlyPlanRunsInTheWindowCount(t *testing.T) {
	metered := run("bg", max, "12-02 09:00", "12-02 09:05")
	metered.Route.CostClass = "metered"
	extra := run("bg", max, "12-02 09:00", "12-02 09:05")
	extra.Route.ExtraUsage = true
	old := run("bg", max, "11-01 09:00", "11-01 09:05")
	// Began before the window and ended in it: still traffic in it.
	edge := run("bg", max, "11-04 10:00", "11-04 12:30")
	bad := run("bg", max, "12-02 09:00", "12-02 09:05")
	bad.StartedAt = "yesterday"
	r := Build(inputs(metered, extra, old, edge, bad), DefaultLines)
	if r.Plans[0].Runs != 1 {
		t.Errorf("runs: %d", r.Plans[0].Runs)
	}
	// Only the hour inside the window is counted.
	if l := line(t, r, max, "hours"); !strings.HasPrefix(l.What, "1 hour of a day's 24 at most (2026-11-04)") {
		t.Errorf("%+v", l)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "1 run record with no start time AFK can read, not counted" {
		t.Errorf("%v", r.Problems)
	}
	if r.From != "2026-11-04T12:00:00Z" || r.To != "2026-12-04T12:00:00Z" || r.Days != 30 || r.Schema != Schema {
		t.Errorf("%s %s", r.From, r.To)
	}
}

func TestAPlanWithNoRunsHasNothingToGoOn(t *testing.T) {
	in := inputs()
	in.Plans = append(in.Plans, Plan{Pool: "openai-plus", CLI: "codex"}) // not installed
	r := Build(in, DefaultLines)
	if len(r.Plans) != 1 || r.Plans[0].Pool != max {
		t.Fatalf("%+v", r.Plans)
	}
	l := line(t, r, max, "runs")
	if l.Verdict != NoData || !strings.Contains(l.What, "no runs on this plan in the last 30 days") {
		t.Errorf("%+v", l)
	}
	if len(r.Plans[0].Lines) != 3 {
		t.Errorf("%+v", r.Plans[0].Lines)
	}
}

func TestRunsOnAPlanWhoseCLIIsGoneAreStillShown(t *testing.T) {
	in := inputs(run("bg", "xai-grok", "12-02 09:00", "12-02 09:05"), run("bg", "team-pool", "12-02 09:00", "12-02 09:05"))
	in.Plans = append(in.Plans, Plan{Pool: "xai-grok", CLI: "grok", Display: "Grok CLI"})
	r := Build(in, DefaultLines)
	var got []string
	for _, p := range r.Plans {
		got = append(got, p.Pool+"/"+p.Display)
	}
	if strings.Join(got, " ") != "anthropic-max/Claude Code team-pool/ xai-grok/Grok CLI" {
		t.Errorf("%v", got)
	}
}

func key(name, kind, cli string) apikey.Key {
	return apikey.Key{Name: name, Kind: kind, Harness: cli, Limits: apikey.DefaultLimits(kind)}
}

func TestKeysReachAPlanOnlyWithPlanRunsOn(t *testing.T) {
	in := inputs()
	in.Keys = []apikey.Key{key("gateway", apikey.KindRouter, "")}
	l := line(t, Build(in, DefaultLines), max, "keys")
	if l.Verdict != Fine || l.What != "serve.plan_runs is off, so no AFK key can run this plan (1 active key)" {
		t.Errorf("%+v", l)
	}
	in.PlanRuns = true
	l = line(t, Build(in, DefaultLines), max, "keys")
	if l.Verdict != Fine || l.What != "1 key can run this plan, each with every limit set" || len(l.Evidence) != 1 || !strings.HasPrefix(l.Evidence[0], "gateway (router key): 10 /min") {
		t.Errorf("%+v", l)
	}
}

func TestWhichKeysReachAPlan(t *testing.T) {
	revoked := key("old", apikey.KindRouter, "")
	at := now
	revoked.Revoked = &at
	folder := key("grok-work", apikey.KindHarness, "grok")
	folder.Dir = "/work"
	grok := Plan{Pool: "xai-grok", CLI: "grok", Installed: true}
	for _, c := range []struct {
		k    apikey.Key
		p    Plan
		want bool
	}{
		{key("r", apikey.KindRouter, ""), claude(), true},
		{key("c", apikey.KindHarness, "claude"), claude(), true},
		{key("x", apikey.KindHarness, "codex"), claude(), false},
		{revoked, claude(), false},
		// No folder: only a CLI that runs with its tools off.
		{key("r", apikey.KindRouter, ""), grok, false},
		{key("g", apikey.KindHarness, "grok"), grok, false},
		{folder, grok, true},
		{key("r", apikey.KindRouter, ""), Plan{Pool: "team-pool"}, false},
	} {
		if got := Reaches(c.k, c.p); got != c.want {
			t.Errorf("%s -> %s: %v", c.k.Name, c.p.Pool, got)
		}
	}
	in := inputs()
	in.PlanRuns = true
	in.Keys = []apikey.Key{key("x", apikey.KindHarness, "codex"), revoked}
	if l := line(t, Build(in, DefaultLines), max, "keys"); l.Verdict != Fine || l.What != "serve.plan_runs is on, and no active key reaches this plan (1 active key)" {
		t.Errorf("%+v", l)
	}
}

func TestAKeyWithALimitOffIsWorthALook(t *testing.T) {
	for _, off := range []func(*apikey.Limits){
		func(l *apikey.Limits) { l.PerMinute = 0 },
		func(l *apikey.Limits) { l.PerDay = 0 },
		func(l *apikey.Limits) { l.Concurrent = 0 },
	} {
		in := inputs()
		in.PlanRuns = true
		open := key("open", apikey.KindHarness, "claude")
		off(&open.Limits)
		in.Keys = []apikey.Key{key("gateway", apikey.KindRouter, ""), open}
		l := line(t, Build(in, DefaultLines), max, "keys")
		if l.Verdict != Look || l.What != "2 keys can run this plan, 1 with a limit turned off" || len(l.Evidence) != 2 {
			t.Errorf("%+v", l)
		}
	}
}

func TestKeysThatCantBeReadAreNotCalledFine(t *testing.T) {
	in := inputs()
	in.PlanRuns, in.KeysErr, in.Listen = true, "keys.json: permission denied", "0.0.0.0:8484"
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "keys"); l.Verdict != NoData {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, max, "address"); l.Verdict != NoData || l.What != "afk serve is set to listen on 0.0.0.0:8484, which other machines can reach, and AFK can't tell which keys can run this plan" {
		t.Errorf("%+v", l)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "API keys: keys.json: permission denied" {
		t.Errorf("%v", r.Problems)
	}
	// With plan runs off no key can run a plan, readable or not.
	in.PlanRuns = false
	r = Build(in, DefaultLines)
	if k, a := line(t, r, max, "keys"), line(t, r, max, "address"); k.Verdict != Fine || a.Verdict != Fine || k.What != "serve.plan_runs is off, so no AFK key can run this plan" {
		t.Errorf("%+v %+v", k, a)
	}
}

func TestTheAddressMattersWhenAKeyCanRunThePlanFromThere(t *testing.T) {
	in := inputs()
	in.PlanRuns = true
	in.Keys = []apikey.Key{key("gateway", apikey.KindRouter, "")}
	l := line(t, Build(in, DefaultLines), max, "address")
	if l.Verdict != Fine || l.What != "afk serve is set to listen on 127.0.0.1:8484, a loopback address" {
		t.Errorf("%+v", l)
	}
	in.Listen = "0.0.0.0:8484"
	l = line(t, Build(in, DefaultLines), max, "address")
	if l.Verdict != Look || l.What != "afk serve is set to listen on 0.0.0.0:8484, which other machines can reach, and 1 key can run this plan from there" || len(l.Evidence) != 1 {
		t.Errorf("%+v", l)
	}
	in.PlanRuns = false
	l = line(t, Build(in, DefaultLines), max, "address")
	if l.Verdict != Fine || !strings.HasSuffix(l.What, "which other machines can reach, and no key can run this plan from there") {
		t.Errorf("%+v", l)
	}
}

// A running afk serve's address counts, and so does the setting: it is
// where the next one listens, and a state file can be out of date.
func TestARunningServeAndTheSettingBothCount(t *testing.T) {
	in := inputs()
	in.PlanRuns = true
	in.Keys = []apikey.Key{key("gateway", apikey.KindRouter, "")}
	in.Running = "127.0.0.1:8484"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != Fine || l.What != "afk serve's state file says it is listening on 127.0.0.1:8484, a loopback address" {
		t.Errorf("the same as the setting: %+v", l)
	}
	in.Running = "0.0.0.0:9999"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != Look || l.What != "afk serve's state file says it is listening on 0.0.0.0:9999, which other machines can reach; serve.listen is set to 127.0.0.1:8484, a loopback address, and 1 key can run this plan from there" {
		t.Errorf("a wider one running: %+v", l)
	}
	in.Running, in.Listen = "127.0.0.1:9999", "0.0.0.0:8484"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != Look || l.What != "afk serve's state file says it is listening on 127.0.0.1:9999, a loopback address; serve.listen is set to 0.0.0.0:8484, which other machines can reach, and 1 key can run this plan from there" {
		t.Errorf("a wider setting: %+v", l)
	}
	// An address AFK can't read is not called loopback.
	in.Running = "0.0.0.0"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != NoData || l.What != `afk serve's state file says it is listening on "0.0.0.0", which AFK can't read as an address` {
		t.Errorf("%+v", l)
	}
}

// Settings AFK couldn't read are not read as the defaults.
func TestUnreadableSettingsAreNotCalledFine(t *testing.T) {
	in := inputs()
	in.SettingsErr = "config.toml: line 3: bad"
	in.Keys = []apikey.Key{key("gateway", apikey.KindRouter, "")}
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "keys"); l.Verdict != NoData || l.What != "AFK couldn't read its settings, so it can't tell whether a key can run this plan" {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, max, "address"); l.Verdict != NoData || l.What != "AFK couldn't read its settings, so it can't tell where afk serve listens" {
		t.Errorf("%+v", l)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "settings: config.toml: line 3: bad" {
		t.Errorf("%v", r.Problems)
	}
	// What a running one says is still known; which keys reach isn't.
	in.Running = "0.0.0.0:8484"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != NoData || l.What != "afk serve's state file says it is listening on 0.0.0.0:8484, which other machines can reach, and AFK can't tell which keys can run this plan" {
		t.Errorf("%+v", l)
	}
	// A loopback address now says nothing of where the next one listens.
	in.Running = "127.0.0.1:8484"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != NoData || l.What != "afk serve's state file says it is listening on 127.0.0.1:8484, a loopback address; AFK couldn't read its settings, so it can't tell where the next afk serve will listen" {
		t.Errorf("%+v", l)
	}
}

func TestKeysOfAPlanWithNoCLIHere(t *testing.T) {
	in := inputs(run("bg", "xai-grok", "12-02 09:00", "12-02 09:05"), run("bg", "team-pool", "12-02 09:00", "12-02 09:05"))
	in.Plans = append(in.Plans, Plan{Pool: "xai-grok", CLI: "grok", Display: "Grok CLI"})
	in.PlanRuns = true
	folder := key("grok-work", apikey.KindHarness, "grok")
	folder.Dir = "/work"
	in.Keys = []apikey.Key{folder, key("gateway", apikey.KindRouter, "")}
	r := Build(in, DefaultLines)
	if l := line(t, r, "xai-grok", "keys"); l.Verdict != Fine || l.What != "its CLI isn't installed here, or is turned off in AFK, so no key can run this plan (2 active keys)" {
		t.Errorf("%+v", l)
	}
	if l := line(t, r, "team-pool", "keys"); l.Verdict != NoData || l.What != "AFK doesn't know which CLI this plan belongs to, so it can't tell which keys reach it" {
		t.Errorf("%+v", l)
	}
	in.Listen = "0.0.0.0:8484"
	r = Build(in, DefaultLines)
	if a, b := line(t, r, "xai-grok", "address"), line(t, r, "team-pool", "address"); a.Verdict != Fine || b.Verdict != NoData {
		t.Errorf("%+v %+v", a, b)
	}
}

func TestWhichAddressesReachBeyondThisMachine(t *testing.T) {
	for addr, want := range map[string][2]bool{
		"127.0.0.1:8484":        {false, true},
		"127.0.0.9:8484":        {false, true},
		"localhost:8484":        {false, true},
		"[::1]:8484":            {false, true},
		"[::ffff:127.0.0.1]:80": {false, true},
		"0.0.0.0:8484":          {true, true},
		":8484":                 {true, true},
		"[::]:8484":             {true, true},
		"192.168.1.5:8484":      {true, true},
		// Not an address AFK can read: neither loopback nor beyond.
		"0.0.0.0":        {false, false},
		"192.168.1.5":    {false, false},
		"not an address": {false, false},
		"somehost:8484":  {false, false},
		"127.0.0.1:":     {false, false},
		"":               {false, false},
	} {
		if beyond, ok := Beyond(addr); beyond != want[0] || ok != want[1] {
			t.Errorf("%q: %v %v", addr, beyond, ok)
		}
	}
}

func TestHourRanges(t *testing.T) {
	var h [24]bool
	for _, i := range []int{0, 8, 9, 10, 14, 22, 23} {
		h[i] = true
	}
	if got := hourRanges(h); got != "00, 08-10, 14, 22-23" {
		t.Errorf("%q", got)
	}
}

func TestNoVerdictReadsSafe(t *testing.T) {
	for _, v := range []string{Fine, Look, NoData} {
		if strings.Contains(v, "safe") {
			t.Errorf("%q", v)
		}
	}
}

// A run that began before the period was under way when it began, so
// it overlaps a quick run in the period's first second for certain.
func TestRunsUnderWayWhenThePeriodBegan(t *testing.T) {
	// The period is the last day: from 12-03 12:00.
	long := func() runrec.Record { return run("bg", max, "12-01 09:00", "12-03 18:00") }
	in := inputs(long(), run("bg", max, "12-03 12:00", "12-03 12:00"))
	in.Days = 1
	if l := line(t, Build(in, DefaultLines), max, "at-once"); l.What != "2 at most, on 2026-12-03 12:00" {
		t.Errorf("%+v", l)
	}
	in = inputs(long(), long(), long(), long(), run("bg", max, "12-03 12:00", "12-03 12:00"))
	in.Days = 1
	if l := line(t, Build(in, DefaultLines), max, "at-once"); l.Verdict != Look || l.What != "5 at most, on 2026-12-03 12:00" {
		t.Errorf("%+v", l)
	}
	// One that began in that same second isn't known to overlap it.
	in = inputs(run("bg", max, "12-03 12:00", "12-03 18:00"), run("bg", max, "12-03 12:00", "12-03 12:00"))
	in.Days = 1
	if l := line(t, Build(in, DefaultLines), max, "at-once"); l.What != "1 at most, on 2026-12-03 12:00" {
		t.Errorf("%+v", l)
	}
}

// Where the clocks move by a half hour, a run across the change is in
// every clock hour it touched.
func TestClockHoursAcrossAHalfHourChange(t *testing.T) {
	lh, err := time.LoadLocation("Australia/Lord_Howe")
	if err != nil {
		t.Skip("no time zone database here")
	}
	// 01:55 at +10:30 to 03:05 at +11:00 on 2026-10-04: the clocks go
	// from 02:00 to 02:30 in between.
	in := inputs(run("bg", max, "10-03 15:25", "10-03 16:05"))
	in.Now, in.Loc = time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC), lh
	l := line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "3 hours of a day's 24 at most (2026-10-04), 3 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 01-03" {
		t.Errorf("%+v", l)
	}
	// And back, from 02:00 at +11:00 to 01:30 at +10:30 on 2027-04-04:
	// 01:10 to 02:10 passes through hour 01 twice.
	in = inputs()
	in.Runs = []runrec.Record{{Where: "bg", StartedAt: "2027-04-03T14:10:00Z", EndedAt: "2027-04-03T15:40:00Z",
		Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: max}}}
	in.Now, in.Loc = time.Date(2027, 4, 20, 12, 0, 0, 0, time.UTC), lh
	l = line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "2 hours of a day's 24 at most (2027-04-04), 3 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 01-02" {
		t.Errorf("%+v", l)
	}
}

// A clock hour ends early where the clocks change inside it.
func TestAClockHourCutShortByAChange(t *testing.T) {
	nf, err := time.LoadLocation("America/St_Johns")
	if err != nil {
		t.Skip("no time zone database here")
	}
	// Newfoundland changed its clocks a minute after midnight then:
	// 00:01 at -03:30 became 01:01 at -02:30 on 2010-03-14. A run from
	// 00:00 to 02:05 touched hours 00 (a minute of it), 01 and 02.
	in := inputs()
	in.Runs = []runrec.Record{{Where: "bg", StartedAt: "2010-03-14T03:30:00Z", EndedAt: "2010-03-14T04:35:00Z",
		Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: max}}}
	in.Now, in.Loc = time.Date(2010, 3, 20, 12, 0, 0, 0, time.UTC), nf
	l := line(t, Build(in, DefaultLines), max, "hours")
	if l.What != "3 hours of a day's 24 at most (2010-03-14), 3 hours in a row at most" || l.Evidence[0] != "hours of the day with runs: 00-02" {
		t.Errorf("%+v", l)
	}
}

// A count that may be short of records AFK couldn't read isn't called
// fine. One already over the line still is.
func TestRecordsAFKCouldntReadLeaveFineUnsaid(t *testing.T) {
	in := inputs(run("bg", max, "12-02 09:00", "12-02 09:05"))
	in.RunsSkipped = 2
	r := Build(in, DefaultLines)
	for _, id := range []string{"at-once", "hours", "unattended"} {
		if l := line(t, r, max, id); l.Verdict != NoData || !strings.HasSuffix(l.What, "; AFK couldn't count 2 run records, so it may be more") {
			t.Errorf("%+v", l)
		}
	}
	if l := line(t, r, max, "address"); l.Verdict != Fine {
		t.Errorf("%+v", l)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "2 run records AFK couldn't read, not counted" {
		t.Errorf("%v", r.Problems)
	}
	var runs []runrec.Record
	for i := 0; i < 5; i++ {
		runs = append(runs, run("bg", max, "12-02 09:00", "12-02 09:30"))
	}
	in = inputs(runs...)
	in.RunsSkipped = 1
	if l := line(t, Build(in, DefaultLines), max, "at-once"); l.Verdict != Look || l.What != "5 at most, on 2026-12-02 09:00" {
		t.Errorf("%+v", l)
	}
	// One with no start time AFK can read counts the same way.
	bad := run("bg", max, "12-02 09:00", "12-02 09:05")
	bad.StartedAt = "yesterday"
	in = inputs(run("bg", max, "12-02 09:00", "12-02 09:05"), bad)
	if l := line(t, Build(in, DefaultLines), max, "at-once"); l.Verdict != NoData || l.What != "1 at most, on 2026-12-02 09:00; AFK couldn't count 1 run record, so it may be more" {
		t.Errorf("%+v", l)
	}
}

// A state file AFK can't read may be a server on another address.
func TestAStateFileAFKCantReadIsNotCalledFine(t *testing.T) {
	in := inputs()
	in.PlanRuns, in.Keys = true, []apikey.Key{key("gateway", apikey.KindRouter, "")}
	in.RunningErr = "permission denied"
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "address"); l.Verdict != NoData || l.What != "afk serve is set to listen on 127.0.0.1:8484, a loopback address; AFK couldn't read afk serve's state file, so it can't tell whether one is listening somewhere else" {
		t.Errorf("%+v", l)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "afk serve's state file: permission denied" {
		t.Errorf("%v", r.Problems)
	}
	// What is known to be beyond this machine still is.
	in.Listen = "0.0.0.0:8484"
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != Look {
		t.Errorf("%+v", l)
	}
	// With no key that can run the plan, no address matters.
	in.Listen, in.PlanRuns = "127.0.0.1:8484", false
	if l := line(t, Build(in, DefaultLines), max, "address"); l.Verdict != Fine {
		t.Errorf("%+v", l)
	}
}

// A record AFK opened and couldn't place in time is on the plan it
// names, and leaves the other plans' counts as they are.
func TestARecordWithNoStartTimeCountsAgainstItsOwnPlan(t *testing.T) {
	bad := run("bg", "xai-grok", "12-02 09:00", "12-02 09:05")
	bad.StartedAt = "yesterday"
	in := inputs(run("bg", max, "12-02 09:00", "12-02 09:05"), bad)
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "at-once"); l.Verdict != Fine || l.What != "1 at most, on 2026-12-02 09:00" {
		t.Errorf("%+v", l)
	}
	// Its plan is shown, though its CLI isn't here and no run was counted.
	if l := line(t, r, "xai-grok", "runs"); l.Verdict != NoData || l.What != "AFK could read no runs on this plan in the last 30 days; it couldn't count 1 run record, so there may be some" {
		t.Errorf("%+v", l)
	}
	for _, p := range r.Plans {
		if want := p.Pool == "xai-grok"; p.Incomplete != want {
			t.Errorf("%s incomplete %v", p.Pool, p.Incomplete)
		}
	}
	if len(r.Problems) != 1 || r.Problems[0] != "1 run record with no start time AFK can read, not counted" {
		t.Errorf("%v", r.Problems)
	}
}

// With records AFK couldn't read, a plan with none it could read isn't
// said to have no runs.
func TestNoReadableRunsIsNotNoRuns(t *testing.T) {
	in := inputs()
	in.RunsSkipped = 3
	r := Build(in, DefaultLines)
	if l := line(t, r, max, "runs"); l.Verdict != NoData || l.What != "AFK could read no runs on this plan in the last 30 days; it couldn't count 3 run records, so there may be some" {
		t.Errorf("%+v", l)
	}
	if !r.Plans[0].Incomplete {
		t.Errorf("%+v", r.Plans[0])
	}
	in = inputs()
	in.RunsErr = "open runs: permission denied"
	r = Build(in, DefaultLines)
	if l := line(t, r, max, "runs"); l.Verdict != NoData || l.What != "AFK couldn't read its run records, so it can't tell what ran on this plan" {
		t.Errorf("%+v", l)
	}
	if !r.Plans[0].Incomplete || len(r.Problems) != 1 || r.Problems[0] != "run records: open runs: permission denied" {
		t.Errorf("%+v %v", r.Plans[0], r.Problems)
	}
	// And with nothing unread, a plan with no runs is just that.
	if r := Build(inputs(), DefaultLines); r.Plans[0].Incomplete || line(t, r, max, "runs").What != "AFK recorded no runs on this plan in the last 30 days" {
		t.Errorf("%+v", r.Plans[0])
	}
}
