package core

import (
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

func TestReadingsAreMeasuredWindowsOnly(t *testing.T) {
	s := func(v string) *string { return &v }
	f := func(v float64) *float64 { return &v }
	p := &router.Probe{Pools: map[string]router.Pool{
		"anthropic-max": {ObservedAt: s("2026-11-07T10:00:00Z"), Plan: "Max", FiveHourUsedPct: f(30), FiveHourResetsAt: s("2026-11-07T12:00:00Z"), WeeklyUsedPct: f(60), WeeklyResetsAt: s("2026-11-08T09:00:00Z")},
		"openai-plus":   {ObservedAt: s("2026-11-07T10:00:00Z"), Window: "5h", UsedPct: f(80), ResetsAt: s("2026-11-07T11:00:00Z")},
		"grok-plan":     {UsedPct: f(50), ResetsAt: s("2026-11-07T11:00:00Z"), Window: "5h"}, // no observation time
		"agy-plan":      {ObservedAt: s("2026-11-07T10:00:00Z"), WeeklyUsedPct: f(10)},       // no reset
		// Antigravity's figures are its fullest model group's.
		"antigravity-pool": {ObservedAt: s("2026-11-07T10:00:00Z"), WeeklyUsedPct: f(10), WeeklyResetsAt: s("2026-11-08T09:00:00Z")},
	}}
	got := Readings(p)
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	if got[0].Pool != "anthropic-max" || got[0].Window != "5h" || got[0].Plan != "Max" || got[1].Window != "weekly" || got[1].UsedPct != 60 {
		t.Errorf("claude: %+v %+v", got[0], got[1])
	}
	if got[2].Pool != "openai-plus" || got[2].Window != "5h" || got[2].UsedPct != 80 {
		t.Errorf("codex: %+v", got[2])
	}
}

func TestReadingsKeepModelLimitsApart(t *testing.T) {
	s := func(v string) *string { return &v }
	f := func(v float64) *float64 { return &v }
	p := &router.Probe{Pools: map[string]router.Pool{
		"anthropic-max": {ObservedAt: s("2026-11-07T10:00:00Z"), WeeklyUsedPct: f(40), WeeklyResetsAt: s("2026-11-08T09:00:00Z"), ModelLimits: []router.ModelLimit{
			{Model: "Fable", Window: "weekly", UsedPct: f(72), ResetsAt: s("2026-11-08T09:00:00Z")},
			{Model: "Fable", Window: "weekly", ResetsAt: s("2026-11-08T09:00:00Z")}, // reset since: no figure
			{Model: "Other", UsedPct: f(5), ResetsAt: s("2026-11-08T09:00:00Z")},    // no length given
		}},
		// No time read at all: nothing to keep.
		"other-pool": {ModelLimits: []router.ModelLimit{{Model: "Big", Window: "weekly", UsedPct: f(9), ResetsAt: s("2026-11-08T09:00:00Z")}}},
	}}
	got := Readings(p)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	if got[0].Limit != "" || got[0].UsedPct != 40 {
		t.Errorf("plan window: %+v", got[0])
	}
	if got[1].Limit != "Fable" || got[1].Window != "weekly" || got[1].UsedPct != 72 || got[1].ObservedAt != "2026-11-07T10:00:00Z" {
		t.Errorf("Fable: %+v", got[1])
	}
}

// A seat's monthly cap is kept by its name, at the time the CLI reported
// it, and not once its month has reset.
func TestReadingsKeepMonthlyCapsAtTheirOwnTime(t *testing.T) {
	s := func(v string) *string { return &v }
	f := func(v float64) *float64 { return &v }
	now := time.Now().Unix()
	asked := now - 600
	p := &router.Probe{
		Pools: map[string]router.Pool{"openai-plus": {ObservedAt: s(time.Unix(now, 0).UTC().Format(time.RFC3339)), UsedPct: f(25)}},
		Harnesses: map[string]router.HarnessState{"codex": {AskedAt: asked, Windows: []harness.Window{
			{Label: "Monthly credit limit", Period: harness.PeriodMonthly, UsedPct: 25, ResetsAt: now + 86400},
			{Label: "Old cap", Period: harness.PeriodMonthly, UsedPct: 90, ResetsAt: now - 60},
		}}},
	}
	got := Readings(p)
	if len(got) != 1 || got[0].Limit != "Monthly credit limit" || !got[0].WholePlan || got[0].Window != "monthly" || got[0].ObservedAt != time.Unix(asked, 0).UTC().Format(time.RFC3339) {
		t.Errorf("%+v", got)
	}
}
