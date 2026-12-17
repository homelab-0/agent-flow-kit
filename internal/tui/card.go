package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// Layout widths: the card is designed for 80 columns and draws a 76-cell
// box; below 70 columns it switches to the compact card.
const (
	boxWidth     = 76
	compactBelow = 70
	plainBelow   = 40
)

// Card is everything the route card shows.
type Card struct {
	Prompt  string
	Task    string
	Guessed bool
	Prefer  string
	Rows    []engine.Route
	Sel     int
	Efforts map[int]string // effort chosen with tab, per row
	Yolo    bool
	// Mode is the permission mode the router was asked with; ModeNotes
	// say, per CLI, when it runs a stricter one.
	Mode      string
	ModeNotes map[string]string
	Prog      float64 // meter fill, 0..1
	Pools     *engine.Pools
	Now       time.Time
	Loc       *time.Location
	// Rules are the route rules that applied to this task.
	Rules []engine.RuleInfo
	// NoInstructions says, for each CLI that would start without the
	// project's instructions, what to tell the person.
	NoInstructions map[string]string
	// MCPNote says which CLIs have the MCP server the prompt names.
	MCPNote string
}

// mcpLines say which CLIs have the MCP server the prompt names. They
// wrap, so the CLIs at the end are never cut.
func (t Theme) mcpLines(c Card, width int) []line {
	if c.MCPNote == "" {
		return nil
	}
	var out []line
	for i, l := range wrap(c.MCPNote, max(width-7, 20)) {
		mark := "      "
		if i == 0 {
			mark = " mcp: "
		}
		out = append(out, line{sg(t.Dim, mark), sg(t.Plain, l)})
	}
	return out
}

// instructionLines warn that the selected CLI would start without the
// project's instructions. They wrap, so the fix at the end is never cut.
func (t Theme) instructionLines(c Card, width int) []line {
	if c.Sel < 0 || c.Sel >= len(c.Rows) {
		return nil
	}
	text := c.NoInstructions[c.Rows[c.Sel].Harness]
	if text == "" {
		return nil
	}
	var out []line
	for i, l := range wrap(text, max(width-4, 20)) {
		mark := "   "
		if i == 0 {
			mark = " ! "
		}
		out = append(out, line{sg(t.Warn, mark+l)})
	}
	return out
}

// rulesLine names the rules that applied, under the routes they shaped.
func (t Theme) rulesLine(c Card, width int) line {
	names := make([]string, len(c.Rules))
	for i, r := range c.Rules {
		names[i] = r.Name
	}
	label := " rule: "
	if len(names) > 1 {
		label = " rules: "
	}
	return fitLine(line{sg(t.Dim, label), sg(t.Plain, strings.Join(names, " · "))}, width)
}

// Route is row i with the user's effort applied.
func (c Card) Route(i int) engine.Route {
	r := c.Rows[i]
	if e, ok := c.Efforts[i]; ok && e != r.Effort {
		return r.WithEffort(e)
	}
	return r
}

func (c Card) loc() *time.Location {
	if c.Loc == nil {
		return time.Local
	}
	return c.Loc
}

func (c Card) now() time.Time {
	if c.Now.IsZero() {
		return time.Now()
	}
	return c.Now
}

func boxW(width int) int {
	if width <= 0 || width > boxWidth {
		return boxWidth
	}
	return width
}

// --- box pieces -------------------------------------------------------

func (t Theme) top(title string, w int, border lipgloss.Style) line {
	if title == "" {
		return line{sg(border, "╭"+strings.Repeat("─", max(w-2, 0))+"╮")}
	}
	title = truncate(title, w-6)
	rest := w - 5 - lenCells(title)
	return line{sg(border, "╭─ "), sg(t.Bold, title), sg(border, " "+strings.Repeat("─", max(rest, 0))+"╮")}
}

func (t Theme) bottom(w int, border lipgloss.Style) line {
	return line{sg(border, "╰"+strings.Repeat("─", max(w-2, 0))+"╯")}
}

