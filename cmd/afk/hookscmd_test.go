package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/alerts"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
)

func TestHooksCommandWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"hooks":                       true,
		"hooks --json":                true,
		"hooks test run.end":          true,
		"hooks remove 2":              true,
		"hooks remove everything":     false,
		"hooks add run.end -- echo x": true,
		"hooks are broken in my app":  false,
		"hooks test everything":       false,
		"hooks add run.end echo x":    true, // the command, which asks for --
		"hooks list --json":           true,
		// A flag makes it a mistyped command, not a prompt.
		"hooks remove 1 -y":              true,
		"hooks test run.end --json":      true,
		"hooks list -y":                  true,
		"hooks remove the old one":       false,
		"hooks test the hook - it hangs": false,
	} {
		if got := isHooksCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func TestHooksAddListRemove(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	var out, errb bytes.Buffer
	if code := hooksCmd([]string{"add", "run.end", "--", "notify-send", "AFK", "{cli} done"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	out.Reset()
	if code := hooksCmd(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), `1  on run.end             run notify-send AFK "{cli} done"`) {
		t.Fatalf("%d %q", code, out.String())
	}
	out.Reset()
	if code := hooksCmd([]string{"test", "run.start"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "no hook is for run.start") {
		t.Fatalf("%d %q", code, out.String())
	}
	if code := hooksCmd([]string{"remove", "1"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	out.Reset()
	hooksCmd(nil, &out, &errb)
	if !strings.Contains(out.String(), "No hooks") {
		t.Fatalf("%q", out.String())
	}
}

type alertHookLog struct{ evs []hooks.Event }

func (l *alertHookLog) Fire(e hooks.Event) { l.evs = append(l.evs, e) }

// A limit.alert hook gets each alert once, however often usage is read.
func TestLimitAlertHooksFireOnce(t *testing.T) {
	c := panelCore(t)
	log := &alertHookLog{}
	c.Hooks = log
	st, err := c.LoadSettings("")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	used := 91.0
	rs := []alerts.Reading{{Pool: "anthropic-max", Name: "claude", Window: "5h", UsedPct: &used, Resets: now.Add(2 * time.Hour), Observed: now}}
	res := alerts.Evaluate(rs, st.Alerts, now, time.Local)
	if len(res.Active) == 0 {
		t.Fatal("no alert to fire")
	}
	fireAlerts(c, st, res, now)
	fireAlerts(c, st, res, now.Add(time.Minute))
	if len(log.evs) != len(res.Active) || log.evs[0].Event != "limit.alert" || log.evs[0].Alert == nil || log.evs[0].Text == "" {
		t.Fatalf("%d alerts, %+v", len(res.Active), log.evs)
	}
}

// A hook AFK can't run is listed in its place, so the numbers afk hooks
// shows are the ones remove takes.
func TestHooksNumbersCountIgnoredHooks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	var out, errb bytes.Buffer
	for _, h := range []string{"first", "second", "third"} {
		if code := hooksCmd([]string{"add", "run.end", "--", "echo", h}, &out, &errb); code != 0 {
			t.Fatal(errb.String())
		}
	}
	path := filepath.Join(home, ".config", "afk", "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte(`run = ["echo", "second"]`), []byte(`run = ["echo", "{nope}"]`), 1)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	hooksCmd(nil, &out, &errb)
	if !strings.Contains(out.String(), "2  on run.end") || !strings.Contains(out.String(), "ignored: {nope}") || !strings.Contains(out.String(), "3  on run.end             run echo third") {
		t.Fatalf("%s", out.String())
	}
	if code := hooksCmd([]string{"remove", "3"}, &out, &errb); code != 0 {
		t.Fatal(errb.String())
	}
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "third") || !strings.Contains(string(b), "{nope}") {
		t.Fatalf("the wrong hook went:\n%s", b)
	}
}

func TestHooksAddWithoutDashesIsAnError(t *testing.T) {
	if !isHooksCommand([]string{"hooks", "add", "run.end", "notify-send", "hi"}) {
		t.Fatal("hooks add <event> without -- should be the command")
	}
	if isHooksCommand([]string{"hooks", "add", "a", "retry", "loop"}) {
		t.Error("hooks add with no event name should stay a prompt")
	}
	var out, errb strings.Builder
	if code := hooksCmd([]string{"add", "run.end", "notify-send", "hi"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "then --") {
		t.Errorf("code %d, stderr %q", code, errb.String())
	}
}

// A mistyped hooks command is an error, never a run.
func TestHooksCommandRefusesExtraArgs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, argv := range [][]string{{"remove", "1", "-y"}, {"test", "run.end", "--json"}, {"list", "-y"}} {
		var out, errb strings.Builder
		if code := hooksCmd(argv, &out, &errb); code != 2 || !strings.Contains(errb.String(), "afk hooks") {
			t.Errorf("%v: exit %d, %q", argv, code, errb.String())
		}
	}
}
