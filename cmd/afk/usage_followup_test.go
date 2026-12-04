package main

import (
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// Only the CLI's own status command says "signed out"; a login file that
// isn't there is just that.
func TestSignedOutIsTheCLIsWord(t *testing.T) {
	if got := signInText(harness.Info{Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByStatus}); got != "signed out" {
		t.Errorf("status said out: %q", got)
	}
	if got := signInText(harness.Info{Name: "pi", Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByFile}); got != "no login on disk" {
		t.Errorf("no file: %q", got)
	}
	// Grok and Antigravity keep their login only in that file: the router
	// counts them signed out, and so does every tab.
	for _, h := range []string{"grok", "agy"} {
		if got := signInText(harness.Info{Name: h, Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByFile}); got != "signed out" {
			t.Errorf("%s with no file: %q", h, got)
		}
	}
}

// A plan split into one group of models alone shows the group as the
// plan's own figure, once; two groups each get a row.
func TestOneGroupIsThePlan(t *testing.T) {
	now := time.Now()
	reset := now.Add(48 * time.Hour).Unix()
	one := []harness.Window{{Scope: "Gemini Models", Minutes: 10080, UsedPct: 2, ResetsAt: reset}}
	if rows := groupLimitRows(one, now); len(rows) != 0 {
		t.Errorf("one group got rows: %+v", rows)
	}
	var row tui.PlanRow
	planWindows(&row, one, now)
	if row.Week == nil || *row.Week != 98 || row.ResetsWindow != "weekly" {
		t.Errorf("one group's figure isn't the plan's: %+v", row)
	}
	two := append(one, harness.Window{Scope: "Claude Models", Minutes: 10080, UsedPct: 40, ResetsAt: reset})
	if rows := groupLimitRows(two, now); len(rows) != 2 {
		t.Errorf("two groups: %+v", rows)
	}
	row = tui.PlanRow{}
	planWindows(&row, two, now)
	if row.Week != nil {
		t.Errorf("two groups made a plan figure: %+v", row)
	}
}

func TestModelLimitTextGivesTheReset(t *testing.T) {
	used, at := 100.0, "2026-12-04T21:00:00Z"
	got := modelLimitText(router.ModelLimit{Model: "Fable", Window: "weekly", UsedPct: &used, ResetsAt: &at, RoutedAround: true}, time.UTC)
	if !strings.Contains(got, "resets Fri Dec 4 21:00") || !strings.Contains(got, "doesn't route to Fable") {
		t.Errorf("%q", got)
	}
}

// A saved login its CLI says it can't use reads "login expired".
func TestSignInTextExpired(t *testing.T) {
	h := harness.Info{Name: "grok", Auth: harness.AuthSignedOut, AuthChecked: harness.AuthByStatus, AuthExpired: true}
	if got := signInText(h); got != "login expired" {
		t.Fatalf("expired login: %q", got)
	}
}
