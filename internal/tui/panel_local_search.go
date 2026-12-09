package tui

import (
	"fmt"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
)

// A Hugging Face search, open over the Local tab's Models view (s): GGUF
// repos for some words, or one repo's quantizations and how each fits.

type searchView struct {
	query   string
	r       *localsearch.Report
	sel     int
	loading bool
	// words is the word search a repo was opened from, so esc goes back
	// to it; prev what showed before this search, back on a failure.
	words, prev *searchView
}

type searchMsg struct {
	panel, gen int
	query      string
	r          *localsearch.Report
	err        error
}

func (searchMsg) panelResult() {}

func (s *searchView) rows() int {
	switch {
	case s == nil || s.r == nil:
		return 0
	case s.r.Repo != nil:
		return len(s.r.Repo.Quants)
	}
	return len(s.r.Repos)
}

// searchAsk opens the search input.
func (p *Panel) searchAsk() tea.Cmd {
	p.ask = &panelAsk{tab: TabLocal, label: "Search Hugging Face", verb: "search",
		hint: "Words to find GGUF models, or a repo (owner/name) to see how each of its quantizations fits here.",
		done: func(q string) tea.Cmd { return p.searchRun(q, nil) }}
	return nil
}

func (p *Panel) searchRun(q string, from *searchView) tea.Cmd {
	src, ctx, id := p.src, p.ctx, p.id
	if src == nil {
		return nil
	}
	p.searchGen++
	gen := p.searchGen
	p.search = &searchView{query: q, loading: true, words: from, prev: p.search}
	return func() tea.Msg {
		r, err := src.LocalSearch(ctx, q)
		return searchMsg{panel: id, gen: gen, query: q, r: r, err: err}
	}
}

func (p *Panel) searchDone(msg searchMsg) {
	if msg.panel != p.id || msg.gen != p.searchGen || p.search == nil {
		return
	}
	if msg.err != nil {
		p.notice = "search: " + msg.err.Error()
		p.search = p.search.prev // back to what showed before
		if p.search != nil && p.search.loading {
			// It was itself still loading, and its answer is now
			// stale: back to the recipes.
			p.search = nil
		}
		if p.search != nil {
			p.search.prev = nil
		}
		return
	}
	p.search.loading, p.search.r, p.search.prev = false, msg.r, nil
}

func (p *Panel) searchKey(k string) tea.Cmd {
	s := p.search
	switch k {
	case "esc":
		p.search = s.words
		if p.search != nil {
			p.search.prev = nil
		}
		p.searchGen++ // a search still running is dropped
		return nil
	case "s":
		return p.searchAsk()
	case "up", "k":
		if s.sel > 0 {
			s.sel--
		}
	case "down", "j":
		if s.sel < s.rows()-1 {
			s.sel++
		}
	case "enter":
		if s.r != nil && s.r.Repo == nil && s.sel < len(s.r.Repos) {
			return p.searchRun(s.r.Repos[s.sel].ID, s)
		}
	case "r":
		if !s.loading {
			return p.searchRun(s.query, s.words)
		}
	case "q", "ctrl+c":
		p.quit = true
	}
	return nil
}

