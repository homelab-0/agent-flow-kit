package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
)

// The Local tab's Models view: which models the Local AI registry's
// catalog says can run on this machine, each recipe checked against what
// was read from it.

const (
	localMachineView = iota
	localModelsView
	localEnginesView
)

var localViews = []string{"This machine", "Models", "Engines"}

// LocalView is the Local tab: the machine as read, and the models.
type LocalView struct {
	Machine *hw.Machine
	Models  LocalModels
	Engines []LocalEngineRow
}

// LocalModels is the catalog checked against the machine.
type LocalModels struct {
	Report *localmodels.Report
	// NoCatalog is a machine with no catalog downloaded yet; Err a
	// catalog that couldn't be read.
	NoCatalog bool
	Err       string
}

// catalogDoneMsg is a catalog download that finished.
type catalogDoneMsg struct {
	panel int
	text  string
	err   error
}

// modelRow is one recipe in the list, under its GPU.
type modelRow struct {
	group int
	fit   localmodels.Fit
}

func (m *LocalModels) rows() []modelRow {
	if m == nil || m.Report == nil {
		return nil
	}
	var out []modelRow
	for gi, g := range m.Report.Groups {
		for _, f := range g.Fits {
			out = append(out, modelRow{gi, f})
		}
	}
	return out
}

func (p *Panel) localKey(k string) tea.Cmd {
	switch p.viewOf(TabLocal) {
	case localModelsView:
		switch k {
		case "u":
			return p.catalogUpdate()
		case "s":
			return p.searchAsk()
		}
		if k == "b" {
			rows := p.data.models.rows()
			if len(rows) == 0 {
				return nil
			}
			// afk local bench says when the recipe isn't running.
			return p.run("local", "bench", rows[min(p.sel[TabLocal], len(rows)-1)].fit.Key)
		}
	case localEnginesView:
		return p.enginesKey(k)
	}
	return nil
}

func (p *Panel) catalogUpdate() tea.Cmd {
	src, ctx, id := p.src, p.ctx, p.id
	if src == nil {
		return nil
	}
	p.notice = "Downloading the model catalog…"
	return func() tea.Msg {
		text, err := src.LocalCatalogUpdate(ctx)
		return catalogDoneMsg{panel: id, text: text, err: err}
	}
}

func fitDot(t Theme, status string) seg {
	switch status {
	case localmodels.Fits:
		return t.dot("ok")
	case localmodels.Busy, localmodels.NeedsSetup:
		return t.dot("partly")
	}
	return t.dot("bad")
}

func fitStatusText(s string) string {
	switch s {
	case localmodels.Fits:
		return "fits"
	case localmodels.Busy:
		return "GPU busy"
	case localmodels.NeedsSetup:
		return "needs setup"
	}
	return "doesn't fit"
}

func ctxShort(n int) string { return localmodels.CtxLabel(n) }

