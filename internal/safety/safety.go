// Package safety is the account safety report: for each subscription
// plan, how it was used through AFK (the patterns of use vendors are
// known to look at) and what can reach it besides you, worked out from
// AFK's own run records, its API keys and where afk serve listens.
//
// Every line reads "fine" or "worth a look", never "safe", or "nothing
// to go on" where AFK can't tell. No vendor publishes the thresholds it
// acts on, so the lines between the first two are AFK's own (Lines), and
// the report says so. AFK counts only the runs it recorded: what you
// start in a CLI outside AFK is not in it.
package safety

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
)

// Schema is the JSON schema name of a Report.
const Schema = "afk-safety/1"

// What a line reads.
const (
	Fine = "fine"
	Look = "worth a look"
	// NoData is a line AFK has nothing to go on for: it ran nothing on
	// the plan, or couldn't read what the line rests on.
	NoData = "nothing to go on"
)

// Lines are where a figure stops reading "fine": AFK's own lines, not a
// vendor's. A figure over one reads "worth a look".
type Lines struct {
	// AtOnce is the most sessions on one plan at the same moment.
	AtOnce int `json:"at_once"`
	// Hours is the most hours with traffic, of one day's 24 or in a row.
	Hours int `json:"hours"`
	// UnattendedDay is the most unattended runs in one day.
	UnattendedDay int `json:"unattended_day"`
}

// DefaultLines are the lines AFK draws: a few terminals' worth of
// sessions, a day with no stretch long enough to sleep in, and the
// number of calls a day a new harness key is limited to.
var DefaultLines = Lines{AtOnce: 4, Hours: 16, UnattendedDay: apikey.DefaultLimits(apikey.KindHarness).PerDay}

// Plan is one subscription plan and the CLI whose sign-in it is.
type Plan struct {
	Pool    string
	CLI     string
	Display string
	Vendor  string
	// Policy is the vendor's own policy page and PolicyChecked when the
	// link was last checked ("" when it wasn't); both come from the
	// CLI's manifest.
	Policy        string
	PolicyChecked string
	// Answers says the CLI can run with its tools off, which a key with
	// no folder needs to reach it.
	Answers bool
	// Installed says the CLI is on this machine and not turned off in
	// AFK. A plan whose CLI isn't is left out unless AFK recorded runs
	// on it.
	Installed bool
}

// Inputs are what the report is worked out from.
type Inputs struct {
	Now  time.Time
	Days int
	// Loc is the time zone days and hours of the day are counted in.
	Loc   *time.Location
	Plans []Plan
	Runs  []runrec.Record
	// Keys are AFK's API keys; KeysErr is why they couldn't be read.
	Keys    []apikey.Key
	KeysErr string
	// SettingsErr is why AFK's settings couldn't be read. PlanRuns and
	// Listen are then not known.
	SettingsErr string
	// PlanRuns is serve.plan_runs: whether a key may run a CLI on its
	// own sign-in at all.
	PlanRuns bool
	// Listen is serve.listen, where afk serve listens when it starts.
	// Running is the address the state file of a running afk serve
	// gives ("" when none is running): afk serve --listen can differ
	// from the setting.
	Listen  string
	Running string
	// RunningErr is why the state file couldn't be read, when it is
	// there and AFK can't tell what it says.
	RunningErr string
	// RunsSkipped is how many run records of the period couldn't be
	// read, so the counts may be short of them.
	RunsSkipped int
	// RunsErr is why the run records couldn't be read at all.
	RunsErr string
}

// Line is one figure about how a plan was used or what can reach it.
type Line struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Verdict string `json:"verdict"`
	What    string `json:"what"`
	// Evidence is what the line rests on, one figure a row.
	Evidence []string `json:"evidence"`
}

// PlanReport is one plan's lines.
type PlanReport struct {
	Pool          string `json:"pool"`
	CLI           string `json:"cli"`
	Display       string `json:"display"`
	Vendor        string `json:"vendor"`
	Policy        string `json:"policy"`
	PolicyChecked string `json:"policy_checked"`
	// Runs is how many of AFK's runs on the plan the lines rest on.
	Runs int `json:"runs"`
	// Incomplete says AFK couldn't read every run record that may be
	// this plan's, so Runs and the counts may be short.
	Incomplete bool   `json:"incomplete"`
	Lines      []Line `json:"lines"`
}

