package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/apikey"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// engine is a stand-in local engine with one embeddings model.
type fakeEngine struct {
	mu   sync.Mutex
	got  []map[string]any
	fail int // a status to answer with instead
}

func (e *fakeEngine) start(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(b, &req)
		e.mu.Lock()
		e.got = append(e.got, req)
		fail := e.fail
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if fail != 0 {
			w.WriteHeader(fail)
			_, _ = w.Write([]byte(`{"error":{"message":"model \"nomic-embed-text\" does not support embeddings"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2,0.3]}],"model":"nomic-embed-text","usage":{"prompt_tokens":3,"total_tokens":3}}`))
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func embedRig(t *testing.T) (*rig, *fakeEngine) {
	r := newRig(t, false)
	e := &fakeEngine{}
	url := e.start(t)
	r.backend.LocalEngines = func(context.Context) ([]router.LocalEngine, error) {
		return []router.LocalEngine{{Engine: "ollama", URL: url, Models: []string{"qwen3:8b"}, Embedding: []string{"nomic-embed-text:latest"}}}, nil
	}
	return r, e
}

func TestEmbeddingsGoToTheLocalEngine(t *testing.T) {
	r, e := embedRig(t)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	resp, body := r.post("/v1/embeddings", token, `{"model":"local/nomic-embed-text","input":["hello"],"encoding_format":"float"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var doc struct {
		Model string `json:"model"`
		Data  []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || doc.Model != "local/nomic-embed-text" || len(doc.Data) != 1 || len(doc.Data[0].Embedding) != 3 {
		t.Errorf("answer: %s", body)
	}
	if got := resp.Header.Get("X-AFK-Route"); got != "local/nomic-embed-text:latest" {
		t.Errorf("X-AFK-Route %q", got)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.got) != 1 || e.got[0]["model"] != "nomic-embed-text:latest" || e.got[0]["encoding_format"] != "float" {
		t.Errorf("the engine got %v", e.got)
	}
	if in, _ := e.got[0]["input"].([]any); len(in) != 1 || in[0] != "hello" {
		t.Errorf("input %v", e.got[0]["input"])
	}
	if r.runCount() != 0 {
		t.Error("an embeddings call ran a CLI")
	}
}

func TestEmbeddingsRefusals(t *testing.T) {
	r, e := embedRig(t)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	harnessKey := r.key(apikey.New{Name: "claude", Kind: apikey.KindHarness, Harness: "claude"})
	for _, tc := range []struct {
		name, token, body string
		status            int
		says              string
	}{
		{"no key", "", `{"model":"local/nomic-embed-text","input":"hi"}`, 401, "no API key"},
		{"a harness key", harnessKey, `{"model":"local/nomic-embed-text","input":"hi"}`, 403, "router key"},
		{"not a local model", rk, `{"model":"text-embedding-3-small","input":"hi"}`, 404, "name the model local/"},
		{"a model no engine has", rk, `{"model":"local/bge-m3","input":"hi"}`, 404, "local/nomic-embed-text:latest"},
		{"a chat model", rk, `{"model":"local/qwen3:8b","input":"hi"}`, 404, "qwen3:8b on ollama is a chat model"},
		{"a tag the engine lacks", rk, `{"model":"local/nomic-embed-text:v1.5","input":"hi"}`, 404, "no local engine here has"},
		{"no input", rk, `{"model":"local/nomic-embed-text"}`, 400, "model and input"},
		{"not JSON", rk, `hello`, 400, "JSON object"},
	} {
		resp, body := r.post("/v1/embeddings", tc.token, tc.body)
		if resp.StatusCode != tc.status || !strings.Contains(body, tc.says) {
			t.Errorf("%s: %d %s", tc.name, resp.StatusCode, body)
		}
	}
	e.mu.Lock()
	n := len(e.got)
	e.mu.Unlock()
	if n != 0 {
		t.Errorf("the engine was called %d times for refused calls", n)
	}

	// The engine's own refusal comes back with its message.
	e.mu.Lock()
	e.fail = 400
	e.mu.Unlock()
	resp, body := r.post("/v1/embeddings", rk, `{"model":"local/nomic-embed-text","input":"hi"}`)
	if resp.StatusCode != 400 || !strings.Contains(body, "does not support embeddings") {
		t.Errorf("engine refusal: %d %s", resp.StatusCode, body)
	}

	// No engine at all.
	r.backend.LocalEngines = func(context.Context) ([]router.LocalEngine, error) { return nil, nil }
	resp, body = r.post("/v1/embeddings", rk, `{"model":"local/nomic-embed-text","input":"hi"}`)
	if resp.StatusCode != 503 || !strings.Contains(body, "no local engine") {
		t.Errorf("no engine: %d %s", resp.StatusCode, body)
	}
}

func TestEmbeddingsCountAgainstTheKeysLimits(t *testing.T) {
	r, _ := embedRig(t)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter, Limits: &apikey.Limits{PerMinute: 1}})
	if resp, body := r.post("/v1/embeddings", token, `{"model":"local/nomic-embed-text","input":"hi"}`); resp.StatusCode != 200 {
		t.Fatalf("first: %d %s", resp.StatusCode, body)
	}
	if resp, body := r.post("/v1/embeddings", token, `{"model":"local/nomic-embed-text","input":"hi"}`); resp.StatusCode != 429 {
		t.Errorf("second: %d %s", resp.StatusCode, body)
	}
}

func TestAnEnginesOwnTroubleIsNotTheKeys(t *testing.T) {
	r, e := embedRig(t)
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter, Limits: &apikey.Limits{}})
	for _, tc := range []struct{ engine, want int }{{401, 502}, {403, 502}, {500, 502}, {429, 503}, {503, 503}, {302, 502}, {422, 422}, {413, 413}, {504, 504}} {
		e.mu.Lock()
		e.fail = tc.engine
		e.mu.Unlock()
		resp, body := r.post("/v1/embeddings", rk, `{"model":"local/nomic-embed-text","input":"hi"}`)
		if resp.StatusCode != tc.want {
			t.Errorf("engine %d: caller got %d %s", tc.engine, resp.StatusCode, body)
		}
	}
}

// The real lookup: only the engines are probed, and a run of calls
// shares one probe.
func TestEmbeddingsFindTheEngineOnThisMachine(t *testing.T) {
	r := newRig(t, false)
	var mu sync.Mutex
	tags := 0
	ol := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.20.0"}`)
		case "/api/tags":
			mu.Lock()
			tags++
			mu.Unlock()
			io.WriteString(w, `{"models":[{"name":"nomic-embed-text:latest"}]}`)
		case "/api/show":
			io.WriteString(w, `{"capabilities":["embedding"]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[]}`)
		case "/v1/embeddings":
			io.WriteString(w, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.25,0.5]}],"model":"nomic-embed-text:latest"}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer ol.Close()
	cfg := filepath.Join(r.home, ".config", "afk", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("version = 1\n\n[local]\nengines = \"off\"\nurls = [\""+ol.URL+"\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.backend.LocalEngines = nil
	r.backend.Core.Live = true
	rk := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter, Limits: &apikey.Limits{}})
	for i := 0; i < 3; i++ {
		resp, body := r.post("/v1/embeddings", rk, `{"model":"local/nomic-embed-text","input":"hi"}`)
		if resp.StatusCode != 200 || !strings.Contains(body, `[0.25,0.5]`) {
			t.Fatalf("call %d: %d %s", i, resp.StatusCode, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if tags != 1 {
		t.Errorf("the engine was probed %d times for three calls", tags)
	}
	if r.runCount() != 0 {
		t.Error("finding the engine ran a CLI")
	}
}

func TestRouterKeyListsLocalEmbeddingModels(t *testing.T) {
	r, _ := embedRig(t)
	token := r.key(apikey.New{Name: "gw", Kind: apikey.KindRouter})
	if resp, body := r.post("/v1/chat/completions", token, `{"model":"local/nomic-embed-text:latest","messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != 404 || !strings.Contains(body, "/v1/embeddings") {
		t.Errorf("chat with an embedding model: %d %s", resp.StatusCode, body)
	}
	resp, body := r.get("/v1/models", token)
	if resp.StatusCode != 200 || !strings.Contains(body, `"local/nomic-embed-text:latest"`) || !strings.Contains(body, `"afk/auto"`) || strings.Contains(body, "qwen3") {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}
