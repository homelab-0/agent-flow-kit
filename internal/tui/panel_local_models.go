package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsources"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// The Local tab's Models view: one list of the models this machine can
// run, from every source that is on. The models the engines here hold,
// Hugging Face's list of GGUF repos, and the recipes of each catalog,
// checked against what was read from the machine.

const (
	localMachineView = iota
	localModelsView
	localEnginesView
	localSourcesView
)

var localViews = []string{"This machine", "Models", "Engines", "Sources"}

// LocalView is the Local tab: the machine as read, and the models.
type LocalView struct {
	Machine *hw.Machine
	Models  LocalModels
	Engines []LocalEngineRow
}

// LocalModels is what the model sources list for this machine.
type LocalModels struct {
	View *localsources.View
	// Err is why the sources couldn't be read (a broken config).
	Err string
	// Token says where the Hugging Face token comes from, in words.
	Token string
}

// catalogDoneMsg is a read of the sources that finished.
type catalogDoneMsg struct {
	panel int
	text  string
	err   error
}

// The kinds of row in the list.
const (
	rowInstalled = iota
	rowRepo
	rowPick
	rowFit
)

// modelRow is one row of the list: a model an engine holds, a Hugging
// Face repo, or a catalog's recipe under its GPU.
type modelRow struct {
	kind   int
	engine localsources.InstalledEngine
	model  localsources.InstalledModel
	repo   localstore.HFRepo
	pick   localsources.LMSModel
	cat    int
	group  int
	fit    localmodels.Fit
}

func (m *LocalModels) rows() []modelRow {
	if m == nil || m.View == nil {
		return nil
	}
	var out []modelRow
	if iv := m.View.Installed; iv != nil {
		for _, e := range iv.Engines {
			for _, x := range e.Models {
				out = append(out, modelRow{kind: rowInstalled, engine: e, model: x})
			}
		}
	}
	if hv := m.View.HuggingFace; hv != nil {
		for _, r := range hv.Repos {
			out = append(out, modelRow{kind: rowRepo, repo: r})
		}
	}
	if lv := m.View.LMStudio; lv != nil {
		for _, x := range lv.Models {
			out = append(out, modelRow{kind: rowPick, pick: x})
		}
	}
	for ci, c := range m.View.Catalogs {
		if c.Report == nil {
			continue
		}
		for gi, g := range c.Report.Groups {
			for _, f := range g.Fits {
				out = append(out, modelRow{kind: rowFit, cat: ci, group: gi, fit: f})
			}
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
			// Only once the sources are read and Hugging Face is on.
			v := p.data.models
			if v == nil || v.View == nil {
				p.notice = "The sources aren't read yet; r reads them again"
				return nil
			}
			if v.View.HuggingFace == nil {
				p.notice = "The Hugging Face source is off; the Sources view turns it on"
				return nil
			}
			return p.searchAsk()
		}
		rows := p.data.models.rows()
		if len(rows) == 0 {
			return nil
		}
		row := rows[min(p.sel[TabLocal], len(rows)-1)]
		switch {
		case k == "b" && row.kind == rowFit && row.fit.ShadowedBy != "":
			// afk local bench would time the other catalog's recipe.
			p.notice = row.fit.ShadowedBy + " has a recipe with this key too, and that one is what afk local run and bench use; this one can't be timed"
		case k == "b" && row.kind == rowFit:
			// afk local bench says when the recipe isn't running.
			return p.run("local", "bench", row.fit.Key)
		case k == "b" && row.kind == rowInstalled && row.engine.Name != "ollama" && row.engine.Name != "llama.cpp" && row.engine.Name != "lmstudio":
			// afk local bench refuses engines AFK only routes to.
			p.notice = row.engine.Display + " loads its own models: AFK routes to them and doesn't time them"
		case k == "b" && row.kind == rowInstalled:
			return p.run("local", "bench", row.model.Name, "--engine", row.engine.Name)
		case (k == "b" || k == "enter") && row.kind == rowPick:
			p.notice = "afk local pull lmstudio:" + row.pick.Key + " downloads it with LM Studio, which picks the size for this machine; b then times it"
		case k == "b":
			p.notice = "↵ shows how " + row.repo.ID + " fits here; afk local pull downloads a model, and then b times it"
		case k == "enter" && row.kind == rowRepo:
			return p.searchRun(row.repo.ID, nil)
		}
	case localEnginesView:
		return p.enginesKey(k)
	case localSourcesView:
		return p.sourcesKey(k)
	}
	return nil
}

