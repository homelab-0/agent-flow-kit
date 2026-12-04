// Package safety is the account safety report: for each subscription
// plan, the patterns of use vendors are known to look at, worked out from
// AFK's own run records, its API keys and where afk serve listens.
//
// Every line reads "fine" or "worth a look", never "safe". No vendor
// publishes the thresholds it acts on, so the lines between the two are
// AFK's own (Lines), and the report says so. AFK counts only the runs it
// recorded: what you start in a CLI outside AFK is not in it.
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
	// link was last checked; both come from the CLI's manifest.
	Policy        string
	PolicyChecked string
	// Answers says the CLI can run with its tools off, which a key with
	// no folder needs to reach it.
	Answers bool
	// Installed says the CLI is on this machine. A plan whose CLI isn't
	// is left out unless AFK recorded runs on it.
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
	// PlanRuns is serve.plan_runs: whether a key may run a CLI on its
	// own sign-in at all.
	PlanRuns bool
	// Listen is where afk serve listens, and Running whether that is
	// the address of one running now (else it is the setting).
	Listen  string
	Running bool
}

// Line is one thing vendors are known to look at, for one plan.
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
	Runs  int    `json:"runs"`
	Lines []Line `json:"lines"`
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

// Unseen is what AFK doesn't record, so the report can't count.
var Unseen = []string{
	"one-shot runs (afk -p) and anything you start in a CLI outside AFK aren't recorded, so they aren't counted",
	"a session you worked in yourself counts for the hour it began: AFK can't see when you typed in it",
	"a run is counted once it has ended",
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
	byPool := map[string][]span{}
	unread := 0
	for _, rec := range in.Runs {
		pool := planOf(rec)
		if pool == "" {
			continue
		}
		start, err := time.Parse(time.RFC3339, rec.StartedAt)
		if err != nil {
			unread++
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
		r.Problems = append(r.Problems, fmt.Sprintf("%d run records have no start time AFK can read and aren't counted", unread))
	}
	if in.KeysErr != "" {
		r.Problems = append(r.Problems, "API keys: "+in.KeysErr)
	}
	plans := append([]Plan(nil), in.Plans...)
	for pool := range byPool {
		if !hasPool(plans, pool) {
			// Runs on a plan whose CLI is gone, or one AFK has no
			// module for: still its traffic.
			plans = append(plans, Plan{Pool: pool})
		}
	}
	sort.SliceStable(plans, func(i, j int) bool { return plans[i].Pool < plans[j].Pool })
	for _, p := range plans {
		spans := byPool[p.Pool]
		if len(spans) == 0 && !p.Installed {
			continue
		}
		pr := PlanReport{Pool: p.Pool, CLI: p.CLI, Display: p.Display, Vendor: p.Vendor, Policy: p.Policy, PolicyChecked: p.PolicyChecked, Runs: len(spans)}
		if len(spans) == 0 {
			pr.Lines = append(pr.Lines, Line{ID: "runs", Title: "runs", Verdict: NoData, Evidence: []string{},
				What: fmt.Sprintf("AFK recorded no runs on this plan in the last %s", daysText(in.Days))})
		} else {
			pr.Lines = append(pr.Lines, atOnce(spans, lines, in.Loc), hours(spans, lines, in.Loc, from, in.Now), unattended(spans, lines, in.Loc))
		}
		reach, keyLine := keys(p, in)
		pr.Lines = append(pr.Lines, keyLine, address(in, reach))
		r.Plans = append(r.Plans, pr)
	}
	return r
}

// planOf is the subscription plan a run drew on: "" for a run billed per
// token, on a gateway, a local model or a plan's extra usage.
func planOf(r runrec.Record) string {
	if r.Route.CostClass != "subscription" || r.Route.ExtraUsage {
		return ""
	}
	return r.Route.EntitlementPool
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

const minute = "2006-01-02 15:04"

// atOnce is the most sessions under way at the same moment. A record
// keeps its times to the second, so two runs count as at once only when
// the records say for certain that they overlapped: one began a second
// or more before the other ended, both ways. A run that ends in the
// second another starts doesn't overlap it, and runs that began and
// ended within one second don't overlap each other.
func atOnce(spans []span, lines Lines, loc *time.Location) Line {
	// At one instant: the runs that ended, then those with no length,
	// then the ones that began.
	const (
		ended = iota
		instant
		began
	)
	type edge struct {
		at   time.Time
		kind int
	}
	var edges []edge
	for _, s := range spans {
		if s.end.After(s.start) {
			edges = append(edges, edge{s.start, began}, edge{s.end, ended})
		} else {
			edges = append(edges, edge{s.start, instant})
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
		case began:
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

// hours is the hours with traffic: the most of one day's 24, and the
// most in a row. A run AFK ran itself counts in every hour it ran; a
// session handed to the terminal counts for the hour it began, since AFK
// can't see when anything was sent in it.
func hours(spans []span, lines Lines, loc *time.Location, from, to time.Time) Line {
	busy := map[int64]bool{}
	for _, s := range spans {
		start, end := s.start, s.end
		if s.handed {
			end = start
		}
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		for h := start.Unix() / 3600; h <= end.Unix()/3600; h++ {
			busy[h] = true
		}
	}
	hs := make([]int64, 0, len(busy))
	for h := range busy {
		hs = append(hs, h)
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i] < hs[j] })
	perDay := map[string]int{}
	ofDay := [24]bool{}
	row, longest := 0, 0
	for i, h := range hs {
		t := time.Unix(h*3600, 0).In(loc)
		perDay[t.Format("2006-01-02")]++
		ofDay[t.Hour()] = true
		if i > 0 && hs[i-1] == h-1 {
			row++
		} else {
			row = 1
		}
		if row > longest {
			longest = row
		}
	}
	day, most := "", 0
	for d, n := range perDay {
		if n > most || n == most && d < day {
			day, most = d, n
		}
	}
	over := most > lines.Hours || longest > lines.Hours
	l := Line{ID: "hours", Title: "hours with traffic", Verdict: verdict(over),
		What:     fmt.Sprintf("%s of a day's 24 at most (%s), %s in a row at most", plural(most, "hour"), day, plural(longest, "hour")),
		Evidence: []string{"hours of the day with runs: " + hourRanges(ofDay)}}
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

// startedBy sorts a run by who started it: you in AFK, another tool you
// drive that has AFK inside it (an editor over ACP, an agent over MCP),
// or nobody at the time (a background run, a call through a key).
func startedBy(where string) string {
	switch where {
	case "bg", "serve":
		return byNobody
	case "mcp", "acp":
		return byTool
	}
	return byYou
}

// unattended is how much ran with nobody at the keyboard.
func unattended(spans []span, lines Lines, loc *time.Location) Line {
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
		perDay[s.start.In(loc).Format("2006-01-02")]++
		if s.key != "" {
			perKey[s.key]++
		}
	}
	day, most := "", 0
	for d, n := range perDay {
		if n > most || n == most && d < day {
			day, most = d, n
		}
	}
	un := count[byNobody]
	l := Line{ID: "unattended", Title: "unattended runs", Verdict: verdict(most > lines.UnattendedDay), Evidence: []string{},
		What: fmt.Sprintf("%d of %s", un, plural(len(spans), "run"))}
	if un > 0 {
		l.What += fmt.Sprintf(" (%d in the background, %d through keys), %d in a day at most (%s)", wheres["bg"], wheres["serve"], most, day)
	}
	if n := count[byTool]; n > 0 {
		l.Evidence = append(l.Evidence, fmt.Sprintf("%s from another tool with AFK inside it (%d over MCP, %d over ACP)", plural(n, "run"), wheres["mcp"], wheres["acp"]))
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
// key, and with no folder only a CLI that can run with its tools off.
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
// (-1 when the keys couldn't be read).
func keys(p Plan, in Inputs) (int, Line) {
	l := Line{ID: "keys", Title: "keys", Evidence: []string{}}
	switch {
	case in.KeysErr != "" && !in.PlanRuns:
		l.Verdict, l.What = Fine, "serve.plan_runs is off, so no AFK key can run this plan"
		return 0, l
	case in.KeysErr != "":
		l.Verdict, l.What = NoData, "serve.plan_runs is on, and AFK couldn't read its API keys"
		return -1, l
	}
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
	switch {
	case !in.PlanRuns:
		l.Verdict = Fine
		l.What = fmt.Sprintf("serve.plan_runs is off, so no AFK key can run this plan (%s)", plural(active, "active key"))
		return 0, l
	case len(reach) == 0:
		l.Verdict = Fine
		l.What = fmt.Sprintf("serve.plan_runs is on, and no active key reaches this plan (%s)", plural(active, "active key"))
		return 0, l
	}
	open := 0
	for _, k := range reach {
		kind := k.Kind + " key"
		l.Evidence = append(l.Evidence, fmt.Sprintf("%s (%s): %s", k.Name, kind, k.Limits))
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
// from other machines: anything but a loopback address.
func Beyond(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

// address is whether where afk serve listens puts the plan within reach
// of other machines.
func address(in Inputs, reach int) Line {
	l := Line{ID: "address", Title: "network address", Evidence: []string{}}
	state := "is set to listen on"
	if in.Running {
		state = "is listening on"
	}
	switch {
	case !Beyond(in.Listen):
		l.Verdict = Fine
		l.What = fmt.Sprintf("afk serve %s %s, which only this machine can reach", state, in.Listen)
	case reach == 0:
		l.Verdict = Fine
		l.What = fmt.Sprintf("afk serve %s %s, which other machines can reach, and no key can run this plan from there", state, in.Listen)
	case reach < 0:
		l.Verdict = NoData
		l.What = fmt.Sprintf("afk serve %s %s, which other machines can reach, and AFK couldn't read which keys can run this plan", state, in.Listen)
	default:
		l.Verdict = Look
		l.What = fmt.Sprintf("afk serve %s %s, which other machines can reach, and %s can run this plan from there", state, in.Listen, plural(reach, "key"))
		l.Evidence = append(l.Evidence, "the API is plain HTTP: keys and prompts cross the network in the clear unless a private network or TLS is in front")
	}
	return l
}
