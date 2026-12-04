package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/usagehist"
)

const reportUsage = `afk report — a month on your plans

  afk report [--month YYYY-MM] [--json]

For each plan: the runs and time AFK recorded on it, how much of each
window that reset this month was used at the last reading before its
reset, and the tokens the CLIs reported. A window with no reading near
its reset says unknown. Plans you barely touched are named at the end.

Usage readings are kept in ~/.local/state/afk/usage-history.ndjson as
AFK reads them, so a month before AFK kept them, or a plan AFK had no
reading for, has nothing to show.

  --month YYYY-MM   which month (default: this one, in local time)
  --json            one object, schema afk-report/1
`

// nearReset is how close to a window's reset a reading must be for the
// report to say how much of the window was used: a reading from earlier
// says too little about the end.
var nearReset = map[string]time.Duration{"5h": time.Hour, "weekly": 12 * time.Hour}

// barelyUsed is the average share of its weekly windows, read near their
// reset, under which a plan counts as barely touched.
const barelyUsed = 25.0

type reportWindow struct {
	Window string `json:"window"`
	// Limit names the models, for a limit the plan puts on some of its
	// models alone (Claude's weekly Fable limit); empty for the plan's
	// own windows.
	Limit    string `json:"limit,omitempty"`
	ResetsAt string `json:"resets_at"`
	// UsedPct is how much was used at the last reading before the reset,
	// when that reading was near it (null: unknown). LastReading is when
	// that reading was taken, BeforeResetS how long before the reset.
	UsedPct      *float64 `json:"used_pct"`
	LastReading  string   `json:"last_reading"`
	BeforeResetS int64    `json:"before_reset_s"`
}

type reportPlan struct {
	Pool    string         `json:"pool"`
	Plan    string         `json:"plan,omitempty"`
	Runs    int            `json:"runs"`
	Seconds int64          `json:"seconds"`
	Windows []reportWindow `json:"windows"`
	// Days are, for each limit and each day of the month AFK read it,
	// the share used at that day's last reading: what the month's chart
	// draws. A window that hasn't reset yet is here, not in Windows.
	Days     []reportDay    `json:"days"`
	Tokens   *runrec.Tokens `json:"tokens"`
	TokenRun int            `json:"token_runs"`
	// Barely is set when the plan's weekly windows read near their reset
	// averaged under barelyUsed percent, or when it has windows this month
	// but no recorded runs and no usage figure (weekly, or a 5-hour one of 25% or more).
	Barely string `json:"barely_touched,omitempty"`
}

// reportDay is one limit's last reading on one day of the month.
type reportDay struct {
	Date        string  `json:"date"` // YYYY-MM-DD, in the report's time zone
	Window      string  `json:"window"`
	Limit       string  `json:"limit,omitempty"`
	UsedPct     float64 `json:"used_pct"`
	LastReading string  `json:"last_reading"`
}

type report struct {
	Schema string       `json:"schema"`
	Month  string       `json:"month"`
	From   string       `json:"from"`
	To     string       `json:"to"`
	Plans  []reportPlan `json:"plans"`
	// Outside is the runs that weren't on a plan: a CLI on an API key,
	// extra usage, a gateway or a local model.
	Outside struct {
		Runs    int   `json:"runs"`
		Seconds int64 `json:"seconds"`
	} `json:"outside_plans"`
	// Prices is why there is no price comparison, while the catalog has
	// no list prices.
	Prices string `json:"prices"`
}

// monthBounds is the month's first instant and the next month's, in loc.
func monthBounds(month string, now time.Time, loc *time.Location) (time.Time, time.Time, error) {
	var from time.Time
	if month == "" {
		n := now.In(loc)
		from = time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, loc)
	} else {
		t, err := time.ParseInLocation("2006-01", month, loc)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("--month takes YYYY-MM, such as %s", now.In(loc).Format("2006-01"))
		}
		from = t
	}
	return from, from.AddDate(0, 1, 0), nil
}

// subscriptionPool is the subscription pool a run drew on, or "" for a run that
// wasn't on a plan: a CLI on an API key, extra usage past the plan's
// windows, a gateway or a local model.
func subscriptionPool(r runrec.Record) string {
	if r.Route.CostClass != "subscription" || r.Route.ExtraUsage {
		return ""
	}
	return r.Route.EntitlementPool
}

// windowSlack is how far apart two readings' reset times may be and still
// be the same window: two sources of one CLI can round its reset
// differently.
var windowSlack = map[string]time.Duration{"5h": 5 * time.Minute, "weekly": time.Hour}

type timedReading struct {
	usagehist.Reading
	reset, at time.Time
}

