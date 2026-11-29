package bg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Limits are limits.plan: what one plan takes of the runs nobody is
// watching. 0 turns a limit off.
type Limits struct {
	// Concurrent is how many may run on the plan at once, and PerHour how
	// many may start on it in an hour.
	Concurrent, PerHour int
	// Reserve is the share of each of the plan's windows, in percent,
	// left for you: no run starts on the plan while a window's reported
	// figure is past 100 minus this.
	Reserve int
}

// Start is one background run started on a plan.
type Start struct {
	Pool string `json:"pool"`
	At   string `json:"at"`
}

func startsPath(dir string) string { return filepath.Join(dir, "starts.json") }

// loadStarts reads the runs started on each plan in the hour before now.
func loadStarts(dir string, now time.Time) []Start {
	b, err := os.ReadFile(startsPath(dir))
	if err != nil {
		return nil
	}
	var all []Start
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	return lastHour(all, now)
}

func lastHour(all []Start, now time.Time) []Start {
	var out []Start
	for _, s := range all {
		if t, err := time.Parse(time.RFC3339, s.At); err == nil && now.Sub(t) < time.Hour && s.Pool != "" {
			out = append(out, s)
		}
	}
	return out
}

func saveStarts(dir string, starts []Start) error {
	if starts == nil {
		starts = []Start{}
	}
	b, err := json.Marshal(starts)
	if err != nil {
		return err
	}
	return statefile.WriteFile(startsPath(dir), b)
}

// NoRoom says, for each plan with no room for another background run
// now, why not. plans are the plans' readings, jobs every job there is,
// and starts the runs started in the last hour. A plan whose CLI reported
// no figure has no reserve AFK can check: only the other two limits hold
// for it.
func NoRoom(l Limits, plans []alerts.Reading, jobs []Job, starts []Start, now time.Time) map[string]string {
	out := map[string]string{}
	for _, p := range plans {
		if l.Concurrent > 0 {
			n := 0
			for _, j := range jobs {
				if j.Status == Running && j.Pool == p.Pool {
					n++
				}
			}
			if n >= l.Concurrent {
				out[p.Pool] = fmt.Sprintf("%s has %s running (limits.plan.concurrent is %d)", p.Name, runs(n), l.Concurrent)
				continue
			}
		}
		if l.PerHour > 0 {
			var at []time.Time
			for _, s := range starts {
				if t, err := time.Parse(time.RFC3339, s.At); err == nil && s.Pool == p.Pool && now.Sub(t) < time.Hour {
					at = append(at, t)
				}
			}
			if len(at) >= l.PerHour {
				sort.Slice(at, func(a, b int) bool { return at[a].Before(at[b]) })
				// The next may start when enough of them are an hour old.
				next := at[len(at)-l.PerHour].Add(time.Hour)
				out[p.Pool] = fmt.Sprintf("%s had %s started in the last hour (limits.plan.per_hour is %d); the next can start in %s", p.Name, runs(len(at)), l.PerHour, engine.Span(next.Sub(now)))
				continue
			}
		}
		if l.Reserve > 0 {
			top := 100 - float64(l.Reserve)
			for _, f := range alerts.Current(p, now) {
				if f.Used <= top {
					continue
				}
				why := fmt.Sprintf("%s has %.0f%% of %s used, and the last %d%% is kept for you (limits.plan.reserve)", p.Name, f.Used, alerts.WindowName(f.Window), l.Reserve)
				if !f.Resets.IsZero() && f.Resets.After(now) {
					why += "; it resets in " + engine.Span(f.Resets.Sub(now))
				}
				if a := engine.ReadAgo(stamp(p.Observed), now); a != "" {
					why += " (read " + a + ")"
				}
				out[p.Pool] = why
				break
			}
		}
	}
	return out
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return Stamp(t)
}

func runs(n int) string {
	if n == 1 {
		return "1 background run"
	}
	return fmt.Sprintf("%d background runs", n)
}

// Resetting are the plans with room whose window resets within
// within(window) with quota unused, soonest first: where a run queued
// with --when reset may go. A window with no reported reset time is never
// taken to be about to reset.
func Resetting(plans []alerts.Reading, noRoom map[string]string, within func(window string) time.Duration, now time.Time) []string {
	type soon struct {
		pool string
		at   time.Time
	}
	var out []soon
	for _, p := range plans {
		if _, full := noRoom[p.Pool]; full {
			continue
		}
		var best time.Time
		for _, f := range alerts.Current(p, now) {
			if f.Resets.IsZero() || !f.Resets.After(now) || f.Used >= 100 || f.Resets.Sub(now) > within(f.Window) {
				continue
			}
			if best.IsZero() || f.Resets.Before(best) {
				best = f.Resets
			}
		}
		if !best.IsZero() {
			out = append(out, soon{p.Pool, best})
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].at.Before(out[b].at) })
	pools := make([]string, len(out))
	for i, s := range out {
		pools[i] = s.pool
	}
	return pools
}

// Reasons are the reasons NoRoom gave, one sentence, in plan order.
func Reasons(noRoom map[string]string) string {
	keys := make([]string, 0, len(noRoom))
	for k := range noRoom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = noRoom[k]
	}
	return strings.Join(parts, "; ")
}
