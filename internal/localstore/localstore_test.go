package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const C = "0123456789abcdef0123456789abcdef01234567"

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// fakeHF serves one repo at one revision.
func fakeHF(t *testing.T, files map[string][]byte, bad map[string]bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/org/model/revision/main":
			_ = json.NewEncoder(w).Encode(map[string]string{"sha": "0123456789abcdef0123456789abcdef01234567"})
		case r.URL.Path == "/api/models/org/model/tree/0123456789abcdef0123456789abcdef01234567":
			var es []map[string]any
			for p, b := range files {
				es = append(es, map[string]any{"type": "file", "path": p, "size": len(b), "lfs": map[string]any{"oid": sum(b), "size": len(b)}})
			}
			es = append(es, map[string]any{"type": "directory", "path": "sub"}, map[string]any{"type": "file", "path": "../evil", "size": 1})
			_ = json.NewEncoder(w).Encode(es)
		case strings.HasPrefix(r.URL.Path, "/org/model/resolve/0123456789abcdef0123456789abcdef01234567/"):
			p := strings.TrimPrefix(r.URL.Path, "/org/model/resolve/0123456789abcdef0123456789abcdef01234567/")
			b, ok := files[p]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if bad[p] {
				b = append([]byte("X"), b[1:]...)
			}
			if rg := r.Header.Get("Range"); rg != "" {
				from, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
				if from >= len(b) {
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(b)-1, len(b)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(b[from:])
				return
			}
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := HFBase
	HFBase = srv.URL
	t.Cleanup(func() { HFBase = old })
	return srv
}

func TestTreeAndDownloadResume(t *testing.T) {
	weights := []byte(strings.Repeat("w", 5000))
	fakeHF(t, map[string][]byte{"model.gguf": weights, "sub/mmproj.gguf": []byte("mm")}, nil)
	tree, err := Tree(context.Background(), http.DefaultClient, "org/model", "0123456789abcdef0123456789abcdef01234567", "")
	if err != nil || len(tree) != 2 {
		t.Fatalf("tree %v %v", tree, err)
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "model.gguf")
	// An earlier try left the first 1200 bytes.
	if err := os.WriteFile(dest+".part", weights[:1200], 0o644); err != nil {
		t.Fatal(err)
	}
	var f HFFile
	for _, x := range tree {
		if x.Path == "model.gguf" {
			f = x
		}
	}
	var last int64
	if err := Download(context.Background(), http.DefaultClient, "org/model", "0123456789abcdef0123456789abcdef01234567", "", f, dest, func(_ string, done, _ int64) { last = done }); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dest)
	if string(got) != string(weights) || last != 5000 {
		t.Errorf("got %d bytes, progress %d", len(got), last)
	}
	if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
		t.Error("the part outlived the download")
	}
}

func TestDownloadHashMismatch(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("real bytes")}, map[string]bool{"model.gguf": true})
	tree, _ := Tree(context.Background(), http.DefaultClient, "org/model", "0123456789abcdef0123456789abcdef01234567", "")
	dest := filepath.Join(t.TempDir(), "model.gguf")
	err := Download(context.Background(), http.DefaultClient, "org/model", "0123456789abcdef0123456789abcdef01234567", "", tree[0], dest, nil)
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Error("a file with the wrong bytes was kept")
	}
}

func TestRefusesBadNames(t *testing.T) {
	for _, repo := range []string{"../x", "a/b/c", "a", "a/..", "a/b c"} {
		if _, err := Tree(context.Background(), http.DefaultClient, repo, "main", ""); err == nil {
			t.Errorf("%q accepted", repo)
		}
	}
	if _, err := ParseWeights(json.RawMessage(`[{"repo":"a/b","revision":"r","files":["../../etc/passwd"]}]`)); err == nil {
		t.Error("a file outside the repo accepted")
	}
}

func TestParseWeights(t *testing.T) {
	cases := map[string]int{
		`[{"repo":"a/b","revision":"r1","files":["x.gguf","y.gguf"],"at":"models","layout":"dir"}]`: 2,
		`[{"repo":"a/b","revision":"r1","files":"x.gguf, y.gguf","layout":"dir"}]`:                  2,
		`{"repo":"a/b","revision":"r1","at":"/models/x"}`:                                           0,
		`[{"repo":"a/b","revision":"r1","layout":"hub"}]`:                                           0,
	}
	for raw, n := range cases {
		ws, err := ParseWeights(json.RawMessage(raw))
		if err != nil || len(ws) != 1 || len(ws[0].Files) != n || ws[0].Repo != "a/b" {
			t.Errorf("%s: %+v %v", raw, ws, err)
		}
	}
	if ws, err := ParseWeights(nil); err != nil || ws != nil {
		t.Errorf("none: %v %v", ws, err)
	}
}

