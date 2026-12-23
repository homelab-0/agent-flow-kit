package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func stubLocalEndpoint() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.15.0"}`)
		case "/api/tags", "/api/ps":
			io.WriteString(w, `{"models":[{"name":"local-test","context_length":32768}]}`)
		case "/api/show":
			io.WriteString(w, `{"capabilities":["completion","tools"]}`)
		case "/v1/messages":
			w.WriteHeader(400)
		default:
			http.NotFound(w, r)
		}
	}))
}

// Two independent engines advertise the same ID. Check the actual
// launch environment and session arguments, not just the route label.
func TestLocalEndpointRollover(t *testing.T) {
	one, two := stubLocalEndpoint(), stubLocalEndpoint()
	defer one.Close()
	defer two.Close()
	cfg := func(urls ...string) string {
		return "[session]\nrollover_at=70\n[local]\nengines=\"off\"\nurls=[\"" + strings.Join(urls, "\",\"") + "\"]\n"
	}
	h, stubs, home := hereWith(t, cfg(one.URL))
	old := h.c.Getenv
	h.c.Getenv = func(k string) string {
		if k == "AFK_LOCAL_ENGINES" {
			return ""
		}
		return old(k)
	}
	h.c.Live = true
	start := h.c.Headless
	h.c.Headless = func(ctx context.Context, args, env []string, cwd string) ([]byte, []byte, int) {
		if !slices.Contains(env, "ANTHROPIC_BASE_URL="+one.URL) || !slices.Contains(env, "ANTHROPIC_AUTH_TOKEN=local") {
			t.Error("provider changed")
		}
		return start(ctx, args, env, cwd)
	}
	stubs.answer = func(string, []string) (string, int) {
		return saidWithContext("remember the test case", 25000, false), 0
	}
	flags := engine.RouteFlags{Harness: "claude", Model: "local-test", Task: "coding", Perm: "read-only"}
	_, conv, _, output := h.send(t, "fix parser", flags, nil)
	if conv == nil || !conv.route.IsLocal() || conv.ctx == nil || conv.ctx.Window != 32768 {
		t.Fatalf("first turn %s", output)
	}
	pend, notice, _, _, _, rolled, out := h.afterTurnNow(t, conv, "")
	if !rolled || pend == nil || pend.Endpoint == nil || !pend.Automatic || len(stubs.ran) != 1 {
		t.Fatalf("handoff %q %s", notice, out)
	}
	pend.PinHarness, pend.PinModel = flags.Harness, flags.Model
	h.handoff = pend
	const next = "cover empty files"
	// A changed model, disappeared endpoint and a newly restricted task
	// must all preserve the draft and note. No other route takes them.
	checkBlocked := func(f engine.RouteFlags) {
		t.Helper()
		r, kept, draft, out := h.send(t, next, f, conv)
		if r != nil || kept != conv || h.handoff != pend || draft != next || len(stubs.ran) != 1 {
			t.Fatalf("failure lost state or launched an agent: %q %s", draft, out)
		}
	}
	changed := flags
	changed.Model = "sonnet"
	checkBlocked(changed)
	setConfig(t, home, cfg(two.URL))
	checkBlocked(flags)
	setConfig(t, home, cfg(two.URL, one.URL))
	changed = flags
	changed.Task = "review"
	checkBlocked(changed)
	r, fresh, draft, out := h.send(t, next, flags, conv)
	if r == nil || fresh == nil || fresh == conv || draft != "" || h.handoff != nil || len(stubs.ran) != 2 {
		t.Fatalf("restart: %q %s", draft, out)
	}
	if !fresh.route.SameLaunch(conv.route) || r.rec.Task != conv.task || r.rec.RolledFrom != conv.last || fresh.link != 2 || fresh.offset != 1 {
		t.Fatal("broken history")
	}
	argv := strings.Join(stubs.last(), " ")
	if strings.Contains(argv, "--resume") || !strings.Contains(argv, "remember the test case") || !strings.Contains(argv, "fix parser") || !strings.Contains(argv, next) {
		t.Fatal(argv)
	}
}

