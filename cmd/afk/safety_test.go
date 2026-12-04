package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runrec"
	"github.com/homelab-0/agent-flow-kit/internal/safety"
)

func testSafety(t *testing.T, since *time.Time) safetyDeps {
	t.Helper()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	rec := func(where, start, end string) runrec.Record {
		return runrec.Record{Where: where, StartedAt: start, EndedAt: end, Headless: where == "here",
			Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}}
	}
	return safetyDeps{now: func() time.Time { return now }, loc: time.UTC, gather: func(s time.Time) (safety.Inputs, []string) {
		if since != nil {
			*since = s
		}
		open := apikey.Key{Name: "lab", Kind: apikey.KindRouter}
		return safety.Inputs{
			Plans: []safety.Plan{
				{Pool: "anthropic-max", CLI: "claude", Display: "Claude Code", Vendor: "Anthropic", Policy: "https://example.com/claude", PolicyChecked: "2026-12-04", Answers: true, Installed: true},
				{Pool: "openai-plus", CLI: "codex", Display: "Codex", Vendor: "OpenAI", Policy: "https://example.com/openai", Answers: true, Installed: true},
				{Pool: "xai-grok", CLI: "grok", Display: "Grok CLI"},
			},
			Runs: []runrec.Record{
				rec("here", "2026-12-02T09:00:00Z", "2026-12-02T09:05:00Z"),
				rec("bg", "2026-12-02T09:02:00Z", "2026-12-02T09:30:00Z"),
			},
			Keys: []apikey.Key{open}, PlanRuns: true, Listen: "0.0.0.0:8484",
		}, []string{"settings: boom"}
	}}
}

func TestSafetyReport(t *testing.T) {
	var since time.Time
	d := testSafety(t, &since)
	var out, errb strings.Builder
	if code := runSafety(d, nil, &out, &errb); code != 0 || errb.Len() != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	s := out.String()
	for _, want := range []string{
		"Account safety: AFK's own runs over the last 30 days",
		"Claude Code (anthropic-max), 2 runs",
		"policy: https://example.com/claude (link checked 2026-12-04)",
		"sessions at once    fine              2 at most, on 2026-12-02 09:02",
		"hours with traffic  fine              1 hour of a day's 24 at most (2026-12-02), 1 hour in a row at most",
		"hours of the day with runs: 09",
		"unattended runs     fine              1 of 2 runs (1 in the background, 0 through keys), 1 in a day at most (2026-12-02)",
		"keys                worth a look      1 key can run this plan, 1 with a limit turned off",
		"lab (router key): no limits",
		"network address     worth a look      afk serve is set to listen on 0.0.0.0:8484, which other machines can reach, and 1 key can run this plan from there",
		"Codex (openai-plus), no runs",
		"policy: https://example.com/openai\n",
		"runs                nothing to go on  AFK recorded no runs on this plan in the last 30 days",
		"more than 4 sessions at once",
		"more\nthan 16 hours of one day or in a row, more than 200 unattended runs in a day",
		"\"fine\" means under AFK's lines and nothing more",
		"What this can't see:",
		"one-shot runs (afk -p)",
		"! settings: boom",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	// A plan whose CLI isn't installed and has no runs isn't listed, and
	// nothing reads "safe".
	if strings.Contains(s, "Grok") || strings.Contains(strings.ReplaceAll(s, "Account safety", ""), "safe") {
		t.Errorf("%s", s)
	}
	if want := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC); !since.Equal(want) {
		t.Errorf("since %s", since)
	}
}

func TestSafetyJSONAndDays(t *testing.T) {
	var since time.Time
	d := testSafety(t, &since)
	var out, errb strings.Builder
	if code := runSafety(d, []string{"--json", "--days=7"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	var r safety.Report
	if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
		t.Fatal(err)
	}
	if r.Schema != "afk-safety/1" || r.Days != 7 || r.From != "2026-11-27T12:00:00Z" || len(r.Plans) != 2 || r.Thresholds != safety.DefaultLines || len(r.Unseen) == 0 {
		t.Errorf("%+v", r)
	}
	if len(r.Problems) != 1 || r.Problems[0] != "settings: boom" {
		t.Errorf("%v", r.Problems)
	}
	for _, want := range []string{`"verdict":"worth a look"`, `"id":"at-once"`, `"policy":"https://example.com/claude"`, `"policy_checked":"2026-12-04"`, `"evidence":[]`, `"thresholds":{"at_once":4,"hours":16,"unattended_day":200}`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s in %s", want, out.String())
		}
	}
	if want := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC); !since.Equal(want) {
		t.Errorf("since %s", since)
	}
	out.Reset()
	if code := runSafety(d, []string{"--days", "1"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "over the last 1 day\n") || !strings.Contains(out.String(), "in the last day") {
		t.Errorf("%d %s", code, out.String())
	}
}

func TestSafetyWithNoPlans(t *testing.T) {
	d := testSafety(t, nil)
	d.gather = func(time.Time) (safety.Inputs, []string) { return safety.Inputs{Listen: "127.0.0.1:8484"}, nil }
	var out, errb strings.Builder
	if code := runSafety(d, nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "No CLI with a subscription plan of its own is installed") {
		t.Errorf("%d %s", code, out.String())
	}
	out.Reset()
	if code := runSafety(d, []string{"--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"plans":[]`) || !strings.Contains(out.String(), `"problems":[]`) {
		t.Errorf("%d %s", code, out.String())
	}
}

func TestSafetyUsageErrorsAndHelp(t *testing.T) {
	d := testSafety(t, nil)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--days", "0"}, 2, "--days takes a number of days from 1 to 3650"},
		{[]string{"--days", "3651"}, 2, "--days takes"},
		{[]string{"--days", "week"}, 2, "--days takes"},
		{[]string{"--days"}, 2, "needs a value"},
		{[]string{"everything"}, 2, "unknown argument"},
		{[]string{"--json", "help"}, 2, "unknown argument"},
	} {
		var out, errb strings.Builder
		if code := runSafety(d, c.args, &out, &errb); code != c.code || !strings.Contains(errb.String(), c.want) || out.Len() != 0 {
			t.Errorf("%v: %d %q", c.args, code, errb.String())
		}
	}
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}, {"--json", "-h"}} {
		var out, errb strings.Builder
		if code := runSafety(d, args, &out, &errb); code != 0 || !strings.Contains(out.String(), "Usage: afk safety") || !strings.Contains(out.String(), "never \"safe\"") {
			t.Errorf("%v: %d %s", args, code, out.String())
		}
	}
}