// windowsOf groups one pool's readings of one kind of window into the
// windows they are of, by reset time, oldest first. Each group's reset is
// the latest any of its readings gave.
func windowsOf(rs []timedReading, slack time.Duration) [][]timedReading {
	sort.Slice(rs, func(i, j int) bool { return rs[i].reset.Before(rs[j].reset) })
	var out [][]timedReading
	for _, r := range rs {
		if n := len(out); n > 0 && r.reset.Sub(out[n-1][len(out[n-1])-1].reset) <= slack {
			out[n-1] = append(out[n-1], r)
			continue
		}
		out = append(out, []timedReading{r})
	}
	return out
}

// buildReport is the month [from, to) from run records and usage
// readings, as of now. Only windows that have reset by now are in it.
func buildReport(recs []runrec.Record, readings []usagehist.Reading, from, to, now time.Time) report {
	rep := report{Schema: "afk-report/1", Month: from.Format("2006-01"), From: runrec.Stamp(from), To: runrec.Stamp(to),
		Prices: "no price comparison: the benchmark catalog has no list prices yet"}
	plans := map[string]*reportPlan{}
	get := func(pool string) *reportPlan {
		p := plans[pool]
		if p == nil {
			p = &reportPlan{Pool: pool, Windows: []reportWindow{}, Days: []reportDay{}}
			plans[pool] = p
		}
		return p
	}
	for _, r := range recs {
		end, err := time.Parse(time.RFC3339, r.EndedAt)
		if err != nil || end.Before(from) || !end.Before(to) || r.Route.Harness == "" {
			continue
		}
		pool := subscriptionPool(r)
		if pool == "" {
			rep.Outside.Runs++
			rep.Outside.Seconds += r.DurationS
			continue
		}
		p := get(pool)
		p.Runs++
		p.Seconds += r.DurationS
		if t := r.Tokens; t != nil {
			if p.Tokens == nil {
				p.Tokens = &runrec.Tokens{}
			}
			p.Tokens.Input += t.Input
			p.Tokens.Output += t.Output
			p.TokenRun++
		}
	}
	type pw struct{ pool, window, limit string }
	type pwd struct {
		pw
		date string
	}
	byKind := map[pw][]timedReading{}
	lastOfDay := map[pwd]timedReading{}
	loc := from.Location()
	for _, rd := range readings {
		reset, err1 := time.Parse(time.RFC3339, rd.ResetsAt)
		at, err2 := time.Parse(time.RFC3339, rd.ObservedAt)
		if err1 != nil || err2 != nil || at.After(reset) {
			continue
		}
		k := pw{rd.Pool, rd.Window, rd.Limit}
		byKind[k] = append(byKind[k], timedReading{rd, reset, at})
		if !at.Before(from) && at.Before(to) && !at.After(now) {
			d := pwd{k, at.In(loc).Format("2006-01-02")}
			if prev, ok := lastOfDay[d]; !ok || !at.Before(prev.at) {
				lastOfDay[d] = timedReading{rd, reset, at}
			}
		}
		if rd.Plan != "" && plans[rd.Pool] != nil {
			plans[rd.Pool].Plan = rd.Plan
		}
	}
	for k, rs := range byKind {
		for _, group := range windowsOf(rs, windowSlack[k.window]) {
			reset := group[len(group)-1].reset
			if reset.After(now) || reset.Before(from) || !reset.Before(to) {
				continue
			}
			last := group[0]
			for _, r := range group[1:] {
				if !r.at.Before(last.at) {
					last = r
				}
			}
			w := reportWindow{Window: k.window, Limit: k.limit, ResetsAt: runrec.Stamp(reset), LastReading: last.ObservedAt, BeforeResetS: int64(reset.Sub(last.at) / time.Second)}
			if near, ok := nearReset[k.window]; ok && reset.Sub(last.at) <= near {
				u := last.UsedPct
				w.UsedPct = &u
			}
			p := get(k.pool)
			if last.Plan != "" {
				p.Plan = last.Plan
			}
			p.Windows = append(p.Windows, w)
		}
	}
	for d, r := range lastOfDay {
		p := get(d.pool)
		if r.Plan != "" && p.Plan == "" {
			p.Plan = r.Plan
		}
		p.Days = append(p.Days, reportDay{Date: d.date, Window: d.window, Limit: d.limit, UsedPct: r.UsedPct, LastReading: r.ObservedAt})
	}
	for _, p := range plans {
		sort.Slice(p.Days, func(i, j int) bool {
			a, b := p.Days[i], p.Days[j]
			if a.Limit != b.Limit {
				return a.Limit < b.Limit
			}
			if a.Window != b.Window {
				return a.Window > b.Window
			}
			return a.Date < b.Date
		})
		sort.Slice(p.Windows, func(i, j int) bool {
			if p.Windows[i].Limit != p.Windows[j].Limit {
				return p.Windows[i].Limit < p.Windows[j].Limit // the plan's own first
			}
			if p.Windows[i].Window != p.Windows[j].Window {
				return p.Windows[i].Window > p.Windows[j].Window // weekly first
			}
			return p.Windows[i].ResetsAt < p.Windows[j].ResetsAt
		})
		sum, n, fiveBusy := 0.0, 0, false
		for _, w := range p.Windows {
			// A limit on some models alone says nothing of the plan's room.
			if w.UsedPct == nil || w.Limit != "" {
				continue
			}
			if w.Window == "weekly" {
				sum += *w.UsedPct
				n++
			} else if *w.UsedPct >= barelyUsed {
				fiveBusy = true
			}
		}
		switch {
		case n > 0 && sum/float64(n) < barelyUsed:
			p.Barely = fmt.Sprintf("its weekly windows were %.0f%% used on average at the last reading before their reset", sum/float64(n))
		case p.Runs == 0 && n == 0 && len(p.Windows) > 0 && !fiveBusy && !busyDay(p.Days):
			p.Barely = "no recorded runs this month, and no usage figure to say otherwise"
		}
		rep.Plans = append(rep.Plans, *p)
	}
	sort.Slice(rep.Plans, func(i, j int) bool {
		a, b := rep.Plans[i], rep.Plans[j]
		if a.Runs != b.Runs {
			return a.Runs > b.Runs
		}
		return a.Pool < b.Pool
	})
	if rep.Plans == nil {
		rep.Plans = []reportPlan{}
	}
	return rep
}

