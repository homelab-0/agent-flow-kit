package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

func TestAdviseStaysOnTheAskersOwnModels(t *testing.T) {
	c, _ := testCore(t)
	man, _ := harness.ManifestFor("claude")
	for _, task := range []string{"quick", "coding", "complex", "review", "architecture"} {
		for _, prefer := range []string{"cheap", "balanced", "best"} {
			a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude", Task: task, Prefer: prefer}, "look over the auth module")
			if err != nil {
				t.Fatalf("%s/%s: %v", task, prefer, err)
			}
			if a.Schema != engine.SchemaAdvice || a.CLI != "claude" || a.Route.Harness != "claude" {
				t.Fatalf("%s/%s: %+v", task, prefer, a)
			}
			// Never a gateway or a local engine: a sub-agent can't be
			// pointed at one.
			if a.Route.IsGateway() || a.Route.IsLocal() {
				t.Errorf("%s/%s: a sub-agent was sent off the plan: %+v", task, prefer, a.Route)
			}
			// Only names Claude Code's sub-agents take.
			if !slices.Contains(man.Subagents.Accepts, a.SubagentModel) {
				t.Errorf("%s/%s: %q is not a model the Agent tool takes", task, prefer, a.SubagentModel)
			}
			for _, alt := range a.Alternatives {
				if alt.Prefer == a.Prefer || alt.Model == a.Model || !slices.Contains(man.Subagents.Accepts, alt.SubagentModel) {
					t.Errorf("%s/%s: alternative %+v", task, prefer, alt)
				}
			}
			if a.Note == "" || len(a.Ways) == 0 {
				t.Errorf("%s/%s: no word on where the name goes: %+v", task, prefer, a)
			}
		}
	}
}

func TestAdviseNeedsACLIItKnows(t *testing.T) {
	c, _ := testCore(t)
	var ue *UsageError
	if _, err := c.Advise(context.Background(), engine.RouteFlags{}, "x"); !errors.As(err, &ue) {
		t.Errorf("no CLI: %v", err)
	}
	if _, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "nosuch"}, "x"); !errors.As(err, &ue) {
		t.Errorf("unknown CLI: %v", err)
	}
}

func TestAdviseSaysWhenItDoesntKnowHowTheCLIPicks(t *testing.T) {
	c, _ := testCore(t)
	a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "codex", Task: "coding"}, "write the parser")
	if err != nil {
		t.Fatal(err)
	}
	if a.Route.Harness != "codex" || a.SubagentModel != a.Model || len(a.Ways) != 0 || a.Note == "" {
		t.Errorf("%+v", a)
	}
}

