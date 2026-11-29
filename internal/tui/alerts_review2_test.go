package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// The composer doesn't draw the alert lines while the shortcuts ("?") or
// the command menu ("/") are open. An alert that arrives then is
// reported as shown although no frame has it; leaving AFK from there
// (ctrl+d) loses it for the window.
func TestAnAlertNotDrawnIsNotReported(t *testing.T) {
	for _, open := range []string{"?", "/"} {
		f := fixtures(t)
		h := designHeader
		shown := 0
		m := New(f, Options{Width: 100, FPS: 30, Dark: true, Compose: true, Header: &h,
			Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"},
			Alerts: func(p *engine.Pools) ([]string, func([]string)) {
				return []string{"codex: 82% of the weekly window used, resets in 30h"}, func([]string) { shown++ }
			}})
		m.Init()
		m.Update(previewMsg{f.ex, m.previewFlags(), m.previewGen})
		press(m, open) // the person is quicker than the pool probe
		msg := m.poolsCmd()()
		_, cmd := m.Update(msg)
		view := ansi.Strip(m.View().Content)
		drawn := strings.Contains(view, "82% of the weekly window used")
		if cmd != nil {
			cmd()
		}
		t.Logf("with %q open: drawn %v, reported shown %d", open, drawn, shown)
		if !drawn && shown != 0 {
			t.Errorf("with %q open the alert is not on screen and was reported as shown", open)
		}
	}
}
