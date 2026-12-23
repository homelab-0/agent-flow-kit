package router

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeOllama answers like Ollama: two chat models that call tools, one
// embedding model, and the Messages API.
func fakeOllama(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.14.2"}`)
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"qwen3.6:27b"},{"name":"nomic-embed-text:latest"},{"name":"tinyllama:latest"},{"name":"gpt-oss:20b"}]}`)
		case "/api/show":
			var b struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&b)
			switch b.Model {
			case "qwen3.6:27b", "gpt-oss:20b":
				io.WriteString(w, `{"capabilities":["completion","tools"]}`)
			case "tinyllama:latest":
				io.WriteString(w, `{"capabilities":["completion"]}`)
			default:
				io.WriteString(w, `{"capabilities":["embedding"]}`)
			}
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestOllamaRemoteTagsStayOutOfLocalRoutes(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[
				{"name":"safe","size":123},{"name":"local-embed"},
				{"name":"proxy","size":321},{"name":"alias"},{"name":"remote-embed"},
				{"name":"tag","remote_model":"elsewhere"},{"name":"tag"},{"name":"running"},
				{"name":"a:cloud"},{"name":"b:8b-cloud"},{"name":"malformed"},{"name":"error"}
			]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[{"name":"safe"},{"name":"proxy"},{"name":"running","remote_host":"remote"}]}`)
		case "/api/show":
			var req struct{ Model string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			switch req.Model {
			case "proxy":
				io.WriteString(w, `{"remote_model":"cloud","capabilities":["tools"]}`)
			case "alias":
				io.WriteString(w, `{"remote_host":"remote","REMOTE_HOST":"","capabilities":["tools"]}`)
			case "malformed":
				io.WriteString(w, `{"remote_model":false,"capabilities":["tools"]}`)
			case "error":
				io.WriteString(w, `{"error":"unavailable","capabilities":["tools"]}`)
			case "local-embed":
				io.WriteString(w, `{"capabilities":["embedding"]}`)
			case "remote-embed":
				io.WriteString(w, `{"remote_host":"remote","capabilities":["embedding"]}`)
			default:
				io.WriteString(w, `{"remote_host":"","remote_model":"","capabilities":["tools"]}`)
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	got := probeOllama(t.Context(), s.Client(), s.URL)
	if got == nil || strings.Join(got.Models, ",") != "safe" || strings.Join(got.Loaded, ",") != "safe" ||
		strings.Join(got.Embedding, ",") != "local-embed" || len(got.Sizes) != 1 || got.Sizes["safe"] != 123 {
		t.Fatalf("unexpected local inventory: %+v", got)
	}
}

func TestLocalInventoryDuringOllamaVersionOutage(t *testing.T) {
	for _, tc := range []struct {
		name, list, tags, show, want string
	}{
		{"cloud suffix", `{"id":"note:cloud","owned_by":"library"}`, `{"name":"note:cloud"}`, "", ""},
		{"unknown owner", `{"id":"note:latest"}`, `{"name":"note:latest"}`, `"remote_host":"remote",`, ""},
		{"incomplete metadata", `{"id":"note:latest","owned_by":"library"}`, "", "", ""},
		{"conflicting metadata", `{"id":"note:latest","owned_by":"library","remote_model":"remote"}`, `{"name":"note:latest"}`, "", ""},
		{"verified local", `{"id":"note:latest","owned_by":"library"}`, `{"name":"note:latest"}`, "", "note:latest"},
		{"generic cloud suffix", `{"id":"note:8b-cloud"}`, "", "", ""},
		{"other engine", `{"id":"note","owned_by":"vllm"}`, "", "", "note"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/version":
					w.WriteHeader(http.StatusServiceUnavailable)
				case "/v1/models":
					io.WriteString(w, `{"data":[`+tc.list+`]}`)
				case "/api/tags", "/api/ps":
					if tc.tags == "" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					io.WriteString(w, `{"models":[`+tc.tags+`]}`)
				case "/api/show":
					io.WriteString(w, `{`+tc.show+`"capabilities":["completion","tools"]}`)
				case "/v1/messages":
					w.WriteHeader(http.StatusBadRequest)
				default:
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			got, _, _ := ProbeAt(t.Context(), s.Client(), s.URL)
			if strings.Join(got.Models, ",") != tc.want || len(got.Embedding) > 0 || tc.want == "" && len(got.Loaded) > 0 {
				t.Fatalf("unexpected models: %+v", got)
			}
		})
	}
}

func TestConfirmLocalOllamaNoRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("followed a redirect during final model check")
		io.WriteString(w, `{"capabilities":["tools"]}`)
	}))
	defer target.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/api/show" || string(b) != `{"model":"test"}` {
			t.Error("unexpected final model check")
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer s.Close()
	if ConfirmLocalOllama(t.Context(), s.URL, "test") {
		t.Fatal("accepted a redirected model check")
	}
}

// fakeOpenAI answers like an OpenAI-compatible engine; messages says
// whether it has the Anthropic Messages API.
func fakeOpenAI(t *testing.T, owner string, messages bool, models ...string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			var data []map[string]string
			for _, m := range models {
				data = append(data, map[string]string{"id": m, "owned_by": owner})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case "/v1/messages":
			if !messages {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		case "/props":
			io.WriteString(w, `{"model_path":"x"}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestProbeLocalFindsEngines(t *testing.T) {
	ol := fakeOllama(t)
	defer ol.Close()
	vl := fakeOpenAI(t, "vllm", true, "Qwen/Qwen3.6-27B", "BAAI/bge-reranker")
	defer vl.Close()
	lc := fakeOpenAI(t, "", true, "gemma-4-12b-Q4_K_M.gguf")
	defer lc.Close()
	old := fakeOpenAI(t, "vllm", false, "some-model")
	defer old.Close()
	st := fakeOpenAI(t, "tabbyAPI", false, "Qwen3.6-27B-exl3")
	defer st.Close()
	em := fakeOpenAI(t, "", false, "BAAI/bge-m3", "text-embedding-nomic-embed-text-v1.5")
	defer em.Close()
	got, noAPI, embedOnly, _ := probeLocal(context.Background(), ProbeEnv{
		Live: true, HTTP: http.DefaultClient,
		LocalURLs: []string{ol.URL, vl.URL + "/", lc.URL, old.URL, st.URL, em.URL, "http://127.0.0.1:1", "http://10.0.0.5:11434", ol.URL},
	})
	// Embedding models are kept apart from chat models, for afk serve's
	// embeddings calls; a reranker is neither.
	if len(embedOnly) != 1 || embedOnly[0].URL != em.URL || strings.Join(embedOnly[0].Embedding, ",") != "BAAI/bge-m3,text-embedding-nomic-embed-text-v1.5" || len(embedOnly[0].Models) != 0 {
		t.Errorf("embedding-only engines: %+v", embedOnly)
	}
	// Engines without the Anthropic Messages API are kept apart: shown,
	// never routed to.
	if len(noAPI) != 2 || noAPI[0].Engine != "vllm" || noAPI[1].Engine != "tabbyapi" || noAPI[1].URL != st.URL {
		t.Errorf("engines without the Messages API: %+v", noAPI)
	}
	if len(got) != 3 {
		t.Fatalf("found %d engines, want 3: %+v", len(got), got)
	}
	want := []struct{ engine, models, state string }{
		{"ollama", "gpt-oss:20b,qwen3.6:27b", "idle"},
		{"vllm", "Qwen/Qwen3.6-27B", ""},
		{"llamacpp", "gemma-4-12b-Q4_K_M.gguf", ""},
	}
	for i, w := range want {
		if got[i].Engine != w.engine || strings.Join(got[i].Models, ",") != w.models || got[i].State != w.state {
			t.Errorf("engine %d = %+v, want %+v", i, got[i], w)
		}
	}
	if strings.Join(got[0].Embedding, ",") != "nomic-embed-text:latest" || len(got[1].Embedding) != 0 {
		t.Errorf("embedding models: ollama %v, vllm %v", got[0].Embedding, got[1].Embedding)
	}
	if got[1].URL != vl.URL {
		t.Errorf("url %q kept its slash", got[1].URL)
	}
	if u, n, eo, _ := probeLocal(context.Background(), ProbeEnv{Live: false, HTTP: http.DefaultClient, LocalURLs: []string{ol.URL}}); u != nil || n != nil || eo != nil {
		t.Error("probed while not live")
	}
}

func TestModelKey(t *testing.T) {
	for _, n := range []string{"qwen3.6:27b", "Qwen/Qwen3.6-27B", "local/qwen3.6-27b", "qwen3.6-27b-instruct-q4_K_M.gguf", "Qwen3.6-27B-Instruct-AWQ"} {
		if k := modelKey(n); k != "qwen3627b" {
			t.Errorf("modelKey(%q) = %q", n, k)
		}
	}
}

func TestLocalRoutes(t *testing.T) {
	probe := &Probe{
		Harnesses: map[string]HarnessState{"claude": {Installed: true}},
		Pools:     map[string]Pool{LocalPool: localPool([]LocalEngine{{}})},
		Local: []LocalEngine{
			{Engine: "ollama", URL: "http://127.0.0.1:11434", Models: []string{"qwen3.6:27b", "mystery:7b"}, State: "idle"},
			{Engine: "lmstudio", URL: "http://127.0.0.1:1234", Models: []string{"mystery-7b"}},
		},
		LocalGPU: "RTX 5090",
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	stage, risk, _ := TaskRoute("coding", "balanced")
	rt := r.Select(Input{Stage: stage, Risk: risk, Surfaces: []string{"code"}, OnlyPool: LocalPool, OnlyEngineURL: "http://127.0.0.1:11434"})
	if rt.IsFallback() {
		t.Fatal("no local route")
	}
	if rt.LaunchClass != LocalLaunch || rt.Model != "qwen3.6:27b" || rt.Engine != "ollama" || rt.EngineGPU != "RTX 5090" ||
		rt.EngineState != "idle" || rt.EngineURL == nil || *rt.EngineURL != "http://127.0.0.1:11434" || rt.Effort != "" || rt.CostClass != "local" {
		t.Errorf("local route = %+v", rt)
	}
	if rt.BenchmarkScore == localEstimate {
		t.Error("a model the catalog knows should take the catalog's score")
	}
	rt = r.Select(Input{Stage: stage, Risk: risk, Surfaces: []string{"code"}, OnlyEngineURL: "http://127.0.0.1:1234"})
	if rt.Model != "mystery-7b" || rt.Engine != "lmstudio" || rt.BenchmarkScore != localEstimate || rt.BenchmarkBasis != "estimate" {
		t.Errorf("unknown model route = %+v", rt)
	}
	rt = r.Select(Input{Stage: stage, Risk: risk, Surfaces: []string{"code"}, ExcludePools: []string{LocalPool}})
	if rt.LaunchClass == LocalLaunch {
		t.Error("ExcludePools kept a local route")
	}
	// No local model reviews work that may merge unattended.
	rs, rr, _ := TaskRoute("review", "balanced")
	if rt := r.Select(Input{Stage: rs, Risk: rr, Surfaces: []string{"code"}, OnlyPool: LocalPool}); !rt.IsFallback() {
		t.Errorf("a local model reviewed: %+v", rt)
	}
}

func TestIsLoopbackURL(t *testing.T) {
	for u, want := range map[string]bool{
		"http://127.0.0.1:11434": true, "http://localhost:1234": true, "http://[::1]:8080": true, "https://127.0.0.2": true,
		"http://10.0.0.5:11434": false, "http://user:pw@127.0.0.1:1": false, "file:///tmp": false, "http://localhost.evil.com": false,
	} {
		if IsLoopbackURL(u) != want {
			t.Errorf("IsLoopbackURL(%q) != %v", u, want)
		}
	}
}

// The owned_by each engine's own server code sends.
func TestEngineFromOwner(t *testing.T) {
	for owner, want := range map[string]string{
		"vllm": "vllm", "koboldcpp": "koboldcpp", "xinference": "xinference", "lmdeploy": "lmdeploy",
		"tabbyAPI": "tabbyapi", "docker": "docker", "lemonade": "lemonade", "strata": "strata",
		"local": "", "openai": "",
	} {
		if got := engineFromOwner(owner); got != want {
			t.Errorf("engineFromOwner(%q) = %q, want %q", owner, got, want)
		}
	}
}

// KoboldCpp answers Ollama's version and tags calls too. It is told
// apart by its own version call, and the "inactive" it lists while it
// holds no model isn't a model.
func TestProbeKoboldCpp(t *testing.T) {
	loaded := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.7.0"}`)
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"inactive"}]}`)
		case "/api/extra/version":
			io.WriteString(w, `{"result":"KoboldCpp","version":"1.126.2"}`)
		case "/v1/models":
			if loaded {
				io.WriteString(w, `{"object":"list","data":[{"id":"koboldcpp/Qwen3-8B-Q4_K_M","owned_by":"koboldcpp"}]}`)
				return
			}
			io.WriteString(w, `{"object":"list","data":[{"id":"inactive","owned_by":"koboldcpp"}]}`)
		case "/v1/messages":
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	le, found, msgs := ProbeAt(context.Background(), srv.Client(), srv.URL)
	if !found || le.Engine != "koboldcpp" || len(le.Models) != 0 || !msgs {
		t.Fatalf("no model: found %v messages %v %+v", found, msgs, le)
	}
	loaded = true
	le, found, _ = ProbeAt(context.Background(), srv.Client(), srv.URL)
	if !found || le.Engine != "koboldcpp" || len(le.Models) != 1 || le.Models[0] != "koboldcpp/Qwen3-8B-Q4_K_M" {
		t.Fatalf("with a model: %v %+v", found, le)
	}
	// Ollama stays Ollama.
	ol := fakeOllama(t)
	defer ol.Close()
	if le, found, _ := ProbeAt(context.Background(), ol.Client(), ol.URL); !found || le.Engine != "ollama" || len(le.Models) != 2 {
		t.Errorf("ollama: %v %+v", found, le)
	}
}

// Lemonade answers Ollama's /api/version too, with an Ollama version;
// its own /v1/health tells it apart, also with no model downloaded.
func TestProbeLemonade(t *testing.T) {
	models := `{"object":"list","data":[{"id":"Qwen3-0.6B-GGUF","owned_by":"lemonade"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.16.1"}`)
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"Qwen3-0.6B-GGUF:latest"}]}`)
		case "/v1/health":
			io.WriteString(w, `{"status":"ok","version":"2026.51.0","models_generation":4,"all_models_loaded":[]}`)
		case "/v1/models":
			io.WriteString(w, models)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	le, found, msgs := ProbeAt(context.Background(), srv.Client(), srv.URL)
	if !found || le.Engine != "lemonade" || len(le.Models) != 1 || le.Models[0] != "Qwen3-0.6B-GGUF" || !msgs {
		t.Fatalf("found %v messages %v %+v", found, msgs, le)
	}
	models = `{"object":"list","data":[]}`
	if le, found, _ := ProbeAt(context.Background(), srv.Client(), srv.URL); !found || le.Engine != "lemonade" {
		t.Errorf("no model downloaded: %v %+v", found, le)
	}
}

func TestLocalBoardFillsEstimatesWithoutChangingCatalog(t *testing.T) {
	original := map[string]Benchmark{"coding_complex": {Score: f64(60), Basis: "estimate"}, "review": {Score: f64(75), Basis: "measured"}}
	r := Router{Catalog: &Catalog{
		Candidates: []Candidate{{Model: "qwen3.6-27b", RequiresGateway: true, Benchmarks: original}},
		Models: []ScoredModel{{Name: "Qwen3.6-27B", Benchmarks: map[string]Benchmark{
			"coding_complex": {Score: f64(90), Basis: "measured"}, "review": {Score: f64(22), Basis: "measured"},
		}}},
	}}
	probe := &Probe{Local: []LocalEngine{{Models: []string{"qwen3.6:27b"}}}}
	bm := r.localCandidates(probe)[0].Benchmarks
	if *bm["coding_complex"].Score != 90 || bm["coding_complex"].Basis != "measured" || *bm["review"].Score != 75 || *original["coding_complex"].Score != 60 {
		t.Fatalf("local scores %+v, catalog %+v", bm, original)
	}
}

func TestModelFailuresStayAtTheServingEndpoint(t *testing.T) {
	const a, b = "http://127.0.0.1:11434", "http://127.0.0.1:11435"
	const model = "sample"
	probe := &Probe{
		Harnesses:         map[string]HarnessState{"claude": {Installed: true}},
		Pools:             map[string]Pool{LocalPool: localPool([]LocalEngine{{}})},
		UnavailableModels: map[string]any{ModelSignalKey(model, a): true},
		Local:             []LocalEngine{{Engine: "ollama", URL: a, Models: []string{model}}, {Engine: "ollama", URL: b, Models: []string{model}}},
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	stage, risk, _ := TaskRoute("coding", "balanced")
	in := Input{Stage: stage, Risk: risk, Surfaces: []string{"code"}, OnlyPool: LocalPool, OnlyEngineURL: a}
	if !r.Select(in).IsFallback() {
		t.Fatal("failed model was reused")
	}
	in.OnlyEngineURL = b
	if rt := r.Select(in); rt.IsFallback() || rt.Model != model {
		t.Fatal("healthy endpoint was excluded")
	}
}
