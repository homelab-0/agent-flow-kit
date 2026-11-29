package alerts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// The pool's main figure belongs to a window the CLI did not name
// (UsageWindow ""), while the 5h and weekly figures are both lower. The
// alert says "the plan's limit" and names neither window.
func TestAWindowIsNeverGuessed(t *testing.T) {
	reset := t0.Add(40 * time.Hour).Format(time.RFC3339)
	p := engine.Pool{PoolID: "anthropic-max", UsedPct: f(90), UsageWindow: "", FiveHourUsedPct: f(30), WeeklyUsedPct: f(50), ResetsAt: reset, QuotaSource: "claude_rate_limit_event"}
	r := FromPool("claude", p)
	res := Evaluate([]Reading{r}, defaults, t0, time.UTC)
	for _, a := range res.Active {
		t.Logf("%s  %q", a.ID, a.Text)
	}
	if r.Window != "" {
		t.Errorf("FromPool named the window %q although the CLI named none and neither window is at 90%%", r.Window)
	}
	if got := ids(res.Active); got != "anthropic-max/limit/used:80" || !strings.Contains(res.Active[0].Text, "90% of the plan's limit used, resets in 40h") {
		t.Errorf("alerts %q %+v", got, res.Active)
	}
	// A figure with no window information at all is not called 5-hour.
	r2 := FromPool("agy", engine.Pool{PoolID: "antigravity-pool", UsedPct: f(90), QuotaSource: "agy_usage_command"})
	res2 := Evaluate([]Reading{r2}, defaults, t0, time.UTC)
	for _, a := range res2.Active {
		t.Logf("%s  %q", a.ID, a.Text)
	}
	if r2.Window != "" || ids(res2.Active) != "antigravity-pool/limit/used:80" {
		t.Errorf("a figure with no window named is called %q: %s", r2.Window, ids(res2.Active))
	}
	// An unnamed main figure that a named window's own figure already
	// covers is said once, under the window's name and with its reset.
	r3 := FromPool("claude", engine.Pool{PoolID: "anthropic-max", UsedPct: f(82), WeeklyUsedPct: f(82), WeeklyResetsAt: reset, ResetsAt: reset, QuotaSource: "claude_rate_limit_event"})
	res3 := Evaluate([]Reading{r3}, defaults, t0, time.UTC)
	if got := ids(res3.Active); got != "anthropic-max/weekly/used:80" || !strings.Contains(res3.Active[0].Text, "82% of the weekly window used, resets in 40h") {
		t.Errorf("said twice or without its reset: %q %+v", got, res3.Active)
	}
}

// For a figure with no known reset, a one-point dip under the upper
// threshold and back raises nothing again: the window's one record holds
// the highest threshold shown.
func TestADipOfAPointRaisesNothingAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	look := func(now time.Time, weeklyUsed float64) string {
		// 5h is the pool's main figure; weekly comes without a reset.
		r := Reading{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: f(99), Resets: now.Add(2 * time.Hour), FiveHourPct: f(99), WeeklyPct: f(weeklyUsed)}
		fresh, err := Fresh(path, ChannelDesktop, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range fresh {
			if a.Window == "weekly" {
				out = append(out, a.ID)
			}
		}
		return strings.Join(out, " ")
	}
	var fired []string
	for i, used := range []float64{82, 95, 94, 95, 94, 95} {
		if got := look(t0.Add(time.Duration(i)*time.Minute), used); got != "" {
			fired = append(fired, got)
		}
	}
	t.Logf("fired: %q", fired)
	if len(fired) != 2 {
		t.Errorf("one weekly window raised %d alerts, want 2 (80 once, 95 once)", len(fired))
	}
}

// A record with no reset doesn't outlive its window when nothing is read
// in between: the next window's alert is raised.
func TestARecordWithoutAResetEndsWithItsWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	look := func(now time.Time, r Reading) string {
		fresh, err := Fresh(path, ChannelTUI, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		return ids(fresh)
	}
	// Friday: 5h is the fuller window, weekly is at 85% and resets
	// tomorrow (its reset isn't carried: it is the secondary figure).
	fri := t0
	if got := look(fri, Reading{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: f(90), Resets: fri.Add(2 * time.Hour), FiveHourPct: f(90), WeeklyPct: f(85)}); !strings.Contains(got, "weekly/used:80") {
		t.Fatalf("first: %q", got)
	}
	// No reading for six days (Claude only reports on an afk one-shot
	// run). The weekly window reset on Saturday. The next reading is of
	// the NEW weekly window, already at 83%, resetting in 2 days.
	thu := fri.Add(6 * 24 * time.Hour)
	got := look(thu, Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(83), Resets: thu.Add(48 * time.Hour), FiveHourPct: f(10), WeeklyPct: f(83)})
	if got != "anthropic-max/weekly/used:80" {
		t.Errorf("the new weekly window at 83%% raised %q, want its 80%% alert", got)
	}
}

