package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

func TestKeysCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("AFK_KEYS_FILE", filepath.Join(home, "keys.json"))
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := keysCmd(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, _ := run(); code != 0 || !strings.Contains(out, "No keys yet") {
		t.Fatalf("empty list: %d %q", code, out)
	}
	// The key alone goes to stdout, so it can be captured.
	code, out, errs := run("add", "gw")
	token := strings.TrimSpace(out)
	if code != 0 || !strings.HasPrefix(token, "afk_") || strings.Contains(token, "\n") || !strings.Contains(errs, "only time it is shown") {
		t.Fatalf("add: %d %q %q", code, out, errs)
	}
	// A harness key carries the note about the vendor's terms, and says
	// it won't answer while plan runs are off.
	code, _, errs = run("add", "my-grok", "--harness", "grok", "--per-day=50", "--models", "grok-5, grok-code")
	if code != 0 || !strings.Contains(errs, "xAI's terms") || !strings.Contains(errs, "sharing one subscription") || !strings.Contains(errs, "serve.plan_runs") {
		t.Fatalf("harness add: %d %q", code, errs)
	}
	if code, _, errs := run("add", "bad", "--harness", "notacli"); code == 0 || !strings.Contains(errs, "not a CLI AFK runs") {
		t.Errorf("unknown harness: %d %q", code, errs)
	}
	if code, _, _ := run("add", "gw"); code == 0 {
		t.Error("a second key with one name")
	}
	code, out, _ = run("--json")
	var list struct {
		Keys []struct {
			Name, Kind, Harness string
			Models              []string
			Limits              struct {
				PerMinute  int `json:"per_minute"`
				PerDay     int `json:"per_day"`
				Concurrent int `json:"concurrent"`
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || len(list.Keys) != 2 {
		t.Fatalf("list: %d %s %v", code, out, err)
	}
	if strings.Contains(out, token[strings.LastIndex(token, "_")+1:]) {
		t.Error("the list shows a secret")
	}
	g := list.Keys[1]
	if g.Name != "my-grok" || g.Harness != "grok" || g.Limits.PerDay != 50 || g.Limits.PerMinute != 6 || len(g.Models) != 2 {
		t.Errorf("harness key %+v", g)
	}
	if code, out, _ := run("set", "my-grok", "--no-limits", "--per-minute", "3"); code != 0 || !strings.Contains(out, "3 /min · no /day limit · no at once limit") {
		t.Errorf("set: %d %q", code, out)
	}
	if code, _, _ := run("set", "my-grok"); code != 2 {
		t.Errorf("set with nothing: %d", code)
	}
	if code, out, _ := run("rotate", "gw"); code != 0 || strings.TrimSpace(out) == token {
		t.Errorf("rotate: %d %q", code, out)
	}
	if code, out, _ := run("revoke", "gw"); code != 0 || !strings.Contains(out, "Revoked gw") {
		t.Errorf("revoke: %d %q", code, out)
	}
	if code, out, _ := run(); code != 0 || !strings.Contains(out, "REVOKED") {
		t.Errorf("list after revoke: %d %q", code, out)
	}
	if code, _, _ := run("rm", "gw"); code != 0 {
		t.Errorf("rm: %d", code)
	}
	if code, _, _ := run("rm", "gw"); code == 0 {
		t.Error("rm of a missing key")
	}
	if code, _, _ := run("add", "x", "--bogus"); code != 2 {
		t.Errorf("unknown option: %d", code)
	}
}

func TestServeBanner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_KEYS_FILE", filepath.Join(home, "keys.json"))
	store, _ := keysEnv()
	local := strings.Join(serveBanner("127.0.0.1:8484", store, false), "\n")
	if !strings.Contains(local, "none yet") || !strings.Contains(local, "serve.plan_runs true") || strings.Contains(local, "plain HTTP") {
		t.Errorf("local banner:\n%s", local)
	}
	wide := strings.Join(serveBanner("0.0.0.0:8484", store, true), "\n")
	if !strings.Contains(wide, "plain HTTP") || !strings.Contains(wide, "may answer calls") {
		t.Errorf("wide banner:\n%s", wide)
	}
}

// --keep keeps a copy of the secret in AFK's secret store: show --reveal
// prints it, rotate updates it, set --no-keep and rm delete it.
func TestKeysKeep(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AFK_CONFIG", "")
	t.Setenv("AFK_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("AFK_KEYS_FILE", filepath.Join(home, "keys.json"))
	mem := &secrets.Memory{}
	t.Cleanup(secrets.UseForTest(mem))
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := keysCmd(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, _, errs := run("add", "plain"); code != 0 || !strings.Contains(errs, "only time") {
		t.Fatalf("plain: %d %q", code, errs)
	}
	if code, _, errs := run("show", "plain", "--reveal"); code == 0 || !strings.Contains(errs, "kept no copy") {
		t.Errorf("show of a key not kept: %d %q", code, errs)
	}
	code, out, errs := run("add", "gw", "--keep")
	token := strings.TrimSpace(out)
	if code != 0 || !strings.Contains(errs, "afk keys show gw --reveal") {
		t.Fatalf("add --keep: %d %q", code, errs)
	}
	if _, out, _ := run("show", "gw", "--reveal"); strings.TrimSpace(out) != token {
		t.Fatalf("show --reveal %q, want the new key", out)
	}
	if _, out, _ := run(); !strings.Contains(out, "· kept") || strings.Count(out, "· kept") != 1 {
		t.Errorf("list: %q", out)
	}
	_, out, _ = run("rotate", "gw")
	rotated := strings.TrimSpace(out)
	if _, out, _ := run("show", "gw", "--reveal"); strings.TrimSpace(out) != rotated || rotated == token {
		t.Fatalf("after rotate %q, want %q", out, rotated)
	}
	if code, _, _ := run("set", "gw", "--no-keep"); code != 0 {
		t.Fatal("set --no-keep")
	}
	if v, _ := mem.Get(context.Background(), "serve.gw"); v != "" {
		t.Error("--no-keep left the copy")
	}
	_, _, _ = run("rotate", "gw", "--keep")
	if code, _, _ := run("rm", "gw"); code != 0 {
		t.Fatal("rm")
	}
	if v, _ := mem.Get(context.Background(), "serve.gw"); v != "" {
		t.Error("rm left the copy")
	}
	if code, _, errs := run("rotate", "plain", "--no-keep"); code != 2 || !strings.Contains(errs, "goes with set") {
		t.Errorf("--no-keep on rotate: %d %q", code, errs)
	}
	if code, _, errs := run("set", "plain", "--no-keep"); code != 0 || !strings.Contains(errs, "kept no copy") {
		t.Errorf("--no-keep with nothing kept: %d %q", code, errs)
	}
	if code, _, errs := run("revoke", "plain", "--keep"); code != 2 || !strings.Contains(errs, "add or rotate") {
		t.Errorf("--keep on revoke: %d %q", code, errs)
	}
}

func TestRejectedKeyEditPreservesLimits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_KEYS_FILE", filepath.Join(home, "keys.json"))
	var out bytes.Buffer
	if keysCmd([]string{"add", "test", "--per-day", "17"}, &out, &out) != 0 {
		t.Fatal("add failed")
	}
	if keysCmd([]string{"set", "test", "--no-limits", "--models", "invalid-for-router"}, &out, &out) == 0 {
		t.Fatal("accepted invalid model list")
	}
	store, _ := keysEnv()
	k, err := store.Get("test")
	if err != nil || k.Limits.PerDay != 17 {
		t.Fatalf("rejected edit changed limits: %+v, %v", k.Limits, err)
	}
}

func TestAgentKeyScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFK_KEYS_FILE", filepath.Join(home, "keys.json"))
	var out, alerts bytes.Buffer
	if keysCmd([]string{"add", "brain", "--agent"}, &out, &alerts) != 0 || !strings.Contains(alerts.String(), "afk/agent") {
		t.Fatal(alerts.String())
	}
	for _, args := range [][]string{{"set", "brain", "--dir", home}, {"set", "brain", "--models", "x"}, {"add", "bad", "--agent", "--harness", "codex"}, {"set", "brain", "--agent", "--no-limits"}} {
		if keysCmd(args, &out, &alerts) == 0 {
			t.Fatalf("allowed %v", args)
		}
	}
	store, _ := keysEnv()
	k, err := store.Get("brain")
	if err != nil || k.Kind != "agent" || k.Dir != "" || len(k.Models) > 0 || k.Limits.Off() {
		t.Fatal("agent scope changed")
	}
}