func TestStorePullListRemove(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights"), "README.md": []byte("readme")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "local-models.json")}
	set := WeightSet{Repo: "org/model", Revision: "main", Files: []string{"model.gguf"}}
	p, err := s.PlanPull(context.Background(), http.DefaultClient, set, "")
	if err != nil || len(p.Files) != 1 || p.Need() != 7 {
		t.Fatalf("plan %+v %v", p, err)
	}
	e, err := s.Pull(context.Background(), http.DefaultClient, p, "", "recipe-1", time.Now(), nil)
	if err != nil || e.Bytes != 7 || len(e.For) != 1 {
		t.Fatalf("pull %+v %v", e, err)
	}
	if p, _ = s.PlanPull(context.Background(), http.DefaultClient, set, ""); p.Need() != 0 {
		t.Errorf("a pulled file still needs %d bytes", p.Need())
	}
	// The whole repo, for another recipe: the entry grows.
	p, _ = s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: "0123456789abcdef0123456789abcdef01234567"}, "")
	if e, err = s.Pull(context.Background(), http.DefaultClient, p, "", "recipe-2", time.Now(), nil); err != nil || len(e.Files) != 2 || len(e.For) != 2 {
		t.Fatalf("second pull %+v %v", e, err)
	}
	if !slices.Equal(e.Complete, []string{"recipe-2"}) {
		t.Fatalf("finished pulls %v", e.Complete)
	}
	es, _ := s.List()
	if len(es) != 1 {
		t.Fatalf("list %+v", es)
	}
	// The hub layout: the snapshot links to a blob named by its sha256.
	link := filepath.Join(s.SnapshotDir("org/model", "0123456789abcdef0123456789abcdef01234567"), "model.gguf")
	if b, err := os.ReadFile(link); err != nil || string(b) != "weights" {
		t.Fatalf("snapshot file: %q %v", b, err)
	}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	if _, err := os.Stat(blob); err != nil {
		t.Fatal(err)
	}
	// Another tool's snapshot of the same repo shares the blob.
	other := filepath.Join(s.Dir, "models--org--model", "snapshots", "zzz999")
	_ = os.MkdirAll(other, 0o755)
	if err := os.Symlink(filepath.Join("..", "..", "blobs", sum([]byte("weights"))), filepath.Join(other, "model.gguf")); err != nil {
		t.Skip(err)
	}
	// recipe-1 still needs it after recipe-2 lets go.
	if _, kept, gone, err := s.Remove("org/model", "", "recipe-2"); err != nil || !kept || !gone {
		t.Fatalf("remove for recipe-2: kept %v gone %v %v", kept, gone, err)
	}
	if es, _ := s.List(); len(es) != 1 || slices.Contains(es[0].Complete, "recipe-2") {
		t.Fatalf("recipe-2 still listed as pulled: %+v", es)
	}
	if _, err := os.Stat(link); err != nil {
		t.Fatal("removed weights another recipe uses")
	}
	// A file another tool put in the snapshot stays.
	theirs := filepath.Join(s.SnapshotDir("org/model", C), "theirs.json")
	_ = os.WriteFile(theirs, []byte("{}"), 0o644)
	if _, kept, _, err := s.Remove("org/model", "main", "recipe-1"); err != nil || kept {
		t.Fatal(err)
	}
	if es, _ = s.List(); len(es) != 0 {
		t.Errorf("after remove %+v", es)
	}
	if _, err := os.Stat(link); !os.IsNotExist(err) {
		t.Error("AFK's link outlived the remove")
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Error("removed a file AFK didn't put there")
	}
	if _, err := os.Stat(blob); err != nil {
		t.Error("a blob another snapshot uses was removed")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("readme")))); !os.IsNotExist(err) {
		t.Error("a blob nothing uses outlived the remove")
	}
	if _, _, gone, _ := s.Remove("org/model", "", ""); gone {
		t.Error("removed a repo AFK has no record of")
	}
}

func TestTreeRefusesBadHashes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"type":"file","path":"model.gguf","size":3,"lfs":{"oid":"../../../victim","size":3}}]`))
	}))
	t.Cleanup(srv.Close)
	old := HFBase
	HFBase = srv.URL
	t.Cleanup(func() { HFBase = old })
	if _, err := Tree(context.Background(), http.DefaultClient, "org/model", C, ""); err == nil {
		t.Fatal("took a sha256 that is a path")
	}
}

func TestTreeSaysGatedForMaskedHashes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"type":"file","path":"model.gguf","size":3,"lfs":{"oid":"` + strings.Repeat("*", 64) + `","size":3}}]`))
	}))
	t.Cleanup(srv.Close)
	old := HFBase
	HFBase = srv.URL
	t.Cleanup(func() { HFBase = old })
	_, err := Tree(context.Background(), http.DefaultClient, "org/model", C, "")
	if err == nil || !strings.Contains(err.Error(), "gated") || strings.Contains(err.Error(), "****") {
		t.Fatalf("err = %v", err)
	}
}