// Report is the whole report.
type Report struct {
	Schema string `json:"schema"`
	Days   int    `json:"days"`
	From   string `json:"from"`
	To     string `json:"to"`
	// Thresholds are AFK's own lines between "fine" and "worth a look".
	Thresholds Lines        `json:"thresholds"`
	Plans      []PlanReport `json:"plans"`
	// Unseen is what the report can't count.
	Unseen   []string `json:"unseen"`
	Problems []string `json:"problems"`
}

// Unseen is what AFK can't see, so the report can't count.
var Unseen = []string{
	"one-shot runs (afk -p) and anything you start in a CLI outside AFK aren't recorded, so they aren't counted",
	"a session you worked in yourself counts for the hour it began: AFK can't see when you typed in it",
	"a run is counted once it has ended",
	"a run on a model you named, on a CLI with no plan of its own, isn't placed on a plan",
	"whether anyone was driving a tool that ran AFK over MCP or ACP",
	"a gateway, proxy or tunnel in front of afk serve: AFK sees only the address it listens on",
}

type span struct {
	start, end time.Time
	where      string
	key        string
	// handed is a session AFK gave the terminal to.
	handed bool
}

// Build works the report out.
func Build(in Inputs, lines Lines) Report {
	if in.Loc == nil {
		in.Loc = time.UTC
	}
	from := in.Now.AddDate(0, 0, -in.Days)
	r := Report{Schema: Schema, Days: in.Days, From: runrec.Stamp(from), To: runrec.Stamp(in.Now), Thresholds: lines,
		Plans: []PlanReport{}, Unseen: Unseen, Problems: []string{}}
	own := map[string]string{}
	for _, p := range in.Plans {
		if p.CLI != "" {
			own[p.CLI] = p.Pool
		}
	}
	byPool := map[string][]span{}
	// The records of each plan with no start time AFK can read.
	unread, unreadBy := 0, map[string]int{}
	for _, rec := range in.Runs {
		pool := planOf(rec, own)
		if pool == "" {
			continue
		}
		start, err := time.Parse(time.RFC3339, rec.StartedAt)
		if err != nil {
			unread++
			unreadBy[pool]++
			continue
		}
		end, err := time.Parse(time.RFC3339, rec.EndedAt)
		if err != nil || end.Before(start) {
			end = start
		}
		if end.Before(from) || start.After(in.Now) {
			continue
		}
		byPool[pool] = append(byPool[pool], span{start: start, end: end, where: rec.Where, key: rec.Key, handed: rec.Where == "here" && !rec.Headless})
	}
	if unread > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%s with no start time AFK can read, not counted", plural(unread, "run record")))
	}
	if in.RunsSkipped > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%s AFK couldn't read, not counted", plural(in.RunsSkipped, "run record")))
	}
	if in.RunsErr != "" {
		r.Problems = append(r.Problems, "run records: "+in.RunsErr)
	}
	if in.SettingsErr != "" {
		r.Problems = append(r.Problems, "settings: "+in.SettingsErr)
	}
	if in.KeysErr != "" {
		r.Problems = append(r.Problems, "API keys: "+in.KeysErr)
	}
	if in.RunningErr != "" {
		r.Problems = append(r.Problems, "afk serve's state file: "+in.RunningErr)
	}
	plans := append([]Plan(nil), in.Plans...)
	for _, pools := range []map[string]bool{poolsOf(byPool), poolsOf(unreadBy)} {
		for pool := range pools {
			if !hasPool(plans, pool) {
				// Runs on a plan AFK has no CLI for: still its traffic.
				plans = append(plans, Plan{Pool: pool})
			}
		}
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Pool < plans[j].Pool })
	for _, p := range plans {
		spans := byPool[p.Pool]
		// A record AFK couldn't open may be on any plan; one it opened
		// and couldn't place in time is on the plan it names. Either
		// way a count that came out under the line isn't known to be.
		missing := unreadBy[p.Pool] + in.RunsSkipped
		if len(spans) == 0 && !p.Installed && unreadBy[p.Pool] == 0 {
			continue
		}
		pr := PlanReport{Pool: p.Pool, CLI: p.CLI, Display: p.Display, Vendor: p.Vendor, Policy: p.Policy, PolicyChecked: p.PolicyChecked,
			Runs: len(spans), Incomplete: missing > 0 || in.RunsErr != ""}
		switch {
		case len(spans) > 0:
		case in.RunsErr != "":
			pr.Lines = append(pr.Lines, Line{ID: "runs", Title: "runs", Verdict: NoData, Evidence: []string{},
				What: "AFK couldn't read its run records, so it can't tell what ran on this plan"})
		case missing > 0:
			pr.Lines = append(pr.Lines, Line{ID: "runs", Title: "runs", Verdict: NoData, Evidence: []string{},
				What: fmt.Sprintf("AFK could read no runs on this plan in the last %s; it couldn't count %s, so there may be some", daysText(in.Days), plural(missing, "run record"))})
		default:
			pr.Lines = append(pr.Lines, Line{ID: "runs", Title: "runs", Verdict: NoData, Evidence: []string{},
				What: fmt.Sprintf("AFK recorded no runs on this plan in the last %s", daysText(in.Days))})
		}
		if len(spans) > 0 {
			pr.Lines = append(pr.Lines, atOnce(spans, lines, in.Loc, from), hours(spans, lines, in.Loc, from, in.Now), unattended(spans, lines, in.Loc, from))
			for i := range pr.Lines {
				if l := &pr.Lines[i]; missing > 0 && l.Verdict == Fine {
					l.Verdict = NoData
					l.What += fmt.Sprintf("; AFK couldn't count %s, so it may be more", plural(missing, "run record"))
				}
			}
		}
		reach, keyLine := keys(p, in)
		pr.Lines = append(pr.Lines, keyLine, address(in, reach))
		r.Plans = append(r.Plans, pr)
	}
	return r
}

