package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// Review finding (item 4): the route card's Why panel prints the pacing
// line on one row of a box at most 80 cells wide. The new line for a
// reading too old to name a time is longer than the row, so the box cuts
// it, and the part that says why no time is named is lost.
func TestTheWhyPanelShowsTheWholePacingLine(t *testing.T) {
	c := fixtureCard(t, -1)
	c.Now = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	c.Loc = time.UTC
	r := c.Rows[c.Sel]
	adj := -4.0
	r.Pacing = &engine.Pacing{Window: "weekly", ResetsAt: "2026-11-28T16:00:00Z", ElapsedPct: 70, RunsOut: true, Adjustment: -4}
	r.PacingAdjustment = &adj
	c.Rows[c.Sel] = r
	for _, width := range []int{30, 40, 80, 120, 200} {
		out := strings.Join(plainLines(join(NewTheme(true).WhyLines(c, width))), "\n")
		// The line takes more than one row: read the rows as one text.
		text := strings.Join(strings.Fields(strings.ReplaceAll(out, "│", " ")), " ")
		if !strings.Contains(text, "weekly window was heading to run out before it resets in 2d 4h (by a reading too old to say when)") {
			t.Errorf("width %d: the pacing line is cut:\n%s", width, out)
		}
	}
}

// Review finding (item 10): the line that says, once, that the desktop
// notifier failed is drawn in the composer's 76-cell box whatever the
// terminal's width, so it is cut after about 70 characters. It is then
// recorded as said and never drawn again.
func TestTheNotifierLineIsDrawnWhole(t *testing.T) {
	note := "alerts.desktop is on, but the desktop notifier failed (exit status 1), so an alert was not shown there; alerts still show in AFK and in afk pools check"
	f := fixtures(t)
	h := designHeader
	shown := 0
	m := New(f, Options{Width: 200, FPS: 30, Dark: true, Compose: true, Header: &h,
		Now: func() time.Time { return frameNow }, Loc: time.UTC, Environ: []string{"PATH=/bin"},
		Alerts: func(p *engine.Pools) ([]string, func([]string)) { return []string{note}, func([]string) { shown++ } }})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	m.Update(previewMsg{f.ex, m.previewFlags(), m.previewGen})
	m.Update(m.poolsCmd()())
	settle(m)
	view := ansi.Strip(m.View().Content)
	if shown != 1 {
		t.Fatalf("the line was recorded as said %d times, want 1", shown)
	}
	// The line takes more than one row: read the rows as one text.
	if text := strings.Join(strings.Fields(view), " "); !strings.Contains(text, note) {
		t.Errorf("recorded as said, with the line cut on a 200-column terminal:\n%s", view)
	}
}
