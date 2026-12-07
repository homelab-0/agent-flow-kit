package localsearch

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

func header(arch, typ string) []byte { return headerCtx(arch, typ, 0) }

// headerCtx is header with a trained context when ctx > 0.
func headerCtx(arch, typ string, ctx uint32) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	str := func(s string) { binary.Write(&b, le, uint64(len(s))); b.WriteString(s) }
	u32 := func(k string, v uint32) { str(k); binary.Write(&b, le, uint32(4)); binary.Write(&b, le, v) }
	n := uint64(4)
	if typ != "" {
		n++
	}
	if ctx > 0 {
		n++
	}
	b.WriteString("GGUF")
	binary.Write(&b, le, uint32(3))
	binary.Write(&b, le, uint64(0))
	binary.Write(&b, le, n)
	str("general.architecture")
	binary.Write(&b, le, uint32(8))
	str(arch)
	if typ != "" {
		str("general.type")
		binary.Write(&b, le, uint32(8))
		str(typ)
	}
	u32(arch+".block_count", 32)
	u32(arch+".attention.head_count_kv", 8)
	u32(arch+".attention.key_length", 128)
	if ctx > 0 {
		u32(arch+".context_length", ctx)
	}
	return b.Bytes()
}

// The header comes from a model file: an importance matrix is skipped,
// and a file that says it isn't a model passes to the next. Two files of
// one quantization get no pull argument.
func TestRepoPicksAModelHeader(t *testing.T) {
	commit := strings.Repeat("a", 40)
	var read []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/o/m-GGUF/revision/main" || r.URL.Path == "/api/models/o/m-GGUF/revision/dev":
			w.Write([]byte(`{"sha":"` + commit + `"}`))
		case r.URL.Path == "/api/models/o/m-GGUF/tree/"+commit:
			w.Write([]byte(`[{"type":"file","path":"imatrix.gguf","size":1},{"type":"file","path":"m-draft-Q2_K.gguf","size":10},
				{"type":"file","path":"m-Q4_K_M.gguf","size":100},{"type":"file","path":"big/m-Q4_K_M.gguf","size":200},{"type":"file","path":"m-Q8_0.gguf","size":300}]`))
		case strings.HasPrefix(r.URL.Path, "/o/m-GGUF/resolve/"+commit+"/"):
			f := strings.TrimPrefix(r.URL.Path, "/o/m-GGUF/resolve/"+commit+"/")
			read = append(read, f)
			if f == "m-draft-Q2_K.gguf" {
				w.Write(header("llama", "adapter"))
				return
			}
			w.Write(header("llama", ""))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := localstore.HFBase
	localstore.HFBase = srv.URL
	defer func() { localstore.HFBase = old }()
	r, err := Repo(context.Background(), srv.Client(), "o/m-GGUF", "", "", hw.Machine{}, 65536, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.Repo.HeaderFrom != "m-Q4_K_M.gguf" || strings.Join(read, ",") != "m-draft-Q2_K.gguf,m-Q4_K_M.gguf" {
		t.Errorf("header from %s, read %v", r.Repo.HeaderFrom, read)
	}
	pulls := map[string]string{}
	for _, q := range r.Repo.Quants {
		pulls[q.Files[0]] = q.Pull
	}
	if pulls["m-Q4_K_M.gguf"] != "" || pulls["big/m-Q4_K_M.gguf"] != "" || pulls["m-Q8_0.gguf"] != "o/m-GGUF:Q8_0" || len(r.Repo.Notes) == 0 {
		t.Errorf("pulls %v notes %v", pulls, r.Repo.Notes)
	}
	if _, ok := pulls["imatrix.gguf"]; ok {
		t.Error("an importance matrix listed as a model")
	}
	if r.Repo.CheckCtx != 65536 {
		t.Errorf("checked at %d", r.Repo.CheckCtx)
	}
	// The adapter whose header said so isn't listed as a model.
	if _, ok := pulls["m-draft-Q2_K.gguf"]; ok {
		t.Error("an adapter listed as a model")
	}
	// On another revision, no pull names (pull takes the default branch).
	r, err = Repo(context.Background(), srv.Client(), "o/m-GGUF", "dev", "", hw.Machine{}, 65536, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Repo.Quants) == 0 {
		t.Fatal("no quantizations on the dev revision")
	}
	for _, q := range r.Repo.Quants {
		if q.Pull != "" {
			t.Errorf("pull %q on another revision", q.Pull)
		}
	}
}

func TestRepoReadsUnnamedFiles(t *testing.T) {
	commit := strings.Repeat("b", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/o/x/revision/main":
			w.Write([]byte(`{"sha":"` + commit + `"}`))
		case r.URL.Path == "/api/models/o/x/tree/"+commit:
			w.Write([]byte(`[{"type":"file","path":"model-a.gguf","size":10},{"type":"file","path":"model-b.gguf","size":20}]`))
		case strings.HasPrefix(r.URL.Path, "/o/x/resolve/"+commit+"/"):
			w.Write(header("llama", ""))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := localstore.HFBase
	localstore.HFBase = srv.URL
	defer func() { localstore.HFBase = old }()
	r, err := Repo(context.Background(), srv.Client(), "o/x", "", "", hw.Machine{}, 65536, time.Now())
	if err != nil || r.Repo.HeaderFrom != "model-a.gguf" {
		t.Fatalf("%v %+v", err, r.Repo)
	}
}

// A model trained for less than the asked context is checked at its own,
// and the report says why no quantization suits agents.
func TestRepoChecksAtTrainedContext(t *testing.T) {
	commit := strings.Repeat("b", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/o/s/revision/main":
			w.Write([]byte(`{"sha":"` + commit + `"}`))
		case r.URL.Path == "/api/models/o/s/tree/"+commit:
			w.Write([]byte(`[{"type":"file","path":"s-Q4_K_M.gguf","size":100}]`))
		case strings.HasPrefix(r.URL.Path, "/o/s/resolve/"+commit+"/"):
			w.Write(headerCtx("llama", "", 40960))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := localstore.HFBase
	localstore.HFBase = srv.URL
	defer func() { localstore.HFBase = old }()
	r, err := Repo(context.Background(), srv.Client(), "o/s", "", "", hw.Machine{}, 65536, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.Repo.CheckCtx != 40960 || r.Repo.TargetCtx != 65536 || r.Repo.Quants[0].Fit.Ctx != 40960 {
		t.Errorf("check %d target %d fit %d", r.Repo.CheckCtx, r.Repo.TargetCtx, r.Repo.Quants[0].Fit.Ctx)
	}
	if !strings.Contains(strings.Join(r.Repo.Notes, "|"), "no quantization is marked for agents") {
		t.Errorf("notes %v", r.Repo.Notes)
	}
}

// A quantization named only by its folder gets no repo:QUANT pull, which
// llama.cpp couldn't match to the file.
func TestRepoFolderNamedQuantHasNoPull(t *testing.T) {
	commit := strings.Repeat("c", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models/o/f/revision/main":
			w.Write([]byte(`{"sha":"` + commit + `"}`))
		case r.URL.Path == "/api/models/o/f/tree/"+commit:
			w.Write([]byte(`[{"type":"file","path":"Q4_K_M/model.gguf","size":100},{"type":"file","path":"model-Q8_0.gguf","size":200}]`))
		case strings.HasPrefix(r.URL.Path, "/o/f/resolve/"+commit+"/"):
			w.Write(header("llama", ""))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := localstore.HFBase
	localstore.HFBase = srv.URL
	defer func() { localstore.HFBase = old }()
	r, err := Repo(context.Background(), srv.Client(), "o/f", "", "", hw.Machine{}, 65536, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pulls := map[string]string{}
	for _, q := range r.Repo.Quants {
		pulls[q.Files[0]] = q.Pull
	}
	if pulls["Q4_K_M/model.gguf"] != "" || pulls["model-Q8_0.gguf"] != "o/f:Q8_0" {
		t.Errorf("pulls %v", pulls)
	}
	if modelStem("Q4_K_M/Qwen3-8B-Q4_K_M-00001-of-00002.gguf", "Q4_K_M") != modelStem("Qwen3-8B-Q8_0.gguf", "Q8_0") || modelStem("base/model-Q4_K_M.gguf", "Q4_K_M") == modelStem("other/model-Q8_0.gguf", "Q8_0") || modelStem("base-Q4_K_M/model-Q4_K_M.gguf", "Q4_K_M") == modelStem("other-Q8_0/model-Q8_0.gguf", "Q8_0") || modelStem("Qwen3-8B-Q4_K_M/Qwen3-8B-Q4_K_M-00001-of-00002.gguf", "Q4_K_M") != modelStem("Qwen3-8B-Q8_0.gguf", "Q8_0") || modelStem("base-Q4_K_M.gguf", "Q4_K_M") == modelStem("other-Q8_0.gguf", "Q8_0") {
		t.Error("model stems")
	}
}

// withTensor adds one F16 tensor of 4096x4096 to a header with none.
func withTensor(h []byte) []byte {
	le := binary.LittleEndian
	out := append([]byte(nil), h...)
	le.PutUint64(out[8:], 1)
	var b bytes.Buffer
	b.Write(out)
	name := "blk.0.attn_q.weight"
	binary.Write(&b, le, uint64(len(name)))
	b.WriteString(name)
	binary.Write(&b, le, uint32(2))
	binary.Write(&b, le, uint64(4096))
	binary.Write(&b, le, uint64(4096))
	binary.Write(&b, le, uint32(1)) // F16
	binary.Write(&b, le, uint64(0))
	return b.Bytes()
}

// A split named only by its files (no split.count in the header) has no
// parameter count from its first part, and its experts aren't placed.
func TestRepoSplitByNamesDropsParams(t *testing.T) {
	commit := strings.Repeat("d", 40)
	for _, split := range []bool{false, true} {
		tree := `[{"type":"file","path":"m-Q4_K_M.gguf","size":100}]`
		if split {
			tree = `[{"type":"file","path":"m-Q4_K_M-00001-of-00002.gguf","size":100},{"type":"file","path":"m-Q4_K_M-00002-of-00002.gguf","size":100}]`
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/models/o/m/revision/main":
				w.Write([]byte(`{"sha":"` + commit + `"}`))
			case r.URL.Path == "/api/models/o/m/tree/"+commit:
				w.Write([]byte(tree))
			case strings.HasPrefix(r.URL.Path, "/o/m/resolve/"+commit+"/"):
				w.Write(withTensor(header("llama", "")))
			default:
				http.NotFound(w, r)
			}
		}))
		old := localstore.HFBase
		localstore.HFBase = srv.URL
		r, err := Repo(context.Background(), srv.Client(), "o/m", "", "", hw.Machine{}, 65536, time.Now())
		localstore.HFBase = old
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if split && (r.Repo.Shape.Params != 0 || r.Repo.Shape.SplitCount != 2) {
			t.Errorf("split: params %d split %d", r.Repo.Shape.Params, r.Repo.Shape.SplitCount)
		}
		if !split && r.Repo.Shape.Params != 4096*4096 {
			t.Errorf("single: params %d", r.Repo.Shape.Params)
		}
	}
}