func TestOllama(t *testing.T) {
	loaded := false
	var gotCtx float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		switch r.URL.Path {
		case "/api/pull":
			if body["model"] == "nope" {
				fmt.Fprintln(w, `{"error":"pull model manifest: file does not exist"}`)
				return
			}
			fmt.Fprintln(w, `{"status":"pulling manifest"}`)
			fmt.Fprintln(w, `{"status":"pulling abc","digest":"sha256:abcdef0123456789abcdef","total":100,"completed":50}`)
			fmt.Fprintln(w, `{"status":"success"}`)
		case "/api/generate":
			if o, ok := body["options"].(map[string]any); ok {
				gotCtx, _ = o["num_ctx"].(float64)
			}
			loaded = true
			fmt.Fprintln(w, `{"model":"qwen3:0.6b","response":"","done":true,"done_reason":"load"}`)
		case "/api/ps":
			if !loaded {
				fmt.Fprintln(w, `{"models":[]}`)
				return
			}
			fmt.Fprintln(w, `{"models":[{"name":"qwen3:0.6b","model":"qwen3:0.6b","size":1000,"size_vram":1000,"context_length":65536}]}`)
		case "/api/delete":
			if body["model"] != "qwen3:0.6b" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintln(w, `{"error":"model 'x' not found"}`)
			}
		}
	}))
	defer srv.Close()
	o := Ollama{Base: srv.URL}
	var seen int64
	if err := o.Pull(context.Background(), "qwen3:0.6b", func(_ string, done, _ int64) { seen = done }); err != nil || seen != 50 {
		t.Fatalf("pull %v %d", err, seen)
	}
	if err := o.Pull(context.Background(), "nope", nil); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("bad pull: %v", err)
	}
	l, err := o.Load(context.Background(), "qwen3:0.6b", 65536, "2m")
	if err != nil || l.SizeVRAM != 1000 || l.Context != 65536 || gotCtx != 65536 {
		t.Fatalf("load %+v %v ctx %v", l, err, gotCtx)
	}
	if err := o.Delete(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("delete: %v", err)
	}
}

func TestHubDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cases are Unix paths")
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, "/h/.cache/huggingface/hub"},
		{map[string]string{"XDG_CACHE_HOME": "/x"}, "/x/huggingface/hub"},
		{map[string]string{"HF_HOME": "/hf", "XDG_CACHE_HOME": "/x"}, "/hf/hub"},
		{map[string]string{"HF_HUB_CACHE": "/hub", "HF_HOME": "/hf"}, "/hub"},
		{map[string]string{"LLAMA_CACHE": "/ll", "HF_HUB_CACHE": "/hub"}, "/ll"},
		{map[string]string{"HF_HOME": "relative"}, "/h/.cache/huggingface/hub"},
	}
	for _, c := range cases {
		if got := HubDir("/h", env(c.env)); filepath.ToSlash(got) != c.want {
			t.Errorf("%v: %s", c.env, got)
		}
	}
}

