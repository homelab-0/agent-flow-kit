package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

var (
	t0       = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	defaults = config.AlertSettings{At: []int{80, 95}, Pace: true, Unused: 25, UnusedWithin: 6 * time.Hour}
)

func f(v float64) *float64 { return &v }

func ids(as []Alert) string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.ID
	}
	return strings.Join(out, " ")
}

func weekly(used float64, resets time.Time) Reading {
	return Reading{Pool: "openai-plus", Name: "codex", Window: "weekly", UsedPct: f(used), Resets: resets, WeeklyPct: f(used)}
}

func TestThresholds(t *testing.T) {
	reset := t0.Add(50 * time.Hour)
	for _, tc := range []struct {
		used        float64
		id, level   string
		textHasPart string
	}{
		{79, "", "", ""},
		{80, "openai-plus/weekly/used:80", LevelWarning, "codex: 80% of the weekly window used, resets in 2d 2h"},
		{94, "openai-plus/weekly/used:80", LevelWarning, "94%"},
		{95, "openai-plus/weekly/used:95", LevelCritical, "95%"},
		{100, "openai-plus/weekly/used:95", LevelCritical, "100%"},
	} {
		res := Evaluate([]Reading{weekly(tc.used, reset)}, defaults, t0, time.UTC)
		if tc.id == "" {
			if len(res.Active) != 0 {
				t.Errorf("%v%%: %s", tc.used, ids(res.Active))
			}
			continue
		}
		// Only the highest threshold crossed is raised, not each one under it.
		if len(res.Active) != 1 || res.Active[0].ID != tc.id || res.Active[0].Level != tc.level || !strings.Contains(res.Active[0].Text, tc.textHasPart) {
			t.Errorf("%v%%: %+v", tc.used, res.Active)
		}
	}
	// An empty list turns them off.
	off := defaults
	off.At = nil
	if res := Evaluate([]Reading{weekly(99, reset)}, off, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("alerts.at = []: %s", ids(res.Active))
	}
}

func TestNothingWithoutAReportedFigure(t *testing.T) {
	reset := t0.Add(2 * time.Hour).Format(time.RFC3339)
	out := t0.Add(time.Hour).Format(time.RFC3339)
	// A projection with no figure behind it can't come from the probe,
	// and must not raise anything if it ever did.
	r := Reading{Pool: "xai-grok", Name: "grok", Resets: t0.Add(2 * time.Hour),
		Pacing: &engine.Pacing{Window: "5h", ResetsAt: reset, RunsOutAt: &out}}
	if res := Evaluate([]Reading{r}, defaults, t0, time.UTC); len(res.Active) != 0 {
		t.Fatalf("raised %s for a plan with no figure", ids(res.Active))
	}
	if got := Line([]Reading{r}, defaults, t0); got != "grok ?" {
		t.Errorf("line %q", got)
	}
}

func TestPaceAndUnused(t *testing.T) {
	reset := t0.Add(5 * time.Hour)
	rs := reset.Format(time.RFC3339)
	out := t0.Add(2 * time.Hour).Format(time.RFC3339)
	early := Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(70), Resets: reset,
		Pacing: &engine.Pacing{Window: "weekly", ResetsAt: rs, ElapsedPct: 60, RunsOutAt: &out}}
	res := Evaluate([]Reading{early}, defaults, t0, time.UTC)
	if len(res.Active) != 1 || res.Active[0].Kind != KindPace || res.Active[0].Text != "claude: weekly window runs out 14:00 at this rate, before it resets in 5h" {
		t.Fatalf("pace: %+v", res.Active)
	}
	noPace := defaults
	noPace.Pace = false
	if res := Evaluate([]Reading{early}, noPace, t0, time.UTC); len(res.Active) != 0 {
		t.Errorf("alerts.pace off: %s", ids(res.Active))
	}

	spare := Reading{Pool: "openai-plus", Name: "codex", Window: "weekly", UsedPct: f(40), Resets: reset,
		Pacing: &engine.Pacing{Window: "weekly", ResetsAt: rs, ElapsedPct: 95, UnusedAtResetPct: f(58)}}
	res = Evaluate([]Reading{spare}, defaults, t0, time.UTC)
	if len(res.Active) != 1 || res.Active[0].Kind != KindUnused || res.Active[0].Level != LevelInfo ||
		res.Active[0].Text != "codex: weekly window resets in 5h with ~58% unused at this rate" {
		t.Fatalf("unused: %+v", res.Active)
	}
	// Too far from the reset, under the share, or switched off: nothing.
	far := spare
	far.Resets = t0.Add(7 * time.Hour)
	little := spare
	little.Pacing = &engine.Pacing{Window: "weekly", ResetsAt: rs, UnusedAtResetPct: f(24)}
	offS := defaults
	offS.Unused = 0
	for name, got := range map[string]Result{
		"far":    Evaluate([]Reading{far}, defaults, t0, time.UTC),
		"little": Evaluate([]Reading{little}, defaults, t0, time.UTC),
		"off":    Evaluate([]Reading{spare}, offS, t0, time.UTC),
	} {
		if len(got.Active) != 0 {
			t.Errorf("%s: %s", name, ids(got.Active))
		}
	}
}

func TestEachAlertFiresOncePerWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "alerts.json")
	reset := t0.Add(50 * time.Hour)
	check := func(now time.Time, r Reading) string {
		t.Helper()
		fresh, err := Fresh(path, ChannelCheck, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		return ids(fresh)
	}
	if got := check(t0, weekly(82, reset)); got != "openai-plus/weekly/used:80" {
		t.Fatalf("first: %q", got)
	}
	if got := check(t0.Add(time.Minute), weekly(83, reset)); got != "" {
		t.Errorf("the same window raised it again: %q", got)
	}
	// A CLI that reports "resets in N minutes" lands a little differently.
	if got := check(t0.Add(2*time.Minute), weekly(84, reset.Add(3*time.Minute))); got != "" {
		t.Errorf("a reset three minutes off counted as a new window: %q", got)
	}
	if got := check(t0.Add(time.Hour), weekly(96, reset)); got != "openai-plus/weekly/used:95" {
		t.Errorf("the next threshold: %q", got)
	}
	if got := check(t0.Add(2*time.Hour), weekly(97, reset)); got != "" {
		t.Errorf("again: %q", got)
	}
	// The next window starts clean.
	next := reset.Add(7 * 24 * time.Hour)
	if got := check(reset.Add(time.Hour), weekly(10, next)); got != "" {
		t.Errorf("new window at 10%%: %q", got)
	}
	if got := check(reset.Add(30*time.Hour), weekly(81, next)); got != "openai-plus/weekly/used:80" {
		t.Errorf("the new window's 80%%: %q", got)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "used:95") {
		t.Errorf("last window's record was kept:\n%s", b)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("state file mode %v %v", fi.Mode(), err)
	}
}

func TestChannelsKeepTheirOwnRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	res := Evaluate([]Reading{weekly(82, t0.Add(50*time.Hour))}, defaults, t0, time.UTC)
	for _, ch := range []string{ChannelCheck, ChannelTUI, ChannelDesktop} {
		if fresh, _ := Fresh(path, ch, res, t0); len(fresh) != 1 {
			t.Errorf("%s: %d alerts on its first look", ch, len(fresh))
		}
		if fresh, _ := Fresh(path, ch, res, t0); len(fresh) != 0 {
			t.Errorf("%s: raised twice", ch)
		}
	}
}