func TestSafetyIsACommandOnlyWithItsOwnWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"safety":                       true,
		"safety --days 7":              true,
		"safety --days=7 --json":       true,
		"safety help":                  true,
		"safety -h":                    true,
		"safety --json help":           false,
		"safety review of the parser":  false,
		"safety --days":                true,
		"check the safety of this":     false,
		"safety --repo .":              false,
		"safety checks for the parser": false,
	} {
		if got := isSafetyCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
	if isSafetyCommand(nil) {
		t.Error("no words")
	}
}

// Every plan the router knows has a CLI whose module links the vendor's
// policy page, so no plan in the report is without one.
func TestEveryPlanHasAPolicyLink(t *testing.T) {
	pools := router.PlanPools()
	if len(pools) != 4 || pools[0] != "anthropic-max" {
		t.Fatalf("%v", pools)
	}
	for _, pool := range pools {
		m, ok := harness.ManifestFor(router.PlanCLI(pool))
		if !ok || m.PolicyURL == "" || m.PolicyChecked == "" || m.Vendor == "" {
			t.Errorf("%s: %+v", pool, m.PolicyURL)
		}
	}
}

// gatherSafety reads this machine: the plans' CLIs, the settings, the
// keys, a running afk serve's address and the run records.
func TestGatherSafetyReadsThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in CLIs are shell scripts")
	}
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "AFK_STATE_DIR", "AFK_CONFIG", "AFK_KEYS_FILE"} {
		t.Setenv(v, "")
	}
	t.Chdir(t.TempDir())
	for _, h := range []string{"claude", "grok"} {
		if err := os.WriteFile(filepath.Join(bin, h), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[serve]\nplan_runs = true\nlisten = \"0.0.0.0:8484\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := config.PathsFor(home, os.Getenv)
	store := &apikey.Store{Path: apikey.PathFor(paths.State, os.Getenv)}
	if _, _, err := store.Create(apikey.New{Name: "gateway", Kind: apikey.KindRouter}); err != nil {
		t.Fatal(err)
	}
	dir, err := runrec.Dir()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	put := func(age time.Duration) {
		id, err := runrec.Reserve(dir)
		if err != nil {
			t.Fatal(err)
		}
		at := runrec.Stamp(now.Add(-age))
		rec := runrec.Record{ID: id, Where: "bg", StartedAt: at, EndedAt: at,
			Route: engine.Route{Harness: "claude", CostClass: "subscription", EntitlementPool: "anthropic-max"}}
		if _, err := runrec.Write(dir, rec); err != nil {
			t.Fatal(err)
		}
	}
	put(time.Hour)
	put(2 * time.Hour)

	in, problems := gatherSafety(now.AddDate(0, 0, -30))
	if len(problems) != 0 {
		t.Errorf("problems: %v", problems)
	}
	if !in.PlanRuns || in.Listen != "0.0.0.0:8484" || in.Running || in.KeysErr != "" || len(in.Keys) != 1 || in.Keys[0].Name != "gateway" || len(in.Runs) != 2 {
		t.Errorf("%+v", in)
	}
	got := map[string]safety.Plan{}
	for _, p := range in.Plans {
		got[p.CLI] = p
	}
	if len(in.Plans) != 4 || !got["claude"].Installed || !got["grok"].Installed || got["codex"].Installed || got["agy"].Installed {
		t.Errorf("%+v", in.Plans)
	}
	if c := got["claude"]; c.Pool != "anthropic-max" || c.Display != "Claude Code" || c.Vendor != "Anthropic" || !strings.HasPrefix(c.Policy, "https://") || c.PolicyChecked == "" || !c.Answers {
		t.Errorf("%+v", c)
	}
	// Grok can't run with its tools off, so a key with no folder can't reach it.
	if got["grok"].Answers {
		t.Errorf("%+v", got["grok"])
	}

	// A running afk serve's own address is the one that counts.
	b, _ := json.Marshal(serveState{PID: os.Getpid(), Listen: "127.0.0.1:9999", Started: runrec.Stamp(now)})
	if err := os.WriteFile(serveStatePath(paths), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if in, _ = gatherSafety(now.AddDate(0, 0, -30)); in.Listen != "127.0.0.1:9999" || !in.Running {
		t.Errorf("%s %v", in.Listen, in.Running)
	}

	// The whole command on the same machine.
	var out, errb strings.Builder
	if code := safetyCmd(nil, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	for _, want := range []string{"Claude Code (anthropic-max), 2 runs", "unattended runs     fine              2 of 2 runs", "1 key can run this plan, each with every limit set", "afk serve is listening on 127.0.0.1:9999", "Grok CLI (xai-grok), no runs", "serve.plan_runs is on, and no active key reaches this plan (1 active key)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Codex") {
		t.Errorf("a plan with no CLI and no runs is listed:\n%s", out.String())
	}
}
