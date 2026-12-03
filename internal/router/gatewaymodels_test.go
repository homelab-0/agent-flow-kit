package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A LiteLLM gateway like a homelab's: a self-hosted model, a paid API, a
// plan login whose price LiteLLM doesn't know, a name with two
// deployments that disagree, an embedding model and one it says nothing
// about.
func liteLLMServer(t *testing.T, infoCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-gw" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"dub-text"},{"id":"deepseek-v4.1-flash"},{"id":"chatgpt-gpt-6-astra"},{"id":"split"},{"id":"nomic"},{"id":"mystery-model"}]}`)
		case "/model/info":
			infoCalls.Add(1)
			fmt.Fprint(w, `{"data":[
			 {"model_name":"dub-text","litellm_params":{"model":"hosted_vllm/Qwen/Qwen3-4B-Instruct-2507","api_key":"secret"},"model_info":{"mode":"chat","input_cost_per_token":0,"output_cost_per_token":0,"litellm_provider":"hosted_vllm"}},
			 {"model_name":"deepseek-v4.1-flash","litellm_params":{"model":"deepseek/deepseek-v4.1-flash"},"model_info":{"mode":"chat","input_cost_per_token":2.7e-7,"output_cost_per_token":1.1e-6,"litellm_provider":"deepseek","max_input_tokens":128000,"supports_function_calling":true}},
			 {"model_name":"chatgpt-gpt-6-astra","litellm_params":{"model":"chatgpt/gpt-6-astra"},"model_info":{"mode":"responses","litellm_provider":"chatgpt"}},
			 {"model_name":"split","litellm_params":{"model":"openai/gpt-6-astra"},"model_info":{"input_cost_per_token":1e-6}},
			 {"model_name":"split","litellm_params":{"model":"hosted_vllm/qwen36-27b"},"model_info":{"input_cost_per_token":0}},
			 {"model_name":"nomic","litellm_params":{"model":"ollama/nomic-embed-text"},"model_info":{"mode":"embedding"}}
			]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func gatewayEnv(srv *httptest.Server, home string) ProbeEnv {
	return ProbeEnv{
		Home: home, Getenv: func(string) string { return "" }, Now: time.Unix(1_800_000_000, 0),
		GatewayURL: srv.URL, GatewayKind: "litellm", Live: true, HTTP: srv.Client(),
		GatewayKey: func(context.Context) (string, error) { return "sk-gw", nil },
	}
}

func byName(ms []GatewayModel) map[string]GatewayModel {
	out := map[string]GatewayModel{}
	for _, m := range ms {
		out[m.Name] = m
	}
	return out
}

// What LiteLLM reports decides what each model is and costs; what it
// doesn't report stays unknown, and only a model known on both counts is
// routable.
func TestGatewayModelsFromLiteLLM(t *testing.T) {
	var calls atomic.Int32
	srv := liteLLMServer(t, &calls)
	home := t.TempDir()
	p := ProbeGateway(context.Background(), gatewayEnv(srv, home))
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	ms := byName(r.GatewayModels())

	if _, ok := ms["nomic"]; ok {
		t.Error("an embedding model is listed")
	}
	if m := ms["dub-text"]; m.Is != "hosted_vllm/Qwen/Qwen3-4B-Instruct-2507" || m.IsFrom != FromGateway || m.Cost != GatewayCostFree || m.CostFrom != FromGateway || !m.Routable || m.Scored {
		t.Errorf("dub-text: %+v", m)
	}
	if m := ms["deepseek-v4.1-flash"]; m.Cost != GatewayCostMetered || !m.Routable || m.Info == nil || *m.Info.InPerMTok != 0.27 || *m.Info.OutPerMTok != 1.1 || m.Info.Context != 128000 {
		t.Errorf("deepseek: %+v %+v", m, m.Info)
	}
	// A plan login behind LiteLLM: AFK knows the model (and its scores)
	// but not the cost, so routing leaves it alone until you set one.
	if m := ms["chatgpt-gpt-6-astra"]; m.Is != "chatgpt/gpt-6-astra" || !m.Scored || m.Cost != CostUnknown || m.Routable || !strings.Contains(m.Why, "costs") {
		t.Errorf("chatgpt-gpt-6-astra: %+v", m)
	}
	// Two deployments that send the name to different models: neither
	// what it is nor what it costs can be told.
	if m := ms["split"]; m.Is != "" || m.Cost != CostUnknown || m.Routable {
		t.Errorf("split: %+v", m)
	}
	if m := ms["mystery-model"]; m.Is != "" || m.Routable || !strings.Contains(m.Why, "can't tell what model") {
		t.Errorf("mystery: %+v", m)
	}
	if calls.Load() != 1 {
		t.Fatalf("/model/info asked %d times", calls.Load())
	}
	// Asked again within the hour with the same list: the kept answer.
	ProbeGateway(context.Background(), gatewayEnv(srv, home))
	if calls.Load() != 1 {
		t.Errorf("the kept answer wasn't used: %d calls", calls.Load())
	}
	e := gatewayEnv(srv, home)
	e.Now = e.Now.Add(2 * time.Hour)
	ProbeGateway(context.Background(), e)
	if calls.Load() != 2 {
		t.Errorf("an answer older than an hour was used: %d calls", calls.Load())
	}
}

// Your settings win over the gateway's report, and a model you name
// takes the catalog's scores for it.
func TestGatewayModelSettingsWin(t *testing.T) {
	var calls atomic.Int32
	srv := liteLLMServer(t, &calls)
	p := ProbeGateway(context.Background(), gatewayEnv(srv, t.TempDir()))
	r := &Router{Catalog: DefaultCatalog(), Probe: p, Gateway: GatewaySettings{Name: "homelab", Models: map[string]GatewayModelSetting{
		"chatgpt-gpt-6-astra": {Cost: GatewayCostSubscription},
		"mystery-model":       {Is: "gpt-6-astra", Cost: GatewayCostFree},
		"deepseek-v4.1-flash": {Cost: CostUnknown},
	}}}
	ms := byName(r.GatewayModels())
	if m := ms["chatgpt-gpt-6-astra"]; m.Cost != GatewayCostSubscription || m.CostFrom != FromYou || !m.Routable {
		t.Errorf("chatgpt-gpt-6-astra: %+v", m)
	}
	if m := ms["mystery-model"]; m.Is != "gpt-6-astra" || m.IsFrom != FromYou || !m.Scored || !m.Routable {
		t.Errorf("mystery-model: %+v", m)
	}
	if m := ms["deepseek-v4.1-flash"]; m.Cost != CostUnknown || m.Routable {
		t.Errorf("deepseek set to unknown: %+v", m)
	}
}

// The gateway's own cost = counts for a model it reports no price for.
func TestGatewayCostSettingFillsIn(t *testing.T) {
	var calls atomic.Int32
	srv := liteLLMServer(t, &calls)
	p := ProbeGateway(context.Background(), gatewayEnv(srv, t.TempDir()))
	r := &Router{Catalog: DefaultCatalog(), Probe: p, Gateway: GatewaySettings{Cost: "free"}}
	ms := byName(r.GatewayModels())
	if m := ms["chatgpt-gpt-6-astra"]; m.Cost != GatewayCostFree || m.CostFrom != FromGatewaySetting {
		t.Errorf("chatgpt-gpt-6-astra: %+v", m)
	}
	// A price the gateway reports still wins.
	if m := ms["deepseek-v4.1-flash"]; m.Cost != GatewayCostMetered {
		t.Errorf("deepseek: %+v", m)
	}
}

// A guess from the name is a suggestion only: it gives no scores and
// doesn't make the model routable.
func TestAGatewayNameMatchIsOnlyASuggestion(t *testing.T) {
	p := &Probe{Harnesses: map[string]HarnessState{GatewayKey: {Online: true, Models: []string{"team-gpt-6-astra"}}}}
	r := &Router{Catalog: DefaultCatalog(), Probe: p, Gateway: GatewaySettings{Cost: "free"}}
	ms := r.GatewayModels()
	if len(ms) != 1 || ms[0].Suggested != "gpt-6-astra" || ms[0].Is != "" || ms[0].Scored || ms[0].Routable || !strings.Contains(ms[0].Why, "confirm") {
		t.Errorf("%+v", ms)
	}
}

// OpenRouter's list names the model and prices it; a vLLM server's says
// which weights it serves.
func TestInfoFromModelLists(t *testing.T) {
	i, ok := infoFromList(listedModel{ID: "deepseek/deepseek-v4.1-flash:free", Pricing: &struct {
		Prompt     json.RawMessage `json:"prompt"`
		Completion json.RawMessage `json:"completion"`
	}{Prompt: json.RawMessage(`"0"`), Completion: json.RawMessage(`"0"`)}, ContextLen: 64000, SupportedParameters: []string{"tools"}})
	if !ok || i.Upstream != "deepseek/deepseek-v4.1-flash:free" || *i.InPerMTok != 0 || i.Tools == nil || !*i.Tools {
		t.Errorf("openrouter: %+v", i)
	}
	if c, from := gatewayCost(GatewayModelSetting{}, &i, ""); c != GatewayCostFree || from != FromGateway {
		t.Errorf("a free OpenRouter model: %s %s", c, from)
	}
	i, ok = infoFromList(listedModel{ID: "qwen", OwnedBy: "vllm", Root: "Qwen/Qwen3.6-27B", MaxModel: 32768})
	if !ok || i.Upstream != "Qwen/Qwen3.6-27B" || !i.SelfHosted || i.Context != 32768 {
		t.Errorf("vllm: %+v", i)
	}
	if _, ok := infoFromList(listedModel{ID: "gpt-oss"}); ok {
		t.Error("a bare name says something")
	}
}

// Routing picks a gateway model it knows, on its own: an unrated one
// below every scored route; a metered one only when metered models are
// allowed. One it doesn't know is still pin-only.
func TestRoutingPicksAKnownGatewayModel(t *testing.T) {
	var calls atomic.Int32
	srv := liteLLMServer(t, &calls)
	p := keyedProbe(t, nil, "chatgpt", "claude")
	gwState := ProbeGateway(context.Background(), gatewayEnv(srv, t.TempDir())).Harnesses[GatewayKey]
	gwState.Installed = true
	p.Harnesses[GatewayKey] = gwState
	pool := p.Pools["litellm-local"]
	pool.State = "available"
	p.Pools["litellm-local"] = pool
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	only := func(want string) func(string, string) bool {
		return func(m, _ string) bool { return m == want }
	}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, GatewayURL: srv.URL, OnlyHarnesses: []string{"claude"}}

	in.KeepModel = only("dub-text")
	got := r.Select(in)
	if got.IsFallback() || got.Model != "dub-text" || got.CostClass != "free" || got.BenchmarkBasis != BasisUnrated {
		t.Errorf("dub-text, known and free: %+v", got)
	}
	in.KeepModel = only("deepseek-v4.1-flash")
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("a metered gateway model without allow_metered: %+v", got)
	}
	in.AllowMetered = true
	if got := r.Select(in); got.IsFallback() || got.CostClass != MeteredPool {
		t.Errorf("a metered gateway model with allow_metered: %+v", got)
	}
	in.AllowMetered = false
	in.KeepModel = only("mystery-model")
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("an unknown gateway model was picked: %+v", got)
	}
	in.Pinned = true
	if got := r.Select(in); got.IsFallback() || got.CostClass != CostUnknown {
		t.Errorf("an unknown gateway model, pinned: %+v", got)
	}
}