func (p *Panel) modelsLines(w int) ([]line, line) {
	t := p.theme
	out := []line{t.subtabs(localViews, localModelsView), nil}
	keys := line{sg(t.Key, "↑↓"), sg(t.Dim, " move  "), sg(t.Key, "b"), sg(t.Dim, " bench  "), sg(t.Key, "u"), sg(t.Dim, " update catalog  "), sg(t.Key, "s"), sg(t.Dim, " search Hugging Face  ")}
	m := p.data.models
	switch {
	case m == nil:
		return append(out, line{sg(t.Dim, " loading…")}), keys
	case m.NoCatalog:
		out = append(out,
			line{sg(t.Plain, " No model catalog on this machine yet.")},
			nil,
			line{sg(t.Plain, " Press "), sg(t.Key, "u"), sg(t.Plain, " to download the Local AI registry's catalog (about 1.5 MB).")})
		for _, l := range wrap("Each recipe in it is a model, engine and settings run on one GPU card, with the run behind it: the registry's own checks, an older run, or its publisher's report. AFK checks each one for this machine's GPU against what it read here.", max(w-4, 20)) {
			out = append(out, line{sg(t.Dim, "  "+l)})
		}
		return out, line{sg(t.Key, "u"), sg(t.Dim, " download catalog  "), sg(t.Key, "s"), sg(t.Dim, " search Hugging Face  ")}
	case m.Err != "":
		out = append(out, line{sg(t.Warn, " ! "+m.Err)}, nil, line{sg(t.Dim, " u downloads it again")})
		return out, keys
	}
	r := m.Report
	cat := "Local AI registry catalog"
	if !r.Catalog.FetchedAt.IsZero() {
		cat += " · downloaded " + r.Catalog.FetchedAt.Local().Format("2006-01-02 15:04")
	}
	out = append(out, line{sg(t.Dim, " "+cat)}, nil)
	rows := m.rows()
	sel := min(p.sel[TabLocal], len(rows)-1)
	// The name column gives way first on a narrow terminal, so the
	// status always shows.
	nameW := 14
	for _, row := range rows {
		nameW = max(nameW, min(ansiWidth(row.fit.ModelName)+4, 32))
	}
	nameW = max(min(nameW, w-4-13-6-10-3), 10)
	i := 0
	for gi, g := range r.Groups {
		name := g.GPU
		if g.Count > 1 {
			name = fmt.Sprintf("%d × %s", g.Count, g.GPU)
		}
		head := t.groupHead(name, len(g.Fits))
		switch {
		case g.Card != "" && g.ByMemory:
			head = append(head, sg(t.Warn, "  taken for the registry's "+g.CardName+" by its memory"))
		case g.Card != "":
			head = append(head, sg(t.Dim, "  the registry's "+g.CardName))
		case len(g.Near) > 0:
			head = append(head, sg(t.Warn, "  not in the registry: AFK's estimate"))
		default:
			head = append(head, sg(t.Dim, "  not in the registry"))
		}
		out = append(out, head)
		if g.Why != "" {
			for _, l := range wrap(g.Why, max(w-4, 20)) {
				out = append(out, line{sg(t.Dim, "   "+l)})
			}
		}
		for _, f := range g.Fits {
			label := f.ModelName
			if f.Pick {
				label += " ★"
			}
			if f.Cards > 1 {
				label += fmt.Sprintf(" ×%d", f.Cards)
			}
			speed := "-"
			if f.TPS > 0 {
				speed = fmt.Sprintf("%.0f tok/s", f.TPS)
			}
			st := fitStatusText(f.Status)
			if f.Status == localmodels.Fits && len(f.Unchecked) > 0 {
				st += "?"
			}
			tail := basisShort(f.Basis) + " · " + f.Engine
			if f.Agent {
				tail += " · agents"
			}
			if f.Measured {
				tail += " · speed measured here"
			}
			// Whose model it is, where AFK knows the family.
			fam, ok := t.familyLogo(f.ModelName)
			if !ok {
				fam = sg(t.Plain, "  ")
			}
			row := line{sg(t.Plain, " "), fitDot(t, f.Status), sg(t.Plain, " "), fam, sg(t.Plain, " "+col(label, nameW-1)+" "), sg(t.Plain, col(st, 13)),
				sg(t.Plain, col(ctxShort(f.Ctx), 6)), sg(t.Plain, col(speed, 10)), sg(t.Dim, tail)}
			if i == sel {
				// The selected recipe opens in place, under its row, and
				// the window keeps all of it in view.
				out = append(out, append(p.selRow(row, i, w), scrollAnchor()))
				d := p.fitDetail(g, f, w-4)
				for k, l := range d {
					l = append(line{sg(t.Plain, "    ")}, l...)
					if k == len(d)-1 {
						l = append(l, scrollAnchor())
					}
					out = append(out, l)
				}
			} else {
				out = append(out, p.selRow(row, i, w))
			}
			i++
		}
		if gi < len(r.Groups)-1 {
			out = append(out, nil)
		}
	}
	for _, n := range r.Notes {
		out = append(out, nil)
		out = append(out, t.wrapField("note", n, w-2)...)
	}
	if len(rows) == 0 {
		return out, keys
	}
	out = append(out, nil)
	legend := "fits? fits, with a check AFK couldn't make here · speed from the run its basis names, unless measured here · agents: tool calls checked and " + ctxShort(r.TargetCtx) + " or more of context"
	if r.AnyPick() {
		legend = "★ the registry's pick · " + legend
	}
	for _, l := range wrap(legend, max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	return out, keys
}

func basisShort(b string) string {
	switch b {
	case localmodels.Tested:
		return "tested"
	case localmodels.Sibling:
		return "tested on a sibling"
	case localmodels.Reported:
		return "reported"
	case localmodels.LoadChat:
		return "older run"
	case localmodels.Estimate:
		return "estimate"
	}
	return b
}

// fitDetail is one recipe in full: what it rests on and every check,
// the checks first so they are in view.
func (p *Panel) fitDetail(g localmodels.Group, f localmodels.Fit, w int) []line {
	t := p.theme
	var out []line
	out = append(out, t.wrapField("basis", f.BasisText, w)...)
	for i, c := range f.Checks {
		label := ""
		if i == 0 {
			label = "checks"
		}
		st := map[string]string{"ok": "ok", "warn": "partly", "busy": "partly", "setup": "partly", "fail": "bad"}[c.State]
		text := c.Name + ": " + c.Text
		if c.State == "unknown" {
			text = c.Name + " (not checked): " + c.Text
		}
		lw := max(10, len(label)+1) + 2
		for j, l := range wrap(text, max(w-lw, 10)) {
			if j == 0 {
				out = append(out, t.field(label, t.dot(st), sg(t.Plain, " "+l)))
			} else {
				out = append(out, line{sg(t.Plain, strings.Repeat(" ", lw)+l)})
			}
		}
	}
	if f.GoodFor != "" {
		out = append(out, t.wrapField("good for", f.GoodFor, w)...)
	}
	runs := "in a container"
	if f.Runs == "host" {
		runs = "as a program on this machine"
	}
	out = append(out, t.field("engine", sg(t.Plain, f.Engine+", "+runs)))
	weights := f.Weights
	if f.Format != "" {
		weights += " · " + f.Format
	}
	if f.SizeGB > 0 {
		weights += fmt.Sprintf(" · %.1f GB", f.SizeGB)
	}
	out = append(out, t.wrapField("weights", weights, w)...)
	out = append(out, t.field("context", sg(t.Plain, fmt.Sprintf("%s, %d at once", ctxShort(f.Ctx), max(f.Seqs, 1)))))
	if f.TPS > 0 {
		sp := fmt.Sprintf("%.0f tok/s decode", f.TPS)
		if f.SpeedFrom != "" {
			sp += ", " + f.SpeedFrom
		}
		out = append(out, t.wrapField("speed", sp, w)...)
	}
	out = append(out, t.wrapField("recipe", f.Key, w)...)
	_ = g
	return out
}

func ansiWidth(s string) int { return ansi.StringWidth(s) }
