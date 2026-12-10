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

	"github.com/homelab-0/agent-flow-kit/internal/loadtime"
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
	// gens are the /api/generate bodies, in order.
	gens []map[string]any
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
			f.gens = append(f.gens, body)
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
	if lt := loadtime.Read(f.e.State); len(lt) != 0 {
		t.Errorf("load time outlived the model: %+v", lt)
	}
}

// A load check times the load, keeps it for routing under the name the
// engine lists, and says it.
func TestLocalLoadKeepsLoadTime(t *testing.T) {
	fo, url := newFakeOllama(t)
	fo.have["qwen3:8b"] = true
	in := ollamaPacman()
	in.URL = url
	f := setupPull(t, in)
	out, errb, code := runLocal("load", "qwen3:8b", "--ctx", "8K")
	if code != 0 {
		t.Fatalf("load %d %s %s", code, out, errb)
	}
	lt := loadtime.Read(f.e.State)
	if len(lt) != 1 || lt[0].Engine != "ollama" || lt[0].Model != "qwen3:8b" || lt[0].Source != "load" || lt[0].Seconds <= 0 {
		t.Fatalf("load times %+v", lt)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].LoadSeconds <= 0 {
		t.Errorf("check %+v", cs)
	}
	if !strings.Contains(out, "Loading it took ") {
		t.Errorf("out %q", out)
	}
	out, _, _ = runLocal("pulled")
	if !strings.Contains(out, "    load: under a second (the one load AFK timed here") {
		t.Errorf("pulled %q", out)
	}
	// The Models view (TUI, web, afk local models --json) shows it too.
	iv := installedView(pulledEngines(context.Background(), f.e, f.infos, nil))
	found := false
	for _, ie := range iv.Engines {
		for _, im := range ie.Models {
			found = found || (im.Name == "qwen3:8b" && strings.HasPrefix(im.LoadTime, "under a second"))
		}
	}
	if !found {
		t.Errorf("models view %+v", iv)
	}
	if routeModel("ollama", "llama3") != "llama3:latest" || routeEngine("llama.cpp") != "llamacpp" {
		t.Error("route names")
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
	// Checked at 8K, then kept at Ollama's default context (no num_ctx),
	// the one a routed run asks for, for good.
	last := fo.gens[len(fo.gens)-1]
	if _, ctx := last["options"]; ctx || last["keep_alive"] != "-1m" || len(fo.gens) != 2 {
		t.Errorf("generate calls %+v", fo.gens)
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
	// An engine that didn't report its context: say so, not "0 context".
	c = modelCheck{GPU: gpu}
	if txt := c.text(); strings.Contains(txt, "0 context") || !strings.Contains(txt, "an unreported context") {
		t.Errorf("unknown ctx: %q", txt)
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

// fakeRouter is a hand-started llama.cpp router for one model. nctx is
// the context a load reports (0: none); preset, when set, is the
// ctx-size the router shows it holds, and reloadTo what it holds after
// GET /models?reload=1 (0: unchanged).
type fakeRouter struct {
	nctx, preset, reloadTo, loads, unloads, reloads, loaded atomic.Int64
	// cache: the router found the model in the cache, and says so even
	// after a reload gives it AFK's preset (as llama.cpp does).
	cache atomic.Bool
	// other: another model, loaded, holding a preset at this context.
	other  atomic.Int64
	mu     sync.Mutex
	stream chan string
}

func newFakeRouter(t *testing.T, id string) (*fakeRouter, string) {
	f := &fakeRouter{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			if r.URL.Query().Get("reload") != "" {
				f.reloads.Add(1)
				// The section in the file changed: the model is unloaded.
				f.loaded.Store(0)
				if n := f.reloadTo.Load(); n > 0 {
					f.preset.Store(n)
				}
			}
			value := "unloaded"
			if f.loaded.Load() == 1 {
				value = "loaded"
			}
			status := fmt.Sprintf(`{"value":%q}`, value)
			if n := f.preset.Load(); n > 0 {
				status = fmt.Sprintf(`{"value":%q,"args":[],"preset":"[%s]\nhf-repo = %s\nctx-size = %d\n\n"}`, value, id, id, n)
			}
			source := "preset"
			if f.cache.Load() {
				source = "cache"
			}
			other := ""
			if n := f.other.Load(); n > 0 {
				other = fmt.Sprintf(`,{"id":"org/other-GGUF:Q4","status":{"value":"loaded","args":[],"preset":"[org/other-GGUF:Q4]\nctx-size = %d\n"},"source":"preset"}`, n)
			}
			fmt.Fprintf(w, `{"data":[{"id":%q,"status":%s,"source":%q,"can_remove":false,"context_length":131072}%s]}`, id, status, source, other)
		case "/models/sse":
			ch := make(chan string, 4)
			f.mu.Lock()
			f.stream = ch
			f.mu.Unlock()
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
			f.loads.Add(1)
			f.loaded.Store(1)
			_, _ = w.Write([]byte(`{"success":true}`))
			mem := ""
			if n := f.nctx.Load(); n > 0 {
				mem = fmt.Sprintf(`,"memory":{"n_ctx":%d,"devices":[{"kind":"device","name":"CUDA0","model":633495552,"context":4697620480,"compute":69875840,"total":33686683648,"free":24826413056}]}`, n)
			}
			f.mu.Lock()
			ch := f.stream
			f.mu.Unlock()
			ch <- fmt.Sprintf(`{"model":%q,"event":"status_change","data":{"status":"loaded"%s}}`, id, mem)
		case "/models/unload":
			f.unloads.Add(1)
			f.loaded.Store(0)
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// A router started by hand with --models-preset, before AFK last changed
// the preset, that doesn't show the preset it holds: it says
// source=preset but may still run the old context. Only a load at the
// preset's context (rounded down) proves it read the file.
func TestLocalLoadUnreadPresetChecksLiveContext(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	if _, err := localengine.SetPreset(f.e, id, 40960); err != nil {
		t.Fatal(err)
	}
	localengine.PresetsRead(f.e)
	if _, err := localengine.SetPreset(f.e, id, 65536); err != nil {
		t.Fatal(err)
	}
	// Still at the old context (rounded): refused, nothing saved.
	fr.nctx.Store(40704)
	_, errb, code := runLocal("load", id, "-y")
	if code != 1 || !strings.Contains(errb, "not the 65536 in AFK's preset") || !strings.Contains(errb, "--ctx 40704") {
		t.Fatalf("stale context: %d %q", code, errb)
	}
	if len(readChecks(f.e)) != 0 || !localengine.PresetPending(f.e, id) || fr.unloads.Load() != 1 {
		t.Errorf("checks %+v pending %v unloads %d", readChecks(f.e), localengine.PresetPending(f.e, id), fr.unloads.Load())
	}
	// A build that says no context: kept without one, the mark stays.
	fr.nctx.Store(0)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("no context said: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 0 || !localengine.PresetPending(f.e, id) {
		t.Errorf("checks %+v pending %v", cs, localengine.PresetPending(f.e, id))
	}
	// Restarted: it loads at the new preset's context.
	fr.nctx.Store(65536)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("after restart: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 65536 || localengine.PresetPending(f.e, id) {
		t.Errorf("checks %+v pending %v", cs, localengine.PresetPending(f.e, id))
	}
	// Its own -c pins 32768: checking at that context gets through in
	// one run (the model is in its preset, so the load decides).
	fr.nctx.Store(32768)
	if _, errb, code := runLocal("load", id, "--ctx", "32768", "-y"); code != 0 {
		t.Fatalf("at its own context: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 32768 || localengine.PresetPending(f.e, id) {
		t.Errorf("checks %+v pending %v", cs, localengine.PresetPending(f.e, id))
	}
}

// A newer router shows the preset it holds: that decides, and AFK asks
// it to read the file again rather than refusing.
func TestLocalLoadUnreadPresetRouterShowsPreset(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	fr.preset.Store(40960)
	fr.nctx.Store(40960)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	if _, err := localengine.SetPreset(f.e, id, 40960); err != nil {
		t.Fatal(err)
	}
	localengine.PresetsRead(f.e)
	if _, err := localengine.SetPreset(f.e, id, 65536); err != nil {
		t.Fatal(err)
	}
	// It still holds 40960 after a reload (its own -c): refused before
	// any load, with the way to check it at that context.
	_, errb, code := runLocal("load", id, "-y")
	if code != 1 || !strings.Contains(errb, "holds ctx-size 40960") || !strings.Contains(errb, "--ctx 40960") {
		t.Fatalf("held preset: %d %q", code, errb)
	}
	if fr.reloads.Load() != 1 || fr.loads.Load() != 0 || len(readChecks(f.e)) != 0 || !localengine.PresetPending(f.e, id) {
		t.Errorf("reloads %d loads %d checks %+v pending %v", fr.reloads.Load(), fr.loads.Load(), readChecks(f.e), localengine.PresetPending(f.e, id))
	}
	// Checked at the context it holds: AFK writes that, the router
	// reads it on request, and the check goes through in one run.
	if _, errb, code := runLocal("load", id, "--ctx", "40960", "-y"); code != 0 {
		t.Fatalf("at its context: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 40960 || localengine.PresetPending(f.e, id) {
		t.Errorf("checks %+v pending %v", cs, localengine.PresetPending(f.e, id))
	}
	// A router that does read the file: a new context in one run.
	fr.reloadTo.Store(65536)
	fr.nctx.Store(65536)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("after reload: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 65536 || localengine.PresetPending(f.e, id) {
		t.Errorf("checks %+v pending %v", cs, localengine.PresetPending(f.e, id))
	}
	// Already holding it: no reload asked for.
	before := fr.reloads.Load()
	_, _ = localengine.SetPreset(f.e, id, 40960)
	_, _ = localengine.SetPreset(f.e, id, 65536) // unread again, file unchanged
	if _, errb, code := runLocal("load", id, "-y"); code != 0 || fr.reloads.Load() != before {
		t.Errorf("held already: %d %q reloads %d->%d", code, errb, before, fr.reloads.Load())
	}
}

// A reload that doesn't prove the new preset still leaves a model the
// user had loaded loaded, and the advice never names a context past the
// model's training.
func TestLocalLoadHeldPresetRestoresAndAdvises(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	fr.preset.Store(8192) // its own -c 8192
	fr.loaded.Store(1)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	_, errb, code := runLocal("load", id, "-y")
	if code != 1 || !strings.Contains(errb, "holds ctx-size 8192") || !strings.Contains(errb, "--ctx 8192") {
		t.Fatalf("%d %q", code, errb)
	}
	if fr.loaded.Load() != 1 {
		t.Error("the user's loaded model was left unloaded")
	}
	if len(readChecks(f.e)) != 0 {
		t.Errorf("checks %+v", readChecks(f.e))
	}
	// -c past the model's training (131072): --ctx can't reach it.
	fr.preset.Store(262144)
	_, errb, _ = runLocal("load", id, "-y")
	if !strings.Contains(errb, "holds ctx-size 262144") || strings.Contains(errb, "--ctx 262144") {
		t.Errorf("advice past training: %q", errb)
	}
}

// A model llama.cpp first found in its cache keeps source "cache" after
// a reload gives it AFK's preset: the context it holds is the proof.
func TestLocalLoadCacheModelTakesPresetOnReload(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	fr.cache.Store(true)
	fr.reloadTo.Store(65536)
	fr.nctx.Store(65536)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	if _, errb, code := runLocal("load", id, "-y"); code != 0 {
		t.Fatalf("%d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 65536 || localengine.PresetPending(f.e, id) || fr.reloads.Load() != 1 {
		t.Errorf("checks %+v pending %v reloads %d", cs, localengine.PresetPending(f.e, id), fr.reloads.Load())
	}
}

// Reading presets again unloads other loaded models whose preset
// changed: AFK asks before it does that.
func TestLocalLoadAsksBeforeReloadUnloadsOthers(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	fr.cache.Store(true)
	fr.reloadTo.Store(65536)
	fr.nctx.Store(65536)
	fr.other.Store(16384)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	if _, err := localengine.SetPreset(f.e, "org/other-GGUF:Q4", 32768); err != nil {
		t.Fatal(err)
	}
	// Not in a terminal: it needs -y.
	f.tty = false
	_, errb, code := runLocal("load", id)
	if code != 2 || !strings.Contains(errb, "needs a yes") || fr.reloads.Load() != 0 || fr.loads.Load() != 0 {
		t.Fatalf("no tty: %d %q reloads %d", code, errb, fr.reloads.Load())
	}
	// In one, the user says no: nothing is reloaded or checked.
	f.tty, f.yes = true, false
	_, errb, code = runLocal("load", id)
	if code != 1 || !strings.Contains(errb, "didn't read its presets again") || fr.reloads.Load() != 0 || len(readChecks(f.e)) != 0 {
		t.Fatalf("said no: %d %q reloads %d", code, errb, fr.reloads.Load())
	}
	f.tty = false
	if _, errb, code := runLocal("load", id, "-y"); code != 0 || fr.reloads.Load() != 1 {
		t.Fatalf("with -y: %d %q reloads %d", code, errb, fr.reloads.Load())
	}
}

// A router started by hand with --models-preset and its own -c holds
// the -c context even when no AFK change is pending: the check stops
// and says so, rather than saving a check at the router's context.
func TestLocalLoadHandRouterOwnCtxWithoutMark(t *testing.T) {
	const id = "ggml-org/Qwen3-0.6B-GGUF:Q8_0"
	fr, url := newFakeRouter(t, id)
	fr.preset.Store(8192)
	fr.nctx.Store(8192)
	in := llamaMissing()
	in.Installed, in.Running, in.URL = true, true, url
	f := setupPull(t, in)
	if _, err := localengine.SetPreset(f.e, id, 40960); err != nil {
		t.Fatal(err)
	}
	localengine.PresetsRead(f.e) // the router read the file: no mark
	_, errb, code := runLocal("load", id, "--ctx", "40960", "-y")
	if code != 1 || !strings.Contains(errb, "holds ctx-size 8192") || !strings.Contains(errb, "--ctx 8192") {
		t.Fatalf("own -c: %d %q", code, errb)
	}
	if fr.loads.Load() != 0 || len(readChecks(f.e)) != 0 {
		t.Errorf("loads %d checks %+v", fr.loads.Load(), readChecks(f.e))
	}
	if _, errb, code := runLocal("load", id, "--ctx", "8192", "-y"); code != 0 {
		t.Fatalf("at its context: %d %q", code, errb)
	}
	if cs := readChecks(f.e); len(cs) != 1 || cs[0].Ctx != 8192 {
		t.Errorf("checks %+v", cs)
	}
}

// With no catalog downloaded, an unknown name says how to get one, as
// it may be a recipe key.
func TestLocalPullNoCatalogSaysSo(t *testing.T) {
	setupPull(t)
	_, errb, code := runLocal("pull", "org/x/recipe.key", "-y")
	if code != 2 || !strings.Contains(errb, "no catalog of recipes here") || !strings.Contains(errb, "afk local sources on registry") || !strings.Contains(errb, "afk local catalog update") {
		t.Errorf("%d %q", code, errb)
	}
}