// fakeRouter is `llama serve` in router mode: /models, the event
// stream, download, load, unload, delete.
func fakeRouter(t *testing.T, loadFails bool) *httptest.Server {
	t.Helper()
	status := map[string]string{"org/cached:Q4_K_M": "unloaded"}
	// Broadcast like the router. A shared queue lets an earlier
	// handler steal a later watch's event while cancellation propagates.
	var mu sync.Mutex
	streams := make(map[chan string]bool)
	publish := func(event string) {
		for stream := range streams {
			select {
			case stream <- event:
			default:
				t.Error("fake router stream overflow")
			}
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/sse" {
			events := make(chan string, 16)
			mu.Lock()
			streams[events] = true
			mu.Unlock()
			defer func() {
				mu.Lock()
				delete(streams, events)
				mu.Unlock()
			}()

			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			for {
				select {
				case ev := <-events:
					fmt.Fprintf(w, "data: %s\n\n", ev)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
		mu.Lock()
		defer mu.Unlock()
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		id := body["model"]
		switch {
		case r.URL.Path == "/models" && r.Method == http.MethodGet:
			var data []map[string]any
			for k, v := range status {
				data = append(data, map[string]any{"id": k, "status": map[string]any{"value": v}, "source": "cache", "can_remove": true, "context_length": 40960})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case r.URL.Path == "/models" && r.Method == http.MethodPost:
			if !strings.Contains(id, "/") {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"invalid HF repo format, expected <user>/<model>[:quant]"}}`)
				return
			}
			status[id] = "downloading"
			fmt.Fprint(w, `{"success":true}`)
			publish(fmt.Sprintf(`{"model":%q,"event":"download_progress","data":{"progress":{"https://huggingface.co/x/resolve/sha/m.gguf":{"done":50,"total":100}}}}`, id))
			status[id] = "unloaded"
			if strings.Contains(id, "broken") {
				status[id] = "failed"
			}
			publish(fmt.Sprintf(`{"model":%q,"event":"download_finished"}`, id))
		case r.URL.Path == "/models/load":
			if _, ok := status[id]; !ok {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"message":"File Not Found","type":"not_found_error","code":404}}`)
				return
			}
			fmt.Fprint(w, `{"success":true}`)
			publish(`{"model":"other","event":"status_change","data":{"status":"loaded"}}`)
			publish(fmt.Sprintf(`{"model":%q,"event":"status_change","data":{"status":"loading"}}`, id))
			if loadFails {
				publish(fmt.Sprintf(`{"model":%q,"event":"status_change","data":{"status":"unloaded","exit_code":1}}`, id))
				return
			}
			status[id] = "loaded"
			publish(fmt.Sprintf(`{"model":%q,"event":"status_change","data":{"status":"loaded","memory":{"n_ctx":40960,"devices":[{"kind":"device","name":"CUDA0","model":633495552,"context":4697620480,"compute":69875840,"total":33686683648,"free":24826413056}]}}}`, id))
		case r.URL.Path == "/models/unload":
			if status[id] != "loaded" {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"model is not running"}`)
				return
			}
			status[id] = "unloaded"
			fmt.Fprint(w, `{"success":true}`)
		case r.URL.Path == "/models" && r.Method == http.MethodDelete:
			delete(status, r.URL.Query().Get("model"))
			fmt.Fprint(w, `{"success":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLlamaRouter(t *testing.T) {
	srv := fakeRouter(t, false)
	l := LlamaRouter{Base: srv.URL}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Keep an older stream open, as can happen until the server sees
	// the previous client's cancellation. Each watch gets every event.
	older, closer, err := l.watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	var seen int64
	if err := l.Pull(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0", func(_ string, done, _ int64) { seen = done }); err != nil || seen != 50 {
		t.Fatalf("pull %v %d", err, seen)
	}
	if ev, ok := nextEvent(older); !ok || ev.Event != "download_progress" {
		t.Fatalf("older watch lost progress: %+v", ev)
	}
	if err := l.Pull(ctx, "nonsense", nil); err == nil || !strings.Contains(err.Error(), "invalid HF repo format") {
		t.Errorf("bad pull: %v", err)
	}
	info, err := l.Load(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0")
	if err != nil || info.Ctx != 40960 || len(info.Devices) != 1 || info.Devices[0].Name != "CUDA0" {
		t.Fatalf("load %+v %v", info, err)
	}
	if err := l.Unload(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0"); err != nil {
		t.Fatal(err)
	}
	if err := l.Unload(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("second unload: %v", err)
	}
	if _, err := l.Load(ctx, "nope/x"); err == nil || !strings.Contains(err.Error(), "File Not Found") {
		t.Errorf("unknown load: %v", err)
	}
	if err := l.Delete(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := l.Find(ctx, "ggml-org/Qwen3-0.6B-GGUF:Q8_0"); ok {
		t.Error("deleted model still listed")
	}
}

func TestLlamaRouterFailedDownload(t *testing.T) {
	l := LlamaRouter{Base: fakeRouter(t, false).URL}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := l.Pull(ctx, "org/broken:Q4_K_M", nil); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("a failed download passed: %v", err)
	}
}

func TestLlamaRouterLoadFails(t *testing.T) {
	l := LlamaRouter{Base: fakeRouter(t, true).URL}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := l.Load(ctx, "org/cached:Q4_K_M"); err == nil || !strings.Contains(err.Error(), "exit 1") {
		t.Errorf("failed load: %v", err)
	}
}

func TestTreePages(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			w.Header().Set("Link", "<"+srv.URL+r.URL.Path+"?recursive=true&cursor=2>; rel=\"next\"")
			_, _ = w.Write([]byte(`[{"type":"file","path":"a.json","size":1}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"type":"file","path":"b.json","size":1}]`))
	}))
	t.Cleanup(srv.Close)
	old := HFBase
	HFBase = srv.URL
	t.Cleanup(func() { HFBase = old })
	tree, err := Tree(context.Background(), http.DefaultClient, "org/model", C, "")
	if err != nil || len(tree) != 2 {
		t.Fatalf("%+v %v", tree, err)
	}
	if _, ok := nextLink(`<https://evil.example/x>; rel="next"`, srv.URL); ok {
		t.Error("followed a next page on another host")
	}
}

func TestPullReplacesCorruptBlob(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	_ = os.MkdirAll(filepath.Dir(blob), 0o755)
	_ = os.WriteFile(blob, []byte("WEIGHTS"), 0o644) // right size, wrong bytes
	p, err := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(blob); string(b) != "weights" {
		t.Errorf("blob %q", b)
	}
}

// A blob that changes between the plan and the pull is hashed again,
// so the snapshot never points at bytes nobody checked.
func TestPullRechecksBlobChangedAfterPlan(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	_ = os.MkdirAll(filepath.Dir(blob), 0o755)
	_ = os.WriteFile(blob, []byte("weights"), 0o644)
	p, err := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if err != nil || p.Need() != 0 {
		t.Fatalf("plan %+v %v", p, err)
	}
	_ = os.WriteFile(blob, []byte("WEIGHTS"), 0o644) // same size, other bytes
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(blob, later, later)
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(blob); string(b) != "weights" {
		t.Errorf("blob %q", b)
	}
}

// A blob swapped for another file with the same size and time is
// hashed again too.
func TestPullRechecksBlobReplacedWithSameTime(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	_ = os.MkdirAll(filepath.Dir(blob), 0o755)
	_ = os.WriteFile(blob, []byte("weights"), 0o644)
	st, _ := os.Stat(blob)
	p, err := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if err != nil || p.Need() != 0 {
		t.Fatalf("plan %+v %v", p, err)
	}
	other := blob + ".swap"
	_ = os.WriteFile(other, []byte("WEIGHTS"), 0o644)
	_ = os.Chtimes(other, st.ModTime(), st.ModTime())
	if err := os.Rename(other, blob); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(blob); string(b) != "weights" {
		t.Errorf("blob %q", b)
	}
}

func TestInterruptedPullStillOwnsItsFiles(t *testing.T) {
	files := map[string][]byte{"a.gguf": []byte("aaaa"), "b.gguf": []byte("bbbb")}
	srv := fakeHF(t, files, map[string]bool{"b.gguf": true}) // b fails its hash
	_ = srv
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	p, _ := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C, Files: []string{"a.gguf", "b.gguf"}}, "")
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err == nil {
		t.Fatal("a bad hash passed")
	}
	// What the stopped download left half-done goes too.
	part := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("bbbb"))+".part")
	_ = os.WriteFile(part, []byte("bb"), 0o644)
	if _, _, gone, err := s.Remove("org/model", C, "r"); err != nil || !gone {
		t.Fatalf("rm after a stopped pull: gone %v %v", gone, err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Error("a half-done download outlived rm")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("aaaa")))); !os.IsNotExist(err) {
		t.Error("a blob the stopped pull downloaded outlived rm")
	}
}