func TestTheOtherWindowsFigure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	// The 5-hour window is the fuller one, so the weekly figure comes
	// without its reset.
	r := Reading{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: f(90), Resets: t0.Add(2 * time.Hour), FiveHourPct: f(90), WeeklyPct: f(85)}
	look := func(now time.Time, r Reading) string {
		t.Helper()
		fresh, err := Fresh(path, ChannelTUI, Evaluate([]Reading{r}, defaults, now, time.UTC), now)
		if err != nil {
			t.Fatal(err)
		}
		return ids(fresh)
	}
	if got := look(t0, r); got != "anthropic-max/5h/used:80 anthropic-max/weekly/used:80" {
		t.Fatalf("both windows: %q", got)
	}
	// The 5-hour window resets and the weekly one becomes the figure,
	// now with its reset: the same weekly window, not a new alert.
	now := t0.Add(3 * time.Hour)
	wk := Reading{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(86), Resets: now.Add(40 * time.Hour), FiveHourPct: f(5), WeeklyPct: f(86)}
	if got := look(now, wk); got != "" {
		t.Errorf("the weekly alert was raised again: %q", got)
	}
	// With no reading at all, nothing is forgotten.
	if got := look(now.Add(time.Hour), Reading{Pool: "anthropic-max", Name: "claude"}); got != "" {
		t.Errorf("no reading: %q", got)
	}
	if got := look(now.Add(2*time.Hour), wk); got != "" {
		t.Errorf("after a gap in readings: %q", got)
	}
}

func TestAFigureWithNoResetRearmsWhenItDrops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	look := func(now time.Time, used float64) string {
		fresh, _ := Fresh(path, ChannelCheck, Evaluate([]Reading{{Pool: "antigravity-pool", Name: "agy", UsedPct: f(used)}}, defaults, now, time.UTC), now)
		return ids(fresh)
	}
	if got := look(t0, 85); got != "antigravity-pool/limit/used:80" {
		t.Fatalf("first: %q", got)
	}
	if got := look(t0.Add(time.Hour), 86); got != "" {
		t.Errorf("again: %q", got)
	}
	if got := look(t0.Add(2*time.Hour), 3); got != "" {
		t.Errorf("after the drop: %q", got)
	}
	if got := look(t0.Add(30*time.Hour), 81); got != "antigravity-pool/limit/used:80" {
		t.Errorf("the next time it fills: %q", got)
	}
}

func TestLineAndWaybar(t *testing.T) {
	out := t0.Add(time.Hour).Format(time.RFC3339)
	rs := []Reading{
		{Pool: "anthropic-max", Name: "claude", Window: "weekly", UsedPct: f(62), Resets: t0.Add(30 * time.Hour),
			Pacing: &engine.Pacing{Window: "weekly", ResetsAt: t0.Add(30 * time.Hour).Format(time.RFC3339), RunsOutAt: &out}},
		{Pool: "openai-plus", Name: "codex", Window: "weekly", UsedPct: f(29), Resets: t0.Add(9 * time.Hour)},
		{Pool: "xai-grok", Name: "grok"},
		{Pool: "antigravity-pool", Name: "agy", SignedOut: true},
	}
	s := defaults
	s.UnusedWithin = 12 * time.Hour
	if got, want := Line(rs, s, t0), "claude 38% left ! · codex 71% left ↻9h · grok ? · agy signed out"; got != want {
		t.Errorf("line\n got %q\nwant %q", got, want)
	}
	if got := Line(nil, s, t0); got != "no plans" {
		t.Errorf("no plans: %q", got)
	}
	res := Evaluate(rs, s, t0, time.UTC)
	w := ForWaybar(rs, res, s, "a <b> & c\n", t0)
	if w.Class != LevelWarning || w.Percentage == nil || *w.Percentage != 38 || w.Tooltip != "a &lt;b&gt; &amp; c" {
		t.Errorf("waybar %+v", w)
	}
	b, _ := json.Marshal(w)
	for _, k := range []string{`"text"`, `"tooltip"`, `"class":"warning"`, `"percentage":38`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("no %s in %s", k, b)
		}
	}
	// A spent plan is critical whatever the thresholds; no figure at all
	// is unknown, with no percentage.
	spent := []Reading{{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(100)}}
	none := config.AlertSettings{}
	if w := ForWaybar(spent, Evaluate(spent, none, t0, time.UTC), none, "", t0); w.Class != LevelCritical || *w.Percentage != 0 {
		t.Errorf("spent: %+v", w)
	}
	unk := []Reading{{Pool: "xai-grok", Name: "grok"}}
	if w := ForWaybar(unk, Evaluate(unk, s, t0, time.UTC), s, "", t0); w.Class != "unknown" || w.Percentage != nil {
		t.Errorf("unknown: %+v", w)
	}
	fine := []Reading{{Pool: "openai-plus", Name: "codex", Window: "5h", UsedPct: f(10)}}
	if w := ForWaybar(fine, Evaluate(fine, s, t0, time.UTC), s, "", t0); w.Class != "ok" {
		t.Errorf("fine: %+v", w)
	}
}