func TestSubagentNames(t *testing.T) {
	man, _ := harness.ManifestFor("claude")
	for in, want := range map[string]string{"opus": "opus", "claude-opus-5-5": "opus", "claude-sonnet-5-5": "sonnet", "claude-haiku-5-5": "haiku", "claude-fable-5-2": "claude-fable-5-2"} {
		if got := man.Subagents.NameFor(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	keep := subagentFilter("claude")
	if keep == nil || !keep("sonnet", "") || keep("claude-fable-5-2", "") || !keep("claude-opus-5-5", "") {
		t.Error("the filter doesn't keep to the Agent tool's names")
	}
	if subagentFilter("codex") != nil || subagentFilter("") != nil {
		t.Error("a CLI with no fixed set should keep every model")
	}
}

func writeConfig(t *testing.T, c *Core, body string) {
	t.Helper()
	cfg := config.PathsFor(c.Home, c.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A model that outscores every one the Agent tool takes, but that it
// has no name for, is never the advice.
func TestAdviseNeverNamesAModelTheSubagentCantTake(t *testing.T) {
	c, _ := testCore(t)
	writeConfig(t, c, "[route]\nsecurity_models = [\"all\"]\n")
	ex, err := c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Task: "security", Prefer: "best"}, "threat model the login flow")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Choice.Model == "opus" || ex.Choice.Model == "sonnet" {
		t.Skipf("the catalog no longer has a stronger claude model the Agent tool can't take (%s)", ex.Choice.Model)
	}
	a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude", Task: "security", Prefer: "best"}, "threat model the login flow")
	if err != nil {
		t.Fatal(err)
	}
	if a.Model == ex.Choice.Model || (a.SubagentModel != "opus" && a.SubagentModel != "sonnet" && a.SubagentModel != "haiku") {
		t.Errorf("routing picks %s; advice gave %s (%s)", ex.Choice.Model, a.Model, a.SubagentModel)
	}
}

// With a local engine up and a CLI whose sub-agents take any model, the
// advice still stays on the CLI's own sign-in.
func TestAdviseNeverSendsASubagentOffThePlan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.15.0"}`)
		case "/api/tags", "/api/ps":
			io.WriteString(w, `{"models":[{"name":"qwen3.6:27b"}]}`)
		case "/api/show":
			io.WriteString(w, `{"capabilities":["completion","tools"]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := testCore(t)
	c.Live = true
	c.Getenv = func(string) string { return "" }
	writeConfig(t, c, "\n[local]\nengines = \"off\"\nurls = [\""+srv.URL+"\"]\n\n[route]\nprefer_free = true\n")
	// The local engine is a route on claude here, and wins it for cheap work.
	ex, err := c.Explain(context.Background(), engine.RouteFlags{Task: "quick", Prefer: "cheap"}, "rename a variable")
	if err != nil {
		t.Fatal(err)
	}
	local := false
	for _, r := range ex.ByHarness {
		local = local || r.IsLocal()
	}
	if !local {
		t.Fatal("the local engine wasn't offered at all; the test proves nothing")
	}
	for _, p := range []string{"cheap", "balanced"} {
		a, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude", Task: "quick", Prefer: p}, "rename a variable")
		if err != nil {
			t.Fatal(err)
		}
		if a.Route.IsLocal() || a.Route.IsGateway() {
			t.Errorf("%s: advice sent a sub-agent off the plan: %+v", p, a.Route)
		}
	}
	// The pools are kept out on their own, not only by Claude Code's
	// fixed set of names: an override with no fixed set must not let a
	// gateway or local route through.
	f := adviceFlags(engine.RouteFlags{Harness: "claude", Model: "x", Avoid: "claude", Perm: "yolo", Pools: &engine.PoolLimits{Avoid: []string{"p"}}})
	if f.Pools == nil || !slices.Contains(f.Pools.Avoid, gatewayPool) || !slices.Contains(f.Pools.Avoid, router.LocalPool) || !slices.Contains(f.Pools.Avoid, "p") {
		t.Errorf("pools: %+v", f.Pools)
	}
	if f.Model != "" || f.Avoid != "" || f.Perm != "read-only" || f.SubagentsOf != "claude" {
		t.Errorf("flags: %+v", f)
	}
}

func TestAdviseRefusesWhatItCantScore(t *testing.T) {
	c, bin := testCore(t)
	os.WriteFile(filepath.Join(bin, "gemini"), []byte("#!/bin/sh\necho 1.0.0\n"), 0o755)
	var ue *UsageError
	if _, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "gemini"}, "x"); !errors.As(err, &ue) || !strings.Contains(ue.Msg, "doesn't route") {
		t.Errorf("gemini: %v", err)
	}
	writeConfig(t, c, "[harness.claude]\nenabled = false\n")
	if _, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude"}, "x"); !errors.As(err, &ue) || !strings.Contains(ue.Msg, "turned off") {
		t.Errorf("claude turned off: %v", err)
	}
}

// Advice runs nothing, so a yolo default doesn't stop it outside a
// trusted repository.
func TestAdviseIgnoresAYoloDefault(t *testing.T) {
	c, _ := testCore(t)
	writeConfig(t, c, "[permissions]\ndefault = \"yolo\"\n")
	if _, err := c.Advise(context.Background(), engine.RouteFlags{Harness: "claude", Task: "review"}, "x"); err != nil {
		t.Errorf("yolo default: %v", err)
	}
}

func TestSubagentNamesPreferTheMostSpecificPattern(t *testing.T) {
	s := harness.Subagents{Accepts: []string{"opus", "sonnet"}, Names: map[string]string{"claude-*": "sonnet", "claude-opus-*": "opus"}}
	if got := s.NameFor("claude-opus-5-5"); got != "opus" {
		t.Errorf("claude-opus-5-5: %s", got)
	}
	if n, ok := s.Name("weird", "claude-opus-5-5"); !ok || n != "opus" {
		t.Errorf("by canonical: %s %v", n, ok)
	}
	if _, ok := s.Name("weird", ""); ok {
		t.Error("a name outside the set was taken")
	}
}

// A model pinned on a CLI whose own plan doesn't serve it, but that the
// CLI reaches through a local engine (or a gateway), runs there: pinned
// on the plan it would be refused as a model the plan lacks. With
// OwnSignIn (afk race, /second) a CLI takes its best plan route.
func TestAPinnedModelRunsWhereTheCLIReachesIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.15.0"}`)
		case "/api/tags", "/api/ps":
			io.WriteString(w, `{"models":[{"name":"qwen3.6:27b"}]}`)
		case "/api/show":
			io.WriteString(w, `{"capabilities":["completion","tools"]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, _ := testCore(t)
	c.Live = true
	c.Getenv = func(string) string { return "" }
	writeConfig(t, c, "\n[local]\nengines = \"off\"\nurls = [\""+srv.URL+"\"]\n")
	ex, err := c.Explain(context.Background(), engine.RouteFlags{Task: "quick", Prefer: "cheap"}, "rename a variable")
	if err != nil {
		t.Fatal(err)
	}
	var local engine.Route
	for _, r := range ex.ByHarness {
		if r.IsLocal() {
			local = r
		}
	}
	if local.Model == "" {
		t.Fatal("the local engine wasn't offered at all; the test proves nothing")
	}
	ex, err = c.Explain(context.Background(), engine.RouteFlags{Harness: local.Harness, Model: local.Model}, "rename a variable")
	if err != nil {
		t.Fatal(err)
	}
	if !ex.Choice.IsLocal() || ex.Choice.Model != local.Model || !ex.Choice.Pinned || local.Pinned {
		t.Errorf("pinned %s / %s ran as %s (%s, pool %s)", local.Harness, local.Model, ex.Choice.Model, ex.Choice.LaunchClass, ex.Choice.EntitlementPool)
	}
	for _, original := range []engine.Route{local, ex.Choice} {
		f := engine.RouteFlags{Task: "quick", Harness: original.Harness, Model: original.Model, NotYourPin: true}
		d, err := c.decideHeld(t.Context(), f, "continue", nil, &original)
		if err != nil {
			t.Fatal(err)
		}
		got, err := toEngineRoute(d.choice)
		if err != nil || got.Pinned != original.Pinned {
			t.Fatalf("restart pin = %v, want %v: %v", got.Pinned, original.Pinned, err)
		}
	}
	// A policy rejection must not turn a discovered engine model
	// into an arbitrary model name on the CLI's own login.
	for name, flags := range map[string]engine.RouteFlags{
		"review":        {Task: "review", Model: local.Model, Harness: local.Harness},
		"model alone":   {Task: "review", Model: local.Model},
		"qualified":     {Task: "review", Model: "ollama/" + local.Model, Harness: local.Harness},
		"pool excluded": {Task: "quick", Model: local.Model, Harness: local.Harness, Pools: &engine.PoolLimits{Avoid: []string{"local"}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.Explain(context.Background(), flags, "check this change")
			var blocked *NoRouteError
			if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "local") {
				t.Fatalf("expected a refusal for the local pin, got %v", err)
			}
		})
	}
	t.Run("reviews enabled", func(t *testing.T) {
		c.Getenv = func(key string) string {
			if key == "AFK_ROUTER_ALLOW_FREE_REVIEWERS" {
				return "1"
			}
			return ""
		}
		defer func() { c.Getenv = func(string) string { return "" } }()
		ex, err := c.Explain(context.Background(), engine.RouteFlags{Task: "review", Model: local.Model, Harness: local.Harness}, "check this change")
		if err != nil || !ex.Choice.IsLocal() || ex.Choice.EngineURL != srv.URL {
			t.Fatalf("local reviewer: %+v %v", ex, err)
		}
	})
	ex, err = c.Explain(context.Background(), engine.RouteFlags{Task: "quick", Harness: "claude", Model: "ollama/" + local.Model}, "hi")
	if err != nil || !ex.Choice.IsLocal() || ex.Choice.Model != local.Model {
		t.Errorf("qualified pin: %+v %v", ex, err)
	}
	// A model the plan serves stays a plain pin.
	ex, err = c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Model: "sonnet"}, "rename a variable")
	if err != nil || ex.Choice.IsLocal() || ex.Choice.IsGateway() || ex.Choice.Model != "sonnet" {
		t.Errorf("claude / sonnet: %+v %v", ex.Choice, err)
	}
	// On its own sign-in only, a CLI named takes a plan route.
	ex, err = c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Task: "quick", Prefer: "cheap", OwnSignIn: true}, "rename a variable")
	if err != nil || ex.Choice.IsLocal() || ex.Choice.IsGateway() {
		t.Errorf("own sign-in: %+v %v", ex.Choice, err)
	}
	t.Run("same ID on two providers", func(t *testing.T) {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"object":"list","data":[{"id":"qwen3.6:27b"}]}`)
		}))
		defer gw.Close()
		c.Getenv = func(k string) string {
			if k == "GWK" {
				return "k"
			}
			return ""
		}
		writeConfig(t, c, "\n[local]\nengines = \"off\"\nurls = [\""+srv.URL+"\"]\n[gateway.gw]\nurl = \""+gw.URL+"\"\nkey = \"env:GWK\"\n")
		ex, err := c.Explain(context.Background(), engine.RouteFlags{Task: "quick", Harness: "claude", Model: "gateway/" + local.Model}, "hi")
		if err != nil || !ex.Choice.IsGateway() || ex.Choice.Model != local.Model {
			t.Fatalf("gateway pin: %+v %v", ex, err)
		}
		for _, h := range []string{"", "claude"} {
			_, err = c.Explain(context.Background(), engine.RouteFlags{Task: "quick", Harness: h, Model: "ollama/" + local.Model, Pools: &engine.PoolLimits{Avoid: []string{"local"}}}, "hi")
			var blocked *NoRouteError
			if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "local") {
				t.Errorf("excluded local pin with harness %q: %v", h, err)
			}
		}
	})
}

