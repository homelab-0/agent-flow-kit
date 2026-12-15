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
	// A self-hosted provider and a zero price don't make it free:
	// LiteLLM reports 0 for a price it doesn't know, and the engine may
	// be someone else's.
	if m := ms["dub-text"]; m.Is != "hosted_vllm/Qwen/Qwen3-4B-Instruct-2507" || m.IsFrom != FromGateway || m.Cost != CostUnknown || m.Routable || m.Scored {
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
	// Two deployments that send the name to different models: what it
	// is can't be told, and since one of them is paid, a call may be.
	if m := ms["split"]; m.Is != "" || m.Cost != GatewayCostMetered || m.Routable {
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
	r := &Router{Catalog: DefaultCatalog(), Probe: p, Gateway: GatewaySettings{Models: map[string]GatewayModelSetting{
		"dub-text":            {Cost: GatewayCostFree},
		"chatgpt-gpt-6-astra": {Cost: GatewayCostSubscription},
	}}}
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
	// A plan behind the gateway, set by you: routable, and run with the
	// gateway's key, never a CLI's own plan login.
	in.KeepModel = only("chatgpt-gpt-6-astra")
	if got := r.Select(in); got.IsFallback() || got.Model != "chatgpt-gpt-6-astra" || got.CostClass != CostGatewaySubscription {
		t.Errorf("a gateway model on a plan behind the gateway: %+v", got)
	}
	in.Pinned = true
	if got := r.Select(in); got.IsFallback() || got.Model != "chatgpt-gpt-6-astra" {
		t.Errorf("a gateway model on a plan behind the gateway, pinned: %+v", got)
	}
	if h := r.ServedBy("chatgpt-gpt-6-astra", []string{"claude"}, false); h["claude"] != "chatgpt-gpt-6-astra" {
		t.Errorf("served by: %v", h)
	}
	in.Pinned = false
	in.KeepModel = only("mystery-model")
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("an unknown gateway model was picked: %+v", got)
	}
	in.Pinned = true
	if got := r.Select(in); got.IsFallback() || got.CostClass != CostUnknown {
		t.Errorf("an unknown gateway model, pinned: %+v", got)
	}
}

// Deployments of one name that price or host the model differently:
// what a call costs depends on which one it reaches, so it is unknown.
func TestLiteLLMDeploymentsThatDisagreeOnPrice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"qwen"},{"id":"odd"}]}`)
		case "/model/info":
			fmt.Fprint(w, `{"data":[
			 {"model_name":"qwen","litellm_params":{"model":"hosted_vllm/qwen3"},"model_info":{"base_model":"qwen3","litellm_provider":"hosted_vllm"}},
			 {"model_name":"qwen","litellm_params":{"model":"together_ai/qwen3"},"model_info":{"base_model":"qwen3","litellm_provider":"together_ai","input_cost_per_token":1e-6,"output_cost_per_token":2e-6}},
			 {"model_name":"odd","litellm_params":{"model":"openai/gpt-6-astra"},"model_info":{"input_cost_per_token":"cheap"}}
			]}`)
		}
	}))
	t.Cleanup(srv.Close)
	e := gatewayEnv(srv, t.TempDir())
	e.GatewayKey = nil
	p := ProbeGateway(context.Background(), e)
	ms := byName((&Router{Catalog: DefaultCatalog(), Probe: p}).GatewayModels())
	// One of them is paid: metered, even with the gateway's cost = free.
	if m := ms["qwen"]; m.Is != "qwen3" || m.Cost != GatewayCostMetered || m.CostFrom != FromGateway {
		t.Errorf("qwen: %+v", m)
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: p, Gateway: GatewaySettings{Cost: "free"}}
	if m := byName(r.GatewayModels())["qwen"]; m.Cost != GatewayCostMetered {
		t.Errorf("qwen with the gateway's cost = free: %+v", m)
	}
	if m := byName(r.GatewayModels())["odd"]; m.Cost != CostUnknown {
		t.Errorf("odd with the gateway's cost = free: %+v", m)
	}
	// One entry AFK can't read leaves that name unknown, not the rest.
	if m := ms["odd"]; m.Is != "" || m.Cost != CostUnknown {
		t.Errorf("odd: %+v", m)
	}
}

// A field of an unexpected type in the model list doesn't take the
// gateway offline; only an entry without a readable id does.
func TestAnOddModelListFieldKeepsTheGatewayOnline(t *testing.T) {
	for _, entry := range []string{`{"id":"a","context_length":131072.0}`, `{"id":"a","context_length":"8192"}`, `{"id":"a","owned_by":{"x":1}}`, `{"id":"a","meta":"x"}`, `{"id":"a","pricing":"free"}`, `{"id":"a","supported_parameters":"tools"}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				fmt.Fprint(w, `{"data":[`+entry+`]}`)
				return
			}
			w.WriteHeader(404)
		}))
		e := gatewayEnv(srv, t.TempDir())
		e.GatewayKey = nil
		gw := ProbeGateway(context.Background(), e).Harnesses[GatewayKey]
		srv.Close()
		if !gw.Online || len(gw.Models) != 1 || gw.Models[0] != "a" {
			t.Errorf("%s: online=%v models=%v", entry, gw.Online, gw.Models)
		}
	}
}

