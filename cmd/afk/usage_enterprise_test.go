package main

import (
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

// A company seat's monthly cap is a line of its own on the card, by the
// vendor's name, and the card says the plan has no 5-hour or weekly
// window rather than "unknown".
func TestMonthlyCapOnThePlanCard(t *testing.T) {
	now := time.Unix(1797000000, 0)
	ws := []harness.Window{{Label: "Monthly credit limit", Period: harness.PeriodMonthly, UsedPct: 12, ResetsAt: 1798761600, Amount: "120.5 of 1000 credits"}}
	rows := labelLimitRows(ws, now)
	if len(rows) != 1 || rows[0].Label != "Monthly credit limit" || rows[0].Window != "monthly" || !rows[0].Plan || rows[0].Detail != "120.5 of 1000 credits" || rows[0].Left == nil || *rows[0].Left != 88 {
		t.Fatalf("rows = %+v", rows)
	}
	if groupLimitRows(ws, now) != nil {
		t.Error("a named cap was taken for a group of models")
	}
	var row tui.PlanRow
	planWindows(&row, ws, now)
	if row.FiveHour != nil || row.Week != nil || !row.NoFiveHour || !row.NoWeek {
		t.Errorf("card = %+v", row)
	}
	// Past its reset the figure no longer holds.
	if r := labelLimitRows(ws, time.Unix(1798761601, 0)); r[0].Left != nil {
		t.Errorf("a reset cap kept its figure: %+v", r[0])
	}
	got := labelLimitText(ws[0], now, time.UTC)
	if !strings.HasPrefix(got, "Monthly credit limit 12% used (120.5 of 1000 credits, resets ") {
		t.Errorf("pools text = %q", got)
	}
}