func TestFromPool(t *testing.T) {
	reset := t0.Add(time.Hour).Format(time.RFC3339)
	r := FromPool("codex", engine.Pool{PoolID: "openai-plus", UsedPct: f(40), ResetsAt: reset, UsageWindow: "weekly", WeeklyUsedPct: f(40), QuotaSource: "codex_rate_limits"})
	if r.Name != "codex" || r.Window != "weekly" || !r.Resets.Equal(t0.Add(time.Hour)) || r.SignedOut || r.SetAside {
		t.Errorf("%+v", r)
	}
	if r := FromPool("agy", engine.Pool{UsedPct: f(40), UsageWindow: "other"}); r.Window != "" {
		t.Errorf("a window of another length was named %q", r.Window)
	}
	if r := FromPool("grok", engine.Pool{QuotaSource: "unauthenticated"}); !r.SignedOut {
		t.Error("signed out not seen")
	}
	if r := FromPool("claude", engine.Pool{QuotaSource: "runtime_signal:quota"}); !r.SetAside || status(r, defaults, t0) != "set aside" {
		t.Error("set aside not seen")
	}
}

func TestNotifyCommand(t *testing.T) {
	defer func(l func(string) (string, error), g string) { lookPath, goos = l, g }(lookPath, goos)
	lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	a := Alert{Text: `codex: 96% used"; rm -rf ~`, Level: LevelCritical}
	goos = "linux"
	got := notifyArgv(a)
	if strings.Join(got, "|") != `/usr/bin/notify-send|--app-name=AFK|--urgency=critical|--|AFK|codex: 96% used"; rm -rf ~` {
		t.Errorf("linux: %q", got)
	}
	goos = "darwin"
	got = notifyArgv(a)
	// The text is an argument, never part of the script.
	if got[0] != "/usr/bin/osascript" || got[len(got)-1] != a.Text || got[len(got)-2] != "--" || strings.Contains(strings.Join(got[:len(got)-1], " "), "rm -rf") {
		t.Errorf("darwin: %q", got)
	}
	goos = "windows"
	if notifyArgv(a) != nil {
		t.Error("windows has no notifier here")
	}
	goos = "linux"
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if err := Desktop(context.Background(), a); !errors.Is(err, ErrNoNotifier) {
		t.Errorf("no notifier: %v", err)
	}
}

func TestNoNotifierIsSaidOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if !NoteNotifier(path, NotifierMissing, "") {
		t.Fatal("not said the first time")
	}
	if NoteNotifier(path, NotifierMissing, "") {
		t.Error("said twice")
	}
	// The TUI says it once of its own, when it has drawn it.
	if got, _ := NotifierUntold(path); got != NotifierMissing {
		t.Fatalf("the TUI has %q to say", got)
	}
	if got, _ := NotifierUntold(path); got != NotifierMissing {
		t.Error("looking used it up")
	}
	NotifierTold(path, NotifierMissing)
	if got, _ := NotifierUntold(path); got != "" {
		t.Errorf("said again in the TUI: %q", got)
	}
}

func TestAStateFileFromAnotherVersionIsStartedOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alerts.json")
	if err := os.WriteFile(path, []byte(`{"schema":"afk-alerts/0","fired":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	res := Evaluate([]Reading{weekly(82, t0.Add(time.Hour))}, defaults, t0, time.UTC)
	if fresh, err := Fresh(path, ChannelCheck, res, t0); err != nil || len(fresh) != 1 {
		t.Fatalf("%v %v", fresh, err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), Schema) {
		t.Errorf("state: %s", b)
	}
}
