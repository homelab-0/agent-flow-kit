package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func (m *Model) openContinuation() tea.Cmd {
	if m.cin.Value() != "" || m.opt.Handoff != nil {
		m.notice = "Finish your draft or handoff first."
		return nil
	}
	cmd := m.openMemory()
	if cmd != nil {
		m.memory.continuing = true
	}
	return cmd
}

type continuationResult struct {
	generation uint64
	label      string
}

// Ask the same router used for a fresh turn about this exact draft.
// This cannot launch a CLI or pin the recommendation for submission.
func (m *Model) previewContinuation() tea.Cmd {
	p := &m.memory
	if !p.continuing || p.failed || p.view.Off || p.hint == "" {
		return nil
	}
	if m.conversation() != nil {
		p.route = "Conversation open · use /new for a fresh route preview."
		return nil
	}
	p.route = "Checking routes…"
	flags := m.opt.Flags
	if k := taskKinds[m.taskIdx]; k != "auto" {
		flags.Task = k
	}
	modeFor, pass := m.opt.ChatMode, m.opt.Pass
	canCheck := m.opt.Panel != nil
	gen, draft, be, parent := p.generation, p.view.Draft(), m.be, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, explainTimeout)
		defer cancel()
		ex, err := be.Explain(ctx, flags, draft)
		label := "Route unavailable."
		if canCheck {
			label += " Ctrl+G checks agents."
		}
		if err == nil && ex != nil && ex.Choice.Harness != "" {
			var info engine.ModeInfo
			if modeFor != nil {
				info = modeFor(ctx, ex.Choice.Harness, ex.Mode, pass)
			}
			label = continuationRoute(ex, info)
		}
		return continuationResult{gen, label}
	}
}

func continuationRoute(ex *engine.Explain, info engine.ModeInfo) string {
	r := ex.Choice
	cost := costText(r.CostClass)
	switch {
	case r.MeteredByYou || r.CostClass == "api-metered":
		cost = "pay-per-token"
	case r.ExtraUsage:
		cost = "extra usage"
	case r.IsLocal():
		cost = "local"
	}
	mode := info.Mode
	if mode == "" {
		mode = "permissions unknown"
	}
	parts := []string{"Preview", cost, RouteLabel(r)}
	if r.PoolHeadroomPct != nil && !r.ExtraUsage && !r.MeteredByYou {
		parts = append(parts, poolLeft(r))
	}
	if ex.Task != "" {
		parts = append(parts, ex.Task)
	}
	parts = append(parts, mode)
	if note := projectText(r); note != "" {
		parts = append(parts, note)
	}
	if info.Note != "" {
		parts = append(parts, info.Note)
	}
	return strings.Join(strings.Fields(CleanOutput(strings.Join(parts, " · "))), " ")
}

func (m *Model) draftMemory() {
	if !m.sameMemory() {
		return
	}
	p := &m.memory
	if m.cin.Value() != "" || m.opt.Handoff != nil {
		p.message = "Finish your draft or handoff first."
		return
	}
	if !p.store.Current(p.view) {
		p.open = false
		m.refreshMemoryHint()
		m.notice = "Memory changed. Reopen /memory."
		return
	}
	m.cin.SetValue(p.view.Draft())
	m.cin.CursorEnd()
	p.open = false
	m.notice = "Draft only · Enter sends · Esc clears. Current permissions apply."
}
