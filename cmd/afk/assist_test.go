package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func testAssist(t *testing.T, a config.AssistSettings, reply string) assistDeps {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"m"}]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	t.Cleanup(srv.Close)
	st := config.Settings{Assist: a, LocalURLs: []string{srv.URL}}
	return assistDeps{settings: func() (config.Settings, error) { return st, nil }, state: t.TempDir(),
		getenv: func(string) string { return "" }, now: func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
		in: strings.NewReader("")}
}

func TestAssistStatus(t *testing.T) {
	d := testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "off"}, "")
	var out, errb strings.Builder
	if code := runAssist(d, nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "Assist is off") {
		t.Errorf("%d %s %s", code, out.String(), errb.String())
	}
	d = testAssist(t, config.AssistSettings{Fast: "local", Reasoning: "plan:claude"}, "")
	out.Reset()
	runAssist(d, []string{"--json"}, &out, &errb)
	for _, want := range []string{`"schema":"afk-assist/1"`, `"source":"plan:claude"`, `assist.fast_model isn't set`, `stays here`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
}

func TestAssistStatusSaysWhenNoEngineHasTheModel(t *testing.T) {
	var out, errb strings.Builder
	d := testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "m"}, "")
	runAssist(d, nil, &out, &errb)
	if strings.Contains(out.String(), "!") {
		t.Errorf("model m is listed, yet: %s", out.String())
	}
	out.Reset()
	d = testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "qwen3:8b"}, "")
	runAssist(d, nil, &out, &errb)
	if !strings.Contains(out.String(), "! no engine on this machine lists the model qwen3:8b") {
		t.Errorf("%s", out.String())
	}
}

// Status says whether a gateway slot is free or metered, and when its
// env: or file: key can't be read, before a call finds out.
func TestAssistStatusGatewayCostAndKey(t *testing.T) {
	home := t.TempDir()
	st := config.Settings{Assist: config.AssistSettings{Fast: "gateway:home", FastModel: "small", Reasoning: "gateway:work", ReasoningModel: "big"},
		Gateways: map[string]config.Gateway{
			"home": {URL: "http://127.0.0.1:1", Cost: "free", Key: "file:~/gw.key"},
			"work": {URL: "http://127.0.0.1:1", Key: "op://vault/item"},
		}}
	d := assistDeps{settings: func() (config.Settings, error) { return st, nil }, state: t.TempDir(), home: home,
		getenv: func(string) string { return "" }, now: time.Now, in: strings.NewReader("")}
	var out, errb strings.Builder
	runAssist(d, nil, &out, &errb)
	for _, want := range []string{`free (the gateway's cost = "free")`, "metered: counts toward", "! gateway home: AFK can't read its key: file:~/gw.key"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	if strings.Count(out.String(), "!") != 1 {
		t.Errorf("status shouldn't look up op:// keys: %s", out.String())
	}
	os.WriteFile(filepath.Join(home, "gw.key"), []byte("k\n"), 0o600)
	out.Reset()
	runAssist(d, []string{"--json"}, &out, &errb)
	if strings.Contains(out.String(), "problem") || !strings.Contains(out.String(), `"cost":"free"`) || !strings.Contains(out.String(), `"cost":"metered"`) {
		t.Errorf("%s", out.String())
	}
}

func TestAssistShorten(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "AGENTS.md")
	old := "# Rules\n\nAlways, always run every one of the tests before you commit anything at all.\n"
	os.WriteFile(p, []byte(old), 0o644)
	d := testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "local", ReasoningModel: "m"}, "# Rules\n\nRun the tests before committing.\n")

	var out, errb strings.Builder
	if code := runAssist(d, []string{"shorten", p}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "add -y") {
		t.Errorf("not a terminal, no -y: %d %s", code, errb.String())
	}
	out.Reset()
	if code := runAssist(d, []string{"shorten", p, "--json"}, &out, &errb); code != 0 || !strings.Contains(out.String(), `"written":false`) || !strings.Contains(out.String(), `"by":"m on this machine"`) {
		t.Errorf("%d %s %s", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(p); string(b) != old {
		t.Fatal("--json alone wrote the file")
	}
	d.interactive, d.in = true, strings.NewReader("n\n")
	out.Reset()
	runAssist(d, []string{"shorten", p}, &out, &errb)
	if s := out.String(); !strings.Contains(s, "Suggested by m on this machine") || !strings.Contains(s, "+ Run the tests before committing.") || !strings.Contains(s, "Nothing changed") {
		t.Errorf("%s", s)
	}
	out.Reset()
	if code := runAssist(d, []string{"shorten", p, "-y"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Written") {
		t.Fatalf("%d %s %s", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(p); string(b) != "# Rules\n\nRun the tests before committing.\n" {
		t.Errorf("%q", b)
	}

	off := testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "off"}, "")
	errb.Reset()
	if code := runAssist(off, []string{"shorten", p, "-y"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "assist.reasoning is off") {
		t.Errorf("%d %s", code, errb.String())
	}
}

func TestAssistIsACommandOnlyWithItsOwnWords(t *testing.T) {
	for argv, want := range map[string]bool{
		"assist":                    true,
		"assist --json":             true,
		"assist status":             true,
		"assist shorten CLAUDE.md":  true,
		"assist shorten a.md -y":    true,
		"assist me with the parser": false,
		"assist shorten":            true,
		"assist shorten -y":         true,
		"assist shorten the readme": true,
		"assist --bogus":            false,
	} {
		if got := isAssistCommand(strings.Fields(argv)); got != want {
			t.Errorf("%q: %v", argv, got)
		}
	}
}

func TestPlanRouteMustBeThePlan(t *testing.T) {
	if why := planRouteProblem(engine.Route{Harness: "claude", CostClass: "api-metered"}); !strings.Contains(why, "API key") {
		t.Error(why)
	}
	if why := planRouteProblem(engine.Route{Harness: "claude", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "http://gw"}); !strings.Contains(why, "gateway") {
		t.Error(why)
	}
	if why := planRouteProblem(engine.Route{Harness: "claude", CostClass: "subscription", LaunchClass: "claude-native"}); why != "" {
		t.Error(why)
	}
}

func TestAssistShortenWithoutAFileIsAUsageError(t *testing.T) {
	d := testAssist(t, config.AssistSettings{Fast: "off", Reasoning: "off"}, "")
	var out, errb strings.Builder
	if code := runAssist(d, []string{"shorten"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "one file") {
		t.Errorf("%d %s", code, errb.String())
	}
}
