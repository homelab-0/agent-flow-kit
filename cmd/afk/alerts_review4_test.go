package main

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// A simulated Claude plan with three windows (five_hour, seven_day and
// one Claude doesn't name here), read by afk -p runs at random times and
// looked at by afk pools check every few minutes, through the real
// pipeline: ParseClaudeUsage, RecordPlanUsage, the probe, Evaluate, Fresh.
func TestRandomClaudeRunsThroughPoolsCheck(t *testing.T) {
	type win struct {
		name  string
		label string
		len   time.Duration
		off   time.Duration
	}
	wins := []win{
		{"five_hour", "of the 5-hour window used", 5 * time.Hour, 0},
		{"seven_day", "of the weekly window used", 7 * 24 * time.Hour, 0},
		{"seven_day_opus", "of the plan's limit used", 31 * time.Hour, 0},
	}
	for seed := int64(1); seed <= 4; seed++ {
		rng := rand.New(rand.NewSource(seed))
		t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
		for i := range wins {
			wins[i].off = time.Duration(rng.Intn(int(wins[i].len/time.Minute))) * time.Minute
		}
		rate := map[[2]int]float64{}
		idx := func(i int, at time.Time) (int, time.Time) {
			d := at.Sub(t0) + wins[i].off
			k := int(d / wins[i].len)
			return k, t0.Add(time.Duration(k+1)*wins[i].len - wins[i].off)
		}
		used := func(i int, at time.Time) float64 {
			k, end := idx(i, at)
			r, ok := rate[[2]int{i, k}]
			if !ok {
				r = rng.Float64() * 1.6 // of the window, per window
				rate[[2]int{i, k}] = r
			}
			u := r * float64(at.Sub(end.Add(-wins[i].len))) / float64(wins[i].len)
			if u > 0.99 {
				u = 0.99
			}
			return float64(int(u*100)) / 100
		}
		now := t0
		c := usageCore(t, now, router.PlanUsage{})
		c.Now = func() time.Time { return now }
		usage := c.Getenv("AFK_PLAN_USAGE_FILE")
		type last struct {
			k    int
			pct  float64
			end  time.Time
			main bool
		}
		var read [3]last
		haveRead := false
		told := map[[3]int]bool{} // window, index, threshold
		thr := func(p float64) int {
			switch {
			case p >= 95:
				return 95
			case p >= 80:
				return 80
			}
			return 0
		}
		for step := 0; step < 250; step++ {
			now = now.Add(time.Duration(2+rng.Intn(40)) * time.Minute)
			if rng.Intn(3) == 0 {
				var parts []string
				fullest := -1.0
				for i, w := range wins {
					k, end := idx(i, now)
					u := used(i, now)
					read[i] = last{k: k, pct: u * 100, end: end}
					if u > fullest {
						fullest = u
					}
					parts = append(parts, fmt.Sprintf(`"%s":{"utilization":%.2f,"resetsAt":%d}`, w.name, u, end.Unix()))
				}
				ev := `{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{` + strings.Join(parts, ",") + `}}}`
				u, ok := router.ParseClaudeUsage([]byte(ev), now)
				if !ok {
					t.Fatal("no reading")
				}
				if err := router.RecordPlanUsage(usage, "anthropic-max", u); err != nil {
					t.Fatal(err)
				}
				haveRead = true
			}
			got := check(t, c)
			for _, l := range strings.Split(strings.TrimSpace(got), "\n") {
				if l == "" || !strings.Contains(l, "% of ") {
					continue
				}
				for i, w := range wins {
					if !strings.Contains(l, w.label) {
						continue
					}
					var p float64
					fmt.Sscanf(strings.TrimPrefix(l, "claude: "), "%f%%", &p)
					if !haveRead || p != read[i].pct {
						t.Fatalf("seed %d step %d %s: %q is not the figure Claude reported for that window (%v%%)", seed, step, now.Format("Jan 2 15:04"), l, read[i].pct)
					}
					if !read[i].end.After(now) {
						t.Fatalf("seed %d step %d %s: %q is of a window that reset at %s", seed, step, now.Format("Jan 2 15:04"), l, read[i].end.Format("Jan 2 15:04"))
					}
					key := [3]int{i, read[i].k, thr(p)}
					if told[key] || (thr(p) == 80 && told[[3]int{i, read[i].k, 95}]) {
						t.Fatalf("seed %d step %d %s: told again: %q", seed, step, now.Format("Jan 2 15:04"), l)
					}
					told[key] = true
				}
			}
			// Never lost: a named window's own figure, still in its window.
			for i := 0; i < 2 && haveRead; i++ {
				th := thr(read[i].pct)
				if th == 0 || !read[i].end.After(now) {
					continue
				}
				if !told[[3]int{i, read[i].k, th}] && !(th == 80 && told[[3]int{i, read[i].k, 95}]) {
					t.Fatalf("seed %d step %d %s: %s at %v%% (resets %s) was never told; this check said %q", seed, step, now.Format("Jan 2 15:04"), wins[i].name, read[i].pct, read[i].end.Format("Jan 2 15:04"), got)
				}
			}
		}
	}
}