func TestSameRevisionInAnotherCacheRefused(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	a := Store{Dir: filepath.Join(root, "a"), Index: idx}
	b := Store{Dir: filepath.Join(root, "b"), Index: idx}
	ws := WeightSet{Repo: "org/model", Revision: C}
	p, _ := a.PlanPull(context.Background(), http.DefaultClient, ws, "")
	if _, err := a.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	p, _ = b.PlanPull(context.Background(), http.DefaultClient, ws, "")
	if _, err := b.Pull(context.Background(), http.DefaultClient, p, "", "r2", time.Now(), nil); err == nil {
		t.Fatal("pulled the same revision into a second cache")
	}
	if _, err := os.Stat(filepath.Join(b.Dir, "models--org--model")); !os.IsNotExist(err) {
		t.Error("the refused pull left folders in the second cache")
	}
	es, _ := a.List()
	if len(es) != 1 || !sameDir(es[0].Dir, a.SnapshotDir("org/model", C)) {
		t.Fatalf("record moved: %+v", es)
	}
	// rm from the second cache leaves the first one's files.
	if _, _, _, err := b.Remove("org/model", C, "r"); err == nil {
		t.Error("rm through another cache went ahead")
	}
	if _, err := os.Stat(filepath.Join(a.SnapshotDir("org/model", C), "model.gguf")); err != nil {
		t.Errorf("first cache lost its file: %v", err)
	}
}

