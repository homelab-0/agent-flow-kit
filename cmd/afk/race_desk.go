package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// Keep the identity-bearing records behind the ballot until a decision.
// Only one operation can be in flight. A keypress cannot change the
// selected pair while a diff is loading or a decision is being saved.
type raceDesk struct {
	pairs                        []*race
	root, runs                   string
	theme                        tui.Theme
	width, height, index, offset int
	busy, choice                 string
	confirmation                 atomic.Pointer[deskPrompt]
	cancelRead                   context.CancelFunc
	quitting                     bool
	result                       deskResult
}

// Bubble Tea can coalesce several views before flushing a frame. Drawing
// the prompt in View isn't evidence that the terminal received it. The
// circled choice in the last line identifies the confirmation frame.
type deskPrompt struct {
	mark    string
	written atomic.Bool
}

type deskScreen struct {
	term.File
	desk *raceDesk
}

func (s *deskScreen) Write(b []byte) (int, error) {
	p := s.desk.confirmation.Load()
	n, err := s.File.Write(b)
	if p != nil && err == nil && n == len(b) && bytes.Contains(b, []byte(p.mark)) {
		p.written.Store(true)
	}
	return n, err
}

type deskResult struct {
	title   string
	lines   []string
	settled bool
	err     error
}

func (m *raceDesk) Init() tea.Cmd { return nil }

func (m *raceDesk) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.choice = ""
		m.confirmation.Store(nil)
	case deskResult:
		m.cancelRead = nil
		if m.quitting {
			return m, tea.Quit
		}
		m.busy, m.choice, m.offset = "", "", 0
		m.confirmation.Store(nil)
		m.result = v
	case tea.KeyPressMsg:
		k := v.String()
		if m.busy != "" {
			// Never interrupt a settlement. For inspection, wait for Git
			// and the temporary indexes to clean up before leaving.
			if m.cancelRead != nil && (k == "q" || k == "esc" || k == "ctrl+c") {
				m.quitting = true
				m.cancelRead()
				m.busy = "Canceling inspection…"
			}
			return m, nil
		}
		if k == "q" || k == "ctrl+c" {
			return m, tea.Quit
		}
		if m.choice != "" {
			if k == "enter" {
				if prompt := m.confirmation.Load(); prompt == nil || !prompt.written.Load() {
					return m, nil
				}
				m.confirmation.Store(nil)
				rs, choice := m.pairs[m.index], m.choice
				m.busy = "Saving decision…"
				return m, func() tea.Msg { return settleDesk(m.root, m.runs, rs, choice) }
			}
			m.choice = ""
			m.confirmation.Store(nil)
			return m, nil
		}
		if k == "r" || m.result.settled && k == "enter" {
			pairs, err := pendingRaces(m.runs, m.root)
			if err != nil {
				m.result = deskResult{err: err}
				return m, nil
			}
			m.pairs, m.index, m.offset, m.result = pairs, 0, 0, deskResult{}
			return m, nil
		}
		if k == "esc" {
			return m, tea.Quit
		}
		if len(m.pairs) == 0 || m.result.settled || m.small() {
			return m, nil
		}
		rs := m.pairs[m.index]
		switch k {
		case "left", "right", "h", "l":
			step := 1
			if k == "left" || k == "h" {
				step = -1
			}
			m.index = (m.index + len(m.pairs) + step) % len(m.pairs)
			m.result, m.offset = deskResult{}, 0
		case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
			step := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -m.room(), "pgdown": m.room(), "home": -len(m.result.lines), "end": len(m.result.lines)}[k]
			m.offset = max(0, min(m.offset+step, len(m.result.lines)-m.room()))
		case "a", "b", "c", "d":
			m.busy = "Checking saved patches…"
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			m.cancelRead = cancel
			return m, func() tea.Msg {
				defer cancel()
				return inspectDesk(ctx, m.root, rs, k)
			}
		case "1", "2", "0":
			choice := map[string]string{"1": "a", "2": "b", "0": "none"}[k]
			if choice != "none" {
				s := rs.Sides[int(choice[0]-'a')]
				if _, err := blindTree(m.root, s); err != nil || s.tree == nil {
					m.result = deskResult{err: errors.New("that side has no verifiable patch")}
					return m, nil
				}
			}
			m.choice = choice
			m.confirmation.Store(nil)
			// Cancel and reselect can land in one frame. Redraw even
			// an identical prompt so this choice gets its own write.
			return m, tea.ClearScreen
		}
	}
	return m, nil
}

