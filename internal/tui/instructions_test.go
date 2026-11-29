package tui

import (
	"context"
	"errors"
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

// The question names every file a yes writes. All of it must be on the
// screen when the yes is given.
func TestTheWholeQuestionIsOnScreen(t *testing.T) {
	// What cmd/afk builds for adopt of .github/copilot-instructions.md with
	// claude and gemini installed (panelSource.instructionRows).
	confirm := "You wrote .github/copilot-instructions.md, so AFK asks first. AGENTS.md is created from .github/copilot-instructions.md; " +
		".github/copilot-instructions.md becomes a one-line note that its text is in AGENTS.md, which every CLI AFK knows of that reads this file reads too; " +
		"CLAUDE.md is written for claude: a pointer to AGENTS.md; GEMINI.md is written for gemini: a pointer to AGENTS.md."
	key := "instructions (adopt .github/copilot-instructions.md)"
	for _, size := range [][2]int{{100, 30}, {80, 24}, {80, 16}, {60, 16}, {80, 12}} {
		src := &fakePanel{}
		p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
		p.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		p.Update(p.Init()())
		p.raw.config = &ConfigView{Path: "/home/you/.config/afk/config.toml", Exists: true,
			Rows: [][2]string{{key, "↵ makes it the source"}},
			Edit: map[string]ConfigEdit{key: {Action: "make it the source", Confirm: confirm, Token: "t"}}}
		p.data.config = p.raw.config
		p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		s := strings.Join(strings.Fields(panelText(p)), " ")
		if !strings.Contains(s, "↵ make it the source") {
			t.Errorf("%dx%d: no question at all", size[0], size[1])
			continue
		}
		if !strings.Contains(s, "GEMINI.md is written for gemini: a pointer to AGENTS.md.") {
			t.Errorf("%dx%d: ↵ is offered, and the end of the question (the last file a yes writes) is not on screen", size[0], size[1])
		}
	}
	// A window too short for the question shows none of it, and takes no
	// yes until it is tall enough.
	src := &fakePanel{}
	p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
	p.Update(tea.WindowSizeMsg{Width: 60, Height: 8})
	p.Update(p.Init()())
	p.raw.config = &ConfigView{Path: "/home/you/.config/afk/config.toml", Exists: true,
		Rows: [][2]string{{key, "↵ makes it the source"}},
		Edit: map[string]ConfigEdit{key: {Action: "make it the source", Confirm: confirm, Token: "t"}}}
	p.data.config = p.raw.config
	p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	// None of it: not its first row either.
	if s := panelText(p); !strings.Contains(s, "The window is too small to show this question.") || strings.Contains(s, "AGENTS.md is created") || strings.Contains(s, "You wrote") {
		t.Fatalf("60x8:\n%s", s)
	}
	for _, yes := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: 'y', Text: "y"}} {
		if cmd := p.Update(yes); cmd != nil || len(src.ran) != 0 || p.cfgAskKey == "" {
			t.Errorf("%q was taken as a yes to a question that wasn't shown: ran %v", yes.String(), src.ran)
		}
	}
	p.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	if s := strings.Join(strings.Fields(panelText(p)), " "); !strings.Contains(s, "GEMINI.md is written for gemini: a pointer to AGENTS.md.") {
		t.Fatalf("60x30:\n%s", s)
	}
	if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd == nil || p.cfgAskKey != "" {
		t.Error("the yes wasn't taken once the question was on screen")
	}
}

const askConfirm = "You wrote .github/copilot-instructions.md, so AFK asks first. AGENTS.md is created from .github/copilot-instructions.md; " +
	".github/copilot-instructions.md becomes a one-line note that its text is in AGENTS.md, which every CLI AFK knows of that reads this file reads too; " +
	"CLAUDE.md is written for claude: a pointer to AGENTS.md; GEMINI.md is written for gemini: a pointer to AGENTS.md."

const askKey = "instructions (adopt .github/copilot-instructions.md)"

// failingConfig is a panel source whose Config can be made to fail.
type failingConfig struct {
	*fakePanel
	fail bool
}

func (s *failingConfig) Config(ctx context.Context) (*ConfigView, error) {
	if s.fail {
		return nil, errors.New("config.toml: permission denied")
	}
	return askView(askConfirm), nil
}

func askView(confirm string) *ConfigView {
	return &ConfigView{Path: "/home/you/.config/afk/config.toml", Exists: true,
		Rows: [][2]string{{askKey, "↵ makes it the source"}},
		Edit: map[string]ConfigEdit{askKey: {Action: "make it the source", Confirm: confirm, Token: "t"}}}
}

