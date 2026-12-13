package serve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
)

func TestSharedPlanAcrossKeys(t *testing.T) {
	r := newRig(t, true)
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	if err := os.WriteFile(cfg, []byte("version=1\n[serve]\nplan_runs=true\n[limits.plan]\nshared=true\nper_hour=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"first", "second"} {
		key := r.key(apikey.New{Name: name, Kind: apikey.KindHarness, Harness: "claude"})
		res, body := r.post("/v1/chat/completions", key, `{"model":"claude/sonnet","messages":[{"role":"user","content":"hi"}]}`)
		if res.StatusCode != []int{200, 429}[i] {
			t.Fatalf("%d: %s", res.StatusCode, body)
		}
	}
	if r.runCount() != 1 {
		t.Fatal("both keys ran")
	}
}