func settleDesk(root, runs string, rs *race, choice string) deskResult {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// keep reopens the same records under the race lock and verifies
	// both digests again. No edit can substitute a patch after inspection.
	applied, warnings, err := keep(ctx, root, runs, rs.Sides, choice)
	if err != nil {
		return deskResult{err: err}
	}
	var b bytes.Buffer
	blindDecision(&b, choice, applied, rs.Sides)
	for _, warning := range warnings {
		fmt.Fprintln(&b, warning)
	}
	return deskResult{settled: true, title: "Decision · " + rs.ID, lines: strings.Split(tui.CleanOutput(b.String()), "\n")}
}

// The terminal shows a preview. Continue consuming the diff even when
// the preview is full so Git's exit status still tells us if it worked.
type deskPreview struct{ capWriter }

func (w *deskPreview) Write(p []byte) (int, error) {
	_, _ = w.capWriter.Write(p)
	return len(p), nil
}

func inspectDesk(ctx context.Context, root string, rs *race, k string) deskResult {
	w := &deskPreview{capWriter{max: 256 << 10}}
	var title string
	if k == "a" || k == "b" {
		s := rs.Sides[int(k[0]-'a')]
		if s.Branch == "" {
			return deskResult{err: errors.New("that side has no patch")}
		}
		c, err := blindCandidate(ctx, root, s)
		if err != nil {
			return deskResult{err: err}
		}
		defer c.Close()
		if err := c.Show(w); err != nil {
			return deskResult{err: err}
		}
		title = "Base → " + strings.ToUpper(k)
	} else {
		var dst io.Writer
		if k == "d" {
			dst = w
		}
		o, err := compareBlind(ctx, root, rs.Sides, dst)
		if err != nil {
			return deskResult{err: err}
		}
		title = overlapLine(o)
		if o.OnlyA+o.Different+o.OnlyB == 0 {
			return deskResult{title: title, lines: []string{"Both patches produce identical Git trees.", "Choose either side or neither. No winner is automatic."}}
		}
		if k == "c" {
			return deskResult{title: title, lines: []string{
				"Same        Both produced the same final file or deletion.",
				"Different   Both changed the path, with different results.",
				"Only        One side left the original path untouched.",
				"",
				"Press d to see the exact difference from A to B.",
			}}
		}
	}
	if w.cut {
		title = "Preview truncated · " + title
	}
	text := strings.ReplaceAll(tui.CleanOutput(w.b.String()), "\t", "    ")
	return deskResult{title: title, lines: strings.Split(strings.TrimRight(text, "\n"), "\n")}
}