func askPanel(t *testing.T, src PanelSource, w, h int, confirm string) *Panel {
	t.Helper()
	p := NewPanel(context.Background(), src, NewTheme(true), TabConfig, "", time.Now)
	p.Update(tea.WindowSizeMsg{Width: w, Height: h})
	p.Update(p.Init()())
	p.raw.config = askView(confirm)
	p.data.config = p.raw.config
	p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if p.cfgAskKey == "" {
		t.Fatal("setup: no question was asked")
	}
	return p
}

// askWhole reports whether every word of the question is on the frame, in
// order, within the rows the window has.
func askWhole(p *Panel, confirm string) bool {
	lines := p.Lines()
	if p.height > 0 && len(lines) > p.height {
		lines = lines[:p.height]
	}
	var rows []string
	for _, l := range lines {
		rows = append(rows, l.plain())
	}
	return strings.Contains(strings.Join(strings.Fields(strings.Join(rows, " ")), " "), strings.Join(strings.Fields(confirm), " "))
}

// The tab loads again while the question is up (a save made just before
// it comes back), and that load fails. The frame is the error and "r to
// try again"; none of the question is drawn, so no yes is taken.
func TestNoYesWhileTheTabShowsALoadError(t *testing.T) {
	src := &failingConfig{fakePanel: &fakePanel{}}
	p := askPanel(t, src, 100, 30, askConfirm)
	if !askWhole(p, askConfirm) {
		t.Fatal("setup: the question isn't whole at 100x30")
	}
	// The save that was on its way comes back and the tab loads again.
	src.fail = true
	cmd := p.Update(configSavedMsg{text: "saved"})
	if cmd == nil {
		t.Fatal("setup: a save didn't load the tab again")
	}
	p.Update(cmd())
	s := panelText(p)
	if !strings.Contains(s, "permission denied") || strings.Contains(s, "AGENTS.md is created") {
		t.Fatalf("setup: expected the error in place of the question:\n%s", s)
	}
	if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || p.cfgAskKey == "" {
		t.Errorf("a yes was taken while the frame showed the load error and none of the question:\n%s", s)
	}
}

// The same through the filter: the rows the filter matches are gone after
// a load, the frame says "Nothing matches", and no yes is taken.
func TestNoYesWhileTheFilterHidesTheQuestion(t *testing.T) {
	src := &failingConfig{fakePanel: &fakePanel{}}
	p := askPanel(t, src, 100, 30, askConfirm)
	p.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) // start over, with a filter
	p.filter[TabConfig] = "adopt"
	p.refilter(TabConfig)
	p.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if p.cfgAskKey == "" || !askWhole(p, askConfirm) {
		t.Skip("setup: no question under a filter")
	}
	// A load comes back without that row (another fix ran in the meantime).
	p.Update(panelMsg{panel: p.id, tab: TabConfig, gen: p.gens[TabConfig],
		v: &ConfigView{Path: "c", Exists: true, Rows: [][2]string{{"route.prefer", "balanced"}}}})
	s := panelText(p)
	if strings.Contains(s, "AGENTS.md is created") {
		t.Skip("the question is still drawn")
	}
	if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || p.cfgAskKey == "" {
		t.Errorf("a yes was taken while the frame showed none of the question:\n%s", s)
	}
}

// A narrow window. The question is wrapped at max(width-4, 20) cells, a
// word longer than that would be cut with …, and under 24 columns every
// row would be cut at the window's edge. A question cut at the side is
// not shown, like one cut at the bottom.
func TestNoYesForAQuestionCutAtTheSide(t *testing.T) {
	for _, w := range []int{34, 30, 22} {
		src := &fakePanel{}
		p := askPanel(t, src, w, 60, askConfirm)
		if askWhole(p, askConfirm) {
			continue
		}
		s := panelText(p)
		if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || p.cfgAskKey == "" {
			t.Errorf("width %d: a yes was taken, and the question on screen was cut:\n%s", w, s)
		}
	}
}

// A window of a few rows: a question of one row is not shown when the
// frame is already taller than the window.
func TestNoYesForAOneRowQuestionBelowTheWindow(t *testing.T) {
	short := "You wrote CLAUDE.md, so AFK asks first. CLAUDE.md gets the line @AGENTS.md at its top; the rest of it stays as it is."
	for _, h := range []int{5, 4, 3} {
		src := &fakePanel{}
		p := askPanel(t, src, 160, h, short)
		lines := p.Lines()
		if askWhole(p, short) {
			continue
		}
		s := panelText(p)
		if cmd := p.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || p.cfgAskKey == "" {
			t.Errorf("160x%d: the frame has %d rows, the question is not within the window's %d, and a yes was taken:\n%s", h, len(lines), h, s)
		}
	}
}
