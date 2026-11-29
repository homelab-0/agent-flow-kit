package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

const narrowAlert = "claude: 85% of the 5-hour window used, resets in 40m (read 3h ago)"

// The alert rows under the composer are never wider than the terminal.
func TestComposerAlertRowsFitANarrowTerminal(t *testing.T) {
	for _, width := range []int{20, 21, 22, 23, 24, 30, 40} {
		f := fixtures(t)
		m := New(f, Options{Width: width, FPS: 30, Dark: true, Compose: true,
			Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"},
			Alerts: func(p *engine.Pools) ([]string, func([]string)) { return []string{narrowAlert}, func([]string) {} }})
		m.Init()
		m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m.Update(previewMsg{f.ex, m.previewFlags(), m.previewGen})
		m.Update(m.poolsCmd()())
		out := ansi.Strip(m.Render())
		if !strings.Contains(out, "▲") {
			t.Fatalf("width %d: no alert row drawn:\n%s", width, out)
		}
		for _, l := range strings.Split(out, "\n") {
			if !strings.Contains(l, "▲") && !strings.HasPrefix(l, "    ") {
				continue
			}
			if n := ansi.StringWidth(l); n > width {
				t.Errorf("width %d: an alert row is %d cells wide: %q", width, n, l)
			}
		}
	}
}

// The same under the route card.
func TestCardAlertRowsFitANarrowTerminal(t *testing.T) {
	for _, width := range []int{20, 22, 23, 30, 40} {
		f := fixtures(t)
		m := New(f, Options{Prompt: framePrompt, Width: width, FPS: 30, Dark: true,
			Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"},
			Alerts: func(p *engine.Pools) ([]string, func([]string)) { return []string{narrowAlert}, func([]string) {} }})
		m.Init()
		m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m.Update(explainMsg{ex: f.ex})
		m.Update(m.poolsCmd()())
		out := ansi.Strip(m.Render())
		if !strings.Contains(out, "▲") {
			t.Fatalf("width %d: no alert row drawn (state %v):\n%s", width, m.st, out)
		}
		seen := false
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "▲") {
				seen = true
			}
			if !seen {
				continue
			}
			if n := ansi.StringWidth(l); n > width {
				t.Errorf("width %d: an alert row is %d cells wide: %q", width, n, l)
			}
		}
	}
}
