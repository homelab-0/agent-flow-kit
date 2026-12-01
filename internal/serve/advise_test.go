package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
)

func TestAdviseAnswersWithoutRunningAnything(t *testing.T) {
	r := newRig(t, false)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"review","prompt":"look over the auth module"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var a struct {
		Schema        string `json:"schema"`
		CLI           string `json:"cli"`
		Task          string `json:"task"`
		SubagentModel string `json:"subagent_model"`
		Route         struct {
			Harness string `json:"harness"`
		} `json:"route"`
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil || a.Schema != "afk-advice/1" || a.CLI != "claude" || a.Task != "review" || a.SubagentModel == "" || a.Route.Harness != "claude" {
		t.Errorf("%v %s", err, body)
	}
	// A harness key asks about its own CLI without naming it.
	hk := r.key(apikey.New{Name: "cc", Kind: apikey.KindHarness, Harness: "claude"})
	if resp, body := r.post("/v1/afk/advise", hk, `{"prompt":"rename a variable"}`); resp.StatusCode != 200 || !strings.Contains(body, `"cli":"claude"`) {
		t.Errorf("harness key: %d %s", resp.StatusCode, body)
	}
	if r.runCount() != 0 {
		t.Error("advice ran a CLI")
	}
}

func TestAdviseRefusals(t *testing.T) {
	r := newRig(t, false)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	hk := r.key(apikey.New{Name: "cc", Kind: apikey.KindHarness, Harness: "claude"})
	for _, tc := range []struct {
		name, token, body string
		status            int
		says              string
	}{
		{"no key", "", `{"cli":"claude","prompt":"x"}`, 401, "no API key"},
		{"another CLI on a harness key", hk, `{"cli":"codex","prompt":"x"}`, 403, "reaches claude only"},
		{"no CLI on a router key", rk, `{"prompt":"x"}`, 400, "name the CLI"},
		{"nothing to go on", rk, `{"cli":"claude"}`, 400, "prompt"},
		{"a CLI AFK doesn't know", rk, `{"cli":"nope","prompt":"x"}`, 400, "doesn't know a CLI"},
		{"a bad task", rk, `{"cli":"claude","task":"dance","prompt":"x"}`, 400, "dance"},
		{"an unknown field", rk, `{"cli":"claude","prompt":"x","model":"opus"}`, 400, "advice request"},
		{"not JSON", rk, `hello`, 400, "advice request"},
		{"too long", rk, `{"cli":"claude","prompt":"` + strings.Repeat("a", MaxPrompt+1) + `"}`, 413, "KiB"},
	} {
		resp, body := r.post("/v1/afk/advise", tc.token, tc.body)
		if resp.StatusCode != tc.status || !strings.Contains(body, tc.says) {
			t.Errorf("%s: %d %s", tc.name, resp.StatusCode, body)
		}
	}
}

func TestAdviseCountsAsARequestButTakesNoRun(t *testing.T) {
	r := newRig(t, false)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter, Limits: &apikey.Limits{PerMinute: 2, Concurrent: 1}})
	k, _ := r.store.Verify(rk)
	// A run is going on the key: advice still answers.
	release, denied := r.srv.Limiter.Acquire(k)
	if denied != nil {
		t.Fatal(denied)
	}
	defer release()
	if resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"quick"}`); resp.StatusCode != 200 {
		t.Fatalf("advice during a run: %d %s", resp.StatusCode, body)
	}
	// The run and the advice are the two requests this minute allows.
	if resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"quick"}`); resp.StatusCode != 429 || !strings.Contains(body, "a minute") {
		t.Errorf("third request: %d %s", resp.StatusCode, body)
	}
}

func TestAdviseRefusesTrailingData(t *testing.T) {
	r := newRig(t, false)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	if resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"quick"} {"cli":"codex"}`); resp.StatusCode != 400 {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestOwnAlertsKeepsOnlyTheKeysCLI(t *testing.T) {
	in := []any{
		map[string]any{"harnesses": []string{"claude"}, "reason": "signed out"},
		map[string]any{"harnesses": []string{"grok"}, "reason": "not signed in"},
		map[string]any{"harnesses": []string{"claude", "codex"}, "reason": "shared pool"},
	}
	if got := ownAlerts(in, "claude"); len(got) != 1 {
		t.Errorf("%v", got)
	}
}

func TestAdviseForAKeyWithNoFolderIgnoresWhereServeRuns(t *testing.T) {
	r := newRig(t, false)
	// afk serve was started in a project that prefers cheap routes.
	p := filepath.Join(r.home, ".afk", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, []byte(`{"route":{"prefer":"cheap"}}`), 0o644)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"quick"}`)
	if resp.StatusCode != 200 || !strings.Contains(body, `"prefer":"balanced"`) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}