func TestSnapshotFileWithOtherContentsRefused(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	snap := filepath.Join(s.SnapshotDir("org/model", C), "model.gguf")
	_ = os.MkdirAll(filepath.Dir(snap), 0o755)
	_ = os.WriteFile(snap, []byte("WEIGHTS"), 0o644) // same size, other bytes
	p, _ := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err == nil {
		t.Fatal("kept a snapshot file whose bytes don't match")
	}
	if b, _ := os.ReadFile(snap); string(b) != "WEIGHTS" {
		t.Errorf("AFK overwrote someone's file: %q", b)
	}
	// The right bytes copied in by hand are taken as they are.
	_ = os.WriteFile(snap, []byte("weights"), 0o644)
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestPlanCountsUnlinkedFiles(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	_ = os.MkdirAll(filepath.Dir(blob), 0o755)
	_ = os.WriteFile(blob, []byte("weights"), 0o644)
	p, err := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Need() != 0 || p.Unlinked != 7 {
		t.Fatalf("need %d unlinked %d, want 0 and 7", p.Need(), p.Unlinked)
	}
}

func TestIndexLockHeldThroughLongUpdate(t *testing.T) {
	oldStale, oldTouch := indexStale, indexTouch
	indexStale, indexTouch = 2*time.Second, 100*time.Millisecond
	defer func() { indexStale, indexTouch = oldStale, oldTouch }()
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	var firstDone, secondIn time.Time
	started := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		errs <- s.update(func(es []Entry) ([]Entry, error) {
			close(started)
			time.Sleep(3 * time.Second) // longer than the stale age
			firstDone = time.Now()
			return append(es, Entry{Repo: "org/a", Revision: C}), nil
		})
	}()
	<-started
	go func() {
		errs <- s.update(func(es []Entry) ([]Entry, error) {
			secondIn = time.Now()
			return append(es, Entry{Repo: "org/b", Revision: C}), nil
		})
	}()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if secondIn.Before(firstDone) {
		t.Fatal("a second update got the index lock while the first still held it")
	}
	if es, _ := s.List(); len(es) != 2 {
		t.Fatalf("an update was lost: %+v", es)
	}
}

func TestSameCacheThroughALink(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	a := Store{Dir: filepath.Join(root, "a"), Index: idx}
	if err := os.Symlink(a.Dir, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	b := Store{Dir: filepath.Join(root, "link"), Index: idx}
	ws := WeightSet{Repo: "org/model", Revision: C}
	p, _ := a.PlanPull(context.Background(), http.DefaultClient, ws, "")
	if _, err := a.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	p, _ = b.PlanPull(context.Background(), http.DefaultClient, ws, "")
	if _, err := b.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatalf("the same cache through a link was refused: %v", err)
	}
	if _, _, gone, err := b.Remove("org/model", C, "r"); err != nil || !gone {
		t.Fatalf("rm through the link: %v %v", gone, err)
	}
}

func TestConcurrentPullsIntoTwoCaches(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	stores := []Store{{Dir: filepath.Join(root, "a"), Index: idx}, {Dir: filepath.Join(root, "b"), Index: idx}}
	ws := WeightSet{Repo: "org/model", Revision: C}
	var plans []Plan
	for _, s := range stores {
		p, err := s.PlanPull(context.Background(), http.DefaultClient, ws, "")
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, p)
	}
	// Both pulls pass the first check before either goes on.
	var arrived sync.WaitGroup
	arrived.Add(2)
	afterFirstCheck = func() { arrived.Done(); arrived.Wait() }
	defer func() { afterFirstCheck = nil }()
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range stores {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = stores[i].Pull(context.Background(), http.DefaultClient, plans[i], "", "r", time.Now(), nil)
		}(i)
	}
	wg.Wait()
	won := -1
	for i, err := range errs {
		if err == nil {
			if won >= 0 {
				t.Fatal("both caches got the same revision")
			}
			won = i
		}
	}
	if won < 0 {
		t.Fatalf("neither pull went through: %v", errs)
	}
	if err := errs[1-won]; !strings.Contains(err.Error(), "another cache than this one") {
		t.Fatalf("the losing pull failed for another reason: %v", err)
	}
	lost := stores[1-won]
	if _, err := os.Stat(filepath.Join(lost.Dir, "models--org--model")); !os.IsNotExist(err) {
		t.Error("the refused pull left files in its cache, outside AFK's record")
	}
	if es, _ := stores[won].List(); len(es) != 1 || !sameDir(es[0].Dir, stores[won].SnapshotDir("org/model", C)) {
		t.Errorf("record %+v", es)
	}
}

func TestPulledThroughALinkStaysRemovable(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	real := Store{Dir: filepath.Join(root, "real"), Index: idx}
	_ = os.MkdirAll(real.Dir, 0o755)
	link := filepath.Join(root, "link")
	if err := os.Symlink(real.Dir, link); err != nil {
		t.Skip(err)
	}
	via := Store{Dir: link, Index: idx}
	p, _ := via.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if _, err := via.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(link)
	es, _ := real.List()
	if len(es) != 1 || !real.Owns(es[0]) {
		t.Fatalf("the real cache doesn't own what was pulled through the link: %+v", es)
	}
	if _, _, gone, err := real.Remove("org/model", C, "r"); err != nil || !gone {
		t.Fatalf("rm from the real cache: %v %v", gone, err)
	}
}

