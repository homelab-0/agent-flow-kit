package core

import (
	"testing"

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