// A gateway that isn't LiteLLM is asked for /model/info once an hour,
// not on every probe.
func TestNoModelInfoIsKeptToo(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"a"}]}`)
			return
		}
		calls.Add(1)
		w.WriteHeader(404)
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	e := gatewayEnv(srv, home)
	e.GatewayKey, e.GatewayKind = nil, ""
	ProbeGateway(context.Background(), e)
	ProbeGateway(context.Background(), e)
	if calls.Load() != 1 {
		t.Errorf("/model/info asked %d times", calls.Load())
	}
	e.Now = e.Now.Add(2 * time.Hour)
	ProbeGateway(context.Background(), e)
	if calls.Load() != 2 {
		t.Errorf("not asked again after an hour: %d", calls.Load())
	}
}

// A gateway model the catalog has no entry for takes what the
// leaderboards measured for it by name; a kind of task they didn't score
// is unrated, never another kind's score or a made-up one.
func TestAGatewayModelTakesLeaderboardScores(t *testing.T) {
	var calls atomic.Int32
	srv := liteLLMServer(t, &calls)
	p := keyedProbe(t, nil, "chatgpt", "claude")
	gwState := ProbeGateway(context.Background(), gatewayEnv(srv, t.TempDir())).Harnesses[GatewayKey]
	gwState.Installed = true
	p.Harnesses[GatewayKey] = gwState
	pool := p.Pools["litellm-local"]
	pool.State = "available"
	p.Pools["litellm-local"] = pool
	cat := DefaultCatalog()
	score := 91.0
	cat.Models = []ScoredModel{{Name: "DeepSeek-V4.1-Flash", Benchmarks: map[string]Benchmark{
		"coding_complex": {Score: &score, Name: "LMArena Agent #9", Basis: "measured", Live: true, SyncedEpoch: 1_800_000_000},
	}}}
	r := &Router{Catalog: cat, Probe: p, Gateway: GatewaySettings{Models: map[string]GatewayModelSetting{"deepseek-v4.1-flash": {Cost: GatewayCostFree}}}}
	m := byName(r.GatewayModels())["deepseek-v4.1-flash"]
	if !m.Scored || m.ScoresFrom != FromLeaderboards || !m.Routable {
		t.Fatalf("%+v", m)
	}
	only := func(m, _ string) bool { return m == "deepseek-v4.1-flash" }
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, GatewayURL: srv.URL, OnlyHarnesses: []string{"claude"}, KeepModel: only, Now: time.Unix(1_800_000_000, 0), CarrySec: 86400}
	got := r.Select(in)
	if got.IsFallback() || got.Model != "deepseek-v4.1-flash" || got.TaskClass == "coding_complex" || got.BenchmarkBasis != BasisUnrated {
		t.Errorf("a task kind the boards didn't score: %+v", got)
	}
	in.Stage, in.Risk = "build", "high"
	if got := r.Select(in); got.IsFallback() || got.BenchmarkBasis != "measured" || got.BenchmarkScore != 91 {
		t.Errorf("a task kind the boards scored: %+v", got)
	}
}

// A board lists a dated release with an effort suffix ("DeepSeek-V4.1-
// Flash-20261017 (Max)"); a gateway names the model without either. The
// model takes the newest dated release's scores, by the name the boards
// were matched on, and a listed name never takes another entry's id.
func TestBoardIndex(t *testing.T) {
	s := func(v float64) map[string]Benchmark {
		return map[string]Benchmark{"coding_complex": {Score: &v, Basis: "measured"}}
	}
	ix := indexBoards([]ScoredModel{
		{ID: "board:deepseek v4.1 flash 20260910", Name: "DeepSeek-V4.1-Flash-20260910 (Max)", Benchmarks: s(70)},
		{ID: "board:deepseek v4.1 flash 20261017", Name: "DeepSeek-V4.1-Flash-20261017 (Max)", Benchmarks: s(80)},
		{ID: "board:gpt 5 2025 08 07", Name: "gpt-5-2025-08-07", Benchmarks: s(81)},
		{ID: "board:claude sonnet 4 20250514", Name: "claude-sonnet-4-20250514", Benchmarks: s(82)},
		{ID: "board:kimi k2", Name: "Kimi K2 (Thinking)", Benchmarks: s(50)},
		{ID: "board:kimi k2 thinking", Name: "Kimi-K2-Thinking", Benchmarks: s(90)},
		{Name: "Older Model", Benchmarks: s(60)},
		{ID: "board:x 2048 16 32", Name: "x-2048-16-32", Benchmarks: s(10)},
	})
	for id, want := range map[string]float64{
		"openai/deepseek-v4.1-flash":   80,
		"deepseek-v4.1-flash-20260910": 70,
		"openai/gpt-5":                 81,
		"anthropic/claude-sonnet-4":    82,
		"moonshot/kimi-k2-thinking":    90,
		"kimi-k2":                      50,
		"older-model":                  60,
	} {
		sm, ok := ix.find(modelKey(id))
		if !ok || *sm.Benchmarks["coding_complex"].Score != want {
			t.Errorf("%s: %v %+v, want %v", id, ok, sm, want)
		}
	}
	for _, id := range []string{"deepseek-v4.1", "gpt-5-mini", "claude-sonnet", "x"} {
		if sm, ok := ix.find(modelKey(id)); ok {
			t.Errorf("%s took %s's scores", id, sm.Name)
		}
	}
}

func TestDatedMatchesArePerTaskAndExplicit(t *testing.T) {
	models := []ScoredModel{
		{ID: "board:test 20260910", Name: "test-20260910", Benchmarks: map[string]Benchmark{"coding_standard": {Score: f64(87), Basis: "measured"}, "webdev": {Score: f64(80), Basis: "measured"}}},
		{ID: "board:test 20261017", Name: "test-20261017", Benchmarks: map[string]Benchmark{"webdev": {Score: f64(85), Basis: "measured"}}},
	}
	ix := indexBoards(models)
	m, ok := ix.find("test")
	if !ok || m.Benchmarks["coding_standard"].Basis != "inferred" || *m.Benchmarks["webdev"].Score != 85 {
		t.Fatal(m)
	}
	exact, _ := ix.find("test20261017")
	if exact.Benchmarks["webdev"].Basis != "measured" || exact.Benchmarks["coding_standard"].Score != nil {
		t.Fatal(exact)
	}
}

func TestExactAndDatedTaskCoverage(t *testing.T) {
	ix := indexBoards([]ScoredModel{
		{ID: "board:demo", Name: "Demo", Benchmarks: map[string]Benchmark{"coding_standard": {Score: f64(84), Basis: "measured"}}},
		{ID: "board:demo 20261017", Name: "Demo-20261017", Benchmarks: map[string]Benchmark{"coding_standard": {Score: f64(80), Basis: "measured"}, "coding_complex": {Score: f64(81), Basis: "measured"}}},
	})
	sm, ok := ix.find("demo")
	if !ok || *sm.Benchmarks["coding_standard"].Score != 84 || sm.Benchmarks["coding_complex"].Basis != "inferred" || len(ix.byKey["demo"].Benchmarks) != 1 {
		t.Fatal(sm)
	}
	if _, ok := ix.find("demo20261018"); ok {
		t.Fatal("borrowed another date")
	}
}

func TestPriceWarningSurvivesIncompleteRefresh(t *testing.T) {
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"data":[{"model_name":"m","model_info":{"input_cost_per_token":1e-12}}]}`)
	}))
	defer srv.Close()
	e := gatewayEnv(srv, t.TempDir())
	e.Now = time.Now()
	list := []listedModel{{ID: "m"}}
	for turn := range 4 {
		switch turn {
		case 1:
			down.Store(true)
			e.RefreshGatewayInfo = true
		case 2:
			e.RefreshGatewayInfo = false
		case 3:
			e.Now = e.Now.Add(2 * time.Hour)
			list = append(list, listedModel{ID: "other"})
		}
		info := describeGateway(context.Background(), e, srv.Client(), "key", list)["m"]
		if cost, _ := gatewayCost(GatewayModelSetting{}, &info, "free"); cost != GatewayCostMetered {
			t.Fatalf("turn %d lost warning: %+v", turn, info)
		}
	}
	if price := perMTok(json.RawMessage("1e-12")); price == nil || *price <= 0 {
		t.Fatal("rounded to free")
	}
}

func TestMixedDeploymentOverridesCachedZero(t *testing.T) {
	var split atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extra := ""
		if split.Load() {
			extra = `,{"model_name":"m","litellm_params":{"model":"other/b"}}`
		}
		fmt.Fprint(w, `{"data":[{"model_name":"m","litellm_params":{"model":"local/a"},"model_info":{"input_cost_per_token":0}}`+extra+`]}`)
	}))
	defer srv.Close()
	e := gatewayEnv(srv, t.TempDir())
	for turn := range 3 {
		split.Store(turn > 0)
		e.RefreshGatewayInfo = turn == 1
		info := describeGateway(context.Background(), e, srv.Client(), "key", []listedModel{{ID: "m"}})["m"]
		cost, _ := gatewayCost(GatewayModelSetting{}, &info, "free")
		if (turn == 0 && cost != GatewayCostFree) || (turn > 0 && (!info.Split || cost != CostUnknown)) {
			t.Fatalf("turn %d: %s %+v", turn, cost, info)
		}
	}
}