func TestBusyPullIntoAnotherCacheSaysWhy(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	old := pullWait
	pullWait = 100 * time.Millisecond
	defer func() { pullWait = old }()
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	a := Store{Dir: filepath.Join(root, "a"), Index: idx}
	b := Store{Dir: filepath.Join(root, "b"), Index: idx}
	ws := WeightSet{Repo: "org/model", Revision: C}
	pa, _ := a.PlanPull(context.Background(), http.DefaultClient, ws, "")
	pb, _ := b.PlanPull(context.Background(), http.DefaultClient, ws, "")
	// A long pull into a holds the lock and has recorded its first file
	// by the time b gives up waiting.
	var held repoLock
	afterFirstCheck = func() {
		var err error
		held, err = lockFresh(filepath.Join(root, "state", "pull-locks", "org--model.lock"), "org/model")
		if err != nil {
			t.Error(err)
		}
		if _, err := a.record(pa, "r", time.Now(), recordIn{Files: pa.Files}); err != nil {
			t.Error(err)
		}
	}
	defer func() { afterFirstCheck = nil }()
	_, err := b.Pull(context.Background(), http.DefaultClient, pb, "", "r", time.Now(), nil)
	held.release()
	if err == nil || !strings.Contains(err.Error(), "another cache than this one") {
		t.Fatalf("got %v", err)
	}
}

func TestLlamaRouterQuietStreamEnds(t *testing.T) {
	old := RouterIdle
	RouterIdle = 200 * time.Millisecond
	defer func() { RouterIdle = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/sse" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			// Open, and silent about this model: another model's
			// download goes on, which mustn't keep this pull waiting.
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-tick.C:
					fmt.Fprint(w, `data: {"model":"org/other:Q8","event":"download_progress","data":{"progress":{"u/o.gguf":{"done":1,"total":9}}}}`+"\n\n")
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // runs before srv.Close, so a failing test doesn't hang
	l := LlamaRouter{Base: srv.URL, Client: http.DefaultClient}
	done := make(chan error, 1)
	go func() { done <- l.Pull(ctx, "org/m:Q4", nil) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "sent no word") {
			t.Fatalf("got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a silent stream held the pull")
	}
}

func TestStoppedFirstFileIsRemovable(t *testing.T) {
	files := map[string][]byte{"a.gguf": []byte("aaaa")}
	fakeHF(t, files, map[string]bool{"a.gguf": true}) // the only file fails
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	p, _ := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err == nil {
		t.Fatal("a bad hash passed")
	}
	part := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("aaaa"))+".part")
	_ = os.WriteFile(part, []byte("aa"), 0o644) // as a stopped download leaves it
	es, _ := s.List()
	if len(es) != 1 || len(es[0].Pending) != 1 || !contains(es[0].For, "r") {
		t.Fatalf("the started download isn't recorded: %+v", es)
	}
	if _, _, gone, err := s.Remove("org/model", C, "r"); err != nil || !gone {
		t.Fatalf("rm: %v %v", gone, err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Error("the part file outlived rm")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "models--org--model", "blobs")); !os.IsNotExist(err) {
		t.Error("an empty blobs folder was left")
	}
}

