package router

import (
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// A newer run's 5-hour figure doesn't lift a seat's monthly cap that is
// still in force; a cap that has reset is no limit any more.
func TestPlanCapsOutlastANewerRun(t *testing.T) {
	now := int64(1_000_000)
	run := quota{OK: true, Source: "claude_rate_limit_event", UsedPct: 10, Window: "5h", FetchedEpochRaw: now}
	st := HarnessState{AskedAt: now - 60, Windows: []harness.Window{{Label: "Usage credits", Period: harness.PeriodMonthly, UsedPct: 100, ResetsAt: now + 86400}}}
	q := withPlanCaps(run, st, "claude_usage_command", now)
	if q.UsedPct != 100 || q.ResetsAtEpoch == nil || q.Window != "" || q.Source != "claude_usage_command" || q.FetchedEpochRaw != now-60 {
		t.Errorf("q = %+v", q)
	}
	st.Windows[0].ResetsAt = now - 1
	if q := withPlanCaps(run, st, "claude_usage_command", now); q.UsedPct != 10 || q.Window != "5h" {
		t.Errorf("after reset q = %+v", q)
	}
	// A workspace stop has no reset: it holds against an older reading,
	// and a newer one is what ends it.
	st.Windows = []harness.Window{{Label: "Workspace limit", UsedPct: 100}}
	older := run
	older.FetchedEpochRaw = now - 120
	if q := withPlanCaps(older, st, "claude_usage_command", now); q.UsedPct != 100 || q.ResetsAtEpoch != nil {
		t.Errorf("stop q = %+v", q)
	}
	if q := withPlanCaps(run, st, "claude_usage_command", now); q.UsedPct != 10 {
		t.Errorf("stop after a newer reading q = %+v", q)
	}
	// No figure: left to the account's own reading.
	if q := withPlanCaps(quota{}, st, "claude_usage_command", now); q.OK {
		t.Errorf("empty q = %+v", q)
	}
}
