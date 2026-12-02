package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

func TestOwnSecretsStayOutOfTheCLI(t *testing.T) {
	c, _ := testCore(t)
	env := map[string]string{
		"AFK_GATEWAY_KEY": "legacy", "WORK_KEY": "w", "MINE": "m", "AFK_GATEWAY_KEY_ENV": "MINE",
		"OPENAI_API_KEY": "o", "AFK_LITELLM_BASE_URL": "https://work.example", "EVALS_KEY": "e",
	}
	c.Getenv = func(k string) string { return env[k] }
	cfg := filepath.Join(c.Home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	// One gateway keeps its key in a plain variable, one in a vendor's own
	// variable (left alone), one in a variable that isn't set.
	body := "version = 1\n[gateway.work]\nurl = \"https://work.example\"\nkey = \"env:WORK_KEY\"\n" +
		"[gateway.oa]\nurl = \"https://oa.example\"\nkey = \"env:OPENAI_API_KEY\"\n" +
		"[gateway.off]\nurl = \"https://off.example\"\nkey = \"env:NOT_SET\"\n" +
		"[bench.custom.evals]\nurl = \"https://evals.example/b.json\"\nkey = \"env:EVALS_KEY\"\nkey_header = \"x-key\"\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	want := []string{"AFK_GATEWAY_KEY", "EVALS_KEY", "MINE", "WORK_KEY"}

	// A plan login launch: the keys go, the vendor's variable stays.
	p, err := c.LaunchPlan(context.Background(), engine.Route{Harness: "codex", Model: "m", LaunchClass: "codex-plan"}, "interactive", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.EnvUnset, want) {
		t.Fatalf("env_unset = %v, want %v", p.EnvUnset, want)
	}

	// A gateway launch still gets its key, copied before the variable goes.
	g, err := c.LaunchPlan(context.Background(), engine.Route{Harness: "claude", Model: "q", EntitlementPool: "litellm-local", CostClass: "free", LaunchClass: "claude-gateway", GatewayURL: "https://work.example"}, "interactive", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	var base []string
	for k, v := range env {
		base = append(base, k+"="+v)
	}
	out, err := launch.BuildEnv(base, g.EnvSet, g.EnvFrom, g.EnvUnset)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(out, "\n") + "\n"
	if !strings.Contains(got, "ANTHROPIC_AUTH_TOKEN=m\n") || !strings.Contains(got, "OPENAI_API_KEY=o\n") {
		t.Fatalf("the launch lost a variable it needs:\n%s", got)
	}
	for _, n := range want {
		if strings.Contains(got, n+"=") {
			t.Fatalf("%s reached the CLI:\n%s", n, got)
		}
	}

	// A benchmark variable that a server synced into this CLI reads stays;
	// a gateway key goes even then, and so does either for a CLI the
	// server isn't synced into.
	mcpToml := "[[server]]\nname = \"evals\"\ncommand = [\"evals-mcp\"]\nenv = [\"EVALS_KEY\", \"WORK_KEY\"]\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(cfg), "mcp.toml"), []byte(mcpToml), 0o644); err != nil {
		t.Fatal(err)
	}
	codexPlan := engine.Route{Harness: "codex", Model: "m", LaunchClass: "codex-plan"}
	if p, err = c.LaunchPlan(context.Background(), codexPlan, "interactive", "", nil, ""); err != nil || !reflect.DeepEqual(p.EnvUnset, want) {
		t.Fatalf("not synced: %v %v", p.EnvUnset, err)
	}
	state := filepath.Join(statedir.Dir(c.Home, c.getenv), "mcp.json")
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte(`{"managed":{"codex/evals":{"hash":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err = c.LaunchPlan(context.Background(), codexPlan, "interactive", "", nil, ""); err != nil || !reflect.DeepEqual(p.EnvUnset, []string{"AFK_GATEWAY_KEY", "MINE", "WORK_KEY"}) {
		t.Fatalf("synced: %v %v", p.EnvUnset, err)
	}

	// AFK_KEEP_SECRETS=1 leaves the environment alone.
	env["AFK_KEEP_SECRETS"] = "1"
	p, err = c.LaunchPlan(context.Background(), engine.Route{Harness: "codex", Model: "m", LaunchClass: "codex-plan"}, "interactive", "", nil, "")
	if err != nil || len(p.EnvUnset) != 0 {
		t.Fatalf("kept: %v %v", p.EnvUnset, err)
	}
}