func (p *Panel) catalogUpdate() tea.Cmd {
	src, ctx, id := p.src, p.ctx, p.id
	if src == nil {
		return nil
	}
	p.notice = "Reading the model sources…"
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
	// Short labels: the line has to fit 80 columns with the panel's own
	// keys after it. Searching and checking a repo need Hugging Face on.
	// ↵ and b are named only on a row they do something on.
	m := p.data.models
	keys := line{sg(t.Key, "↑↓"), sg(t.Dim, " move  ")}
	if rows := m.rows(); len(rows) > 0 {
		switch row := rows[min(p.sel[TabLocal], len(rows)-1)]; row.kind {
		case rowRepo:
			keys = append(keys, sg(t.Key, "↵"), sg(t.Dim, " check repo  "))
		case rowPick:
			keys = append(keys, sg(t.Key, "↵"), sg(t.Dim, " how to get it  "))
		case rowFit:
			if row.fit.ShadowedBy == "" {
				keys = append(keys, sg(t.Key, "b"), sg(t.Dim, " bench  "))
			}
		case rowInstalled:
			if n := row.engine.Name; n == "ollama" || n == "llama.cpp" || n == "lmstudio" {
				keys = append(keys, sg(t.Key, "b"), sg(t.Dim, " bench  "))
			}
		}
	}
	keys = append(keys, sg(t.Key, "u"), sg(t.Dim, " reread sources  "))
	if m != nil && m.View != nil && m.View.HuggingFace != nil {
		keys = append(keys, sg(t.Key, "s"), sg(t.Dim, " search  "))
	}
	switch {
	case m == nil:
		return append(out, line{sg(t.Dim, " loading…")}), keys
	case m.Err != "":
		for _, l := range wrap(m.Err, max(w-4, 20)) {
			out = append(out, line{sg(t.Warn, " "+l)})
		}
		return out, keys
	}
	v := m.View
	rows := m.rows()
	sel := min(p.sel[TabLocal], len(rows)-1)
	// The name column gives way first on a narrow terminal, so the
	// status always shows.
	nameW := 14
	for _, row := range rows {
		if row.kind == rowFit {
			nameW = max(nameW, min(ansiWidth(row.fit.ModelName)+4, 32))
		}
	}
	nameW = max(min(nameW, w-4-13-6-10-3), 10)
	i := 0
	section := func() {
		if len(out) > 2 {
			out = append(out, nil)
		}
	}
	if iv := v.Installed; iv != nil {
		section()
		out = append(out, line{sg(t.Bold, " On this machine"), sg(t.Dim, "  what your engines hold")})
		if len(iv.Engines) == 0 {
			out = append(out, line{sg(t.Dim, "   No engine is installed yet. The Engines view installs one.")})
		}
		mw := 12
		for _, e := range iv.Engines {
			for _, x := range e.Models {
				mw = max(mw, min(ansiWidth(x.Name)+2, 44))
			}
		}
		mw = max(min(mw, w-8-14), 10)
		for _, e := range iv.Engines {
			switch {
			case e.Note != "":
				out = append(out, line{sg(t.Plain, "   "), t.engineLogo(strings.ReplaceAll(e.Name, ".", "")), sg(t.Dim, " "+e.Display+": "+e.Note)})
			case len(e.Models) == 0:
				out = append(out, line{sg(t.Plain, "   "), t.engineLogo(strings.ReplaceAll(e.Name, ".", "")), sg(t.Dim, " "+e.Display+": no models yet")})
			}
			for _, x := range e.Models {
				dot, st := t.dot("idle"), "not loaded by AFK yet"
				// AFK loads and times models in these engines only; it
				// routes to the models of any other.
				loads := e.Name == "ollama" || e.Name == "llama.cpp" || e.Name == "lmstudio"
				switch {
				case !loads && x.Check == "":
					st = "held by " + e.Display
				case strings.HasPrefix(x.Check, "didn't load"):
					dot, st = t.dot("bad"), "didn't load"
				case x.Check != "":
					dot, st = t.dot("ok"), "loaded here "+x.CheckedAt.Local().Format("2006-01-02")
				}
				if x.Status != "" {
					st += " · " + x.Status
				}
				row := line{sg(t.Plain, " "), dot, sg(t.Plain, " "), t.engineLogo(strings.ReplaceAll(e.Name, ".", "")), sg(t.Plain, " "+col(x.Name, mw)+" "), sg(t.Dim, e.Display+" · "+st)}
				if i == sel {
					out = append(out, append(p.selRow(row, i, w), scrollAnchor()))
					var d []line
					if x.Check != "" {
						d = append(d, t.wrapField("load", x.Check, w-4)...)
					} else if !loads {
						d = append(d, t.wrapField("load", e.Display+" loads its own models: AFK routes to them and doesn't load or time them", w-4)...)
					} else {
						d = append(d, t.wrapField("load", "AFK hasn't loaded it: afk local load "+x.Name+" --engine "+e.Name+" loads it once and measures what it takes", w-4)...)
					}
					if x.LoadTime != "" {
						d = append(d, t.wrapField("load time", x.LoadTime, w-4)...)
					}
					if x.Speed != "" {
						d = append(d, t.wrapField("speed", x.Speed, w-4)...)
					}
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
		}
	}
	if hv := v.HuggingFace; hv != nil {
		section()
		sub := ""
		switch hv.Sort {
		case localstore.SortTrending:
			sub = "trending GGUF repos"
		case localstore.SortDownloads:
			sub = "most downloaded GGUF repos"
		}
		if !hv.FetchedAt.IsZero() {
			sub += " · read " + hv.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		head := line{sg(t.Bold, " Hugging Face"), sg(t.Dim, "  "+sub)}
		if hv.Stale {
			head = append(head, sg(t.Warn, " · u reads it again"))
		}
		out = append(out, head)
		if hv.Error != "" {
			for _, l := range wrap(hv.Error, max(w-6, 20)) {
				out = append(out, line{sg(t.Warn, "   "+l)})
			}
		}
		if hv.NotRead && hv.Error == "" {
			out = append(out, line{sg(t.Plain, "   Press "), sg(t.Key, "u"), sg(t.Plain, " to read what is trending, or "), sg(t.Key, "s"), sg(t.Plain, " to search.")})
			for _, l := range wrap("AFK asks Hugging Face for a list of repos, and reads a model's header when you open one. It checks each against this machine itself and sends nothing about the machine.", max(w-6, 20)) {
				out = append(out, line{sg(t.Dim, "   "+l)})
			}
		}
		rw := 20
		for _, r := range hv.Repos {
			rw = max(rw, min(ansiWidth(r.ID)+2, 56))
		}
		rw = max(min(rw, w-4-30-3), 12)
		for _, r := range hv.Repos {
			tail := ""
			if r.Gated {
				tail = "gated"
			}
			// The family of the model the repo is named after.
			fam, ok := t.familyLogo(r.ID[strings.LastIndex(r.ID, "/")+1:])
			if !ok {
				fam = sg(t.Plain, "  ")
			}
			row := line{sg(t.Plain, "   "), fam, sg(t.Plain, " "+col(r.ID, rw)+" "), sg(t.Plain, col(downloadsText(r.Downloads)+" ↓", 10)), sg(t.Dim, col(strconv.FormatInt(r.Likes, 10)+" ♥", 8)), sg(t.Warn, tail)}
			out = append(out, p.selRow(row, i, w))
			i++
		}
	}
	if lv := v.LMStudio; lv != nil {
		section()
		sub := "its own figures"
		if !lv.FetchedAt.IsZero() {
			sub += " · read " + lv.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		head := line{sg(t.Bold, " LM Studio's picks"), sg(t.Dim, "  "+sub)}
		if lv.Stale {
			head = append(head, sg(t.Warn, " · u reads it again"))
		}
		out = append(out, head)
		if lv.Error != "" {
			for _, l := range wrap(lv.Error, max(w-6, 20)) {
				out = append(out, line{sg(t.Warn, "   "+l)})
			}
		}
		if lv.NotRead && lv.Error == "" {
			out = append(out, line{sg(t.Plain, "   Press "), sg(t.Key, "u"), sg(t.Plain, " to read the list.")})
			for _, l := range wrap("AFK asks lmstudio.ai for the list LM Studio's own app shows, and sends nothing about the machine. The list isn't a documented one, so it can change.", max(w-6, 20)) {
				out = append(out, line{sg(t.Dim, "   "+l)})
			}
		}
		kw := 20
		for _, x := range lv.Models {
			kw = max(kw, min(ansiWidth(x.Key)+2, 44))
		}
		kw = max(min(kw, w-4-12-12-3), 12)
		for _, x := range lv.Models {
			need, tone := "", t.Dim
			if x.MinMemory > 0 {
				need = fmt.Sprintf("from %.1f GiB", float64(x.MinMemory)/(1<<30))
			}
			if lv.TooBig(x) {
				tone = t.Warn
			}
			fam, ok := t.familyLogo(x.Key[strings.LastIndex(x.Key, "/")+1:])
			if !ok {
				fam = sg(t.Plain, "  ")
			}
			row := line{sg(t.Plain, "   "), fam, sg(t.Plain, " "+col(x.Key, kw)+" "), sg(t.Plain, col(strings.Join(x.Params, " "), 12)), sg(tone, need)}
			if i != sel {
				out = append(out, p.selRow(row, i, w))
				i++
				continue
			}
			out = append(out, append(p.selRow(row, i, w), scrollAnchor()))
			var d []line
			if x.Description != "" {
				d = append(d, t.wrapField("about", x.Description, w-4)...)
			}
			if x.MinMemory > 0 {
				txt := fmt.Sprintf("LM Studio says its smallest download takes at least %.1f GiB of memory", float64(x.MinMemory)/(1<<30))
				if lv.TooBig(x) {
					txt += fmt.Sprintf(", more than this machine has (%.1f GiB)", float64(lv.MemoryBytes)/(1<<30))
				}
				d = append(d, t.wrapField("needs", txt+". AFK hasn't measured it.", w-4)...)
			}
			var can []string
			if x.ToolUse {
				can = append(can, "tool use")
			}
			switch x.Vision {
			case "yes":
				can = append(can, "vision")
			case "some":
				can = append(can, "vision in some sizes")
			}
			if x.Reasoning {
				can = append(can, "reasoning")
			}
			if x.MaxContext > 0 {
				can = append(can, "context up to "+ctxShort(int(min(x.MaxContext, 1<<31-1))))
			}
			if len(x.Formats) > 0 {
				can = append(can, strings.Join(x.Formats, " and "))
			}
			if len(can) > 0 {
				d = append(d, t.wrapField("says", strings.Join(can, " · "), w-4)...)
			}
			get := "afk local pull lmstudio:" + x.Key
			if !lv.Installed {
				get += " (after LM Studio is installed: the Engines view installs it)"
			}
			d = append(d, t.wrapField("get", get, w-4)...)
			for k, l := range d {
				l = append(line{sg(t.Plain, "    ")}, l...)
				if k == len(d)-1 {
					l = append(l, scrollAnchor())
				}
				out = append(out, l)
			}
			i++
		}
	}
	anyPick, anyFit, target := false, false, 0
	for _, c := range v.Catalogs {
		section()
		word := "the catalog"
		if c.Source == localsources.Registry {
			word = "the registry"
		}
		head := line{sg(t.Bold, " "+c.Name)}
		switch {
		case c.NotDownloaded:
			out = append(out, head, line{sg(t.Plain, "   Not downloaded yet. Press "), sg(t.Key, "u"), sg(t.Plain, " to download it.")})
			if c.Source == localsources.Registry {
				for _, l := range wrap("Each recipe in it is a model, engine and settings run on one GPU card, with the run behind it: its own checks, an older run, or its publisher's report. AFK checks each one for this machine's GPU against what it read here.", max(w-6, 20)) {
					out = append(out, line{sg(t.Dim, "   "+l)})
				}
			}
			continue
		case c.Error != "":
			out = append(out, head)
			for _, l := range wrap(c.Error, max(w-6, 20)) {
				out = append(out, line{sg(t.Warn, "   "+l)})
			}
			continue
		}
		r := c.Report
		sub := "catalog of tested recipes"
		if !r.Catalog.FetchedAt.IsZero() {
			sub += " · downloaded " + r.Catalog.FetchedAt.Local().Format("2006-01-02 15:04")
		}
		out = append(out, append(head, sg(t.Dim, "  "+sub)))
		anyPick, target = anyPick || r.AnyPick(), r.TargetCtx
		for _, g := range r.Groups {
			name := g.GPU
			if g.Count > 1 {
				name = fmt.Sprintf("%d × %s", g.Count, g.GPU)
			}
			head := t.groupHead(name, len(g.Fits))
			switch {
			case g.Card != "" && g.ByMemory:
				head = append(head, sg(t.Warn, "  taken for "+word+"'s "+g.CardName+" by its memory"))
			case g.Card != "":
				head = append(head, sg(t.Dim, "  "+word+"'s "+g.CardName))
			case len(g.Near) > 0:
				head = append(head, sg(t.Warn, "  not in "+word+": AFK's estimate"))
			default:
				head = append(head, sg(t.Dim, "  not in "+word))
			}
			out = append(out, head)
			if g.Why != "" {
				for _, l := range wrap(g.Why, max(w-4, 20)) {
					out = append(out, line{sg(t.Dim, "   "+l)})
				}
			}
			for _, f := range g.Fits {
				anyFit = true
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
				if f.ShadowedBy != "" {
					// The same key in an earlier catalog: that one runs.
					tail = "also in " + f.ShadowedBy + ", which runs · " + tail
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
		}
		for _, n := range r.Notes {
			out = append(out, t.wrapField("note", n, w-2)...)
		}
	}
	if len(out) == 2 {
		out = append(out, line{sg(t.Plain, " No model source is on.")}, nil,
			line{sg(t.Plain, " The "), sg(t.Key, "Sources"), sg(t.Plain, " view (press "), sg(t.Key, "]"), sg(t.Plain, " twice) turns them on: Hugging Face, the models your engines hold, and catalogs of tested recipes.")})
		return out, keys
	}
	if anyFit {
		out = append(out, nil)
		legend := "fits? fits, with a check AFK couldn't make here · speed from the run its basis names, unless measured here · agents: tool calls checked and " + ctxShort(target) + " or more of context"
		if anyPick {
			legend = "★ a catalog's pick for the card · " + legend
		}
		for _, l := range wrap(legend, max(w-4, 20)) {
			out = append(out, line{sg(t.Dim, " "+l)})
		}
	}
	if off := v.Off(); len(off) > 0 {
		names := make([]string, 0, len(off))
		for _, s := range off {
			names = append(names, s.Name)
		}
		out = append(out, nil, line{sg(t.Dim, " Off: "+strings.Join(names, ", ")+" · the Sources view turns a source on")})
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