func (p *Panel) searchLines(w int) ([]line, line) {
	t := p.theme
	s := p.search
	out := []line{t.subtabs(localViews, localModelsView), nil}
	keys := line{sg(t.Key, "↑↓"), sg(t.Dim, " move  "), sg(t.Key, "s"), sg(t.Dim, " search again  "), sg(t.Key, "esc"), sg(t.Dim, " close  ")}
	if s.loading {
		what := "Searching Hugging Face for “" + s.query + "”…"
		if localsearch.LooksLikeRepo(s.query) {
			what = "Reading " + s.query + " on Hugging Face: its files, and one model's header…"
		}
		return append(out, line{sg(t.Dim, " "+what)}), keys
	}
	if s.r.Repo != nil {
		return p.searchRepoLines(out, *s.r.Repo, w), keys
	}
	out = append(out, line{sg(t.Dim, " GGUF repos on Hugging Face for “"+s.query+"”, most downloaded first")}, nil)
	if len(s.r.Repos) == 0 {
		return append(out, line{sg(t.Plain, " Nothing found.")}), keys
	}
	nameW := 20
	for _, r := range s.r.Repos {
		nameW = max(nameW, min(ansiWidth(r.ID)+2, 56))
	}
	nameW = max(min(nameW, w-4-24), 12)
	for i, r := range s.r.Repos {
		tail := ""
		if r.Gated {
			tail = "gated"
		}
		row := line{sg(t.Plain, " "+col(r.ID, nameW)+" "), sg(t.Plain, col(downloadsText(r.Downloads)+" ↓", 10)), sg(t.Dim, col(strconv.FormatInt(r.Likes, 10)+" ♥", 8)), sg(t.Warn, tail)}
		out = append(out, p.hiRow(row, i == p.search.sel, w))
	}
	out = append(out, nil)
	for _, l := range wrap("↵ on a repo reads its files and one model's header (not the weights) and shows how each quantization fits here.", max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	keys = append(line{sg(t.Key, "↵"), sg(t.Dim, " open  ")}, keys...)
	return out, keys
}

func (p *Panel) searchRepoLines(out []line, r localsearch.RepoReport, w int) []line {
	t := p.theme
	s := r.Shape
	title := r.ID
	if s.Name != "" {
		title = s.Name + " · " + r.ID
	}
	out = append(out, line{sg(t.Accent, " "+title)})
	var shape []string
	if s.Arch != "" {
		shape = append(shape, s.Arch)
	}
	if s.Experts > 0 {
		shape = append(shape, fmt.Sprintf("%d experts, %d per token", s.Experts, s.ExpertsUsed))
	}
	if s.Layers > 0 {
		shape = append(shape, fmt.Sprintf("%d layers", s.Layers))
	}
	if s.TrainCtx > 0 {
		shape = append(shape, "trained for "+ctxShort(s.TrainCtx))
	}
	if s.KVKnown {
		shape = append(shape, hw.Bytes(s.KVPerToken*1024)+" KV per 1K tokens")
	}
	switch {
	case s.Tools:
		shape = append(shape, "handles tools")
	case s.HasTemplate:
		shape = append(shape, "template has no tools")
	default:
		shape = append(shape, "no chat template")
	}
	for _, l := range wrap(joinDot(shape), max(w-4, 20)) {
		out = append(out, line{sg(t.Dim, " "+l)})
	}
	out = append(out, nil)
	for i, q := range r.Quants {
		f := q.Fit
		st := "ok"
		switch f.Level {
		case localmodels.ExpertsCPU, localmodels.CPUOffload, localmodels.Busy:
			st = "partly"
		case localmodels.TooBig, localmodels.Unknown:
			st = "bad"
		}
		fit := localmodels.LevelText(f.Level)
		switch {
		case f.Level == localmodels.Busy:
			if f.NowCtx > 0 {
				fit += " · now ≤" + ctxShort(f.NowCtx)
			}
		case f.Level != localmodels.OnGPU && f.MaxCtx >= 4096 && f.MaxCtx < f.Ctx:
			fit += " · GPU ≤" + ctxShort(f.MaxCtx)
		}
		tail := ""
		if f.Agent {
			tail = "agents"
		}
		need := "-"
		if f.Need > 0 {
			need = "needs " + hw.Bytes(f.Need)
		}
		row := line{sg(t.Plain, " "), t.dot(st), sg(t.Plain, " "+col(q.Name, 14)+" "), sg(t.Plain, col(hw.Bytes(q.Bytes), 10)), sg(t.Plain, col(need, 16)), sg(t.Plain, col(fit, 26)), sg(t.Dim, tail)}
		if i == p.search.sel {
			out = append(out, append(p.hiRow(row, i == p.search.sel, w), scrollAnchor()))
			var d []string
			d = append(d, f.Text)
			if q.Pull != "" {
				d = append(d, "afk local pull "+q.Pull+" downloads it into llama.cpp and loads it once to measure the fit")
			} else {
				d = append(d, "afk local pull can't pick this file by repo:QUANT (its name has no quantization, another file shares it, or this report is on another revision)")
			}
			d = append(d, f.Notes...)
			for k, text := range d {
				// wrapAll keeps a long pull name whole.
				ls := wrapAll(text, max(w-8, 20))
				for j, l := range ls {
					ln := line{sg(t.Dim, "    "+l)}
					if k == len(d)-1 && j == len(ls)-1 {
						ln = append(ln, scrollAnchor())
					}
					out = append(out, ln)
				}
			}
		} else {
			out = append(out, p.hiRow(row, i == p.search.sel, w))
		}
	}
	if len(r.Quants) > 0 {
		f := r.Quants[0].Fit
		out = append(out, nil)
		unread := ""
		if f.GPUUnread {
			unread = "; a GPU whose use AFK can't read is counted as idle"
		}
		ram := hw.Bytes(f.RAMFree)
		if f.FreeUnread {
			ram = "an unread amount"
		}
		against := fmt.Sprintf("%s free on the GPUs and %s of system memory (less reserves%s)", hw.Bytes(f.GPUFree), ram, unread)
		if f.Unified {
			free := hw.Bytes(f.GPUFree) + " free"
			if f.FreeUnread {
				free = "an unread amount"
			}
			against = fmt.Sprintf("%s of the memory the GPU shares with the machine (less a %s reserve%s)", free, hw.Bytes(f.Reserve), unread)
			if f.RAMFree > 0 {
				against += fmt.Sprintf(", and %s past the GPU's limit for the CPU", hw.Bytes(f.RAMFree))
			}
			if f.Capacity > 0 {
				against += fmt.Sprintf("; with nothing else running that would be %s", hw.Bytes(f.Capacity))
			}
		}
		for _, l := range wrap(fmt.Sprintf("AFK's estimate at %s of context, from %s's header: weights, KV cache and about 600 MB for llama.cpp, against %s. A load measures the real figure.",
			ctxShort(r.CheckCtx), r.HeaderFrom, against), max(w-4, 20)) {
			out = append(out, line{sg(t.Dim, " "+l)})
		}
	}
	for _, n := range r.Notes {
		out = append(out, t.wrapField("note", n, w-2)...)
	}
	return out
}

func joinDot(xs []string) string {
	s := ""
	for i, x := range xs {
		if i > 0 {
			s += " · "
		}
		s += x
	}
	return s
}

func downloadsText(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case n >= 10_000:
		return strconv.FormatInt(n/1000, 10) + "K"
	}
	return strconv.FormatInt(n, 10)
}
