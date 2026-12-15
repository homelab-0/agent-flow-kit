package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func TestOllamaTurnWindow(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		if req.Method != "GET" || req.URL.RequestURI() != "/api/ps" || req.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return
		}
		io.WriteString(w, `{"models":[{"name":"other","context_length":128000},{"model":"qwen3:8b","context_length":32768},{"name":"empty"},{"name":"small:latest","context_length":8192}]}`)
	}))
	defer srv.Close()
	route := engine.Route{Harness: "claude", Engine: "ollama", EngineURL: srv.URL, Model: "qwen3:8b", LaunchClass: "claude-local"}
	log := session.Log{Context: &session.Context{Source: session.SourceClaudeStream, Used: 24000, Window: 1000000}}
	cx, _, _ := turnContext("", nil, route, "", &log)
	if cx.Window != 32768 || cx.Used != 24000 || !strings.Contains(cx.Source, "ollama") || log.Context.Window != 1000000 {
		t.Fatalf("want usage from CLI and window from Ollama without altering raw events: %+v", cx)
	}
	if rolloverDue(config.Settings{RolloverAt: 70, Rollover: "auto"}, &conversation{ctx: cx}) == "" {
		t.Fatal("a 73% full local session missed rollover")
	}
	if rec := recordContext(cx, 0); rec.Window == nil || *rec.Window != 32768 {
		t.Fatal("stored the wrong window")
	}
	route.Model = "SMALL"
	if n := ollamaWindow(route); n != 8192 {
		t.Fatalf("default tag: %d", n)
	}
	for _, model := range []string{"empty", "qwen3:4b"} {
		route.Model = model
		got, _, _ := turnContext("", nil, route, "", &log)
		retainTurnWindow(route, got, log.Context, model)
		if got.Window != 0 || got.Used != 24000 || recordContext(got, 0).Window != nil {
			t.Fatalf("unknown window for %s: %+v", model, got)
		}
	}
	turnContext("", nil, route, "", &session.Log{})
	route.LaunchClass = ""
	native, _, _ := turnContext("", nil, route, "", &log)
	if native.Window != 1000000 || requests.Load() != 4 {
		t.Fatalf("native route or missing usage queried Ollama: %+v, %d requests", native, requests.Load())
	}
}

func TestOllamaContextStaysLocal(t *testing.T) {
	var followed atomic.Bool
	dest := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer dest.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, http.StatusFound) }))
	defer srv.Close()
	for _, u := range []string{srv.URL, "https://example.invalid", "http://user:token@localhost"} {
		route := engine.Route{Harness: "claude", Engine: "ollama", EngineURL: u, Model: "x", LaunchClass: "claude-local"}
		cx, _, _ := turnContext("", nil, route, "", &session.Log{Context: &session.Context{Used: 100, Window: 1000000}})
		if cx.Window != 0 || followed.Load() {
			t.Fatal("used an unverified context window or followed a redirect")
		}
	}
}