func TestRemoveKeepsAnotherRevisionsPart(t *testing.T) {
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	const C2 = "1123456789abcdef0123456789abcdef01234567"
	fa := HFFile{Path: "a.gguf", Size: 4, SHA256: sum([]byte("aaaa"))}
	fb := HFFile{Path: "b.gguf", Size: 4, SHA256: sum([]byte("bbbb"))}
	pa := Plan{Set: WeightSet{Repo: "org/model", Revision: C}, Commit: C, Dir: s.SnapshotDir("org/model", C)}
	pb := Plan{Set: WeightSet{Repo: "org/model", Revision: C2}, Commit: C2, Dir: s.SnapshotDir("org/model", C2)}
	_, _ = s.record(pa, "r1", time.Now(), recordIn{Pending: &fa})
	_, _ = s.record(pb, "r2", time.Now(), recordIn{Pending: &fb})
	blobs := filepath.Join(s.Dir, "models--org--model", "blobs")
	_ = os.MkdirAll(blobs, 0o755)
	_ = os.WriteFile(filepath.Join(blobs, fa.SHA256+".part"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(blobs, fb.SHA256+".part"), []byte("b"), 0o644)
	if _, _, _, err := s.Remove("org/model", C, "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(blobs, fa.SHA256+".part")); !os.IsNotExist(err) {
		t.Error("the removed revision's part stayed")
	}
	if _, err := os.Stat(filepath.Join(blobs, fb.SHA256+".part")); err != nil {
		t.Error("another revision's part was deleted")
	}
}

func TestRemoveThroughAnotherCacheChangesNothing(t *testing.T) {
	root := t.TempDir()
	idx := filepath.Join(root, "state", "pulled.json")
	a := Store{Dir: filepath.Join(root, "a"), Index: idx}
	b := Store{Dir: filepath.Join(root, "b"), Index: idx}
	f := HFFile{Path: "a.gguf", Size: 4, SHA256: sum([]byte("aaaa"))}
	p := Plan{Set: WeightSet{Repo: "org/model", Revision: C}, Commit: C, Dir: a.SnapshotDir("org/model", C)}
	_, _ = a.record(p, "r1", time.Now(), recordIn{Files: []HFFile{f}})
	_, _ = a.record(p, "r2", time.Now(), recordIn{Files: []HFFile{f}})
	if _, _, _, err := b.Remove("org/model", C, "r1"); err == nil {
		t.Fatal("rm through another cache went ahead")
	}
	if es, _ := a.List(); len(es) != 1 || len(es[0].For) != 2 {
		t.Fatalf("the refused rm changed the record: %+v", es)
	}
}

func TestPlanCountsCorruptBlobAsDownload(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	blob := filepath.Join(s.Dir, "models--org--model", "blobs", sum([]byte("weights")))
	_ = os.MkdirAll(filepath.Dir(blob), 0o755)
	_ = os.WriteFile(blob, []byte("WEIGHTS"), 0o644)
	p, _ := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if p.Need() != 7 {
		t.Fatalf("a corrupt blob counted as here: need %d", p.Need())
	}
	_ = os.WriteFile(blob, []byte("weights"), 0o644)
	p, _ = s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if p.Need() != 0 {
		t.Fatalf("a right blob counted as missing: need %d", p.Need())
	}
}

func TestBlobOwnedEvenWhenLinkingFails(t *testing.T) {
	fakeHF(t, map[string][]byte{"model.gguf": []byte("weights")}, nil)
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "hub"), Index: filepath.Join(root, "state", "pulled.json")}
	snap := filepath.Join(s.SnapshotDir("org/model", C), "model.gguf")
	_ = os.MkdirAll(filepath.Dir(snap), 0o755)
	_ = os.WriteFile(snap, []byte("WEIGHTS"), 0o644)
	p, _ := s.PlanPull(context.Background(), http.DefaultClient, WeightSet{Repo: "org/model", Revision: C}, "")
	if _, err := s.Pull(context.Background(), http.DefaultClient, p, "", "r", time.Now(), nil); err == nil {
		t.Fatal("a conflicting snapshot file passed")
	}
	es, _ := s.List()
	if len(es) != 1 || !contains(es[0].Blobs, sum([]byte("weights"))) {
		t.Fatalf("the downloaded blob isn't AFK's: %+v", es)
	}
}

func TestRouterShowsHeldPreset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"o/a:Q4","status":{"value":"unloaded","args":[],"preset":"[o/a:Q4]\nhf-repo = o/a:Q4\nctx-size = 40960\nload-on-startup = false\n\n"},"source":"preset"},{"id":"o/b:Q4","status":{"value":"unloaded"},"source":"cache"},{"id":"o/c:Q4","status":{"value":"unloaded","preset":"[o/c:Q4]\nhf-repo = o/c:Q4\n"},"source":"preset"}]}`))
	}))
	t.Cleanup(srv.Close)
	ms, err := LlamaRouter{Base: srv.URL}.Models(context.Background())
	if err != nil || len(ms) != 3 {
		t.Fatal(ms, err)
	}
	if !ms[0].HasPreset || ms[0].PresetCtx != 40960 || ms[1].HasPreset || !ms[2].HasPreset || ms[2].PresetCtx != 0 {
		t.Errorf("%+v", ms)
	}
}

// A killed llama-server leaves its chunked event stream cut short; the
// load should say llama.cpp stopped, not print a raw EOF.
func TestLlamaRouterDiesMidLoad(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/sse" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `data: {"model":"org/m:Q4","event":"status_change","data":{"status":"loading"}}`+"\n\n")
			w.(http.Flusher).Flush()
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close() // no closing 0-chunk
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	l := LlamaRouter{Base: srv.URL, Client: http.DefaultClient}
	_, err := l.Load(context.Background(), "org/m:Q4")
	if err == nil || !strings.Contains(err.Error(), "stopped or restarted") {
		t.Fatalf("got %v", err)
	}
}