// The TUI marks an alert with the time it ASKED at (tuiAlerts keeps `now`
// for the closure), not the time it drew the line. The branch's tests for
// a late mark (TestAMarkAfterTheWindowEndedWritesNothing,
// TestALateMarkLeavesANewerRecordWithoutAReset) pass the later time, which
// no caller does. With the time the TUI really passes, a line drawn late
// writes the old window's record over the next window's, the record is
// dropped as over on the next look, and the next window's alert is shown
// a second time.
func TestATUILineDrawnLateDoesNotBringBackTheNextWindowsAlert(t *testing.T) {
	c := panelCore(t)
	env := map[string]string{"AFK_LOCAL_ENGINES": "off", "XDG_STATE_HOME": filepath.Join(c.Home, "state")}
	c.Getenv = func(k string) string { return env[k] }
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	now := t0
	c.Now = func() time.Time { return now }
	codex := func(used float64, resets time.Time, read time.Time) *engine.Pools {
		p := engine.Pool{UsedPct: &used, FiveHourUsedPct: &used, UsageWindow: "5h", QuotaSource: "codex_rate_limits", ObservedAt: read.Format(time.RFC3339)}
		if !resets.IsZero() {
			p.ResetsAt, p.FiveHourResetsAt = resets.Format(time.RFC3339), resets.Format(time.RFC3339)
		}
		return &engine.Pools{Pools: map[string]engine.Pool{"openai-plus": p}}
	}
	ctx := context.Background()
	// 12:00, one AFK: 85% of the 5-hour window, which resets at 13:00.
	// A tab is open over the composer, so the line isn't drawn yet.
	linesA, drawnA := tuiAlerts(ctx, c, codex(85, t0.Add(time.Hour), t0))
	if len(linesA) != 1 || drawnA == nil {
		t.Fatalf("first AFK: %q", linesA)
	}
	// 14:00, a second AFK, in the next window: Codex's figure comes with
	// no reset time. Its line is drawn at once.
	now = t0.Add(2 * time.Hour)
	next := codex(88, time.Time{}, now)
	linesB, drawnB := tuiAlerts(ctx, c, next)
	if len(linesB) != 1 || drawnB == nil {
		t.Fatalf("second AFK: %q", linesB)
	}
	drawnB(linesB)
	// 14:01: the first AFK's tab is closed and its line is drawn.
	now = now.Add(time.Minute)
	drawnA(linesA)
	// 14:02 and 14:03: AFK is started again.
	for i := 0; i < 2; i++ {
		now = now.Add(time.Minute)
		lines, drawn := tuiAlerts(ctx, c, next)
		if len(lines) != 0 {
			t.Errorf("%s: the next window's alert, drawn at 14:00, is shown again: %q", now.Format("15:04"), lines)
		}
		if drawn != nil {
			drawn(lines)
		}
	}
}