// planOf is the subscription plan a run drew on: "" for a run billed per
// token, on a gateway, a local model or a plan's extra usage. own is the
// plan of each CLI's own sign-in.
func planOf(r runrec.Record, own map[string]string) string {
	rt := r.Route
	switch {
	case rt.ExtraUsage:
		return ""
	case rt.CostClass == "subscription":
		return rt.EntitlementPool
	case rt.Pinned && rt.CostClass == "" && rt.EntitlementPool == "" && !rt.IsGateway() && !rt.IsLocal():
		// A model you named (--model, a harness key's call, an editor's
		// model over ACP) runs the CLI on its own sign-in, and its
		// record carries no pool or price unless that sign-in is an API
		// key or the plan's extra usage. So it drew on the CLI's plan.
		return own[rt.Harness]
	}
	return ""
}

func poolsOf[V any](m map[string]V) map[string]bool {
	out := map[string]bool{}
	for k := range m {
		out[k] = true
	}
	return out
}

func hasPool(ps []Plan, pool string) bool {
	for _, p := range ps {
		if p.Pool == pool {
			return true
		}
	}
	return false
}

func daysText(n int) string {
	if n == 1 {
		return "day"
	}
	return fmt.Sprintf("%d days", n)
}

func verdict(over bool) string {
	if over {
		return Look
	}
	return Fine
}

const (
	minute = "2006-01-02 15:04"
	day    = "2006-01-02"
)

// atOnce is the most sessions under way at the same moment in the
// period. A record keeps its times to the second, so two runs count as
// at once only when the records say for certain that they overlapped:
// one began a second or more before the other ended, both ways. A run
// that ends in the second another starts doesn't overlap it, and runs
// that began and ended within one second don't overlap each other.
func atOnce(spans []span, lines Lines, loc *time.Location, from time.Time) Line {
	// At one instant: the runs already under way when the period began,
	// then the runs that ended, then those with no length, then the
	// ones that began.
	const (
		carried = iota
		ended
		instant
		began
	)
	type edge struct {
		at   time.Time
		kind int
	}
	var edges []edge
	for _, s := range spans {
		start, kind := s.start, began
		if start.Before(from) {
			// It began before anything in the period did, so it was
			// under way for certain at the period's first second.
			start, kind = from, carried
		}
		if s.end.After(start) {
			edges = append(edges, edge{start, kind}, edge{s.end, ended})
		} else {
			edges = append(edges, edge{start, instant})
		}
	}
	sort.SliceStable(edges, func(i, j int) bool {
		if !edges[i].at.Equal(edges[j].at) {
			return edges[i].at.Before(edges[j].at)
		}
		return edges[i].kind < edges[j].kind
	})
	n, peak := 0, 0
	var when time.Time
	for _, e := range edges {
		at := n + 1
		switch e.kind {
		case ended:
			n--
			continue
		case began, carried:
			n++
		}
		if at > peak {
			peak, when = at, e.at
		}
	}
	l := Line{ID: "at-once", Title: "sessions at once", Verdict: verdict(peak > lines.AtOnce), Evidence: []string{},
		What: fmt.Sprintf("%d at most, on %s", peak, when.In(loc).Format(minute))}
	if peak > lines.AtOnce {
		l.Evidence = append(l.Evidence, fmt.Sprintf("AFK's line is %d at once", lines.AtOnce))
	}
	return l
}

