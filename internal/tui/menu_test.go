package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestComposerShowsTheTabs(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.Panel = &fakePanel{}
	s := ansi.Strip(m.Render())
	if !strings.Contains(s, "1 Route 2 Harnesses 3 Bench 4 Skills 5 MCP 6 Usage 7 Config 8 API 9 Local") {
		t.Fatalf("the tabs aren't in sight on the composer:\n%s", s)
	}
	// Without the panel (afk "task" mode) there is nothing to switch to.
	m.opt.Panel = nil
	if strings.Contains(ansi.Strip(m.Render()), "2 Harnesses") {
		t.Error("tabs shown with no panel behind them")
	}
}

func TestSlashMenu(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.Panel = &fakePanel{}
	typeText(m, "/")
	s := ansi.Strip(m.Render())
	for _, w := range []string{"/harnesses", "/config", "/local", "tab complete"} {
		if !strings.Contains(s, w) {
			t.Errorf("the menu lacks %q:\n%s", w, s)
		}
	}
	typeText(m, "up")
	s = ansi.Strip(m.Render())
	for _, w := range []string{"/update [cli|all]", "update the agent CLIs"} {
		if !strings.Contains(s, w) {
			t.Errorf("the menu lacks %q:\n%s", w, s)
		}
	}
	for range 2 {
		m.Update(key("backspace"))
	}
	// It narrows as you type; tab completes a command that takes a value,
	// and then its values are listed.
	typeText(m, "eff")
	m.Update(key("tab"))
	if m.cin.Value() != "/effort " {
		t.Fatalf("tab completed to %q", m.cin.Value())
	}
	if s := ansi.Strip(m.Render()); !strings.Contains(s, "high") {
		t.Fatalf("no effort values:\n%s", s)
	}
	m.Update(key("down"))
	m.Update(key("enter"))
	if m.opt.Flags.Effort == "" || m.cin.Value() != "" {
		t.Fatalf("↵ on a value didn't pin it: effort %q, input %q", m.opt.Flags.Effort, m.cin.Value())
	}
	// ↵ on a partial command that takes a value completes it and waits.
	typeText(m, "/pre")
	m.Update(key("enter"))
	if m.cin.Value() != "/prefer " {
		t.Fatalf("↵ on /pre left %q", m.cin.Value())
	}
	// esc closes the menu and leaves the text.
	m.Update(key("esc"))
	if m.menuItems() != nil || m.cin.Value() != "/prefer " {
		t.Fatalf("esc: menu %v, input %q", m.menuItems(), m.cin.Value())
	}
}

func TestSlashUpdateRunsTheUpdate(t *testing.T) {
	for in, want := range map[string]string{
		"/update":       "harness update --all",
		"/update all":   "harness update --all",
		"/update codex": "harness update codex",
		"/update afk":   "update",
	} {
		m, _ := composeModel(t, 80, false)
		src := &fakePanel{}
		m.opt.Panel = src
		m.cin.SetValue(in)
		m.menuOff = true
		_, cmd := m.Update(key("enter"))
		if cmd == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != want {
			t.Errorf("%s ran %v, want %q", in, src.cmds, want)
		}
	}
}

