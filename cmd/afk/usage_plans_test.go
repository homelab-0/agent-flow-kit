package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// The Plans view has a card for every installed CLI that isn't signed
// out, with what its CLI reported, and Claude's card shows its weekly
// Fable limit beside the plan's own week.
func TestEveryInstalledCLIGetsAPlanCard(t *testing.T) {
	c := panelCore(t)
	installed := map[string]bool{"claude": true, "devin": true, "copilot": true, "kimi": true, "kiro": true}
	c.Installed = func(h string) bool { return installed[h] }
	reset := time.Now().Add(30 * time.Hour).Unix()
	c.Accounts = func(_ context.Context, h string) (harness.Account, bool) {
		switch h {
		case "claude":
			return harness.Account{Plan: "max_20x", UsageSource: harness.SourceVendor, At: time.Now().Unix(),
				Windows:      []harness.Window{{Minutes: 10080, UsedPct: 83, ResetsAt: reset}},
				ModelWindows: []harness.Window{{Minutes: 10080, UsedPct: 100, ResetsAt: reset, Model: "Fable"}},
			}, true
		case "devin":
			return harness.Account{Plan: "Teams", UsageNote: "Devin CLI shows no plan usage outside its app", At: time.Now().Unix()}, true
		case "copilot":
			return harness.Account{UsageNote: "Copilot shows plan usage only inside copilot, with /usage", At: time.Now().Unix()}, true
		}
		return harness.Account{}, false
	}
	s := newPanelSource(c, "")
	s.discover = func(context.Context) harness.Report {
		return harness.Report{Harnesses: []harness.Info{
			{Name: "claude", Display: "Claude Code", Installed: true, Auth: harness.AuthOK, AuthChecked: harness.AuthByStatus},
			{Name: "devin", Display: "Devin CLI", Installed: true, Auth: harness.AuthOK, AuthChecked: harness.AuthByStatus},
			{Name: "copilot", Display: "GitHub Copilot CLI", Installed: true, Auth: harness.AuthOK, AuthChecked: harness.AuthByFile},
			{Name: "kimi", Display: "Kimi Code", Installed: true, Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByStatus},
			{Name: "qwen", Display: "Qwen Code", Installed: false},
			// No login on disk says nothing for sure (it may be in a
			// keyring): the card stays.
			{Name: "kiro", Display: "Kiro CLI", Installed: true, Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByFile},
		}}
	}
	v, err := s.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]tui.PlanRow{}
	var order []string
	for _, p := range v.Plans {
		byName[p.Harness] = p
		order = append(order, p.Harness)
	}
	if strings.Join(order, ",") != "claude,devin,copilot,kiro" {
		t.Fatalf("cards %v, want claude, devin, copilot, kiro (kimi says it is signed out, qwen isn't installed)", order)
	}
	if len(v.SignedOut) != 1 || v.SignedOut[0] != "Kimi Code" {
		t.Errorf("signed out = %v", v.SignedOut)
	}
	cl := byName["claude"]
	if cl.Week == nil || *cl.Week != 17 {
		t.Errorf("Claude's week = %v, want 17%% left (the plan's own, not Fable's)", cl.Week)
	}
	if len(cl.Limits) != 1 || cl.Limits[0].Label != "Fable" || cl.Limits[0].Window != "weekly" || cl.Limits[0].Left == nil || *cl.Limits[0].Left != 0 || !cl.Limits[0].Avoided {
		t.Errorf("Claude's limits = %+v", cl.Limits)
	}
	d := byName["devin"]
	if d.Plan != "Devin CLI · Teams" || d.SignIn != "signed in" || d.Note != "Devin CLI shows no plan usage outside its app" || d.Week != nil {
		t.Errorf("Devin card = %+v", d)
	}
	cp := byName["copilot"]
	if cp.Plan != "GitHub Copilot CLI" || cp.SignIn != "login on disk" || !strings.Contains(cp.Note, "/usage") {
		t.Errorf("Copilot card = %+v", cp)
	}
}