// clockHour is the clock hour t falls in, from one o'clock on the wall
// to the next: when it began and ended. The two are less than an hour
// apart where the zone's clocks changed inside it.
func clockHour(t time.Time, loc *time.Location) (begin, end time.Time) {
	lt := t.In(loc)
	begin = lt.Add(-time.Duration(lt.Minute())*time.Minute - time.Duration(lt.Second())*time.Second - time.Duration(lt.Nanosecond()))
	end = begin.Add(time.Hour)
	since, until := lt.ZoneBounds()
	if !since.IsZero() && since.After(begin) {
		begin = since
	}
	if !until.IsZero() && until.Before(end) {
		end = until
	}
	return begin, end
}

// hours is the hours with traffic: the most of one day's 24, and the
// most in a row, in clock hours of the time zone. A run AFK ran itself
// counts in every hour it ran; a session handed to the terminal counts
// for the hour it began, since AFK can't see when anything was sent in
// it, and not at all when it began before the period.
func hours(spans []span, lines Lines, loc *time.Location, from, to time.Time) Line {
	// The clock hours with traffic: when each began, and when it ended.
	busy := map[int64]int64{}
	for _, s := range spans {
		start, end := s.start, s.end
		if s.handed {
			if start.Before(from) {
				continue
			}
			end = start
		}
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		for t := start; ; {
			b, e := clockHour(t, loc)
			busy[b.Unix()] = e.Unix()
			if e.After(end) || !e.After(t) {
				break
			}
			t = e
		}
	}
	l := Line{ID: "hours", Title: "hours with traffic", Evidence: []string{}}
	if len(busy) == 0 {
		l.Verdict = NoData
		l.What = "the runs in this period are sessions you worked in yourself that began before it, so AFK can't place them in an hour"
		return l
	}
	hs := make([]int64, 0, len(busy))
	for h := range busy {
		hs = append(hs, h)
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i] < hs[j] })
	// A day's clock hours, so a day the clocks go back on still has 24.
	perDay := map[string]map[int]bool{}
	ofDay := [24]bool{}
	row, longest := 0, 0
	for i, h := range hs {
		t := time.Unix(h, 0).In(loc)
		d := t.Format(day)
		if perDay[d] == nil {
			perDay[d] = map[int]bool{}
		}
		perDay[d][t.Hour()] = true
		ofDay[t.Hour()] = true
		if i > 0 && busy[hs[i-1]] == h {
			row++
		} else {
			row = 1
		}
		if row > longest {
			longest = row
		}
	}
	busiest, most := "", 0
	for d, set := range perDay {
		if n := len(set); n > most || n == most && d < busiest {
			busiest, most = d, n
		}
	}
	over := most > lines.Hours || longest > lines.Hours
	l.Verdict = verdict(over)
	l.What = fmt.Sprintf("%s of a day's 24 at most (%s), %s in a row at most", plural(most, "hour"), busiest, plural(longest, "hour"))
	l.Evidence = append(l.Evidence, "hours of the day with runs: "+hourRanges(ofDay))
	if over {
		l.Evidence = append(l.Evidence, fmt.Sprintf("AFK's line is %d hours, of one day or in a row", lines.Hours))
	}
	return l
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// hourRanges is the hours of the day that are set, as "08-11, 14, 22-23".
func hourRanges(h [24]bool) string {
	var parts []string
	for i := 0; i < 24; i++ {
		if !h[i] {
			continue
		}
		j := i
		for j+1 < 24 && h[j+1] {
			j++
		}
		if j == i {
			parts = append(parts, fmt.Sprintf("%02d", i))
		} else {
			parts = append(parts, fmt.Sprintf("%02d-%02d", i, j))
		}
		i = j
	}
	return strings.Join(parts, ", ")
}

