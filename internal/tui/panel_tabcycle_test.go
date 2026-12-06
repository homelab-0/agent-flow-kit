package tui

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// afk status quits on Route, so tab from the last tab (or shift+tab from
// the first) steps over it instead of closing the panel.
func TestStandaloneTabCyclingStepsOverRoute(t *testing.T) {
	p := NewPanel(context.Background(), &fakePanel{}, NewTheme(true), TabLocal, "", time.Now).Standalone()
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	p.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if p.quit || p.tab != Tab(1) {
		t.Fatalf("tab from Local: quit %v, tab %v", p.quit, p.tab)
	}
	p.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if p.quit || p.tab != TabLocal {
		t.Fatalf("shift+tab from Harnesses: quit %v, tab %v", p.quit, p.tab)
	}
	// Inside AFK, tab onto Route still goes back to the composer.
	q := NewPanel(context.Background(), &fakePanel{}, NewTheme(true), TabLocal, "", time.Now)
	q.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	q.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !q.back {
		t.Error("tab from Local inside AFK should go back to the composer")
	}
}
