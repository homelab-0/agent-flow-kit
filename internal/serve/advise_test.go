package serve

import (
	"encoding/json"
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

func TestAdviseDoesntSpendTheKeysRuns(t *testing.T) {
	r := newRig(t, false)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter, Limits: &apikey.Limits{PerMinute: 1}})
	for i := 0; i < 3; i++ {
		if resp, body := r.post("/v1/afk/advise", rk, `{"cli":"claude","task":"quick"}`); resp.StatusCode != 200 {
			t.Fatalf("advice %d: %d %s", i, resp.StatusCode, body)
		}
	}
}
