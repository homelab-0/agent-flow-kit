package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/project"
)

// The project panel shares the composer input. Opening it never rewrites
// the draft, opts into repairs, changes a permission or starts a process.
type projectPanel struct {
	info                   project.Info
	open, trusted, confirm bool
	selected               int
	cancel                 context.CancelFunc
	message                string
}

type projectResult string

func (m *Model) openProject() {
	m.help = false
	p := projectPanel{open: true, info: m.opt.Project(true), trusted: m.opt.CanVerify != nil && m.opt.CanVerify()}
	for i, s := range p.info.Suites {
		if s.Blocked == "" {
			p.selected = i
			break
		}
	}
	m.project = p
}

func (p projectPanel) choice() project.Suite {
	if len(p.info.Suites) == 0 {
		return project.Suite{}
	}
	return p.info.Suites[p.selected]
}

func (m *Model) projectKey(key string) tea.Cmd {
	p := &m.project
	if p.cancel != nil {
		if key == "esc" || key == "ctrl+c" {
			p.cancel()
			p.message = "Stopping check…"
		}
		return nil
	}
	if key == "esc" || key == "ctrl+c" || key == "ctrl+t" {
		if p.confirm {
			p.confirm = false
		} else {
			p.open = false
		}
		return nil
	}
	if !p.confirm {
		switch key {
		case "up", "down", "tab":
			if n := len(p.info.Suites); n > 1 {
				delta := 1
				if key == "up" {
					delta = -1
				}
				p.selected = (p.selected + n + delta) % n
				p.message = ""
			}
			return nil
		case "m":
			if m.opt.Memory != nil {
				p.open = false
				return m.openMemory()
			}
			return nil
		case "c":
			if !p.trusted && p.info.Git && m.opt.Panel != nil {
				p.open = false
				cmd := m.openPanel(TabConfig)
				m.panel.filter[TabConfig] = "trust.repos"
				return cmd
			}
			return nil
		case "x":
			if m.verify.Preset != "" {
				m.verify, m.discovered = evidence.Verification{}, nil
				p.open = false
				m.notice = "Verification off."
			}
			return nil
		case "enter", "r":
		default:
			return nil
		}
	} else if key != "y" {
		p.confirm = false
		return nil
	}
	suite := p.choice()
	v := evidence.Verification{Preset: suite.Preset}
	if !p.trusted || suite.Blocked != "" || v.Command() == "" || !m.projectRoom() {
		return nil
	}
	if !m.opt.CanVerify() {
		p.trusted, p.confirm = false, false
		p.message = ""
		return nil
	}
	if key == "enter" {
		m.verify, m.discovered = v, &suite
		p.open = false
		m.notice = "After your next answer, AFK will check a copy. No repair. Ctrl+T then x cancels."
		return nil
	}
	if m.opt.ProjectCheck == nil {
		return nil
	}
	if key == "r" {
		p.message = ""
		p.confirm = true
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	p.cancel = cancel
	p.confirm = false
	p.message = "Checking a copy…"
	run := m.opt.ProjectCheck
	return func() tea.Msg {
		defer cancel()
		return projectResult(run(ctx, suite))
	}
}

func (m *Model) projectRoom() bool {
	return (m.height == 0 || m.height >= 7) && (m.width == 0 || m.width >= 40)
}

func (m *Model) projectHint(w int) line {
	t := m.theme
	var names []string
	for _, s := range m.project.info.Suites {
		names = append(names, s.Name)
	}
	label := strings.Join(names, " + ")
	if w < 60 && len(names) > 1 {
		label = fmt.Sprintf("%d stacks", len(names))
	}
	return fitLine(line{sg(t.Bold, "  "+label), sg(t.Dim, " · "), sg(t.Key, "ctrl+t"), sg(t.Dim, " project & tests")}, w)
}

func (m *Model) projectLines(w int) []line {
	p, t := m.project, m.theme
	out := []line{m.inputBar(w)}
	add := func(l line) { out = append(out, fitLine(l, w)) }
	plain := func(s string) {
		for _, part := range wrapAll(s, w-2) {
			add(line{sg(t.Plain, "  "+part)})
		}
	}
	var footer []line
	key := func(s string) { footer = append(footer, fitLine(line{sg(t.Key, "  "+s)}, w)) }
	suite := p.choice()
	title := "Project"
	if suite.Name != "" {
		title = suite.Name
	}
	if n := len(p.info.Suites); n > 1 {
		title += fmt.Sprintf(" · ↑↓ %d/%d", p.selected+1, n)
	}
	place := ""
	if p.info.Above {
		place = " · parent"
	}
	add(line{sg(t.Bold, "  "+title), sg(t.Dim, "  "+suite.Marker+place)})
	switch {
	case p.cancel != nil:
		plain(p.message)
		key("Esc stop")
	case !m.projectRoom():
		plain("Enlarge terminal for tests.")
		key("Esc back")
	case !p.info.Git:
		plain("Open AFK inside a Git project to find tests.")
		key("Esc back")
	case len(p.info.Suites) == 0:
		plain("No built-in test suite detected. Try ? for an editable prompt.")
		key("Esc back")
	default:
		command := (evidence.Verification{Preset: suite.Preset}).Command()
		if command != "" {
			plain(command)
		}
		switch {
		case p.confirm:
			plain("Run project code as you in a copy? No agent will start.")
			key("y run now · Esc cancel")
		case suite.Blocked != "":
			plain(suite.Blocked)
			key("Esc back")
		case !p.trusted:
			plain("Check disabled. Review Trusted folders in /config first.")
			if m.opt.Panel != nil {
				key("c review trust · Esc back")
			} else {
				key("Esc back")
			}
		default:
			if p.message != "" {
				plain(p.message)
			} else if p.info.Above {
				plain("Starts here in a copy. Runs as you.")
			} else {
				plain("Runs as you in a copy. No repair.")
			}
			key("Enter check after next answer")
			key("r test now · Esc back")
		}
	}
	if !p.confirm && p.cancel == nil && m.opt.Memory != nil && (m.height == 0 || len(out)+len(footer)+2 <= m.height) {
		key("m project memory")
	}
	if !p.confirm && p.cancel == nil && m.verify.Preset != "" {
		if len(footer) == 2 && m.height > 0 && len(out)+len(footer) >= m.height {
			footer = footer[:1]
			key("r test now · x remove · Esc back")
		} else {
			key("x remove next check")
		}
	}
	if m.height > 0 {
		footer = footer[:min(len(footer), m.height-1)]
		out = out[:min(len(out), m.height-len(footer))]
	}
	return append(out, footer...)
}
