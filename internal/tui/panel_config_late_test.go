package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// latePanel has a row whose value takes a while.
type latePanel struct {
	fakePanel
	value string
}

func (*latePanel) Config(context.Context) (*ConfigView, error) {
	return &ConfigView{Exists: true, Rows: [][2]string{{PilotVoiceSetupKey, "looking…"}},
		Edit: map[string]ConfigEdit{PilotVoiceSetupKey: {Action: "set up"}}}, nil
}

func (p *latePanel) ConfigLate(context.Context) map[string]string {
	return map[string]string{PilotVoiceSetupKey: p.value}
}

func TestConfigLateValue(t *testing.T) {
	src := &latePanel{value: "needs setup"}
	p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "0.2.0", nil)
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	look := p.Update(p.load(TabConfig)())
	if look == nil || !strings.Contains(panelText(p), "looking…") {
		t.Fatal("the tab waited for the value:\n" + panelText(p))
	}
	old := look()
	if p.Update(old); !strings.Contains(panelText(p), "needs setup") {
		t.Error(panelText(p))
	}
	src.value = "ready"
	look = p.Update(p.load(TabConfig)())
	p.Update(look())
	if p.Update(old); !strings.Contains(panelText(p), "ready") { // not the old answer
		t.Error(panelText(p))
	}
	if p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}) == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "pilot voice setup" {
		t.Error(src.cmds)
	}
}

// hangingPanel never finds out the value.
type hangingPanel struct{ latePanel }

func (*hangingPanel) ConfigLate(ctx context.Context) map[string]string { <-ctx.Done(); return nil }

func TestConfigLateEnds(t *testing.T) {
	p := NewPanel(context.Background(), &hangingPanel{}, NewTheme(true), TabConfig, "0.2.0", nil)
	ask := func() <-chan tea.Msg {
		look, done := p.Update(p.load(TabConfig)()), make(chan tea.Msg, 1)
		go func() { done <- look() }()
		return done
	}
	ended := func(what string, c <-chan tea.Msg) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatal("still looking after", what)
		}
	}
	first := ask()
	second := ask()
	ended("the next load", first)
	select {
	case <-second:
		t.Fatal("the last one ended too")
	default:
	}
	p.Close()
	ended("closing the panel", second)
}
