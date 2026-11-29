package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The card warns when the selected CLI would start without the project's
// instructions, and only then.
func TestTheCardWarnsAboutMissingInstructions(t *testing.T) {
	c := fixtureCard(t, -1)
	if out := ansi.Strip(renderCard(c, 80)); strings.Contains(out, "instructions") {
		t.Fatalf("nothing to warn about, yet:\n%s", out)
	}
	warn := "codex would start without this project's instructions: it reads none of this project's instructions (CLAUDE.md) (afk instructions adopt CLAUDE.md shares them)"
	c.NoInstructions = map[string]string{"codex": warn}
	// The router's choice is Claude: nothing to say.
	if out := ansi.Strip(renderCard(c, 80)); strings.Contains(out, "would start without") {
		t.Fatalf("warned about a CLI that isn't selected:\n%s", out)
	}
	sel := -1
	for i, r := range c.Rows {
		if r.Harness == "codex" {
			sel = i
		}
	}
	if sel < 0 {
		t.Fatal("the fixture has no codex row")
	}
	c.Sel = sel
	for _, w := range []int{80, 60} {
		out := strings.Join(strings.Fields(ansi.Strip(renderCard(c, w))), " ")
		if !strings.Contains(out, "! "+warn) {
			t.Errorf("width %d: the warning is missing or cut:\n%s", w, ansi.Strip(renderCard(c, w)))
		}
	}
}

// A row that is something to do asks first, says what it will change, and
// saves "yes" only on enter.
func TestConfigActionRowAsksFirst(t *testing.T) {
	src := &fakePanel{}
	p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	p.Update(p.Init()())
	key := "instructions (link CLAUDE.md)"
	p.raw.config = &ConfigView{Path: "c", Exists: true,
		Rows: [][2]string{{key, "↵ adds a line that includes AGENTS.md"}},
		Edit: map[string]ConfigEdit{key: {Action: "add the line", Confirm: "You wrote CLAUDE.md, so AFK asks first."}}}
	p.data.config = p.raw.config
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	if cmd := p.Update(enter); cmd != nil || len(src.ran) != 0 {
		t.Fatalf("the first enter did it: %v", src.ran)
	}
	if s := panelText(p); !strings.Contains(s, "You wrote CLAUDE.md, so AFK asks first.") || !strings.Contains(s, "↵ add the line") || !strings.Contains(s, "esc cancel") || !strings.Contains(s, "Keep CLAUDE.md too") {
		t.Fatalf("the question:\n%s", s)
	}
	if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEscape}); cmd != nil || len(src.ran) != 0 || p.notice != "nothing was changed" {
		t.Fatalf("esc: ran %v, notice %q", src.ran, p.notice)
	}
	p.Update(enter)
	cmd := p.Update(enter)
	if cmd == nil {
		t.Fatal("the second enter did nothing")
	}
	cmd()
	if got := src.ran[len(src.ran)-1]; got[1] != key || got[2] != "yes" {
		t.Fatalf("saved %v", got)
	}
	// A question that carries a token saves the token: the one the
	// question was asked with, even when the tab loaded again while it
	// was on screen and the row now carries another.
	p.raw.config.Edit[key] = ConfigEdit{Action: "add the line", Confirm: "asked", Token: "plan-1"}
	p.Update(enter)
	p.raw.config = &ConfigView{Path: "c", Exists: true,
		Rows: [][2]string{{key, "↵ adds a line that includes AGENTS.md"}},
		Edit: map[string]ConfigEdit{key: {Action: "add the line", Confirm: "now", Token: "plan-2"}}}
	p.data.config = p.raw.config
	if s := panelText(p); !strings.Contains(s, "asked") {
		t.Fatalf("the question on screen changed:\n%s", s)
	}
	if cmd = p.Update(enter); cmd == nil {
		t.Fatal("the yes did nothing")
	}
	cmd()
	if got := src.ran[len(src.ran)-1]; got[1] != key || got[2] != "plan-1" {
		t.Fatalf("saved %v", got)
	}
}

func TestInstructionRowsInTheConfigTab(t *testing.T) {
	for key, want := range map[string]string{
		"instructions.warn":              "Warn before a CLI starts without them",
		"instructions.commit":            "Let AFK's files be committed",
		"project instructions":           "This project",
		"instructions: claude":           "  claude",
		"instructions (sync)":            "Write what is missing",
		"instructions (link CLAUDE.md)":  "Keep CLAUDE.md too",
		"instructions (adopt CLAUDE.md)": "Make CLAUDE.md the source",
	} {
		m := cfgInfo(key)
		if m.group != "Project instructions" || m.label != want || m.desc == "" {
			t.Errorf("%s: group %q label %q desc %q", key, m.group, m.label, m.desc)
		}
	}
}