// boxLine is one line inside a box: "│ " + content padded + " │".
func (t Theme) boxLine(w int, border lipgloss.Style, content line) line {
	inner := append(line{sg(t.Plain, " ")}, content...)
	inner = fitLine(inner, w-3)
	out := line{sg(border, "│")}
	out = append(out, inner.pad(w-3, t.Plain)...)
	return append(out, sg(t.Plain, " "), sg(border, "│"))
}

// fitLine cuts a line to w cells, ending the last kept seg in ….
func fitLine(l line, w int) line {
	if l.width() <= w {
		return l
	}
	var out line
	used := 0
	for _, s := range l {
		n := lenCells(s.s)
		if used+n <= w {
			out = append(out, s)
			used += n
			continue
		}
		out = append(out, seg{st: s.st, s: truncate(s.s+"…", w-used)})
		break
	}
	return out
}

func lenCells(s string) int { return line{seg{s: s}}.width() }

// --- the route card ---------------------------------------------------

func (t Theme) promptLine(prompt string, width int) line {
	w := width
	if w <= 0 {
		w = boxWidth
	}
	if prompt == "" {
		return line{sg(t.Accent, "› "), sg(t.Dim, truncate("no prompt: the CLI opens without one", w-2))}
	}
	return line{sg(t.Accent, "› "), sg(t.Plain, truncate(oneLine(prompt), w-2))}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// LaunchMode is the permission mode a launch from the card asks for:
// yolo only while the yolo toggle is on, else the routed mode (ask when
// the routed mode was yolo and the toggle was turned off).
func (c Card) LaunchMode() string {
	if c.Yolo {
		return "yolo"
	}
	if c.Mode == "" || c.Mode == "yolo" {
		return "ask"
	}
	return c.Mode
}

func (t Theme) yoloTag() seg { return sg(t.YoloTag, " yolo ") }

// routeBox is the box for the selected row.
func (t Theme) routeBox(c Card, w int) []line {
	r := c.Route(c.Sel)
	head := line{t.logo(r), sg(t.Bold, " "+routeName(r)), sg(t.Dim, " · "), sg(t.Plain, r.Model),
		sg(t.Dim, " · effort "), sg(t.Plain, effortText(r.Effort))}
	if r.EffortEscalated && r.Effort == c.Rows[c.Sel].Effort {
		head = append(head, sg(t.Dim, "      "), sg(t.Warn, "↑ escalated"))
	}
	if c.Yolo {
		head = append(head, sg(t.Plain, "  "), t.yoloTag())
	} else if m := c.LaunchMode(); m != "ask" {
		head = append(head, sg(t.Dim, "  mode "), sg(t.Plain, m))
	}
	out := []line{t.top("Route", w, t.Border), t.boxLine(w, t.Border, head)}
	out = append(out, t.boxLine(w, t.Border, line{sg(t.Dim, "  "+taskText(c.Task, c.Guessed)+" · "+loginText(r))}))
	if n := c.ModeNotes[r.Harness]; n != "" && !c.Yolo {
		out = append(out, t.boxLine(w, t.Border, line{sg(t.Warn, "  "+n)}))
	}
	if n := gpuNote(r); n != "" {
		ls := wrap(n, w-8)
		if len(ls) > 2 {
			ls = []string{ls[0], truncate(ls[1]+" "+ls[2], w-8)}
		}
		for _, l := range ls {
			out = append(out, t.boxLine(w, t.Border, line{sg(t.Warn, "  "+l)}))
		}
	}
	out = append(out, t.boxLine(w, t.Border, nil))
	why := wrap(reasonText(c.Rows, c.Sel, c.Task, c.now().In(c.loc())), w-8)
	for len(why) < 2 {
		why = append(why, "")
	}
	if len(why) > 2 {
		why = []string{why[0], truncate(why[1]+" "+why[2], w-8)}
	}
	for _, l := range why {
		out = append(out, t.boxLine(w, t.Border, line{sg(t.Plain, "  "+l)}))
	}
	out = append(out, t.boxLine(w, t.Border, nil))
	out = append(out, t.boxLine(w, t.Border, t.poolLine(c, r)))
	return append(out, t.bottom(w, t.Border))
}

func (t Theme) poolLine(c Card, r engine.Route) line {
	if r.IsLocal() {
		where := localEngineName(r) + " on this PC"
		if r.EngineGPU != "" {
			where += " (" + r.EngineGPU + ")"
		}
		state := r.ModelStateText()
		if state == "" {
			state = r.EngineState
		}
		if state == "" {
			state = "state " + unknownText
		}
		return line{sg(t.Dim, "  runs on  "), t.engineLogo(r.Engine), sg(t.Plain, " "+where), sg(t.Dim, " · "+state)}
	}
	if r.IsGateway() {
		if r.Engine != "" {
			where := engineName(r.Engine)
			if h := engineHost(r); h != "" {
				where += " on " + h
			}
			l := line{sg(t.Dim, "  runs on  "), t.engineLogo(r.Engine), sg(t.Plain, " "+where)}
			if r.GatewayName != "" {
				l = append(l, sg(t.Dim, " · through "+r.GatewayName))
			}
			return append(l, sg(t.Dim, " · state "+unknownText))
		}
		where := "the model gateway"
		if h := gatewayHost(r); h != "" {
			where = "the gateway at " + h
		}
		return line{sg(t.Dim, "  runs on  "), t.gatewayLogo(r), sg(t.Plain, " "+where), sg(t.Dim, " · state "+unknownText)}
	}
	head, win, resets := c.poolFigure(r)
	// A figure the CLI reported a while ago says when, so it isn't taken
	// for the plan's state right now.
	age := ""
	if c.Pools != nil && head != nil {
		if a := c.Pools.Pools[r.EntitlementPool].ReadAgo(c.now()); a != "" {
			age = " · read " + a
		}
	}
	l := line{sg(t.Dim, "  pool  ")}
	l = append(l, t.meter(head, c.Prog)...)
	if head == nil {
		// Nothing reported this plan's usage: say so, with no window or
		// reset time made up beside it.
		return append(l, sg(t.Dim, " "+poolWhy(r)))
	}
	l = append(l, sg(t.Plain, " "+pctText(head)+" left"))
	// The window is named only when the reading named it; the reset and
	// the reading's age are shown either way.
	if tail := strings.TrimSpace(win + " " + resets); tail != "" {
		age = " · " + tail + age
	}
	if age == "" {
		return l
	}
	return append(l, sg(t.Dim, age))
}

// poolFigure is a route's headroom with the window and reset time it is
// for, all from one reading: the pools snapshot when it has the route's
// pool (it may be newer than the row), else the row's own figure.
func (c Card) poolFigure(r engine.Route) (*float64, string, string) {
	if c.Pools != nil {
		if p, ok := c.Pools.Pools[r.EntitlementPool]; ok && p.HeadroomPct != nil {
			return p.HeadroomPct, windowText(c.Pools, r.EntitlementPool), resetsText(c.Pools, r.EntitlementPool, c.loc())
		}
	}
	// No snapshot: the row doesn't say which window, so none is named.
	return r.PoolHeadroomPct, "", ""
}

func modelCol(w int) int { return max(17-(boxWidth-w), 8) }

// gapCol is col with a space always left before the next column, so a
// value as wide as the column doesn't run into its neighbour.
func gapCol(s string, w int) string { return col(truncate(s, w-1), w) }

func (t Theme) tableHeader(w int) line {
	return line{sg(t.Dim, "      "+col("route", 13)+col("model", modelCol(w))+col("effort", 7)+col("score", 7)+col("headroom", 17)+"cost")}
}

func (t Theme) tableRow(c Card, i int, w int) line {
	r := c.Route(i)
	row := line{sg(t.Plain, "  "), t.logo(r),
		sg(t.Plain, " "+col(routeName(r), 13)+gapCol(r.Model, modelCol(w))+col(effortText(r.Effort), 7))}
	scoreSt := t.Plain
	if i == 0 {
		scoreSt = t.Bold
	}
	row = append(row, sg(scoreSt, col(scoreText(r.EffectiveScore), 4)), sg(t.Plain, "   "))
	switch {
	case r.IsLocal():
		where := "this PC"
		if r.EngineGPU != "" {
			where += " · " + shortGPU(r.EngineGPU)
		}
		row = append(row, t.engineLogo(r.Engine), sg(t.Dim, " "+col(where, 14)))
	case r.IsGateway():
		if r.Engine != "" {
			where := engineName(r.Engine)
			if h := engineHost(r); h != "" {
				where += " · " + h
			}
			row = append(row, t.engineLogo(r.Engine), sg(t.Dim, " "+col(where, 14)))
			break
		}
		host := gatewayHost(r)
		if host == "" {
			host = "gateway"
		}
		row = append(row, t.gatewayLogo(r), sg(t.Dim, " "+col(host, 14)))
	case r.PoolHeadroomPct == nil:
		row = append(row, sg(t.Dim, unknownMeter), sg(t.Dim, " "+unknownText))
	default:
		row = append(row, t.meter(r.PoolHeadroomPct, c.Prog)...)
		row = append(row, sg(t.Plain, " "+fmt.Sprintf("%4s", pctText(r.PoolHeadroomPct))+" "))
	}
	costSt := t.Dim
	if r.CostClass == "free" || r.CostClass == "local" {
		costSt = t.OK
	}
	row = append(row, sg(costSt, " "+costText(r.CostClass)))
	if i == c.Sel {
		return append(line{sg(t.Accent, "▌")}, row.pad(w-1, t.Plain).on(t.SelBG)...)
	}
	return append(line{sg(t.Plain, " ")}, row...)
}

func (t Theme) hints() line {
	return line{sg(t.Key, " ↵"), sg(t.Dim, " launch  "), sg(t.Key, "↑↓"), sg(t.Dim, " pick  "), sg(t.Key, "tab"), sg(t.Dim, " effort  "),
		sg(t.Key, "w"), sg(t.Dim, " where: "), sg(t.Plain, "here"), sg(t.Dim, "  "), sg(t.Key, "?"), sg(t.Dim, " why  "), sg(t.Key, "esc"), sg(t.Dim, " cancel")}
}

// CardLines is the full route card: box, table and (when hints) key hints.
func (t Theme) CardLines(c Card, width int, hints bool) []line {
	w := boxW(width)
	out := []line{t.promptLine(c.Prompt, width)}
	out = append(out, t.routeBox(c, w)...)
	out = append(out, nil, t.tableHeader(w))
	for i := range c.Rows {
		out = append(out, t.tableRow(c, i, w))
	}
	if len(c.Rules) > 0 {
		out = append(out, t.rulesLine(c, w))
	}
	out = append(out, t.mcpLines(c, w)...)
	out = append(out, t.instructionLines(c, w)...)
	if hints {
		out = append(out, nil, t.hints())
	}
	return out
}

// CompactLines is the card below 70 columns.
func (t Theme) CompactLines(c Card, width int, hints bool) []line {
	r := c.Route(c.Sel)
	out := []line{t.promptLine(c.Prompt, width)}
	head := line{sg(t.Accent, "▸ "), t.logo(r), sg(t.Bold, " "+routeName(r)), sg(t.Plain, " "+shortModel(r)), sg(t.Dim, " · "), sg(t.Plain, effortText(r.Effort))}
	if c.Yolo {
		head = append(head, sg(t.Plain, " "), t.yoloTag())
	} else if m := c.LaunchMode(); m != "ask" {
		head = append(head, sg(t.Dim, " · "+m))
	}
	out = append(out, fitLine(head, width))
	if n := c.ModeNotes[r.Harness]; n != "" && !c.Yolo {
		out = append(out, fitLine(line{sg(t.Warn, "  "+n)}, width))
	}
	pool := "pool " + pctText(r.PoolHeadroomPct)
	if r.IsGateway() {
		pool = "gateway"
	}
	if r.IsLocal() {
		pool = "this PC"
		if r.ModelState != "" {
			pool += " · " + r.ModelState
		}
	}
	out = append(out, fitLine(line{sg(t.Plain, "  "+scoreText(r.EffectiveScore)), sg(t.Dim, " · "+pool+" · "+costText(r.CostClass))}, width))
	var also []string
	for i := range c.Rows {
		if i != c.Sel {
			o := c.Route(i)
			also = append(also, routeName(o)+" "+scoreText(o.EffectiveScore))
		}
	}
	if len(also) > 0 {
		out = append(out, fitLine(line{sg(t.Dim, "  also: "+strings.Join(also, " · "))}, width))
	}
	if len(c.Rules) > 0 {
		out = append(out, t.rulesLine(c, width))
	}
	out = append(out, t.mcpLines(c, width)...)
	out = append(out, t.instructionLines(c, width)...)
	if hints {
		out = append(out, fitLine(line{sg(t.Plain, "  "), sg(t.Key, "↵"), sg(t.Dim, " go "), sg(t.Key, "↑↓"), sg(t.Dim, " pick "), sg(t.Key, "?"), sg(t.Dim, " why "), sg(t.Key, "esc")}, width))
	}
	return out
}

// WhyLines is the why panel for the selected row.
func (t Theme) WhyLines(c Card, width int) []line {
	w := boxW(width)
	r := c.Route(c.Sel)
	orig := c.Rows[c.Sel]
	row := func(label string, parts ...seg) line {
		return append(line{sg(t.Dim, "  "+col(label, 15))}, parts...)
	}
	stage := []string{}
	if orig.Stage != "" {
		stage = append(stage, "stage "+orig.Stage)
	}
	if orig.Risk != "" {
		stage = append(stage, "risk "+orig.Risk)
	}
	tc := orig.TaskClass
	if tc == "" {
		tc = unknownText
	}
	taskLine := row("task class", sg(t.Plain, humanize(tc)))
	if len(stage) > 0 {
		taskLine = append(taskLine, sg(t.Dim, "  ("+strings.Join(stage, ", ")+")"))
	}
	bench := orig.BenchmarkName
	if bench == "" {
		bench = unknownText
	}
	synced := ""
	if d, ok := syncedDay(orig.BenchmarkSyncedAt, c.loc()); ok {
		synced = " " + d
	}
	basis := orig.BenchmarkBasis
	if basis == "" {
		basis = "basis " + unknownText
	}
	head, win, _ := c.poolFigure(orig)
	poolTxt := poolLeft(orig)
	if head != nil {
		poolTxt = pctText(head) + " left"
		if win != "" {
			poolTxt = pctText(head) + " of " + win + " left"
		}
	}
	if orig.PoolState != "" {
		poolTxt += " (" + orig.PoolState + ")"
	}
	// How the pool figure was found, on its own row so the narrow box
	// never cuts it.
	var poolBasis string
	switch b := orig.PoolBasis(); {
	case strings.HasPrefix(b, "set by"):
		poolBasis = "failed run"
	case strings.HasPrefix(b, "measured at"):
		poolBasis = "measured (last -p)"
	default:
		poolBasis = b
	}
	cost := orig.CostClass
	if cost == "" {
		cost = unknownText
	}
	costNote := ""
	if cost == "subscription" || cost == "free" {
		costNote = "   no pay-per-use spend"
	}
	if cost == "local" {
		costNote = "   runs on this PC, no spend"
	}
	effort := effortText(r.Effort)
	var effortNote string
	switch {
	case r.Effort != orig.Effort:
		effort = effortText(orig.Effort) + " → " + effortText(r.Effort)
		effortNote = "   you chose it"
	case orig.BaseEffort != "" && orig.BaseEffort != orig.Effort:
		effort = orig.BaseEffort + " → " + effortText(orig.Effort)
		effortNote = "   " + humanize(orig.EffortReason)
	case orig.EffortReason != "":
		effortNote = "   " + humanize(orig.EffortReason)
	}
	eff := unknownText
	if orig.EffectiveScore != nil {
		eff = fmt.Sprintf("%.2f", *orig.EffectiveScore)
	}
	lines := []line{
		taskLine,
		row("benchmark", sg(t.Plain, bench+" "+scoreText(orig.BenchmarkScore)), sg(t.Dim, "   "+basis+synced)),
		row("pool factor", sg(t.Plain, "× "+unknownText), sg(t.Dim, "   "+poolTxt)),
	}
	if poolBasis != "" {
		lines = append(lines, row("pool figure", sg(t.Dim, poolBasis)))
	}
	lines = append(lines, t.pacingRows(c, orig, row, w-21)...)
	lines = append(lines,
		row("cost class", sg(t.Plain, cost), sg(t.Dim, costNote)),
		row("effort", sg(t.Plain, effort), sg(t.Dim, effortNote)),
		row("effective", sg(t.Plain, eff)),
	)
	if orig.ProjectRating != nil || orig.ProjectPick != "" {
		label := "project"
		for _, l := range wrapAll(projectText(orig), max(w-21, 8)) {
			lines = append(lines, row(label, sg(t.Plain, l)))
			label = ""
		}
	}
	if alerts := alertText(orig.AuthAlerts); alerts != "" {
		lines = append(lines, row("sign-in", sg(t.Warn, "! "+alerts)))
	}
	for i, ru := range c.Rules {
		label := ""
		if i == 0 {
			label = "rules"
		}
		did := "removed no route"
		switch {
		case ru.Removed == 1:
			did = "removed 1 route"
		case ru.Removed > 1:
			did = fmt.Sprintf("removed %d routes", ru.Removed)
		}
		switch ru.Source {
		case "project":
			did += " · this project's"
		case "pack":
			did += " · the " + ru.Pack + " pack's"
		}
		// A row for the name and rows for what it did, so a long name
		// never cuts that. What it did and what AFK couldn't tell are
		// said in full, on as many rows as a narrow window takes.
		lines = append(lines, row(label, sg(t.Plain, ru.Name)))
		for _, s := range wrap(ru.Effect()+" · "+did, max(w-21, 12)) {
			lines = append(lines, row("", sg(t.Dim, s)))
		}
		warn := func(text string) {
			for _, s := range wrap(text, max(w-21, 12)) {
				lines = append(lines, row("", sg(t.Warn, s)))
			}
		}
		switch {
		case ru.Unsure > 0 && ru.Removed == 1:
			warn("because AFK can't tell which sign-in it runs on")
		case ru.Unsure > 0 && ru.Unsure == ru.Removed:
			warn("because AFK can't tell which sign-in they run on")
		case ru.Unsure > 0:
			warn(fmt.Sprintf("%d of them because AFK can't tell which sign-in they run on", ru.Unsure))
		}
		if ru.Note != "" {
			// It applies for want of a full lookup, not because its
			// pattern was seen to match: afk rules test says why.
			warn("taken to apply, not checked in full (afk rules test)")
		}
	}
	out := []line{t.promptLine(c.Prompt, width), t.top("Why "+routeName(r)+" / "+r.Model, w, t.Border)}
	for _, l := range lines {
		out = append(out, t.boxLine(w, t.Border, l))
	}
	out = append(out, t.bottom(w, t.Border))
	keys := line{sg(t.Key, " ?"), sg(t.Dim, " close   "), sg(t.Key, "e"), sg(t.Dim, " edit prompt   "), sg(t.Key, "y"), sg(t.Dim, " yolo   "), sg(t.Key, "esc"), sg(t.Dim, " cancel")}
	return append(out, fitLine(keys, w))
}

// pacingRows say where the route's plan window is heading and what that
// did to the score: the effect on one row and the projection under it,
// on as many rows of room cells as it needs, so the narrow box never
// cuts it.
func (t Theme) pacingRows(c Card, r engine.Route, row func(string, ...seg) line, room int) []line {
	text := engine.PaceText(r.Pacing, c.now(), c.loc())
	if text == "" {
		return nil
	}
	// The box is narrow: the projection is at the rate so far, which the
	// row's label already says, so drop the words that repeat it.
	text = strings.Replace(text, " at this rate", "", 1)
	text = strings.Replace(text, ", before it resets", ", resets", 1)
	var effect seg
	switch {
	case r.PacingAdjustment != nil:
		effect = sg(t.Plain, fmt.Sprintf("%+.1f to the score", *r.PacingAdjustment))
	case r.Pacing.Adjustment != 0:
		effect = sg(t.Dim, "not applied (route.pacing is off)")
	default:
		effect = sg(t.Dim, "no change to the score")
	}
	out := []line{row("pacing", effect, sg(t.Dim, "   at the rate so far"))}
	for _, l := range wrapAll(text, max(room, 8)) {
		out = append(out, row("", sg(t.Dim, l)))
	}
	return out
}

func projectText(r engine.Route) string {
	var parts []string
	if r.ProjectRating != nil {
		parts = append(parts, r.ProjectRating.Text())
	}
	if r.ProjectPick != "" {
		parts = append(parts, r.ProjectPick)
	}
	return strings.Join(strings.Fields(CleanOutput(strings.Join(parts, " · "))), " ")
}

func alertText(a []any) string {
	var parts []string
	for _, x := range a {
		switch v := x.(type) {
		case string:
			parts = append(parts, v)
		default:
			if b, err := json.Marshal(v); err == nil {
				parts = append(parts, string(b))
			}
		}
	}
	return strings.Join(parts, " · ")
}

// ErrorLines is the launch error dialog: red border, what failed, and the
// next-best route on a key.
func (t Theme) ErrorLines(c Card, width int, reason string, next int) []line {
	w := boxW(width)
	r := c.Route(c.Sel)
	out := []line{t.promptLine(c.Prompt, width), t.top("Can't launch "+routeName(r)+" / "+r.Model, w, t.Bad)}
	for _, l := range wrap(reason, w-8) {
		out = append(out, t.boxLine(w, t.Bad, line{sg(t.Plain, "  "+l)}))
	}
	out = append(out, t.boxLine(w, t.Bad, nil))
	out = append(out, t.boxLine(w, t.Bad, line{sg(t.Dim, "  AFK never copies or forwards a plan login.")}))
	out = append(out, t.bottom(w, t.Bad))
	keys := line{sg(t.Key, " r"), sg(t.Dim, " retry  ")}
	if next >= 0 {
		n := c.Route(next)
		keys = append(keys, sg(t.Key, "↵"), sg(t.Dim, " use next best ("+routeName(n)+" / "+n.Model+")  "))
	}
	keys = append(keys, sg(t.Key, "esc"), sg(t.Dim, " cancel"))
	return append(out, fitLine(keys, max(width, 1)))
}

// LaunchLine is the receipt line printed when the CLI starts:
// ▸ CL claude · claude-fable-5-2 · high · here    run r-7f3c
func (t Theme) LaunchLine(r engine.Route, where, id string, yolo bool, width int) line {
	l := line{sg(t.Accent, "▸ "), t.logo(r), sg(t.Bold, " "+routeName(r)), sg(t.Dim, " · "+r.Model+" · "+effortText(r.Effort)+" · "+where)}
	if yolo {
		l = append(l, sg(t.Plain, "  "), t.yoloTag())
	}
	tail := "run " + id
	gap := 70 - l.width() - lenCells(tail)
	if gap < 2 {
		gap = 2
	}
	l = append(l, sg(t.Dim, strings.Repeat(" ", gap)+tail))
	if width > 0 {
		l = fitLine(l, width)
	}
	return l
}

// SessionRule is printed just before the CLI takes the terminal.
func (t Theme) SessionRule(r engine.Route) line {
	label := " " + routeName(r) + " session "
	right := 45 - lenCells(label) // the rule is 77 cells wide
	return line{sg(t.Dim, "  "+strings.Repeat("─", 27)+" "), t.logo(r), sg(t.Dim, label+strings.Repeat("─", max(right, 3)))}
}

// EndRule closes the session in scrollback.
func (t Theme) EndRule() line { return line{sg(t.Dim, "  "+strings.Repeat("─", 74))} }

// gpuNote says what the GPU did to the route: local models passed over
// for it, or a local route run on a busy GPU ("" for neither).
func gpuNote(r engine.Route) string {
	var n string
	if r.LocalBusy != "" {
		n = "nothing else could take it, so it runs here though " + r.LocalBusy
	}
	if r.LocalPassedOver != "" {
		if n != "" {
			n += "; "
		}
		n += "local models passed over: " + r.LocalPassedOver
	}
	return n
}