// Who started a run, from where it was recorded.
const (
	byYou    = "you"
	byTool   = "tool"
	byNobody = "nobody"
)

// startedBy sorts a run by how it was started: by you in AFK, by another
// tool that has AFK inside it (an editor over ACP, an agent over MCP;
// AFK can't tell whether anyone was driving it), or with nobody at the
// keyboard (a background run, a call through a key).
func startedBy(where string) string {
	switch where {
	case "bg", "serve":
		return byNobody
	case "mcp", "acp":
		return byTool
	}
	return byYou
}

// unattended is how much ran with nobody at the keyboard: background
// runs and calls through keys. Runs from another tool are listed beside
// the figure, not counted in it.
func unattended(spans []span, lines Lines, loc *time.Location, from time.Time) Line {
	count := map[string]int{}
	perDay := map[string]int{}
	perKey := map[string]int{}
	wheres := map[string]int{}
	for _, s := range spans {
		by := startedBy(s.where)
		count[by]++
		wheres[s.where]++
		if by != byNobody {
			continue
		}
		start := s.start
		if start.Before(from) {
			start = from
		}
		perDay[start.In(loc).Format(day)]++
		if s.key != "" {
			perKey[s.key]++
		}
	}
	busiest, most := "", 0
	for d, n := range perDay {
		if n > most || n == most && d < busiest {
			busiest, most = d, n
		}
	}
	un := count[byNobody]
	l := Line{ID: "unattended", Title: "unattended runs", Verdict: verdict(most > lines.UnattendedDay), Evidence: []string{},
		What: fmt.Sprintf("%d of %s", un, plural(len(spans), "run"))}
	if un > 0 {
		l.What += fmt.Sprintf(" (%d in the background, %d through keys), %d in a day at most (%s)", wheres["bg"], wheres["serve"], most, busiest)
	}
	if n := count[byTool]; n > 0 {
		l.Evidence = append(l.Evidence, fmt.Sprintf("%s from another tool with AFK inside it (%d over MCP, %d over ACP), not counted as unattended", plural(n, "run"), wheres["mcp"], wheres["acp"]))
	}
	names := make([]string, 0, len(perKey))
	for k := range perKey {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		l.Evidence = append(l.Evidence, fmt.Sprintf("key %s: %s", k, plural(perKey[k], "run")))
	}
	if most > lines.UnattendedDay {
		l.Evidence = append(l.Evidence, fmt.Sprintf("AFK's line is %d unattended runs in a day", lines.UnattendedDay))
	}
	return l
}

// Reaches reports whether a call through the key could run the plan's
// CLI, were serve.plan_runs on: a router key or the CLI's own harness
// key, and with no folder only a CLI that can run with its tools off. A
// call can still be refused when it is made (the CLI's version, an API
// key in the CLI's place, a folder that is gone); this is what is set up.
func Reaches(k apikey.Key, p Plan) bool {
	if !k.Active() || p.CLI == "" {
		return false
	}
	if k.Kind == apikey.KindHarness && k.Harness != p.CLI {
		return false
	}
	return k.Dir != "" || p.Answers
}

