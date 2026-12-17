package tui

import (
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// Unknown values are shown as unknown, never as a zero.
const (
	unknownMeter = "[??????????]"
	unknownText  = "n/e"
)

var badgeCodes = map[string]string{
	"claude": "CL", "codex": "CX", "grok": "GK", "agy": "AG", "opencode": "OC",
	"pi": "PI", "devin": "DV", "copilot": "CP", "ollama": "OL", "vllm": "VL",
	"gemini": "GE", "cursor": "CU", "kiro": "KR", "qwen": "QW", "kimi": "KM",
}

// badge is the 2-cell text logo of a route (step 1 draws no images).
func badge(r engine.Route) string {
	if r.IsLocal() {
		if c := engineCodes[r.Engine]; c != "" {
			return c
		}
		return "LO"
	}
	if r.IsGateway() {
		return "GW"
	}
	if c, ok := badgeCodes[r.Harness]; ok {
		return c
	}
	h := strings.ToUpper(r.Harness)
	if len(h) >= 2 {
		return h[:2]
	}
	return col(h, 2)
}

// routeName is the display id: the CLI, or "gateway" for a gateway route.
func routeName(r engine.Route) string {
	if r.IsLocal() {
		if r.Engine != "" {
			return r.Engine
		}
		return "local"
	}
	if r.IsGateway() {
		if r.GatewayName != "" && r.GatewayName != "default" {
			return r.GatewayName
		}
		return "gateway"
	}
	return r.Harness
}

func effortText(e string) string {
	if e == "" {
		return "—"
	}
	return e
}

func scoreText(p *float64) string {
	if p == nil {
		return unknownText
	}
	if *p >= 99.95 {
		return fmt.Sprintf("%.0f", *p)
	}
	return fmt.Sprintf("%.1f", *p)
}

func pctText(p *float64) string {
	if p == nil {
		return unknownText
	}
	return fmt.Sprintf("%d%%", int(math.Round(*p)))
}

func costText(c string) string {
	switch c {
	case "subscription":
		return "plan"
	case "gateway-subscription":
		return "plan via gateway"
	case "local":
		return "free"
	case "api-metered":
		return "pay-per-token"
	case "", "unknown":
		return "cost " + unknownText
	}
	return c
}

// localEngineName is a local route's engine as it is written.
func localEngineName(r engine.Route) string {
	if r.Engine == "" {
		return "a local engine"
	}
	return engineName(r.Engine)
}

// localWhere is where a local route runs: "this PC's RTX 5090", or "this
// PC" when the GPU is unknown.
func localWhere(r engine.Route) string {
	if r.EngineGPU != "" {
		return "this PC's " + r.EngineGPU
	}
	return "this PC"
}

// shortGPU is a GPU name for the table: "RTX 5090" is "5090".
func shortGPU(g string) string {
	for _, p := range []string{"RTX ", "GTX "} {
		if strings.HasPrefix(g, p) {
			return strings.TrimPrefix(g, p)
		}
	}
	return g
}

// gatewayHost is the gateway's host name; never the rest of the URL, which
// could carry user info.
func gatewayHost(r engine.Route) string {
	if r.GatewayURL == "" {
		return ""
	}
	u, err := url.Parse(r.GatewayURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// loginText says which sign-in a route uses. A plan login is only ever its
// own vendor's CLI's.
func loginText(r engine.Route) string {
	if r.IsLocal() {
		return localEngineName(r) + " on localhost · nothing leaves this PC"
	}
	if r.IsGateway() {
		if n := routeName(r); n != "gateway" {
			return n + " · gateway key, no plan login"
		}
		return "gateway key, no plan login · separate config dir"
	}
	switch r.Harness {
	case "claude":
		return "Claude plan login · own config dir"
	case "codex":
		return "ChatGPT plan login · codex’s own auth"
	case "grok":
		return "Grok sign-in · grok’s own auth"
	case "agy":
		return "Google sign-in · agy’s own auth"
	case "opencode":
		if r.CostClass == "free" {
			return "OpenCode free tier · opencode’s own auth"
		}
	}
	pool := r.EntitlementPool
	if pool == "" {
		pool = "sign-in " + unknownText
	}
	return pool + " · " + r.Harness + "’s own auth"
}

func taskText(task string, guessed bool) string {
	if task == "" {
		task = unknownText
	}
	if guessed {
		return task + " (guessed)"
	}
	return task
}

// resetsText is when the pool's 5-hour window resets, in local time.
// windowText is the window a pool's figure is for ("5h window"), and ""
// when the reading didn't name one: a window is never guessed.
func windowText(pools *engine.Pools, id string) string {
	if pools != nil {
		if p, ok := pools.Pools[id]; ok && p.Window() != "" {
			return p.Window() + " window"
		}
	}
	return ""
}

func resetsText(pools *engine.Pools, id string, loc *time.Location) string {
	if pools != nil {
		if p, ok := pools.Pools[id]; ok {
			if t, ok := p.Resets(); ok {
				// A reset more than a day off needs its day.
				if time.Until(t) > 20*time.Hour {
					return "resets " + t.In(loc).Format("Mon 15:04")
				}
				return "resets " + t.In(loc).Format("15:04")
			}
		}
	}
	return "resets " + unknownText
}

// headroomStyle: amber below 60%, red below 20%.
func (t Theme) headroom(p *float64) styleName {
	switch {
	case p == nil:
		return stDim
	case *p < 20:
		return stBad
	case *p < 60:
		return stWarn
	}
	return stOK
}

type styleName int

const (
	stPlain styleName = iota
	stDim
	stOK
	stWarn
	stBad
)

func (t Theme) style(n styleName) lipgloss.Style {
	switch n {
	case stDim:
		return t.Dim
	case stOK:
		return t.OK
	case stWarn:
		return t.Warn
	case stBad:
		return t.Bad
	}
	return t.Plain
}

// meterCells is how many of n cells a percentage fills at progress p.
func meterCells(pct float64, n int, p float64) int {
	f := int(math.Round(pct / 100 * float64(n) * p))
	if f < 0 {
		f = 0
	}
	if f > n {
		f = n
	}
	return f
}

// meter is a 10-cell bar, or the unknown marker.
func (t Theme) meter(pct *float64, prog float64) line {
	if pct == nil {
		return line{sg(t.Dim, unknownMeter)}
	}
	f := meterCells(*pct, 10, prog)
	return line{sg(t.style(t.headroom(pct)), strings.Repeat("█", f)), sg(t.Dim, strings.Repeat("░", 10-f))}
}

func trimNum(f float64) string {
	s := fmt.Sprintf("%.1f", f)
	return strings.TrimSuffix(s, ".0")
}

func basisText(r engine.Route, now time.Time) string {
	switch r.BenchmarkBasis {
	case "measured":
		if d, ok := syncedDay(r.BenchmarkSyncedAt, now.Location()); ok {
			if d == now.Format("2006-01-02") {
				return "measured today"
			}
			return "measured " + d
		}
		return "measured"
	case "estimate":
		return "a catalog estimate"
	case engine.BasisUnrated:
		return "no benchmark for this model yet"
	case "capped":
		return "capped"
	case "":
		return "basis " + unknownText
	}
	return r.BenchmarkBasis
}

func syncedDay(s string, loc *time.Location) (string, bool) {
	if s == "" {
		return "", false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.In(loc).Format("2006-01-02"), true
		}
	}
	return "", false
}

// reasonText is a plain-English reason for row i, from the router's fields
// only. The engine's own reason string is a log line; this says the same
// facts in words.
func reasonText(rows []engine.Route, i int, task string, now time.Time) string {
	r := rows[i]
	if r.Pinned {
		if r.IsLocal() || r.IsGateway() {
			return "You picked this model. AFK checked the endpoint and routing rules."
		}
		return "You picked this harness and model, so the router was not asked."
	}
	if task == "" {
		task = "this"
	}
	best, most := -1, -1
	for j, x := range rows {
		if x.EffectiveScore != nil && (best < 0 || *x.EffectiveScore > *rows[best].EffectiveScore) {
			best = j
		}
		if x.PoolHeadroomPct != nil && (most < 0 || *x.PoolHeadroomPct > *rows[most].PoolHeadroomPct) {
			most = j
		}
	}
	score := scoreText(r.EffectiveScore)
	hasMost := most >= 0 && r.PoolHeadroomPct != nil && *r.PoolHeadroomPct == *rows[most].PoolHeadroomPct
	var b strings.Builder
	switch {
	case r.BenchmarkBasis == engine.BasisUnrated:
		b.WriteString("The CLI lists this model for your plan, but there is no benchmark for it yet, so it ranks below rated models")
	case r.EffectiveScore == nil || best < 0:
		fmt.Fprintf(&b, "The router has no %s score for this route", task)
	case best == i || *r.EffectiveScore == *rows[best].EffectiveScore:
		if len(rows) > 1 {
			fmt.Fprintf(&b, "Highest %s score among installed CLIs (%s, %s)", task, score, basisText(r, now))
		} else {
			fmt.Fprintf(&b, "Scores %s on %s (%s)", score, task, basisText(r, now))
		}
	default:
		d := trimNum(*rows[best].EffectiveScore - *r.EffectiveScore)
		if hasMost && len(rows) > 1 {
			fmt.Fprintf(&b, "Most headroom left, but %s points lower on %s than %s", d, task, routeName(rows[best]))
		} else {
			fmt.Fprintf(&b, "%s points behind %s on %s", d, routeName(rows[best]), task)
		}
		if r.BenchmarkBasis == "estimate" {
			b.WriteString(", and the score is a catalog estimate, not measured.")
			return b.String()
		}
	}
	switch {
	case r.IsLocal():
		fmt.Fprintf(&b, "; free and private, running on %s with %s.", localWhere(r), localEngineName(r))
	case r.IsGateway() && r.Engine != "" && r.CostClass == "free":
		fmt.Fprintf(&b, "; free, served by %s", engineName(r.Engine))
		if h := engineHost(r); h != "" {
			fmt.Fprintf(&b, " on %s", h)
		}
		if n := routeName(r); n != "gateway" {
			fmt.Fprintf(&b, " through %s", n)
		}
		b.WriteString(".")
	case r.IsGateway():
		cost := "; "
		switch r.CostClass {
		case "free", "local":
			cost = "; free, "
		case "api-metered":
			cost = "; billed per token, "
		case "subscription", "gateway-subscription":
			cost = "; on a plan behind the gateway, "
		default:
			cost = "; cost unknown (AFK can't tell what this gateway model costs), "
		}
		if h := gatewayHost(r); h != "" {
			fmt.Fprintf(&b, "%sthrough the gateway at %s.", cost, h)
		} else {
			b.WriteString(cost + "through the model gateway.")
		}
	case r.CostClass == "free":
		b.WriteString(", and free.")
	case r.ExtraUsage:
		b.WriteString("; " + r.Harness + "'s plan is spent, so this draws on its extra usage, billed beyond the plan.")
	case r.PoolQuotaSource == "api_key":
		b.WriteString("; " + r.Harness + " runs on an API key, billed per token.")
	case r.PoolHeadroomPct == nil:
		b.WriteString("; " + r.Harness + " hasn't reported its plan usage.")
	case hasMost && len(rows) > 1 && (best == i):
		b.WriteString(" and the most reported headroom left.")
	case hasMost:
		b.WriteString(".")
	default:
		fmt.Fprintf(&b, ", with %s of its plan left.", pctText(r.PoolHeadroomPct))
	}
	return b.String()
}

// usageUnknown is what stands where a plan's usage figure would be when
// its CLI hasn't reported one. AFK shows no estimate in its place.
const usageUnknown = "usage unknown"

// poolLeft is a route's plan usage in words: the reported figure, or why
// there is none.
func poolLeft(r engine.Route) string {
	switch {
	case r.ExtraUsage:
		return "plan spent, extra usage"
	case r.PoolHeadroomPct != nil:
		return pctText(r.PoolHeadroomPct) + " left"
	case r.PoolQuotaSource == "unauthenticated":
		return "not signed in"
	case r.PoolQuotaSource == "api_key":
		return "on an API key"
	}
	return usageUnknown
}

// poolWhy is poolLeft with the CLI's own reason when there is no figure:
// "usage unknown · Grok shows plan usage only inside grok (/usage)".
func poolWhy(r engine.Route) string {
	s := poolLeft(r)
	if s == usageUnknown && r.PoolUsageNote != "" {
		s += " · " + r.PoolUsageNote
	}
	// A CLI on an API key: the note is the whole of it.
	if (r.PoolQuotaSource == "api_key" || r.ExtraUsage) && r.PoolUsageNote != "" {
		s = r.PoolUsageNote
	}
	return s
}

// effortCycle orders a route's supported efforts from low to high.
func effortCycle(supported []string) []string {
	rank := map[string]int{"minimal": 0, "low": 1, "medium": 2, "high": 3, "xhigh": 4, "max": 5, "ultra": 6}
	out := append([]string(nil), supported...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, aok := rank[out[j-1]]
			b, bok := rank[out[j]]
			if !aok {
				a = 99
			}
			if !bok {
				b = 99
			}
			if a <= b {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// nextEffort is the effort after cur in the route's supported list.
func nextEffort(supported []string, cur string) string {
	c := effortCycle(supported)
	if len(c) == 0 {
		return cur
	}
	for i, e := range c {
		if e == cur {
			return c[(i+1)%len(c)]
		}
	}
	return c[0]
}

// humanize turns an identifier like benchmark_task_coding into words.
func humanize(s string) string { return strings.ReplaceAll(s, "_", " ") }

// shortModel drops the CLI's own name from the model for the compact card.
func shortModel(r engine.Route) string {
	return strings.TrimPrefix(r.Model, r.Harness+"-")
}

// duration formats a session length like 23m 41s.
func duration(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, (s%3600)/60)
}