// Each window's figure comes with its own reset. Once the 5-hour window
// has reset, the figure read for it raises nothing for the window that
// began since.
func TestAFigureDoesNotOutliveItsWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	look := func(now time.Time, r Reading) string {
		fresh, err := Fresh(path, ChannelDesktop, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range fresh {
			out = append(out, a.Text)
		}
		return strings.Join(out, " | ")
	}
	r5 := t0.Add(2 * time.Hour)
	rw := t0.Add(60 * time.Hour)
	// 10:00 run: 5h 85% (main figure), weekly 82%.
	t.Log(look(t0, Reading{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: f(85), Resets: r5, FiveHourPct: f(85), WeeklyPct: f(82)}))
	// 11:00 run: weekly overtakes: 5h 88%, weekly 89% (main figure now).
	later := Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(89), Resets: rw, FiveHourPct: f(88), FiveHourResets: r5, WeeklyPct: f(89)}
	if got := look(t0.Add(time.Hour), later); got != "" {
		t.Fatalf("11:00: %q", got)
	}
	// 12:01: the 5-hour window has reset. The reading (still valid: its
	// weekly reset is days away, and it is under 12h old) is unchanged.
	if got := look(r5.Add(time.Minute), later); got != "" {
		t.Errorf("one minute after the 5-hour window reset: %q", got)
	}
}

// A CLI that reports "resets in N minutes" lands a little differently
// each time. The record follows the reset reported now, so the alert
// isn't raised again in the window's last minutes.
func TestARecordFollowsTheResetTheCLIReports(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	reset := t0.Add(2 * time.Hour)
	look := func(now time.Time, r Reading) string {
		fresh, _ := Fresh(path, ChannelDesktop, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		return ids(fresh)
	}
	if got := look(t0, weekly(82, reset)); got == "" {
		t.Fatal("first")
	}
	// The CLI now says the same window resets three minutes later.
	if got := look(t0.Add(time.Hour), weekly(83, reset.Add(3*time.Minute))); got != "" {
		t.Fatalf("mid-window: %q", got)
	}
	if got := look(reset.Add(time.Minute), weekly(84, reset.Add(3*time.Minute))); got != "" {
		t.Errorf("two minutes before the window ends it is raised again: %q", got)
	}
}

// A projection whose run-out time has passed is not an alert: the reading
// is too old to say when the window runs out.
func TestAPastRunOutTimeIsNotAnAlert(t *testing.T) {
	past := t0.Add(-time.Hour).Format(time.RFC3339)
	ahead := t0.Add(3 * time.Hour).Format(time.RFC3339)
	r := Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(60), Resets: t0.Add(30 * time.Hour), Observed: t0.Add(-4 * time.Hour),
		Pacing: &engine.Pacing{Window: "weekly", ResetsAt: t0.Add(30 * time.Hour).Format(time.RFC3339), RunsOutAt: &past}}
	if res := Evaluate([]Reading{r}, defaults, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("raised %+v", res.Active)
	}
	if got := Line([]Reading{r}, defaults, t0); got != "claude 40% left (4h ago)" {
		t.Errorf("line %q", got)
	}
	// One still ahead is, and says how old the reading is.
	r.Pacing.RunsOutAt = &ahead
	res := Evaluate([]Reading{r}, defaults, t0, time.UTC)
	if len(res.Active) != 1 || res.Active[0].Kind != KindPace || !strings.HasSuffix(res.Active[0].Text, "(read 4h ago)") {
		t.Errorf("raised %+v", res.Active)
	}
	if got := Line([]Reading{r}, defaults, t0); got != "claude 40% left ! (4h ago)" {
		t.Errorf("line %q", got)
	}
	// A projection for another window than the reading's is not used.
	r.Pacing.Window = "5h"
	if res := Evaluate([]Reading{r}, defaults, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("a projection for another window raised %+v", res.Active)
	}
}

// "About to reset with a lot unused" is for the end of a window: never
// earlier than its last quarter, whatever alerts.unused_within says.
func TestUnusedIsForTheLastQuarterOfAWindow(t *testing.T) {
	unused := 60.0
	mk := func(left time.Duration) Reading {
		reset := t0.Add(left)
		return Reading{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(20), Resets: reset,
			Pacing: &engine.Pacing{Window: "5h", ResetsAt: reset.Format(time.RFC3339), ElapsedPct: 50, UnusedAtResetPct: &unused}}
	}
	if res := Evaluate([]Reading{mk(4 * time.Hour)}, defaults, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("an hour into a 5-hour window: %+v", res.Active)
	}
	if got := Line([]Reading{mk(4 * time.Hour)}, defaults, t0); strings.Contains(got, "↻") {
		t.Errorf("line %q", got)
	}
	res := Evaluate([]Reading{mk(time.Hour)}, defaults, t0, time.UTC)
	if ids(res.Active) != "openai-plus/5h/unused" {
		t.Errorf("an hour before the reset: %+v", res.Active)
	}
	if got := Line([]Reading{mk(time.Hour)}, defaults, t0); got != "codex 80% left ↻1h" {
		t.Errorf("line %q", got)
	}
	if UnusedSpan(defaults, "5h") != 75*time.Minute || UnusedSpan(defaults, "weekly") != 6*time.Hour || UnusedSpan(defaults, "") != 6*time.Hour {
		t.Error("spans")
	}
}