func durText(s int64) string {
	d := time.Duration(s) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", s)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

func tokText(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

func printReport(w io.Writer, rep report, loc *time.Location) {
	from, _ := time.Parse(time.RFC3339, rep.From)
	fmt.Fprintf(w, "Your plans in %s\n", from.In(loc).Format("January 2006"))
	if len(rep.Plans) == 0 && rep.Outside.Runs == 0 {
		fmt.Fprintln(w, "\nNo runs and no usage readings this month.")
		return
	}
	for _, p := range rep.Plans {
		name := p.Pool
		if p.Plan != "" {
			name += " (" + p.Plan + ")"
		}
		fmt.Fprintf(w, "\n%s\n", name)
		fmt.Fprintf(w, "  runs      %d, %s\n", p.Runs, durText(p.Seconds))
		var weekly, limits []string
		five, fiveKnown, fiveSum, fiveLow := 0, 0, 0.0, 0
		for _, win := range p.Windows {
			reset, _ := time.Parse(time.RFC3339, win.ResetsAt)
			if win.Limit != "" {
				when := reset.In(loc).Format("Jan 2 15:04")
				if win.UsedPct != nil {
					limits = append(limits, fmt.Sprintf("%s (%s) %s %.0f%% used", win.Limit, win.Window, when, *win.UsedPct))
				} else {
					limits = append(limits, fmt.Sprintf("%s (%s) %s unknown (last reading %s before)", win.Limit, win.Window, when, durText(win.BeforeResetS)))
				}
				continue
			}
			switch win.Window {
			case "weekly":
				when := reset.In(loc).Format("Jan 2 15:04")
				if win.UsedPct != nil {
					weekly = append(weekly, fmt.Sprintf("%s %.0f%% used", when, *win.UsedPct))
				} else {
					weekly = append(weekly, fmt.Sprintf("%s unknown (last reading %s before)", when, durText(win.BeforeResetS)))
				}
			case "5h":
				five++
				if win.UsedPct != nil {
					fiveKnown++
					fiveSum += *win.UsedPct
					if *win.UsedPct < 20 {
						fiveLow++
					}
				}
			}
		}
		for i, s := range weekly {
			lab := "            "
			if i == 0 {
				lab = "  weekly    "
			}
			fmt.Fprintf(w, "%s%s\n", lab, s)
		}
		for i, s := range limits {
			lab := "            "
			if i == 0 {
				lab = "  model     "
			}
			fmt.Fprintf(w, "%s%s\n", lab, s)
		}
		if five > 0 {
			line := fmt.Sprintf("%d seen to reset this month", five)
			if fiveKnown > 0 {
				line += fmt.Sprintf("; %d read within an hour of the reset: %.0f%% used on average, %d under 20%%", fiveKnown, fiveSum/float64(fiveKnown), fiveLow)
			}
			if five > fiveKnown {
				line += fmt.Sprintf("; %d unknown", five-fiveKnown)
			}
			fmt.Fprintf(w, "  5-hour    %s\n", line)
		}
		if len(p.Windows) == 0 && p.Pool == antigravityPool {
			fmt.Fprintln(w, "  windows   not kept: Antigravity's figures are its fullest model group's, not one window's")
		} else if len(p.Windows) == 0 && len(p.Days) > 0 {
			fmt.Fprintln(w, "  windows   none reset yet this month")
		} else if len(p.Windows) == 0 {
			fmt.Fprintln(w, "  windows   unknown: no usage reading this month")
		}
		for _, l := range dayLines(p.Days) {
			fmt.Fprintln(w, "  "+l)
		}
		if p.Tokens != nil {
			fmt.Fprintf(w, "  tokens    %s in, %s out, reported for %d of %d runs\n", tokText(p.Tokens.Input), tokText(p.Tokens.Output), p.TokenRun, p.Runs)
		} else if p.Runs > 0 {
			fmt.Fprintln(w, "  tokens    not reported")
		}
	}
	if rep.Outside.Runs > 0 {
		fmt.Fprintf(w, "\nNot on a plan (API key, extra usage, gateway or local model)\n  runs      %d, %s\n", rep.Outside.Runs, durText(rep.Outside.Seconds))
	}
	var barely []string
	for _, p := range rep.Plans {
		if p.Barely != "" {
			barely = append(barely, p.Pool+": "+p.Barely)
		}
	}
	if len(barely) > 0 {
		fmt.Fprintln(w, "\nBarely touched")
		for _, b := range barely {
			fmt.Fprintln(w, "  "+b)
		}
	}
	fmt.Fprintf(w, "\n%s.\n", strings.ToUpper(rep.Prices[:1])+rep.Prices[1:])
}

// isReportCommand says argv is afk report: the word on its own or with
// its options only, so a prompt such as "report the flaky test" is still
// routed as a prompt.
func isReportCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "report" {
		return false
	}
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "--json", a == "-h", a == "--help", strings.HasPrefix(a, "--month="):
		case a == "--month":
			i++
		default:
			return false
		}
	}
	return true
}

