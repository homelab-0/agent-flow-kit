package router

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// Pictures only narrow the choice: among the models that take them, the
// pick, its score and its reasons are those of any other task.
func TestPicturesNarrowWithoutReranking(t *testing.T) {
	var scenarios []scenario
	var probes map[string]*Probe
	readJSON(t, "testdata/scenarios.json", &scenarios)
	readJSON(t, "testdata/probes.json", &probes)
	claude, _ := harness.ManifestFor("claude")
	codex, _ := harness.ManifestFor("codex")
	narrowed := 0
	for _, s := range scenarios {
		r := &Router{Catalog: DefaultCatalog(), Probe: probes[s.Probe]}
		in := Input{Stage: s.Stage, Risk: s.Risk, Round: s.Round, Surfaces: s.Surfaces, DiffLines: s.Diff, BuilderFamily: s.BuilderFamily,
			OnlyHarnesses: s.Only, GatewayURL: s.GatewayURL, AllowMetered: s.AllowMetered, PreferFree: s.PreferFree, SecurityModels: s.SecModels}
		plain := r.Select(in)
		in.Pictures = true
		got := r.Select(in)
		in.Pictures = false
		in.KeepModel = func(m, canonical string) bool {
			return claude.Pictures.TakesPictures(m, canonical) || codex.Pictures.TakesPictures(m, canonical)
		}
		if len(s.Only) == 0 {
			in.OnlyHarnesses = []string{"claude", "codex"}
		} else if !slices.Contains(s.Only, "claude") && !slices.Contains(s.Only, "codex") {
			if !got.IsFallback() {
				t.Errorf("%s: %s / %s was picked for pictures", s.Name, got.Harness, got.Model)
			}
			continue
		}
		want := r.Select(in)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			t.Errorf("%s:\n got %s\nwant %s", s.Name, a, b)
		}
		if plain.Model != got.Model {
			narrowed++
		}
	}
	if narrowed == 0 {
		t.Error("no scenario's pick changed, so nothing was tested")
	}
}

func TestPicturesFromEnginesAndGateways(t *testing.T) {
	serve := func(answers map[string]string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var q struct{ Model string }
			_ = json.Unmarshal(body, &q)
			if a, ok := answers[r.URL.Path+q.Model]; ok {
				_, _ = io.WriteString(w, a)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	ollama := serve(map[string]string{
		"/api/version": `{"version":"0.15.0"}`, "/v1/messages": `{}`, "/api/tags": `{"models":[{"name":"sees"},{"name":"blind"}]}`,
		"/api/showsees": `{"capabilities":["tools","vision"]}`, "/api/showblind": `{"capabilities":["tools"]}`,
	})
	studio := serve(map[string]string{
		"/v1/messages": `{}`, "/v1/models": `{"data":[{"id":"sees","owned_by":"organization_owner"},{"id":"blind"}]}`,
		"/api/v0/models": `{"data":[{"id":"sees","type":"vlm"},{"id":"blind","type":"llm"}]}`,
	})
	vllm := serve(map[string]string{"/v1/messages": `{}`, "/v1/models": `{"data":[{"id":"unsaid","owned_by":"vllm"}]}`})
	p := &Probe{Harnesses: map[string]HarnessState{}}
	for _, u := range []string{ollama, studio, vllm} {
		le := probeEngine(context.Background(), http.DefaultClient, u)
		if le == nil {
			t.Fatal("engine not found")
		}
		p.Local = append(p.Local, *le)
	}
	lite, _ := liteLLMInfo(context.Background(), http.DefaultClient, serve(map[string]string{"/model/info": `{"data":[
		{"model_name":"sees","model_info":{"supports_vision":true}}, {"model_name":"blind","model_info":{"supports_vision":false}},
		{"model_name":"unsaid","model_info":{"supports_vision":null}},
		{"model_name":"split","model_info":{"supports_vision":true}}, {"model_name":"split","model_info":{}}]}`}), "")
	var listed listedModel
	_ = json.Unmarshal([]byte(`{"id":"open/sees","pricing":{},"architecture":{"input_modalities":["text","image"]}}`), &listed)
	lite["open/sees"], _ = infoFromList(listed)
	p.Harnesses[GatewayKey] = HarnessState{ModelInfo: lite}
	r := &Router{Probe: p}
	for _, u := range []string{ollama, studio, vllm, ""} {
		for m, want := range map[string]bool{"sees": u != vllm, "blind": false, "unsaid": false, "split": false, "open/sees": u == ""} {
			c := Candidate{Harness: "claude", LaunchClass: LocalLaunch, Model: m, engineURL: u}
			if u == "" {
				c.LaunchClass = "claude-gateway"
			}
			if r.takesPictures(c) != want {
				t.Errorf("%q at %q: want %v", m, u, want)
			}
		}
	}
}
