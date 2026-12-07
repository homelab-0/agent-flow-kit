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

func header(arch, typ string) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	str := func(s string) { binary.Write(&b, le, uint64(len(s))); b.WriteString(s) }
	u32 := func(k string, v uint32) { str(k); binary.Write(&b, le, uint32(4)); binary.Write(&b, le, v) }
	n := uint64(4)
	if typ != "" {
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