func reportCmd(argv []string, stdout, stderr io.Writer) int {
	month, asJSON := "", false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, reportUsage)
			return 0
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "--month="):
			month = strings.TrimPrefix(a, "--month=")
		case a == "--month":
			if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "-") {
				fmt.Fprintln(stderr, "afk report: --month takes YYYY-MM")
				return 2
			}
			i++
			month = argv[i]
		default:
			fmt.Fprintf(stderr, "afk report: unknown option %s\n", a)
			return 2
		}
	}
	now, loc := time.Now(), time.Local
	from, to, err := monthBounds(month, now, loc)
	if err != nil {
		fmt.Fprintln(stderr, "afk report:", err)
		return 2
	}
	dir, err := runrec.Dir()
	if err != nil {
		fmt.Fprintln(stderr, "afk report:", err)
		return 1
	}
	c := core.New()
	readings, err := usagehist.Load(c.UsageHistoryPath(), from.Add(-8*24*time.Hour), to)
	if err != nil {
		fmt.Fprintln(stderr, "afk report: usage history:", err)
		return 1
	}
	rep := buildReport(runrec.LoadAll(dir, from), readings, from, to, now)
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return 1
		}
		return 0
	}
	printReport(stdout, rep, loc)
	return 0
}

// antigravityPool's usage isn't kept in the history (see core.Readings).
const antigravityPool = "antigravity-pool"

// dayLines say, for each limit, on how many days AFK read it and on how
// many of those it was used up, as the month's chart shows them.
func dayLines(days []reportDay) []string {
	type key struct{ window, limit string }
	var order []key
	read, full := map[key]int{}, map[key]int{}
	for _, d := range days {
		k := key{d.Window, d.Limit}
		if read[k] == 0 {
			order = append(order, k)
		}
		read[k]++
		if d.UsedPct >= 100 {
			full[k]++
		}
	}
	var out []string
	for _, k := range order {
		name := map[string]string{"5h": "5-hour", "weekly": "weekly"}[k.window]
		if name == "" {
			name = "other"
		}
		if k.limit != "" {
			name = k.limit + " " + name
		}
		at := "never at the limit"
		if n := full[k]; n > 0 {
			at = fmt.Sprintf("at the limit on %d", n)
		}
		out = append(out, fmt.Sprintf("days      %s: read on %d, %s", name, read[k], at))
	}
	return out
}

// busyDay reports whether a day's reading of the plan's own limits says
// it was used: then "no usage figure to say otherwise" would be wrong.
func busyDay(days []reportDay) bool {
	for _, d := range days {
		if d.Limit == "" && d.UsedPct >= barelyUsed {
			return true
		}
	}
	return false
}
