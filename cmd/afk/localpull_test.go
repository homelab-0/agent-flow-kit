package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

func TestResolvePullTarget(t *testing.T) {
	isRecipe := func(k string) bool { return k == "qwen3-8b-awq" }
	for _, c := range []struct {
		arg, engine string
		want        pullTarget
		bad         bool
	}{
		{arg: "qwen3:8b", want: pullTarget{Engine: "ollama", Model: "qwen3:8b"}},
		{arg: "ollama:qwen3:8b", want: pullTarget{Engine: "ollama", Model: "qwen3:8b"}},
		{arg: "ggml-org/Qwen3-0.6B-GGUF:Q8_0", want: pullTarget{Engine: "llama.cpp", Model: "ggml-org/Qwen3-0.6B-GGUF:Q8_0"}},
		{arg: "qwen3-8b-awq", want: pullTarget{Recipe: "qwen3-8b-awq"}},
		{arg: "qwen3-8b-awq", engine: "ollama", want: pullTarget{Engine: "ollama", Model: "qwen3-8b-awq"}},
		{arg: "hf.co/org/x:Q4", engine: "ollama", want: pullTarget{Engine: "ollama", Model: "hf.co/org/x:Q4"}},
		{arg: "ollama:qwen3", engine: "llama.cpp", bad: true},
		{arg: "a/b/c", bad: true},
		{arg: "x", engine: "nope", bad: true},
	} {
		got, err := resolvePullTarget(c.arg, c.engine, isRecipe)
		if c.bad {
			if err == nil {
				t.Errorf("%s --engine %q: no error, got %+v", c.arg, c.engine, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s --engine %q: %+v %v, want %+v", c.arg, c.engine, got, err, c.want)
		}
	}
}

func TestParseCtx(t *testing.T) {
	for in, want := range map[string]int{"65536": 65536, "64K": 65536, "32k": 32768, " 8192 ": 8192} {
		if got, err := parseCtx(in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "-1", "big", "99999999"} {
		if _, err := parseCtx(in); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
}

// fakeOllama answers pull, generate (load/unload), ps and delete.
type fakeOllama struct {
	mu      sync.Mutex
	loaded  map[string]bool
	have    map[string]bool
	pulls   []string
	deleted []string
}

func newFakeOllama(t *testing.T) (*fakeOllama, string) {
	f := &fakeOllama{loaded: map[string]bool{}, have: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m, _ := body["model"].(string)
		switch r.URL.Path {
		case "/api/pull":
			f.pulls = append(f.pulls, m)
			f.have[m] = true
			_, _ = w.Write([]byte(`{"status":"pulling manifest"}` + "\n" + `{"status":"pulling x","digest":"sha256:x","total":100,"completed":100}` + "\n" + `{"status":"success"}` + "\n"))
		case "/api/generate":
			if !f.have[m] {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"model '` + m + `' not found"}`))
				return
			}
			if ka, ok := body["keep_alive"].(float64); ok && ka == 0 {
				delete(f.loaded, m)
			} else {
				f.loaded[m] = true
			}
			_, _ = w.Write([]byte(`{"done":true,"done_reason":"load"}`))
		case "/api/ps":
			var ms []map[string]any
			for name := range f.loaded {
				ms = append(ms, map[string]any{"name": name, "model": name, "size": 6 << 30, "size_vram": 5 << 30, "context_length": 40960})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": ms})
		case "/api/delete":
			if !f.have[m] {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"model not found"}`))
				return
			}
			delete(f.have, m)
			f.deleted = append(f.deleted, m)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func setupPull(t *testing.T, infos ...localengine.Info) *fakeEngines {
	t.Helper()
	f := setupEngines(t, infos...)
	oldDetect, oldCat, oldStore := detectEngine, pullCatalog, modelStore
	detectEngine = func(_ context.Context, _ localengine.Env, man localengine.Manifest) localengine.Info {
		for _, in := range f.infos {
			if in.Name == man.Name {
				return in
			}
		}
		return localengine.Info{Name: man.Name, Display: man.Display}
	}
	pullCatalog = func(context.Context) *localmodels.Catalog { return nil }
	cache := filepath.Join(f.e.Home, "hub")
	modelStore = func(e localengine.Env) localstore.Store {
		return localstore.Store{Dir: cache, Index: filepath.Join(e.State, "pulled.json")}
	}
	t.Cleanup(func() { detectEngine, pullCatalog, modelStore = oldDetect, oldCat, oldStore })
	return f
}

func TestLocalPullOllamaChecksFit(t *testing.T) {
	fo, url := newFakeOllama(t)
	in := ollamaPacman()
	in.URL = url
	f := setupPull(t, in)
	out, errb, code := runLocal("pull", "qwen3:0.6b", "-y")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	if len(fo.pulls) != 1 || fo.pulls[0] != "qwen3:0.6b" {
		t.Errorf("pulls %v", fo.pulls)
	}
	if !strings.Contains(out, "Downloaded qwen3:0.6b into Ollama") || !strings.Contains(out, "spills to the CPU at 40K context") || !strings.Contains(out, "64K was asked") {
		t.Errorf("out %q", out)
	}
	if len(fo.loaded) != 0 {
		t.Errorf("left loaded: %v", fo.loaded)
	}
	cs := readChecks(f.e)
	if len(cs) != 1 || cs[0].GPU != 5<<30 || cs[0].CPU != 1<<30 || cs[0].Ctx != 40960 || cs[0].Asked != 65536 {
		t.Errorf("checks %+v", cs)
	}
	// pulled lists it with the check; rm deletes it and the check.
	out, _, code = runLocal("pulled", "--json")
	var v pulledView
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil || v.Schema != "afk-local-pulled/1" {
		t.Fatalf("pulled %d %s", code, out)
	}
	if _, _, code := runLocal("rm", "qwen3:0.6b", "-y"); code != 0 || len(fo.deleted) != 1 {
		t.Fatalf("rm %d %v", code, fo.deleted)
	}
	if cs := readChecks(f.e); len(cs) != 0 {
		t.Errorf("check outlived the model: %+v", cs)
	}
}

func TestLocalLoadKeepAndMissing(t *testing.T) {
	fo, url := newFakeOllama(t)
	fo.have["qwen3:8b"] = true
	in := ollamaPacman()
	in.URL = url
	setupPull(t, in)
	if out, errb, code := runLocal("load", "qwen3:8b", "--ctx", "8K", "--keep"); code != 0 || !fo.loaded["qwen3:8b"] {
		t.Fatalf("load --keep %d %s %s %v", code, out, errb, fo.loaded)
	}
	_, errb, code := runLocal("load", "nope:1b")
	if code != 1 || !strings.Contains(errb, "not found") {
		t.Errorf("missing model: %d %q", code, errb)
	}
}

func TestLocalPullNeedsRunningEngineAndYes(t *testing.T) {
	in := ollamaPacman()
	in.Running = false
	f := setupPull(t, in)
	_, errb, code := runLocal("pull", "qwen3:0.6b", "-y")
	if code != 1 || !strings.Contains(errb, "sudo systemctl start ollama.service") {
		t.Errorf("not running: %d %q", code, errb)
	}
	_, url := newFakeOllama(t)
	f.infos[0].Running, f.infos[0].URL = true, url
	f.tty = false
	_, errb, code = runLocal("pull", "qwen3:0.6b")
	if code != 2 || !strings.Contains(errb, "add -y") {
		t.Errorf("no terminal: %d %q", code, errb)
	}
	// --json is no yes either.
	f.tty = true
	out, _, code := runLocal("rm", "qwen3:0.6b", "--json")
	if code != 2 || !strings.Contains(out, "needs a yes") {
		t.Errorf("rm --json without -y: %d %q", code, out)
	}
	installsAllowed = func() (bool, string) { return false, "local.installs is off" }
	_, errb, code = runLocal("pull", "qwen3:0.6b", "-y")
	if code != 1 || !strings.Contains(errb, "local.installs is off") {
		t.Errorf("installs off: %d %q", code, errb)
	}
	// load only reads, so it still works with installs off.
	if _, errb, code := runLocal("load", "qwen3:0.6b"); code != 1 || strings.Contains(errb, "installs") {
		t.Errorf("load with installs off: %d %q", code, errb)
	}
}

func TestLocalLoadLlamaNotStartedByAFK(t *testing.T) {
	var source atomic.Value
	source.Store("cache")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"ggml-org/Qwen3-0.6B-GGUF:Q8_0","status":{"value":"unloaded"},"source":"` + source.Load().(string) + `","can_remove":true,"context_length":40960}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, srv.URL
	f := setupPull(t, in)
	_, errb, code := runLocal("load", "ggml-org/Qwen3-0.6B-GGUF:Q8_0")
	if code != 1 || !strings.Contains(errb, "wasn't started by AFK") || !strings.Contains(errb, "--models-preset") {
		t.Errorf("%d %q", code, errb)
	}
	// The preset is written, so the file the advice names has it.
	if ps, _ := localengine.Presets(f.e); len(ps) != 1 || ps[0].Ctx != 40960 {
		t.Errorf("presets %+v", ps)
	}
	// They restart it themselves with --models-preset: AFK goes by the
	// router's word, not by its own mark for servers it restarts.
	source.Store("preset")
	if _, errb, _ := runLocal("load", "ggml-org/Qwen3-0.6B-GGUF:Q8_0"); strings.Contains(errb, "wasn't started by AFK") {
		t.Errorf("a server started with the preset was still refused: %q", errb)
	}
}

func TestLocalPullRecipeWeights(t *testing.T) {
	files := map[string][]byte{"config.json": []byte(`{"a":1}`), "model.safetensors": []byte(strings.Repeat("w", 3000)), "README.md": []byte("readme")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/org/model/tree/0123456789abcdef0123456789abcdef01234567":
			var es []map[string]any
			for p, b := range files {
				h := sha256.Sum256(b)
				es = append(es, map[string]any{"type": "file", "path": p, "size": len(b), "lfs": map[string]any{"oid": hex.EncodeToString(h[:]), "size": len(b)}})
			}
			_ = json.NewEncoder(w).Encode(es)
		case strings.HasPrefix(r.URL.Path, "/org/model/resolve/0123456789abcdef0123456789abcdef01234567/"):
			b, ok := files[strings.TrimPrefix(r.URL.Path, "/org/model/resolve/0123456789abcdef0123456789abcdef01234567/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldBase := localstore.HFBase
	localstore.HFBase = srv.URL
	t.Cleanup(func() { localstore.HFBase = oldBase })

	f := setupPull(t)
	cat := &localmodels.Catalog{Recipes: map[string]localmodels.Recipe{
		"model-awq": {Engine: "vllm", Launch: localmodels.Launch{Weights: json.RawMessage(`{"repo":"org/model","revision":"0123456789abcdef0123456789abcdef01234567","files":["config.json","model.safetensors"]}`)}},
	}}
	pullCatalog = func(context.Context) *localmodels.Catalog { return cat }

	out, errb, code := runLocal("pull", "model-awq", "--dry-run")
	if code != 0 || !strings.Contains(out, "org/model@0123456789ab: 2 files") {
		t.Fatalf("dry run %d %q %q", code, out, errb)
	}
	cache := modelStore(f.e).Dir
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Error("a dry run wrote the cache")
	}
	out, errb, code = runLocal("pull", "model-awq", "-y")
	if code != 0 || !strings.Contains(out, "Done: model-awq") {
		t.Fatalf("pull %d %q %q", code, out, errb)
	}
	got, err := os.ReadFile(filepath.Join(cache, "models--org--model", "snapshots", "0123456789abcdef0123456789abcdef01234567", "model.safetensors"))
	if err != nil || len(got) != 3000 {
		t.Fatalf("snapshot file: %d %v", len(got), err)
	}
	if _, err := os.Stat(filepath.Join(cache, "models--org--model", "snapshots", "0123456789abcdef0123456789abcdef01234567", "README.md")); !os.IsNotExist(err) {
		t.Error("pulled a file the recipe didn't name")
	}
	out, _, _ = runLocal("pulled")
	if !strings.Contains(out, "org/model@0123456789ab:") || !strings.Contains(out, "model-awq") {
		t.Errorf("pulled %q", out)
	}
	if out, errb, code := runLocal("load", "model-awq"); code != 2 || !strings.Contains(errb, "is a recipe") {
		t.Errorf("load recipe %d %q %q", code, out, errb)
	}
	// The catalog drops the recipe: rm still finds it by AFK's record.
	pullCatalog = func(context.Context) *localmodels.Catalog { return &localmodels.Catalog{} }
	if _, errb, code := runLocal("rm", "model-awq", "-y"); code != 0 {
		t.Fatalf("rm %d %q", code, errb)
	}
	if _, err := os.Stat(filepath.Join(cache, "models--org--model", "snapshots", "0123456789abcdef0123456789abcdef01234567")); !os.IsNotExist(err) {
		t.Error("rm left the snapshot")
	}
}

func TestSplitLlamaMemory(t *testing.T) {
	// The forge's 0.6B load: everything on the GPU, plus the embeddings
	// llama.cpp keeps on the host. That isn't a spill.
	full := []localstore.Device{
		{Kind: "device", Name: "CUDA0", Model: 633495552, Context: 4697620480, Compute: 69875840, Total: 33686683648, Free: 24826413056},
		{Kind: "host", Name: "CPU", Model: 165306368, Compute: 51005472},
	}
	gpu, cpu, host, isFull, _ := splitLlamaMemory(full)
	if gpu == 0 || cpu != 0 || host != 165306368+51005472 || isFull {
		t.Errorf("full offload: gpu %d cpu %d host %d full %v", gpu, cpu, host, isFull)
	}
	c := modelCheck{Ctx: 40960, Asked: 65536, GPU: gpu, Host: host}
	if txt := c.text(); !strings.HasPrefix(txt, "fits on the GPU") || !strings.Contains(txt, "in system memory") {
		t.Errorf("text %q", txt)
	}
	// A GPU with under 1 GiB left: say so, without calling it a spill.
	full[0].Free = 700 << 20
	gpu, cpu, host, isFull, _ = splitLlamaMemory(full)
	c = modelCheck{Ctx: 40960, GPU: gpu, CPU: cpu, Host: host, Full: isFull}
	if !isFull || cpu != 0 || !strings.HasPrefix(c.text(), "fills the GPU") {
		t.Errorf("full GPU: %v %d %q", isFull, cpu, c.text())
	}
	if _, cpu, _, _, _ := splitLlamaMemory(full[1:]); cpu == 0 {
		t.Error("a CPU-only load wasn't counted")
	}
}

func TestLocalRmUnloadsOllamaFirst(t *testing.T) {
	fo, url := newFakeOllama(t)
	fo.have["qwen3:0.6b"], fo.loaded["qwen3:0.6b"] = true, true
	in := ollamaPacman()
	in.URL = url
	f := setupPull(t, in)
	if _, errb, code := runLocal("rm", "qwen3:0.6b", "-y"); code != 0 {
		t.Fatalf("%d %s", code, errb)
	}
	if fo.loaded["qwen3:0.6b"] {
		t.Error("the deleted model is still loaded")
	}
	// A model the engine doesn't have leaves no check behind.
	if _, _, code := runLocal("load", "nope:1b"); code != 1 {
		t.Errorf("exit %d", code)
	}
	if cs := readChecks(f.e); len(cs) != 0 {
		t.Errorf("checks %+v", cs)
	}
}

func TestFailedSetupKeepsLastCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"org/m-GGUF:Q4_K_M","status":{"value":"unloaded"},"source":"cache","context_length":40960}]}`))
	}))
	t.Cleanup(srv.Close)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, srv.URL
	f := setupPull(t, in)
	good := modelCheck{Engine: "llama.cpp", Model: "org/m-GGUF:Q4_K_M", Ctx: 40960, Asked: 65536, GPU: 5 << 30, At: time.Now()}
	saveCheck(f.e, good)
	// The server wasn't started by AFK, so nothing is loaded or measured.
	if _, _, code := runLocal("load", "org/m-GGUF:Q4_K_M", "-y"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].GPU != good.GPU || cs[0].Error != "" {
		t.Errorf("the last good check went: %+v", cs)
	}
}

// A router started by hand with --models-preset, before AFK last changed
// the preset: it says source=preset but still runs the old context. The
// load's own context is the proof, so the old measurement isn't saved.
func TestLocalLoadUnreadPresetChecksLiveContext(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	var nctx atomic.Int64
	nctx.Store(32768)
	var unloads atomic.Int64
	var mu sync.Mutex
	var stream chan string // the live /models/sse watcher's
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"` + id + `","status":{"value":"unloaded"},"source":"preset","can_remove":true,"context_length":40960}]}`))
		case "/models/sse":
			ch := make(chan string, 4)
			mu.Lock()
			stream = ch
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			for {
				select {
				case ev := <-ch:
					fmt.Fprintf(w, "data: %s\n\n", ev)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		case "/models/load":
			_, _ = w.Write([]byte(`{"success":true}`))
			mem := ""
			if n := nctx.Load(); n > 0 {
				mem = fmt.Sprintf(`,"memory":{"n_ctx":%d,"devices":[{"kind":"device","name":"CUDA0","model":633495552,"context":4697620480,"compute":69875840,"total":33686683648,"free":24826413056}]}`, n)
			}
			mu.Lock()
			ch := stream
			mu.Unlock()
			ch <- fmt.Sprintf(`{"model":%q,"event":"status_change","data":{"status":"loaded"%s}}`, id, mem)
		case "/models/unload":
			unloads.Add(1)
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, srv.URL
	f := setupPull(t, in)
	// The router started with the preset at 32768; then AFK changed it.
	if _, err := localengine.SetPreset(f.e, id, 32768); err != nil {
		t.Fatal(err)
	}
	localengine.PresetsRead(f.e)
	if _, err := localengine.SetPreset(f.e, id, 40960); err != nil {
		t.Fatal(err)
	}
	_, errb, code := runLocal("load", id, "-y")
	if code != 1 || !strings.Contains(errb, "hasn't read the preset") || !strings.Contains(errb, "32768") {
		t.Fatalf("stale context: %d %q", code, errb)
	}
	if len(readChecks(f.e)) != 0 {
		t.Errorf("a stale measurement was saved: %+v", readChecks(f.e))
	}
	if !localengine.PresetPending(f.e, id) {
		t.Error("the mark went though the router never ran the preset")
	}
	if unloads.Load() != 1 {
		t.Errorf("the refused load wasn't unloaded: %d", unloads.Load())
	}
	// A build that doesn't say its context: saved, but nothing proven.
	nctx.Store(0)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("no context said: %d %q", code, errb)
	}
	if !localengine.PresetPending(f.e, id) {
		t.Error("the mark went on a load that said no context")
	}
	// They restart it; it loads at the new preset's context (rounded,
	// as llama.cpp may). Saved, and the mark goes.
	nctx.Store(40704)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("after restart: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 40704 {
		t.Errorf("checks %+v", cs)
	}
	if localengine.PresetPending(f.e, id) {
		t.Error("still marked unread after loading at another context than the old one")
	}
}