func TestGatewayEndpointRollover(t *testing.T) {
	for _, model := range []string{"gw-test", "qwen36-27b"} {
		t.Run(model, func(t *testing.T) { testGatewayEndpointRollover(t, model) })
	}
}
func testGatewayEndpointRollover(t *testing.T, model string) {
	var state atomic.Value
	state.Store("free")
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"object":"list","data":[{"id":"`+model+`"}]}`)
		case "/model/info":
			price := `,"input_cost_per_token":0`
			upstream := "local/a"
			switch state.Load().(string) {
			case "paid":
				price = `,"input_cost_per_token":0.0001`
			case "down":
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			case "missing":
				io.WriteString(w, `{"data":[]}`)
				return
			case "unpriced":
				price = ""
			case "changed":
				upstream = "other/b"
			}
			io.WriteString(w, `{"data":[{"model_name":"`+model+`","litellm_params":{"model":"`+upstream+`"},"model_info":{"mode":"chat"`+price+`}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()
	cfg := func(name string) string {
		return "[gateway." + name + "]\nurl=\"" + gw.URL + "\"\nkey=\"env:GWK\"\nkind=\"litellm\"\ncost=\"free\"\n"
	}
	h, stubs, home := hereWith(t, cfg("original"))
	h.c.Live = true
	old := h.c.Getenv
	h.c.Getenv = func(k string) string {
		if k == "GWK" {
			return "test-key"
		}
		return old(k)
	}
	h.c.Environ = func() []string { return []string{"PATH=/usr/bin", "GWK=test-key"} }
	stubs.answer = func(string, []string) (string, int) { return saidWithContext("first answer", 780000, false), 0 }
	flags := engine.RouteFlags{Harness: "claude", Model: model, Task: "coding"}
	_, conv, _, output := h.send(t, "first request", flags, nil)
	if conv == nil || !conv.route.IsGateway() || !conv.route.CanRestartEndpoint() {
		t.Fatalf("first turn %s", output)
	}
	pend, _, _, _, _, rolled, out := h.afterTurnNow(t, conv, "")
	if !rolled || pend == nil || pend.Endpoint == nil || len(stubs.ran) != 1 {
		t.Fatalf("handoff: %s", out)
	}
	pend.PinHarness, pend.PinModel = flags.Harness, flags.Model
	h.handoff = pend
	repair := func() bool {
		res, err := h.c.Print(t.Context(), core.PrintRequest{Flags: engine.RouteFlags{Harness: "claude", Task: "coding", Perm: "edits", NotYourPin: true}, Prompt: "repair", RequireContinuationMode: "edits", Continue: &core.Conversation{Route: conv.route, Session: conv.session}}, nil)
		return err == nil && res.Continued && res.OK
	}
	blocked := func() {
		t.Helper()
		if repair() || len(stubs.ran) != 1 {
			t.Fatal("automatic repair used stale gateway metadata")
		}
		r, kept, draft, out := h.send(t, "continue", flags, conv)
		if r != nil || kept != conv || h.handoff != pend || draft != "continue" || len(stubs.ran) != 1 {
			t.Fatalf("unexpected launch or dropped state: %s", out)
		}
	}
	for _, stage := range []string{"paid", "down", "missing", "unpriced", "changed"} {
		state.Store(stage)
		blocked() // no manual cache invalidation
	}
	state.Store("free")
	setConfig(t, home, cfg("different"))
	blocked()
	setConfig(t, home, cfg("original"))
	r, fresh, _, out := h.send(t, "continue", flags, conv)
	if r == nil || fresh == nil || fresh == conv || !fresh.route.SameLaunch(conv.route) || len(stubs.ran) != 2 || slices.Contains(stubs.last(), "--resume") {
		t.Fatalf("restart: %s", out)
	}
	if !repair() || len(stubs.ran) != 3 || !slices.Contains(stubs.last(), "--resume") {
		t.Fatal("verified gateway did not resume")
	}
	// A bundled score is not evidence that the model is free.
	setConfig(t, home, strings.Replace(cfg("original"), "cost=\"free\"", "", 1))
	_, unverified, _, out := h.send(t, "new", flags, nil)
	if unverified == nil || unverified.route.CostClass != "unknown" || unverified.route.CanRestartEndpoint() {
		t.Fatalf("unknown catalog cost: %s %+v", out, unverified)
	}
	// A gateway subscription override conflicting with reported billing
	// must not reserve a note the same endpoint would then refuse.
	state.Store("paid")
	blockedPrice := cfg("original") + "\n[gateway.original.models." + model + "]\ncost=\"subscription\"\n"
	setConfig(t, home, blockedPrice)
	_, _, _, _ = h.send(t, "continue", flags, fresh) // force a fresh price probe
	_, conflict, _, out := h.send(t, "new", flags, nil)
	if conflict == nil || conflict.route.CanRestartEndpoint() || conflict.route.CostClass != "gateway-subscription" {
		t.Fatalf("conflicting price: %s %+v", out, conflict)
	}
}

func TestGatewayHandoffCostEligibility(t *testing.T) {
	for _, cost := range []string{"", "unknown", "api-metered", "subscription", "free", "gateway-subscription"} {
		r := engine.Route{LaunchClass: "claude-gateway", Harness: "claude", Model: "m", GatewayURL: "https://gateway.invalid", CostClass: cost}
		if r.CanRestartEndpoint() {
			t.Fatal("no verified listing")
		}
		r.GatewayIdentity = "checked"
		if r.CanRestartEndpoint() != (cost == "free" || cost == "gateway-subscription") {
			t.Errorf("unexpected eligibility for %s", cost)
		}
		r.MeteredByYou = true
		if r.CanRestartEndpoint() {
			t.Errorf("accepted a metered pin for %s", cost)
		}
	}
}
