package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func filesPanel(t *testing.T) (*Panel, *fakePanel, func(string)) {
	t.Helper()
	src := &fakePanel{}
	p := NewPanel(context.Background(), src, NewTheme(true), TabHarnesses, "", nil)
	p.Update(tea.WindowSizeMsg{Width: 110, Height: 40})
	p.Update(p.Init()())
	run := func(k string) {
		if cmd := p.Update(key(k)); cmd != nil {
			if c2 := p.Update(cmd()); c2 != nil {
				p.Update(c2())
			}
		}
	}
	return p, src, run
}

func TestFilesViewOpensAndShowsFilesAndSettings(t *testing.T) {
	p, _, run := filesPanel(t)
	if !strings.Contains(panelText(p), "f files · settings") {
		t.Errorf("the Harnesses tab should offer f:\n%s", panelText(p))
	}
	run("f")
	s := panelText(p)
	for _, want := range []string{"Claude Code · its own files", "FILES", "▌ instructions", "120 bytes · 4 lines", "changed outside AFK", "agent reviewer", "model sonnet", "SETTINGS", "model", "opus", "(unset)", "Other settings, to change in claude: env, hooks", "x unset · forget"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q:\n%s", want, s)
		}
	}
	run("esc")
	if p.files != nil || p.back {
		t.Error("esc should go back to the CLIs")
	}
}

func TestFilesViewEditsAFileInTheTerminal(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	run("down") // the reviewer agent
	p.Update(key("enter"))
	if len(src.cmds) == 0 || strings.Join(src.cmds[len(src.cmds)-1], " ") != "harness files edit claude agent reviewer" {
		t.Errorf("cmds: %v", src.cmds)
	}
}

func TestFilesViewTypesASettingAndCyclesAnEnum(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	run("down")
	run("down") // model
	run("enter")
	if p.files.typing != "model" || !strings.Contains(panelText(p), "opus▏") {
		t.Fatalf("typing: %q\n%s", p.files.typing, panelText(p))
	}
	run("ctrl+u")
	for _, k := range []string{"h", "a", "i", "k", "u"} {
		run(k)
	}
	run("enter")
	last := src.ran[len(src.ran)-2] // the set, then the reload
	if strings.Join(last, " ") != "files set claude model haiku" {
		t.Errorf("ran: %v", src.ran)
	}
	run("down") // updates
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files set claude updates latest" {
		t.Errorf("enum: %v", got)
	}
}

func TestFilesViewAsksBeforeALooseningValueAndUnset(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	for range 4 {
		run("down")
	}
	// permissions: unset, so its next value is the first, default.
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files set claude permissions default" {
		t.Errorf("first: %v", got)
	}
	// Pretend default is now set: the next value loosens.
	p.files.v.Settings[2].Value, p.files.v.Settings[2].Set = "default", true
	n := len(src.ran)
	run("enter")
	if len(src.ran) != n || !strings.Contains(p.notice, "press enter again") {
		t.Fatalf("no question: %q %v", p.notice, src.ran[n:])
	}
	p.files.v.Settings[2].Value = "default"
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files set claude permissions bypassPermissions" {
		t.Errorf("second: %v", got)
	}
	// x asks once, then unsets.
	p.files.v.Settings[2].Set = true
	n = len(src.ran)
	run("x")
	if len(src.ran) != n {
		t.Error("x unset without asking")
	}
	run("x")
	if got := strings.Join(src.ran[n], " "); got != "files unset claude permissions" {
		t.Errorf("unset: %v", src.ran[n:])
	}
}

func TestFilesViewAdopt(t *testing.T) {
	_, src, run := filesPanel(t)
	run("f")
	run("a")
	found := false
	for _, r := range src.ran {
		found = found || strings.Join(r, " ") == "files adopt claude"
	}
	if !found {
		t.Errorf("ran: %v", src.ran)
	}
}
