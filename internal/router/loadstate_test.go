package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
)

// Each engine says which models are in memory its own way; one that
// doesn't say leaves the state unknown, never cold.
func TestProbeLoadedModels(t *testing.T) {
	ol := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			io.WriteString(w, `{"version":"0.40.0"}`)
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"qwen3:8b"},{"name":"gpt-oss:20b"},{"name":"nomic-embed-text:latest"}]}`)
		case "/api/show":
			if strings.Contains(readAll(r), "nomic") {
				io.WriteString(w, `{"capabilities":["embedding"]}`)
				return
			}
			io.WriteString(w, `{"capabilities":["completion","tools"]}`)
		case "/api/ps":
			io.WriteString(w, `{"models":[{"name":"qwen3:8b"},{"name":"nomic-embed-text:latest"}]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ol.Close()
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"a","owned_by":"llamacpp","status":{"value":"loaded"}},{"id":"b","owned_by":"llamacpp","status":{"value":"unloaded"}}]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer router.Close()
	lms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"m1","owned_by":"organization_owner"},{"id":"m2","owned_by":"organization_owner"}]}`)
		case "/api/v0/models":
			io.WriteString(w, `{"data":[{"id":"m1","type":"llm","state":"not-loaded"},{"id":"m2","type":"llm","state":"loaded"}]}`)
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	defer lms.Close()
	vl := fakeOpenAI(t, "vllm", true, "Qwen/Qwen3-8B")
	defer vl.Close()
	tb := fakeOpenAI(t, "koboldcpp", true, "some-model")
	defer tb.Close()
	ls := fakeOpenAI(t, "llamacpp", true, "gemma-4-12b-Q4_K_M.gguf")
	defer ls.Close()
	got, _, _, _ := probeLocal(context.Background(), ProbeEnv{Live: true, HTTP: http.DefaultClient, LocalURLs: []string{ol.URL, router.URL, lms.URL, vl.URL, tb.URL, ls.URL}})
	if len(got) != 6 {
		t.Fatalf("found %d engines: %+v", len(got), got)
	}
	want := []struct {
		engine, loaded string
		read           bool
	}{
		{"ollama", "qwen3:8b", true},
		{"llamacpp", "a", true},
		{"lmstudio", "m2", true},
		{"vllm", "Qwen/Qwen3-8B", true},
		{"koboldcpp", "", false},
		{"llamacpp", "gemma-4-12b-Q4_K_M.gguf", true}, // a plain llama-server
	}
	for i, w := range want {
		if got[i].Engine != w.engine || strings.Join(got[i].Loaded, ",") != w.loaded || got[i].LoadedRead != w.read {
			t.Errorf("engine %d = %s loaded %v read %v, want %+v", i, got[i].Engine, got[i].Loaded, got[i].LoadedRead, w)
		}
	}
}

// A quick task leans away from a cold load: a slow or untimed one as
// much as a plan near its limit, one AFK timed as fast barely at all. A
// warm model, and any task that isn't quick, pay nothing.
func TestColdLoadOnQuickTask(t *testing.T) {
	const url = "http://127.0.0.1:11434"
	probe := &Probe{
		Harnesses: map[string]HarnessState{"claude": {Installed: true}},
		Pools:     map[string]Pool{LocalPool: localPool([]LocalEngine{{}})},
		Local: []LocalEngine{{Engine: "ollama", URL: url, Models: []string{"cold:8b", "fast:8b", "warm:8b"},
			State: "loaded", Loaded: []string{"warm:8b"}, LoadedRead: true}},
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe, LoadTimes: map[loadtime.Key]loadtime.Estimate{
		{Engine: "ollama", Model: "fast:8b"}: {Seconds: 1.2, N: 2},
		{Engine: "ollama", Model: "warm:8b"}: {Seconds: 9, N: 1},
	}}
	stage, risk, _ := TaskRoute("coding", "balanced")
	route := func(model string, light bool) Route {
		t.Helper()
		in := Input{Stage: stage, Risk: "low", Surfaces: []string{"code"}, OnlyPool: LocalPool, Light: light,
			KeepModel: func(m, _ string) bool { return m == model }}
		if !light {
			in.Risk = risk
		}
		rt := r.Select(in)
		if rt.IsFallback() || rt.Model != model {
			t.Fatalf("%s: got %+v", model, rt)
		}
		return rt
	}
	cold := func(rt Route) float64 {
		for _, p := range rt.ScoreParts {
			if strings.HasPrefix(p.Label, "cold load") {
				return p.Points
			}
		}
		return 0
	}
	rt := route("cold:8b", true)
	if rt.ModelState != "cold" || rt.LoadSeconds != nil || cold(rt) != -15 {
		t.Errorf("untimed cold model: state %q load %v cold %v parts %+v", rt.ModelState, rt.LoadSeconds, cold(rt), rt.ScoreParts)
	}
	rt = route("fast:8b", true)
	if rt.ModelState != "cold" || rt.LoadSeconds == nil || *rt.LoadSeconds != 1.2 || rt.LoadTimed != 2 || cold(rt) != -3 {
		t.Errorf("fast cold model: %+v", rt)
	}
	rt = route("warm:8b", true)
	if rt.ModelState != "warm" || cold(rt) != 0 || rt.LoadSeconds == nil {
		t.Errorf("warm model: %+v", rt)
	}
	if rt := route("cold:8b", false); cold(rt) != 0 || rt.ModelState != "cold" {
		t.Errorf("cold model on a task that isn't quick: %+v", rt.ScoreParts)
	}
	// An engine that didn't say what is loaded: unknown, never cold.
	probe.Local[0].LoadedRead, probe.Local[0].Loaded = false, nil
	if rt := route("cold:8b", true); rt.ModelState != "" || cold(rt) != 0 {
		t.Errorf("unread state: %+v", rt)
	}
}

func readAll(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}
