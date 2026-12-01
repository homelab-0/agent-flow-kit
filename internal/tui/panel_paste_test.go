package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// gwPanel is fakePanel whose saves name the row to fill in next, as the
// real source does for a gateway added without its key.
type gwPanel struct {
	fakePanel
	next string
	err  error
}

func (g *gwPanel) ConfigSetNext(ctx context.Context, key, value string) (string, string, error) {
	g.ran = append(g.ran, []string{"config-set", key, value})
	return "saved", g.next, g.err
}

// Josh's report: adding a gateway didn't save. A pasted address never
// reached the input (paste was dropped), and a refused value was lost.
// Now a paste types into the open input, a refused value comes back to
// be fixed, and a gateway added without a key opens its key row.
func TestGatewayAddPasteAndKeyRow(t *testing.T) {
	src := &gwPanel{}
	p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
	p.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	view := func(rows ...[2]string) {
		v := &ConfigView{Path: "c", Exists: true, Rows: rows, Edit: map[string]ConfigEdit{}}
		for _, r := range rows {
			v.Edit[r[0]] = ConfigEdit{Hint: "hint for " + r[0]}
		}
		p.Update(panelMsg{panel: p.id, tab: TabConfig, gen: p.gens[TabConfig], v: v})
	}
	view([2]string{"gateway (add)", "↵ to add one"})
	p.sel[TabConfig] = 0
	p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if p.cfgKey != "gateway (add)" {
		t.Fatalf("the add row didn't open: %q", p.cfgKey)
	}
	// A paste with a newline at the end, as a terminal sends a copied line.
	p.Update(tea.PasteMsg{Content: "https://litellm.example:4000\tenv:LITELLM_KEY\n"})
	if p.cfgText != "https://litellm.example:4000 env:LITELLM_KEY" {
		t.Fatalf("pasted: %q", p.cfgText)
	}
	// Refused: the input opens again with what was typed.
	src.err = errors.New("the address must start with http:// or https://")
	msg := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})()
	p.Update(msg)
	if p.cfgKey != "gateway (add)" || p.cfgText != "https://litellm.example:4000 env:LITELLM_KEY" || !strings.Contains(p.notice, "not saved") {
		t.Fatalf("after a refusal: key %q text %q notice %q", p.cfgKey, p.cfgText, p.notice)
	}
	// A key itself is not put back on the screen.
	p.cfgText = "https://x.example sk-live-1"
	src.err = errors.New("after the address comes where the key is, never the key: must be a reference (env:NAME, file:/path, cmd:..., op://..., keychain:NAME), never the secret itself")
	p.Update(p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})())
	if strings.Contains(p.cfgText, "sk-live") {
		t.Fatalf("the key came back: %q", p.cfgText)
	}
	// Saved without a key: once the tab reloads, the key row is open,
	// even when a filter would hide it.
	p.filter[TabConfig] = "add"
	src.err, src.next = nil, "gateway.litellm.key"
	p.cfgText = "https://litellm.example:4000"
	p.Update(p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})())
	view([2]string{"gateway (add)", "↵ to add one"}, [2]string{"gateway.litellm.key", "not set"}, [2]string{"gateway.litellm.url", "litellm.example:4000"})
	if p.cfgKey != "gateway.litellm.key" {
		t.Fatalf("the key row didn't open: %q (sel %d)", p.cfgKey, p.sel[TabConfig])
	}
	p.Update(tea.PasteMsg{Content: "op://Private/litellm/credential"})
	cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	cmd()
	if got := src.ran[len(src.ran)-1]; got[1] != "gateway.litellm.key" || got[2] != "op://Private/litellm/credential" {
		t.Fatalf("saved %v", got)
	}
	// A paste with nothing being typed does nothing.
	if cmd := p.Update(tea.PasteMsg{Content: "q"}); cmd != nil || p.quit {
		t.Fatal("a paste outside an input acted")
	}
}