func (m *raceDesk) small() bool { return m.width < 64 || m.height < 16 }
func (m *raceDesk) room() int   { return max(1, m.height-12) }
func (m *raceDesk) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *raceDesk) render() string {
	if m.small() {
		return "Race inbox needs 64 × 16. Resize or press q."
	}
	t := m.theme
	width := min(110, m.width-4)
	var lines []string
	add := func(style lipgloss.Style, text string) {
		lines = append(lines, "  "+style.Render(ansi.Truncate(text, width, "…")))
	}
	rule := strings.Repeat("─", width)
	add(t.Accent.Bold(true), "AFK   /   BLIND RACES")
	add(t.Border, rule)
	if m.result.settled {
		add(t.Bold, m.result.title)
		for _, s := range m.result.lines {
			add(t.Plain, s)
		}
		add(t.Key, "Enter  return to inbox     q  quit")
		return strings.Join(lines, "\n")
	}
	if len(m.pairs) == 0 {
		add(t.Plain, "No pending blind races.")
		add(t.Dim, "Pairs from afk race --blind or --adaptive appear here.")
		add(t.Key, "r  refresh     q  quit")
		return strings.Join(lines, "\n")
	}
	rs := m.pairs[m.index]
	add(t.Bold, fmt.Sprintf("%s    ·    %d of %d     ← → switch races", rs.ID, m.index+1, len(m.pairs)))
	b := ballot(rs)
	for _, side := range b.Sides {
		status := "finished"
		if !side.OK {
			status = "failed"
		}
		style := t.Plain
		switch side.Verdict {
		case "improved":
			style = t.OK
		case "regressed", "still-failing":
			style = t.Bad
		}
		evidence := ""
		if side.Evidence {
			evidence = " · saved proof"
		}
		add(style, fmt.Sprintf("%s   %-21s  %-11s  %s%s", strings.ToUpper(side.Side), side.Verdict, files(side.Files), status, evidence))
	}
	add(t.Border, rule)
	switch {
	case m.busy != "":
		add(t.Warn, m.busy)
	case m.choice != "":
		prompt := "Keep neither? Both patches stay available."
		if m.choice != "none" {
			target := rs.Sides[int(m.choice[0]-'a')].tree
			checkout := strings.Split(ansi.Hardwrap(fmt.Sprintf("Checkout · %q", target.Repo), width, true), "\n")
			if len(checkout)+10 > m.height {
				add(t.Warn, "Resize to see the full checkout before confirming.")
				return strings.Join(lines, "\n")
			}
			for _, row := range checkout {
				add(t.Plain, row)
			}
			add(t.Dim, "Base     · "+target.Base[:12])
			prompt = "Apply " + strings.ToUpper(m.choice) + " to its original checkout? Both patches stay."
		}
		add(t.Warn, prompt)
		p := m.confirmation.Load()
		if p == nil {
			p = &deskPrompt{mark: map[string]string{"a": "①", "b": "②", "none": "⓪"}[m.choice]}
			m.confirmation.Store(p)
		}
		add(t.Key, p.mark+"  Enter  confirm and reveal     Esc  cancel")
	case m.result.err != nil:
		add(t.Bad, tui.CleanOutput(m.result.err.Error()))
		add(t.Dim, "Check afk worktrees or refresh with r.")
	case m.result.title != "":
		add(t.Bold, m.result.title)
		top := min(m.offset, max(0, len(m.result.lines)-m.room()))
		for _, l := range m.result.lines[top:min(len(m.result.lines), top+m.room())] {
			style := t.Plain
			switch {
			case strings.HasPrefix(l, "diff --git"), strings.HasPrefix(l, "@@"):
				style = t.Accent
			case strings.HasPrefix(l, "+"):
				style = t.OK
			case strings.HasPrefix(l, "-"):
				style = t.Bad
			}
			add(style, l)
		}
	default:
		if d := b.Consensus; d != nil {
			add(t.Accent, consensusLine(*d))
		}
		add(t.Bold, "Where do the patches agree?")
		add(t.Plain, "c   Compare final files without showing names")
		add(t.Plain, "d   See what changes from A to B")
		add(t.Dim, "Diff contents can identify an agent.")
	}
	if m.choice == "" && m.busy == "" {
		for len(lines) < m.height-5 {
			lines = append(lines, "")
		}
		add(t.Border, rule)
		add(t.Key, "a b  inspect    c  compare    d  A → B    ↑ ↓  scroll")
		add(t.Key, "1  keep A    2  keep B    0  neither    r  refresh    q  quit")
		if len(m.result.lines) > m.room() {
			top := min(m.offset, len(m.result.lines)-m.room())
			add(t.Dim, fmt.Sprintf("Lines %d–%d of %d · PgUp / PgDown", top+1, top+m.room(), len(m.result.lines)))
		}
	}
	return strings.Join(lines, "\n")
}
