package tui

import (
	"strings"
	"testing"
)

func TestVerifyNextTask(t *testing.T) {
	m, _ := composeModel(t, 80, false)
	m.opt.RunHere = true
	typeText(m, "/verify fix go")
	press(m, "enter")
	if !m.verify.Fix || m.Decision().RunHere || !strings.Contains(m.Render(), "1 repair") {
		t.Fatal(m.Render())
	}
	typeText(m, "/verify off")
	press(m, "enter")
	if m.verify.Preset != "" {
		t.Fatal("still armed")
	}
	typeText(m, "/verify go ; echo injected")
	press(m, "enter")
	if m.verify.Preset != "" {
		t.Fatal("accepted arbitrary check")
	}
	typeText(m, "/verify go")
	press(m, "enter")
	typeText(m, "fix parser")
	press(m, "ctrl+o")
	if m.Decision().RunHere || m.cin.Value() != "fix parser" {
		t.Fatal("lost prompt")
	}
	press(m, "enter")
	d := m.Decision()
	if !d.RunHere || d.Verify.Command() != "go test ./..." || d.Verify.Fix || d.Prompt != "fix parser" {
		t.Fatalf("%+v", d)
	}
}

func TestVerifyTrustAndClear(t *testing.T) {
	m, _ := composeModel(t, 64, false)
	m.opt.RunHere = true
	m.opt.CanVerify = func() bool { return false }
	typeText(m, "/verify fix go")
	press(m, "enter")
	if m.verify.Preset != "" || !strings.Contains(m.notice, "Trusted folders") {
		t.Fatal(m.Render())
	}
	m.opt.CanVerify = func() bool { return true }
	for _, cmd := range []string{"/new", "/clear"} {
		typeText(m, "/verify fix go")
		press(m, "enter")
		typeText(m, cmd)
		press(m, "enter")
		if m.verify.Preset != "" {
			t.Fatal(m.Render())
		}
	}
}