// A plan set aside after a rate-limit or quota error is said once, is
// critical in a status bar, and is said again the next time it happens.
func TestASpentPlan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	until := t0.Add(58 * time.Minute)
	spent := FromPool("claude", engine.Pool{PoolID: "anthropic-max", QuotaSource: "runtime_signal:quota", SetAsideUntil: until.Format(time.RFC3339)})
	if !spent.Spent || !spent.SetAside || spent.UsedPct != nil {
		t.Fatalf("reading %+v", spent)
	}
	res := Evaluate([]Reading{spent}, defaults, t0, time.UTC)
	if len(res.Active) != 1 || res.Active[0].ID != "anthropic-max/limit/spent" || res.Active[0].Level != LevelCritical ||
		res.Active[0].Text != "claude: a run failed with a rate-limit or quota error; set aside for 58m" {
		t.Fatalf("alerts %+v", res.Active)
	}
	if w := ForWaybar([]Reading{spent}, res, defaults, "", t0); w.Class != LevelCritical || w.Percentage != nil || w.Text != "claude set aside" {
		t.Errorf("waybar %+v", w)
	}
	look := func(now time.Time, r Reading) string {
		fresh, err := Fresh(path, ChannelCheck, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		return ids(fresh)
	}
	if look(t0, spent) == "" || look(t0.Add(time.Minute), spent) != "" {
		t.Error("not raised once")
	}
	// The hour passes, and the plan refuses a run again the day after.
	again := spent
	again.SetAsideUntil = t0.Add(25 * time.Hour)
	if got := look(t0.Add(24*time.Hour), again); got != "anthropic-max/limit/spent" {
		t.Errorf("the next day: %q", got)
	}
	// A plan set aside for another reason (its sign-in) is not spent,
	// and one set aside until someone clears it says so.
	auth := FromPool("claude", engine.Pool{PoolID: "anthropic-max", QuotaSource: "runtime_signal:auth"})
	if res := Evaluate([]Reading{auth}, defaults, t0, time.UTC); auth.Spent || len(res.Active) != 0 {
		t.Errorf("a sign-in failure raised %+v", res.Active)
	}
	held := FromPool("claude", engine.Pool{PoolID: "anthropic-max", QuotaSource: "runtime_signal:quota"})
	if res := Evaluate([]Reading{held}, defaults, t0, time.UTC); len(res.Active) != 1 || !strings.HasSuffix(res.Active[0].Text, "set aside until it is cleared") {
		t.Errorf("held: %+v", res.Active)
	}
	// Once cleared, the record goes, so the next time is said.
	p2 := filepath.Join(t.TempDir(), "alerts.json")
	f1, _ := Fresh(p2, ChannelCheck, Evaluate([]Reading{held}, defaults, t0, time.UTC), t0)
	Fresh(p2, ChannelCheck, Evaluate([]Reading{{Pool: "anthropic-max", Name: "claude"}}, defaults, t0.Add(time.Hour), time.UTC), t0.Add(time.Hour))
	f2, _ := Fresh(p2, ChannelCheck, Evaluate([]Reading{held}, defaults, t0.Add(2*time.Hour), time.UTC), t0.Add(2*time.Hour))
	if len(f1) != 1 || len(f2) != 1 {
		t.Errorf("held, cleared, held again: %d then %d", len(f1), len(f2))
	}
	// alerts.at off turns it off with the thresholds.
	off := defaults
	off.At = nil
	if res := Evaluate([]Reading{spent}, off, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("with alerts.at off: %+v", res.Active)
	}
}

// Pending leaves an alert new until Mark says it was shown.
func TestPendingIsNotShown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	res := Evaluate([]Reading{weekly(82, t0.Add(50*time.Hour))}, defaults, t0, time.UTC)
	for i := 0; i < 2; i++ {
		got, err := Pending(path, ChannelTUI, res, t0)
		if err != nil || len(got) != 1 {
			t.Fatalf("pending %d: %v %v", i, got, err)
		}
	}
	got, _ := Pending(path, ChannelTUI, res, t0)
	if err := Mark(path, ChannelTUI, got, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := Pending(path, ChannelTUI, res, t0); len(got) != 0 {
		t.Errorf("after mark: %v", got)
	}
	// Another channel has its own record.
	if got, _ := Fresh(path, ChannelCheck, res, t0); len(got) != 1 {
		t.Errorf("check: %v", got)
	}
}