// keys is which of AFK's API keys can run the plan, and how many can
// (-1 when AFK can't tell).
func keys(p Plan, in Inputs) (int, Line) {
	l := Line{ID: "keys", Title: "keys", Evidence: []string{}}
	active := 0
	var reach []apikey.Key
	for _, k := range in.Keys {
		if k.Active() {
			active++
		}
		if Reaches(k, p) {
			reach = append(reach, k)
		}
	}
	count := ""
	if in.KeysErr == "" {
		count = fmt.Sprintf(" (%s)", plural(active, "active key"))
	}
	switch {
	case in.SettingsErr != "":
		l.Verdict, l.What = NoData, "AFK couldn't read its settings, so it can't tell whether a key can run this plan"
		return -1, l
	case !in.PlanRuns:
		l.Verdict, l.What = Fine, "serve.plan_runs is off, so no AFK key can run this plan"+count
		return 0, l
	case in.KeysErr != "":
		l.Verdict, l.What = NoData, "serve.plan_runs is on, and AFK couldn't read its API keys"
		return -1, l
	case p.CLI == "":
		l.Verdict, l.What = NoData, "AFK doesn't know which CLI this plan belongs to, so it can't tell which keys reach it"
		return -1, l
	case !p.Installed:
		l.Verdict, l.What = Fine, "its CLI isn't installed here, or is turned off in AFK, so no key can run this plan"+count
		return 0, l
	case len(reach) == 0:
		l.Verdict, l.What = Fine, "serve.plan_runs is on, and no active key reaches this plan"+count
		return 0, l
	}
	open := 0
	for _, k := range reach {
		l.Evidence = append(l.Evidence, fmt.Sprintf("%s (%s key): %s", k.Name, k.Kind, k.Limits))
		if k.Limits.PerMinute == 0 || k.Limits.PerDay == 0 || k.Limits.Concurrent == 0 {
			open++
		}
	}
	l.Verdict = verdict(open > 0)
	l.What = fmt.Sprintf("%s can run this plan", plural(len(reach), "key"))
	if open > 0 {
		l.What += fmt.Sprintf(", %d with a limit turned off", open)
	} else {
		l.What += ", each with every limit set"
	}
	return len(reach), l
}

// Beyond reports whether an address afk serve listens on can be reached
// from other machines: anything but a loopback address. ok is false for
// an address AFK can't read.
func Beyond(listen string) (beyond, ok bool) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return false, false
	}
	if host == "localhost" {
		return false, true
	}
	if host == "" {
		return true, true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false, false
	}
	return !ip.IsLoopback(), true
}

// address is whether where afk serve listens puts the plan within reach
// of other machines. With one running, both its address and the setting
// count: the setting is where the next one listens.
func address(in Inputs, reach int) Line {
	l := Line{ID: "address", Title: "network address", Evidence: []string{}}
	type addr struct{ said, at string }
	var addrs []addr
	if in.Running != "" {
		addrs = append(addrs, addr{"afk serve's state file says it is listening on", in.Running})
	}
	if in.SettingsErr == "" && in.Listen != in.Running {
		said := "afk serve is set to listen on"
		if in.Running != "" {
			said = "serve.listen is set to"
		}
		addrs = append(addrs, addr{said, in.Listen})
	}
	if len(addrs) == 0 {
		l.Verdict, l.What = NoData, "AFK couldn't read its settings, so it can't tell where afk serve listens"
		return l
	}
	wide := false
	var parts []string
	for _, a := range addrs {
		beyond, ok := Beyond(a.at)
		switch {
		case !ok:
			l.Verdict, l.What = NoData, fmt.Sprintf("%s %q, which AFK can't read as an address", a.said, a.at)
			return l
		case beyond:
			wide = true
			parts = append(parts, fmt.Sprintf("%s %s, which other machines can reach", a.said, a.at))
		default:
			parts = append(parts, fmt.Sprintf("%s %s, a loopback address", a.said, a.at))
		}
	}
	l.What = strings.Join(parts, "; ")
	switch {
	case wide && reach > 0:
		l.Verdict = Look
		l.What += fmt.Sprintf(", and %s can run this plan from there", plural(reach, "key"))
		l.Evidence = append(l.Evidence, "the API is plain HTTP: keys and prompts cross the network in the clear unless a private network or TLS is in front")
	case wide && reach == 0:
		l.Verdict = Fine
		l.What += ", and no key can run this plan from there"
	case wide:
		l.Verdict = NoData
		l.What += ", and AFK can't tell which keys can run this plan"
	case in.SettingsErr != "":
		// The state file is where one listens now. The setting is
		// where the next one will, and that isn't known.
		l.Verdict = NoData
		l.What += "; AFK couldn't read its settings, so it can't tell where the next afk serve will listen"
	case in.RunningErr != "" && reach != 0:
		l.Verdict = NoData
		l.What += "; AFK couldn't read afk serve's state file, so it can't tell whether one is listening somewhere else"
	default:
		l.Verdict = Fine
	}
	return l
}
