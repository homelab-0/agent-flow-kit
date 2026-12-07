package main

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
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localbench"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// fakeLMStudio is LM Studio's /api/v1 REST API: models with their loaded
// instances, load and unload.
type fakeLMStudio struct {
	mu       sync.Mutex
	models   []map[string]any // key, type, max_context_length, loaded_instances
	loads    []map[string]any
	unloaded []string
	status   int  // answer every call with this, when set
	loadFail bool // a load answers 500, though LM Studio loaded it
}

func newFakeLMStudio(t *testing.T) (*fakeLMStudio, string) {
	t.Helper()
	f := &fakeLMStudio{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/api/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"models": f.models})
		case "/api/v1/models/load":
			f.loads = append(f.loads, body)
			if f.loadFail {
				for _, m := range f.models {
					if m["key"] == body["model"] {
						m["loaded_instances"] = []any{map[string]any{"id": "late", "config": map[string]any{"context_length": 8192}}}
					}
				}
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"message":"out of memory"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "llm", "instance_id": body["model"].(string) + ":2", "status": "loaded"})
		case "/api/v1/models/unload":
			f.unloaded = append(f.unloaded, body["instance_id"].(string))
			_ = json.NewEncoder(w).Encode(map[string]any{"instance_id": body["instance_id"]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func lmStudioUp(url string) localengine.Info {
	return localengine.Info{Name: "lmstudio", Display: "LM Studio", Engine: "lmstudio", Installed: true, Path: "/home/u/.lmstudio/bin/lms", Bin: "lms",
		Port: 1234, URL: url, Running: true}
}

func TestLocalBenchLMStudio(t *testing.T) {
	asked := fakeBench(t)
	fl, url := newFakeLMStudio(t)
	fl.models = []map[string]any{
		{"key": "qwen/qwen3-8b", "type": "llm", "max_context_length": 40960, "loaded_instances": []any{}},
		{"key": "nomic-embed", "type": "embedding", "loaded_instances": []any{}},
	}
	f := setupPull(t, lmStudioUp(url))

	// Not loaded: AFK loads it at just enough context, benches that
	// instance, and unloads it after.
	out, errb, code := runLocal("bench", "lmstudio:qwen/qwen3-8b", "--runs", "1")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	if len(*asked) != 1 || (*asked)[0].Kind != localbench.OpenAI || (*asked)[0].Model != "qwen/qwen3-8b:2" || (*asked)[0].Base != url {
		t.Fatalf("asked %+v", *asked)
	}
	if len(fl.loads) != 1 || fl.loads[0]["context_length"] != float64(4000+256+512) || len(fl.unloaded) != 1 || fl.unloaded[0] != "qwen/qwen3-8b:2" {
		t.Fatalf("loads %v unloaded %v", fl.loads, fl.unloaded)
	}
	if !strings.Contains(out, "LM Studio ran it at") || !strings.Contains(errb, "loading qwen/qwen3-8b in LM Studio") {
		t.Errorf("out %q err %q", out, errb)
	}
	bs := readBenches(f.e)
	if len(bs) != 1 || bs[0].Engine != "lmstudio" || bs[0].Model != "qwen/qwen3-8b" {
		t.Fatalf("kept %+v", bs)
	}

	// Loaded with room: timed as it is and left loaded.
	fl.models[0]["loaded_instances"] = []any{map[string]any{"id": "qwen/qwen3-8b", "config": map[string]any{"context_length": 32768}}}
	if _, errb, code := runLocal("bench", "qwen/qwen3-8b", "--engine", "lmstudio"); code != 0 || (*asked)[1].Model != "qwen/qwen3-8b" || len(fl.loads) != 1 || len(fl.unloaded) != 1 {
		t.Fatalf("loaded %d %q %+v %v %v", code, errb, *asked, fl.loads, fl.unloaded)
	}

	// Loaded with too little context: left alone, and the bench says so.
	fl.models[0]["loaded_instances"] = []any{map[string]any{"id": "qwen/qwen3-8b", "config": map[string]any{"context_length": 4096}}}
	if _, errb, code := runLocal("bench", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "loaded at 4096 tokens") || !strings.Contains(errb, "lms unload qwen/qwen3-8b") || len(fl.loads) != 1 {
		t.Fatalf("small %d %q", code, errb)
	}

	// pulled lists every model LM Studio has, loaded or not, with the bench.
	if out, _, _ := runLocal("pulled"); !strings.Contains(out, "qwen/qwen3-8b") || !strings.Contains(out, "nomic-embed") || !strings.Contains(out, "speed:") {
		t.Errorf("pulled %q", out)
	}
	// A load LM Studio refused, with an instance there afterwards: it may
	// be another program's, so AFK names it and leaves it.
	fl.models[0]["loaded_instances"] = []any{}
	fl.loadFail = true
	n := len(fl.unloaded)
	if _, errb, code := runLocal("bench", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "LM Studio says: out of memory") || !strings.Contains(errb, "lms unload late") || len(fl.unloaded) != n {
		t.Errorf("failed load %d %q %v", code, errb, fl.unloaded)
	}
	fl.loadFail = false
	for _, c := range []struct{ arg, want string }{
		{"lmstudio:qwen3-8b@q4_k_m", "by its LM Studio key"},
		{"lmstudio:nomic-embed", "embedding model"},
		{"lmstudio:nope/missing", "doesn't have nope/missing"},
	} {
		if _, errb, code := runLocal("bench", c.arg); code == 0 || !strings.Contains(errb, c.want) {
			t.Errorf("%s: %d %q", c.arg, code, errb)
		}
	}
	// The picker lists chat models only.
	f.tty = false
	if _, errb, code := runLocal("bench", "--engine", "lmstudio"); code != 2 || !strings.Contains(errb, "qwen/qwen3-8b") || strings.Contains(errb, "nomic") {
		t.Errorf("pick %d %q", code, errb)
	}
	// An older LM Studio without /api/v1, and one asking for a key.
	fl.status = http.StatusNotFound
	if _, errb, code := runLocal("bench", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "LM Studio 0.4") {
		t.Errorf("old %d %q", code, errb)
	}
	fl.status = http.StatusUnauthorized
	if _, errb, code := runLocal("bench", "lmstudio:qwen/qwen3-8b"); code != 1 || !strings.Contains(errb, "API key") {
		t.Errorf("key %d %q", code, errb)
	}
}

func TestEngineRunningStartedByAFK(t *testing.T) {
	in := lmStudioUp("http://127.0.0.1:1234")
	in.Started = true
	if s := engineRunning(in); s != "running at http://127.0.0.1:1234 (started by AFK in LM Studio's daemon)" {
		t.Errorf("%q", s)
	}
	in.Started = false
	if s := engineRunning(in); s != "running at http://127.0.0.1:1234" {
		t.Errorf("%q", s)
	}
}

// lms get's own error is printed once: when its output went to the
// terminal the error points there; when it was hidden, the error holds
// its last line, without escape codes.
func TestLmsGetErrorOnce(t *testing.T) {
	lms := filepath.Join(t.TempDir(), "lms")
	if err := os.WriteFile(lms, []byte("#!/bin/sh\nprintf '\\033[31mError:\\033[0m model not found\\n' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var shown strings.Builder
	err := lmsGet(context.Background(), lms, "x/y", true, &shown)
	if err == nil || strings.Contains(err.Error(), "model not found") || !strings.Contains(err.Error(), "message is above") || !strings.Contains(shown.String(), "model not found") {
		t.Errorf("shown: %v / %q", err, shown.String())
	}
	err = lmsGet(context.Background(), lms, "x/y", true, io.Discard)
	if err == nil || !strings.HasSuffix(err.Error(), ": Error: model not found") {
		t.Errorf("quiet: %v", err)
	}
}

// After a cut-off load, AFK waits for the instance it may still make.
func TestNewLMStudioInstance(t *testing.T) {
	fl, url := newFakeLMStudio(t)
	fl.models = []map[string]any{{"key": "m", "type": "llm", "loaded_instances": []any{map[string]any{"id": "m"}}}}
	old := lmStudioPoll
	lmStudioPoll = 10 * time.Millisecond
	t.Cleanup(func() { lmStudioPoll = old })
	l := localstore.LMStudio{Base: url}
	m, _, _ := l.Find(context.Background(), "m")
	go func() {
		time.Sleep(50 * time.Millisecond)
		fl.mu.Lock()
		fl.models[0]["loaded_instances"] = []any{map[string]any{"id": "m"}, map[string]any{"id": "m:2"}}
		fl.mu.Unlock()
	}()
	if got := newLMStudioInstance(l, m, 2*time.Second); got != "m:2" {
		t.Errorf("%q", got)
	}
	if got := newLMStudioInstance(l, localstore.LMStudioModel{Key: "m", Loaded: []localstore.LMStudioInstance{{ID: "m"}, {ID: "m:2"}}}, 0); got != "" {
		t.Errorf("nothing new: %q", got)
	}
}