// A state file from 0.5.0 kept one record per threshold. It is read, not
// thrown away: an alert already shown is not shown again after an update.
func TestStateFromTheLastVersionIsKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	reset := t0.Add(50 * time.Hour).Format(time.RFC3339)
	old := `{"schema":"afk-alerts/1","fired":{"check":{` +
		`"openai-plus/weekly/used:80":{"at":"2026-11-28T10:00:00Z","resets_at":"` + reset + `"},` +
		`"openai-plus/weekly/used:95":{"at":"2026-11-28T11:00:00Z","resets_at":"` + reset + `"},` +
		`"openai-plus/weekly/pace":{"at":"2026-11-28T11:00:00Z","resets_at":"` + reset + `"}}},"no_notifier_said":true}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	st := readState(path)
	if got := st.Fired[ChannelCheck]["openai-plus/weekly/used"]; got.Threshold != 95 || got.Resets != reset || !st.NoNotifierSaid || len(st.Fired[ChannelCheck]) != 2 {
		t.Fatalf("read as %+v", st)
	}
	if got, err := Fresh(path, ChannelCheck, Evaluate([]Reading{weekly(96, t0.Add(50*time.Hour))}, defaults, t0, time.UTC), t0); err != nil || len(got) != 0 {
		t.Errorf("shown again after the update: %v %v", got, err)
	}
	// The next change writes the file in the new form.
	if got, _ := Fresh(path, ChannelTUI, Evaluate([]Reading{weekly(96, t0.Add(50*time.Hour))}, defaults, t0, time.UTC), t0); len(got) == 0 {
		t.Error("the TUI's own record was taken as there")
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `"afk-alerts/2"`) || strings.Contains(string(b), "used:") {
		t.Errorf("state %s", b)
	}
}

// Forty status bars asking at once raise an alert once.
func TestFreshAtTheSameTimeRaisesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "alerts.json")
	res := Evaluate([]Reading{weekly(82, t0.Add(50*time.Hour))}, defaults, t0, time.UTC)
	var fired, errs int64
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fresh, err := Fresh(path, ChannelDesktop, res, t0)
			if err != nil {
				atomic.AddInt64(&errs, 1)
			}
			atomic.AddInt64(&fired, int64(len(fresh)))
		}()
	}
	wg.Wait()
	t.Logf("fired %d, errors %d", fired, errs)
	if fired != 1 {
		t.Errorf("fired %d times", fired)
	}
}

// Desktop runs the system's notifier with the alert as an argument of
// its own, and says when the notifier fails. A failure is said once, and
// again only after a notification has gone through.
func TestDesktopRunsTheNotifier(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	dir := t.TempDir()
	got := filepath.Join(dir, "got")
	stub := filepath.Join(dir, "notify-send")
	write := func(exit string) {
		script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> \"" + got + "\"; done\nexit " + exit + "\n"
		if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	defer func(l func(string) (string, error), g string) { lookPath, goos = l, g }(lookPath, goos)
	lookPath, goos = func(string) (string, error) { return stub, nil }, "linux"
	a := Alert{Text: "codex: 96% of the weekly window used; $(touch " + filepath.Join(dir, "ran") + ")", Level: LevelCritical}
	write("0")
	if err := Desktop(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(got)
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 5 || lines[4] != a.Text || lines[1] != "--urgency=critical" {
		t.Errorf("the notifier got %q", lines)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Error("the alert's text was run")
	}
	write("1")
	if err := Desktop(context.Background(), a); err == nil || errors.Is(err, ErrNoNotifier) {
		t.Errorf("a failing notifier: %v", err)
	}
	path := filepath.Join(dir, "alerts.json")
	if !NoteNotifier(path, NotifierBroken, "exit status 1") || NoteNotifier(path, NotifierBroken, "exit status 1") {
		t.Error("a failure is said once")
	}
	if got, why := NotifierUntold(path); got != NotifierBroken || why != "exit status 1" {
		t.Errorf("the TUI has %q (%q) to say", got, why)
	}
	NotifierTold(path, NotifierBroken)
	if got, _ := NotifierUntold(path); got != "" {
		t.Errorf("said twice in the TUI: %q", got)
	}
	NotifierWorks(path)
	if !NoteNotifier(path, NotifierBroken, "exit status 1") {
		t.Error("a failure after it worked again is not said")
	}
	if got, _ := NotifierUntold(path); got != NotifierBroken {
		t.Error("a failure after it worked again is not said in the TUI")
	}
}
