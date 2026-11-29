package bg

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
)

func pct(f float64) *float64 { return &f }

func TestNoRoomForEachLimit(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	plans := []alerts.Reading{
		{Pool: "anthropic-max", Name: "claude"},
		{Pool: "openai-plus", Name: "codex"},
		{Pool: "xai-grok", Name: "grok", Window: "weekly", UsedPct: pct(75), Resets: now.Add(26 * time.Hour), Observed: now.Add(-time.Minute)},
		// No figure: no reserve to check.
		{Pool: "antigravity-pool", Name: "agy"},
	}
	jobs := []Job{{ID: "a", Status: Running, Pool: "anthropic-max"}, {ID: "b", Status: Done, Pool: "openai-plus"}}
	starts := []Start{
		{Pool: "openai-plus", At: Stamp(now.Add(-50 * time.Minute))},
		{Pool: "openai-plus", At: Stamp(now.Add(-10 * time.Minute))},
		// Over an hour ago: doesn't count.
		{Pool: "openai-plus", At: Stamp(now.Add(-61 * time.Minute))},
	}
	got := NoRoom(Limits{Concurrent: 1, PerHour: 2, Reserve: 30}, plans, jobs, starts, now)
	if len(got) != 3 {
		t.Fatalf("%v", got)
	}
	if !strings.Contains(got["anthropic-max"], "1 background run running (limits.plan.concurrent is 1)") {
		t.Errorf("concurrent: %q", got["anthropic-max"])
	}
	if !strings.Contains(got["openai-plus"], "2 background runs started in the last hour") || !strings.Contains(got["openai-plus"], "next can start in 10m") {
		t.Errorf("per hour: %q", got["openai-plus"])
	}
	if !strings.Contains(got["xai-grok"], "75% of the weekly window used, and the last 30% is kept for you") || !strings.Contains(got["xai-grok"], "resets in 26h") {
		t.Errorf("reserve: %q", got["xai-grok"])
	}
	// Off is off.
	if got := NoRoom(Limits{}, plans, jobs, starts, now); len(got) != 0 {
		t.Errorf("no limits: %v", got)
	}
	// A window that has reset since the figure was read says nothing.
	old := []alerts.Reading{{Pool: "xai-grok", Name: "grok", Window: "weekly", UsedPct: pct(99), Resets: now.Add(-time.Hour)}}
	if got := NoRoom(Limits{Reserve: 30}, old, nil, nil, now); len(got) != 0 {
		t.Errorf("a reset window: %v", got)
	}
	// At the line is still room.
	at := []alerts.Reading{{Pool: "xai-grok", Name: "grok", UsedPct: pct(70)}}
	if got := NoRoom(Limits{Reserve: 30}, at, nil, nil, now); len(got) != 0 {
		t.Errorf("at 70%%: %v", got)
	}
}

func TestResettingPlans(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	within := func(w string) time.Duration {
		if w == "5h" {
			return 75 * time.Minute
		}
		return 6 * time.Hour
	}
	plans := []alerts.Reading{
		{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: pct(20), Resets: now.Add(time.Hour)},
		{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: pct(20), Resets: now.Add(2 * time.Hour)},
		{Pool: "xai-grok", Name: "grok", Window: "weekly", UsedPct: pct(10), Resets: now.Add(30 * time.Minute)},
		{Pool: "antigravity-pool", Name: "agy", Window: "weekly", UsedPct: pct(10)},
		{Pool: "spent", Name: "spent", Window: "weekly", UsedPct: pct(100), Resets: now.Add(time.Minute)},
	}
	got := Resetting(plans, nil, within, now)
	if strings.Join(got, ",") != "xai-grok,anthropic-max" {
		t.Errorf("%v", got)
	}
	if got := Resetting(plans, map[string]string{"xai-grok": "full"}, within, now); strings.Join(got, ",") != "anthropic-max" {
		t.Errorf("with grok full: %v", got)
	}
}

// Two queued jobs on one plan, at one run a plan at a time, run one after
// the other; the second says why it waits.
func TestTwoQueuedJobsOnOnePlanRunInTurn(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	queue(t, dir, "r-2")
	plans := []alerts.Reading{{Pool: "anthropic-max", Name: "claude"}}
	var mu sync.Mutex
	running, most := 0, 0
	release := make(chan struct{})
	sawWait := make(chan string, 1)
	s := &Supervisor{Dir: dir, Recheck: time.Hour,
		Admit: func(_ context.Context, j Job, jobs []Job, starts []Start) (Job, string) {
			if full := NoRoom(Limits{Concurrent: 1}, plans, jobs, starts, time.Now()); len(full) > 0 {
				return j, "no plan has room: " + Reasons(full)
			}
			j.Pool = "anthropic-max"
			return j, ""
		},
		Run: func(_ context.Context, j Job) Job {
			mu.Lock()
			running++
			if running > most {
				most = running
			}
			first := running == 1 && j.ID == "r-1"
			mu.Unlock()
			if first {
				// Hold the first until the second is seen waiting.
				<-release
			}
			mu.Lock()
			running--
			mu.Unlock()
			j.Status = Done
			return j
		}}
	done := serve(t, s)
	deadline := time.After(5 * time.Second)
	for waiting := ""; waiting == ""; {
		select {
		case <-deadline:
			t.Fatal("the second job never said it waits")
		case <-time.After(10 * time.Millisecond):
		}
		for _, id := range []string{"r-1", "r-2"} {
			if j := mustLoad(t, dir, id); j.Status == Queued && j.Waiting != "" {
				waiting = j.Waiting
				sawWait <- waiting
			}
		}
	}
	if w := <-sawWait; !strings.Contains(w, "claude has 1 background run running") {
		t.Errorf("waiting: %q", w)
	}
	close(release)
	wait(t, done)
	for _, id := range []string{"r-1", "r-2"} {
		if j := mustLoad(t, dir, id); j.Status != Done || j.Pool != "anthropic-max" || j.Waiting != "" {
			t.Errorf("%s: %+v", id, j)
		}
	}
	if most != 1 {
		t.Errorf("%d ran at once", most)
	}
	if st := loadStarts(dir, time.Now()); len(st) != 2 || st[0].Pool != "anthropic-max" {
		t.Errorf("starts %+v", st)
	}
}

