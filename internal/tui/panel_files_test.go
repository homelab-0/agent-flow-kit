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
	if !strings.Contains(panelText(p), "f files") {
		t.Errorf("the Harnesses tab should offer f:\n%s", panelText(p))
	}
	run("f")
	s := panelText(p)
	for _, want := range []string{"Claude Code · its own files", "FILES", "▌ instructions", "120 bytes · 4 lines", "changed outside AFK", "agent reviewer", "Code Reviewer", "model sonnet", "SETTINGS", "model", "opus", "(unset)", "Other settings, to change in claude: env, hooks", "x unset · forget"} {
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

func TestFilesViewTypingAColonStaysInTheValue(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	run("down")
	run("down") // model
	run("enter")
	run("ctrl+u")
	for _, k := range []string{"q", "w", ":", "8", "/", "b"} {
		run(k)
	}
	if p.pal != nil || p.typing || p.files.text != "qw:8/b" {
		t.Fatalf("pal=%v filter=%v text=%q", p.pal != nil, p.typing, p.files.text)
	}
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files set claude model qw:8/b" {
		t.Errorf("%v", got)
	}
}

func TestFilesViewTypedLooseningValueTakesASecondEnter(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	p.files.v.Settings[0].Loosens = []string{"yolo"}
	run("down")
	run("down") // model
	run("enter")
	run("ctrl+u")
	for _, k := range []string{"y", "o", "l", "o"} {
		run(k)
	}
	n := len(src.ran)
	run("enter")
	if len(src.ran) != n || !strings.Contains(p.notice, "press enter again") || p.files.typing == "" {
		t.Fatalf("no question: %q %v", p.notice, src.ran[n:])
	}
	run("enter")
	if got := strings.Join(src.ran[n], " "); got != "files set claude model yolo" {
		t.Errorf("%v", src.ran[n:])
	}
}

func TestFilesViewIgnoresAnOldCLIsReload(t *testing.T) {
	p, _, run := filesPanel(t)
	run("f")
	p.files.v.Harness = "codex" // the view moved on to another CLI
	if cmd := p.Update(filesDoneMsg{panel: p.id, text: "done", harness: "claude"}); cmd != nil {
		t.Error("reloaded the other CLI's files")
	}
}

func TestALateListingDoesntReopenTheFilesView(t *testing.T) {
	p, _, run := filesPanel(t)
	run("f")
	reload := p.filesLoad("claude") // a reload on its way
	p.Update(key("esc"))
	p.Update(reload())
	if p.files != nil {
		t.Error("a listing that arrived after esc opened the view again")
	}
	first := p.Update(key("f"))
	p.Update(key("3")) // another tab and back before it arrived
	p.Update(key("2"))
	p.Update(first())
	if p.files != nil {
		t.Error("a listing that arrived on another tab opened the view")
	}
}

func TestAReloadKeepsTheChangesNotice(t *testing.T) {
	p, _, run := filesPanel(t)
	run("f")
	p.Update(filesDoneMsg{panel: p.id, text: "Adopted 2 files", harness: "claude"})
	p.Update(p.filesLoad("claude")())
	if p.notice != "Adopted 2 files" {
		t.Errorf("notice after the reload: %q", p.notice)
	}
}

func TestHarnessesTabAdoptRunsInTheTerminal(t *testing.T) {
	p, src, _ := filesPanel(t)
	if !strings.Contains(panelText(p), "o adopt") {
		t.Errorf("no hint:\n%s", panelText(p))
	}
	p.Update(key("o"))
	if len(src.cmds) == 0 || strings.Join(src.cmds[len(src.cmds)-1], " ") != "harness adopt" {
		t.Errorf("cmds: %v", src.cmds)
	}
}

func TestFilesViewTurnsExtensionsOnAndOff(t *testing.T) {
	p, src, run := filesPanel(t)
	run("f")
	for i := 0; i < 5; i++ { // two files, three settings
		run("down")
	}
	s := panelText(p)
	for _, want := range []string{"EXTENSIONS", "hook Stop#a1b2c3", "runs notify-send done", "plugin tidy@market", "this project", "1.2.0", "switch it in claude", "disableAllHooks", "↵ on · off"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q:\n%s", want, s)
		}
	}
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files ext-off claude hook user Stop#a1b2c3 ~/.claude/settings.json" {
		t.Errorf("off: %v", src.ran)
	}
	run("down")
	run("enter")
	if got := strings.Join(src.ran[len(src.ran)-2], " "); got != "files ext-on claude plugin project tidy@market " {
		t.Errorf("on: %v", src.ran)
	}
	run("down")
	n := len(src.ran)
	run("enter")
	if len(src.ran) != n || !strings.Contains(p.notice, "only lists") {
		t.Errorf("a listed-only kind was switched: %v %q", src.ran[n:], p.notice)
	}
}