// A gateway model pinned while the gateway is set aside after a failed run
// is refused with the reason, never sent to the CLI's own sign-in.
func TestAPinnedGatewayModelOnASetAsideGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"object":"list","data":[{"id":"gw-only-model"}]}`)
	}))
	defer srv.Close()
	c, _ := testCore(t)
	c.Live = true
	signals := filepath.Join(c.Home, "signals.json")
	if err := os.WriteFile(signals, []byte(`{"pools":{"litellm-local":{"degraded_kind":"auth","degraded_reason":"401 upstream rejected\nmore","ttl_sec":86400,"updated_epoch":`+strconv.FormatInt(time.Now().Unix(), 10)+`,"used_pct":100}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AFK_ROUTER_SIGNALS_FILE": signals, "GWK": "k"}
	c.Getenv = func(k string) string { return env[k] }
	writeConfig(t, c, "\n[local]\nengines = \"off\"\n\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\n")
	_, err := c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Model: "gw-only-model"}, "hi")
	if err == nil || !strings.Contains(err.Error(), "set aside") || !strings.Contains(err.Error(), "401 upstream rejected") || strings.Contains(err.Error(), "more") {
		t.Errorf("err %v", err)
	}
}

// A gateway model the gateway prices runs when you pin it yourself, and
// says it is billed per token; a served call naming it, with
// pay-per-token routes off, is refused with why, never sent to the CLI's
// own sign-in.
func TestAPinnedMeteredGatewayModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"paid-model"}]}`)
		case "/model/info":
			io.WriteString(w, `{"data":[{"model_name":"paid-model","litellm_params":{"model":"deepseek/deepseek-v4.1-flash"},"model_info":{"input_cost_per_token":2.7e-7,"output_cost_per_token":1.1e-6}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, _ := testCore(t)
	c.Live = true
	env := map[string]string{"GWK": "k"}
	c.Getenv = func(k string) string { return env[k] }
	writeConfig(t, c, "\n[local]\nengines = \"off\"\n\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\nkind = \"litellm\"\n")
	ex, err := c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Model: "paid-model"}, "hi")
	if err != nil || !ex.Choice.IsGateway() || ex.Choice.CostClass != "api-metered" {
		t.Fatalf("pinned by hand: %+v %v", ex, err)
	}
	for _, name := range []string{"paid-model", "gateway/paid-model"} {
		_, err = c.Explain(context.Background(), engine.RouteFlags{Task: "review", Harness: "claude", Model: name}, "check this change")
		var blocked *NoRouteError
		if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "gateway") {
			t.Errorf("expected a refusal for the gateway pin, got %v", err)
		}
	}
	_, err = c.Explain(context.Background(), engine.RouteFlags{Harness: "claude", Model: "paid-model", NotYourPin: true}, "hi")
	if err == nil || !strings.Contains(err.Error(), "billed per token") || !strings.Contains(err.Error(), "route.allow_metered") {
		t.Errorf("served: %v", err)
	}
}

func TestGatewayAliasPin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"object":"list","data":[{"id":"qwen36-27b"}]}`)
	}))
	defer srv.Close()
	c, _ := testCore(t)
	c.Live = true
	c.Getenv = func(k string) string {
		if k == "GWK" {
			return "k"
		}
		return ""
	}
	writeConfig(t, c, "\n[local]\nengines = \"off\"\n[gateway.gw]\nurl = \""+srv.URL+"\"\nkey = \"env:GWK\"\ncost = \"free\"\n")
	for _, id := range []string{"local/qwen3.6-27b", "gateway/qwen36-27b"} {
		for _, h := range []string{"claude", ""} {
			f := engine.RouteFlags{Task: "quick", Harness: h, Model: id}
			ex, err := c.Explain(context.Background(), f, "hi")
			if err != nil || !ex.Choice.IsGateway() || !ex.Choice.Pinned || ex.Choice.Model != "qwen36-27b" {
				t.Errorf("expected gateway for %s (%q), err=%v", id, h, err)
			}
			f.Task = "review"
			_, err = c.Explain(context.Background(), f, "check")
			var blocked *NoRouteError
			if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "gateway") {
				t.Errorf("expected refusal for %s (%q), err=%v", id, h, err)
			}
		}
	}
}