func TestAPanickingAdmitHoldsTheJob(t *testing.T) {
	dir := t.TempDir()
	queue(t, dir, "r-1")
	ctx, cancel := context.WithCancel(context.Background())
	s := &Supervisor{Dir: dir, Poll: 10 * time.Millisecond, Recheck: time.Hour,
		Admit: func(context.Context, Job, []Job, []Start) (Job, string) { panic("boom") },
		Run:   func(_ context.Context, j Job) Job { t.Error("it ran"); return j }}
	ended := make(chan struct{})
	go func() { s.Serve(ctx); close(ended) }()
	defer func() { cancel(); <-ended }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if j := mustLoad(t, dir, "r-1"); strings.Contains(j.Waiting, "boom") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the job didn't say why it waits")
}

// Queued jobs are admitted oldest first, and a job asked to stop while it
// was being admitted never starts.
func TestAdmissionIsOldestFirstAndHonoursAStop(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"r-1", "r-2", "r-3"} {
		if err := Save(dir, Job{ID: id, Prompt: "p", Status: Queued, Created: Stamp(base.Add(time.Duration(i) * time.Minute))}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var order []string
	s := &Supervisor{Dir: dir, Recheck: time.Hour,
		Admit: func(_ context.Context, j Job, jobs []Job, _ []Start) (Job, string) {
			if j.ID == "r-2" {
				_ = RequestStop(dir, j.ID)
			}
			for _, o := range jobs {
				if o.Status == Running {
					return j, "one at a time"
				}
			}
			return j, ""
		},
		Run: func(_ context.Context, j Job) Job {
			mu.Lock()
			order = append(order, j.ID)
			mu.Unlock()
			j.Status = Done
			return j
		}}
	wait(t, serve(t, s))
	if strings.Join(order, ",") != "r-1,r-3" {
		t.Errorf("ran %v", order)
	}
	if j := mustLoad(t, dir, "r-2"); j.Status != Stopped {
		t.Errorf("r-2: %+v", j)
	}
}

// A slow admission doesn't hold up a stop of a running job.
func TestASlowAdmissionDoesNotHoldUpAStop(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"r-1", "r-2"} {
		if err := Save(dir, Job{ID: id, Prompt: "p", Status: Queued, Created: Stamp(base.Add(time.Duration(i) * time.Minute))}); err != nil {
			t.Fatal(err)
		}
	}
	slow := make(chan struct{})
	s := &Supervisor{Dir: dir, Recheck: time.Hour,
		Admit: func(_ context.Context, j Job, _ []Job, _ []Start) (Job, string) {
			if j.ID == "r-2" {
				<-slow
			}
			return j, ""
		},
		Run: func(ctx context.Context, j Job) Job {
			if j.ID == "r-1" {
				<-ctx.Done()
				j.Status = Stopped
				return j
			}
			j.Status = Done
			return j
		}}
	done := serve(t, s)
	for deadline := time.Now().Add(5 * time.Second); mustLoad(t, dir, "r-1").Status != Running; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("r-1 never started")
		}
	}
	if err := RequestStop(dir, "r-1"); err != nil {
		t.Fatal(err)
	}
	stopped := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if mustLoad(t, dir, "r-1").Status == Stopped {
			stopped = true
			break
		}
	}
	close(slow)
	wait(t, done)
	if !stopped {
		t.Error("the stop waited for the admission")
	}
	if j := mustLoad(t, dir, "r-2"); j.Status != Done {
		t.Errorf("r-2: %+v", j)
	}
}

// An older job asked about again while a newer one's admission lands
// never starts beside it on a plan that takes one run at a time.
func TestAdmissionsInFlightKeepTheLimit(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	for i, id := range []string{"r-1", "r-2"} {
		if err := Save(dir, Job{ID: id, Prompt: "p", Status: Queued, Created: Stamp(base.Add(time.Duration(i) * time.Minute))}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	running, most, firstAsk := 0, 0, true
	s := &Supervisor{Dir: dir, Recheck: 20 * time.Millisecond,
		Admit: func(_ context.Context, j Job, jobs []Job, _ []Start) (Job, string) {
			mu.Lock()
			first := firstAsk && j.ID == "r-1"
			if first {
				firstAsk = false
			}
			mu.Unlock()
			if first {
				return j, "not yet"
			}
			if j.ID == "r-2" {
				time.Sleep(150 * time.Millisecond)
			}
			for _, o := range jobs {
				if o.Status == Running {
					return j, "one at a time"
				}
			}
			return j, ""
		},
		Run: func(_ context.Context, j Job) Job {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			j.Status = Done
			return j
		}}
	wait(t, serve(t, s))
	if most != 1 {
		t.Errorf("%d ran at once", most)
	}
	for _, id := range []string{"r-1", "r-2"} {
		if j := mustLoad(t, dir, id); j.Status != Done {
			t.Errorf("%s: %+v", id, j)
		}
	}
}