func TestPanelPalette(t *testing.T) {
	src := &fakePanel{}
	p := panelAt(t, TabHarnesses)
	p.src = src
	p.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if p.pal == nil {
		t.Fatal("ctrl+p didn't open the palette")
	}
	s := panelText(p)
	for _, w := range []string{"Commands", "Go to Config", "Update all agent CLIs", "Update claude"} {
		if !strings.Contains(s, w) {
			t.Errorf("palette lacks %q:\n%s", w, s)
		}
	}
	for _, r := range "cnfg" {
		p.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	p.Update(key("enter"))
	if p.pal != nil || p.tab != TabConfig {
		t.Fatalf("“cnfg” ↵ went to %s", tabNames[p.tab])
	}
	p.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	for _, r := range "update all" {
		p.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if cmd := p.Update(key("enter")); cmd == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "harness update --all" {
		t.Fatalf("update all ran %v", src.cmds)
	}
	// U on the Harnesses tab updates every CLI.
	p.switchTo(TabHarnesses)
	src.cmds = nil
	if cmd := p.Update(tea.KeyPressMsg{Code: 'U', Text: "U"}); cmd == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "harness update --all" {
		t.Fatalf("U ran %v", src.cmds)
	}
}

func TestConfigGroupsAndExplains(t *testing.T) {
	p := panelAt(t, TabConfig)
	p.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	s := panelText(p)
	for _, w := range []string{"Routing", "Gateways", "Prefer", "How AFK weighs quality against cost", "route.prefer"} {
		if !strings.Contains(s, w) {
			t.Errorf("config lacks %q:\n%s", w, s)
		}
	}
	// Each group is listed once, whatever order the rows came in.
	v := &ConfigView{Rows: [][2]string{{"trust.repos", "0"}, {"route.prefer", "x"}, {"permissions.default", "ask"}, {"route.learn", "on"}}}
	sortConfig(v)
	var got []string
	for _, r := range v.Rows {
		got = append(got, r[0])
	}
	if strings.Join(got, ",") != "route.prefer,route.learn,trust.repos,permissions.default" {
		t.Errorf("order %v", got)
	}
}

// installPanel is fakePanel with a second CLI that isn't installed, one
// AFK has no way to install here.
type installPanel struct{ *fakePanel }

func (s installPanel) Harnesses(ctx context.Context) (*HarnessesView, error) {
	v, err := s.fakePanel.Harnesses(ctx)
	v.Rows = append(v.Rows, HarnessRow{Name: "kiro"})
	return v, err
}

// i on a CLI that isn't installed hands the terminal to afk harness add,
// which shows the command and asks. The row says how its vendor installs
// it, and a CLI AFK has no way for here says so and runs nothing.
func TestInstallFromTheHarnessesTab(t *testing.T) {
	src := &fakePanel{}
	p := NewPanel(context.Background(), installPanel{src}, NewTheme(true), TabHarnesses, "0.2.0", nil)
	p.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if cmd := p.Init(); cmd != nil {
		p.Update(cmd())
	}
	press := func(k string) tea.Cmd { return p.Update(tea.KeyPressMsg{Code: rune(k[0]), Text: k}) }
	// On an installed CLI nothing runs, and the key isn't offered.
	if cmd := press("i"); cmd != nil || len(src.cmds) != 0 || !strings.Contains(p.notice, "claude is already installed") {
		t.Fatalf("i on claude: ran %v, notice %q", src.cmds, p.notice)
	}
	if s := panelText(p); strings.Contains(s, "i install") || !strings.Contains(s, "d doctor") {
		t.Errorf("the keys for an installed CLI:\n%s", s)
	}
	for range 4 {
		p.Update(key("down"))
	}
	s := panelText(p)
	for _, w := range []string{"Not installed on this machine.", "npm install -g @mariozechner/pi-coding-agent", "i shows the command and asks before it runs", "i install"} {
		if !strings.Contains(s, w) {
			t.Errorf("the pi row lacks %q:\n%s", w, s)
		}
	}
	if strings.Contains(s, "l sign in") {
		t.Errorf("a CLI that isn't here is offered a sign-in:\n%s", s)
	}
	if cmd := press("i"); cmd == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "harness add pi" {
		t.Fatalf("i on pi ran %v", src.cmds)
	}
	p.Update(key("down"))
	src.cmds = nil
	if cmd := press("i"); cmd != nil || len(src.cmds) != 0 || !strings.Contains(p.notice, "AFK has no way to install kiro on this machine") {
		t.Fatalf("i on kiro: ran %v, notice %q", src.cmds, p.notice)
	}
	if s := panelText(p); strings.Contains(s, "shows the command and asks") || strings.Contains(s, "i install") || !strings.Contains(s, "U update all") {
		t.Errorf("kiro offers an install:\n%s", s)
	}
	// The palette offers it for pi only.
	p.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	for _, r := range "install" {
		p.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if s := panelText(p); !strings.Contains(s, "Install pi") || strings.Contains(s, "Install kiro") || strings.Contains(s, "Install claude") {
		t.Errorf("the palette:\n%s", s)
	}
}

// remotePanel is fakePanel whose first CLI afk host can sign in.
type remotePanel struct{ *fakePanel }

func (s remotePanel) Harnesses(ctx context.Context) (*HarnessesView, error) {
	v, err := s.fakePanel.Harnesses(ctx)
	if err == nil && len(v.Rows) > 0 {
		v.Rows[0].Remote = true
	}
	return v, err
}

// L signs a CLI in through afk host, by afk harness login --remote; a
// CLI the host can't sign in says so and runs nothing.
func TestRemoteSignInFromTheHarnessesTab(t *testing.T) {
	src := &fakePanel{}
	p := NewPanel(context.Background(), remotePanel{src}, NewTheme(true), TabHarnesses, "0.2.0", nil)
	p.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if cmd := p.Init(); cmd != nil {
		p.Update(cmd())
	}
	press := func(k string) tea.Cmd { return p.Update(tea.KeyPressMsg{Code: rune(k[0]), Text: k}) }
	if s := panelText(p); !strings.Contains(s, "signs in through afk host") {
		t.Errorf("no L hint:\n%s", s)
	}
	if cmd := press("L"); cmd == nil || len(src.cmds) != 1 || strings.Join(src.cmds[0], " ") != "harness login --remote claude" {
		t.Fatalf("L on claude ran %v", src.cmds)
	}
	p.Update(key("down"))
	src.cmds = nil
	if cmd := press("L"); cmd != nil || len(src.cmds) != 0 || !strings.Contains(p.notice, "no sign-in afk host can run") {
		t.Fatalf("L on codex: ran %v, notice %q", src.cmds, p.notice)
	}
}
