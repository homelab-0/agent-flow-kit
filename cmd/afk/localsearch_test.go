package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
	"github.com/homelab-0/agent-flow-kit/internal/localstore"
)

// qwenHeader is a GGUF header shaped like Qwen3 8B.
func qwenHeader() []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	str := func(s string) { binary.Write(&b, le, uint64(len(s))); b.WriteString(s) }
	u32 := func(k string, v uint32) { str(k); binary.Write(&b, le, uint32(4)); binary.Write(&b, le, v) }
	b.WriteString("GGUF")
	binary.Write(&b, le, uint32(3))
	binary.Write(&b, le, uint64(0))
	binary.Write(&b, le, uint64(8))
	str("general.architecture")
	binary.Write(&b, le, uint32(8))
	str("qwen3")
	str("tokenizer.chat_template")
	binary.Write(&b, le, uint32(8))
	str("{% for tool in tools %}{% endfor %}")
	u32("qwen3.block_count", 36)
	u32("qwen3.context_length", 131072)
	u32("qwen3.attention.head_count", 32)
	u32("qwen3.attention.head_count_kv", 8)
	u32("qwen3.attention.key_length", 128)
	u32("qwen3.attention.value_length", 128)
	return b.Bytes()
}

func fakeSearchHF(t *testing.T) {
	commit := strings.Repeat("c", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			w.Write([]byte(`[{"id":"Qwen/Qwen3-8B-GGUF","downloads":123456,"likes":42,"lastModified":"2026-11-01T00:00:00Z"},{"id":"meta/gated-GGUF","downloads":7,"gated":"manual"}]`))
		case "/api/models/Qwen/Qwen3-8B-GGUF/revision/main":
			w.Write([]byte(`{"sha":"` + commit + `"}`))
		case "/api/models/Qwen/Qwen3-8B-GGUF/tree/" + commit:
			w.Write([]byte(`[{"type":"file","path":"Qwen3-8B-Q4_K_M.gguf","size":5200000000},{"type":"file","path":"Qwen3-8B-Q8_0.gguf","size":8700000000},{"type":"file","path":"Qwen3-8B-BF16.gguf","size":16400000000}]`))
		case "/Qwen/Qwen3-8B-GGUF/resolve/" + commit + "/Qwen3-8B-Q4_K_M.gguf":
			w.WriteHeader(http.StatusPartialContent)
			w.Write(qwenHeader())
		case "/api/models/meta/gated-GGUF/revision/main":
			http.Error(w, "Access to model meta/gated-GGUF is restricted", http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old, oldC := localstore.HFBase, searchHTTP
	localstore.HFBase, searchHTTP = srv.URL, srv.Client()
	t.Cleanup(func() { localstore.HFBase, searchHTTP = old, oldC })
	oldP := probeMachine
	probeMachine = func(context.Context) hw.Machine {
		return hw.Machine{
			GPUs:   []hw.GPU{{Vendor: "nvidia", Name: "RTX 5090", Counts: true, VRAMKnown: true, UsedKnown: true, VRAMTotal: 32607 << 20, VRAMUsed: 3 << 30}},
			Memory: hw.Memory{Available: 8 << 30, AvailableKnown: true},
		}
	}
	t.Cleanup(func() { probeMachine = oldP })
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
}

func TestLocalSearchWords(t *testing.T) {
	fakeSearchHF(t)
	var out, errb bytes.Buffer
	if code := localCmd([]string{"search", "qwen3", "8b"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	s := out.String()
	t.Log("\n" + s)
	if !strings.Contains(s, "Qwen/Qwen3-8B-GGUF") || !strings.Contains(s, "123K") || !strings.Contains(s, "gated") {
		t.Errorf("%s", s)
	}
}

func TestLocalSearchRepo(t *testing.T) {
	fakeSearchHF(t)
	var out, errb bytes.Buffer
	if code := localCmd([]string{"search", "Qwen/Qwen3-8B-GGUF"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	s := out.String()
	t.Log("\n" + s)
	for _, want := range []string{"36 layers", "handles tools", "Q4_K_M", "fits on GPU", "Qwen/Qwen3-8B-GGUF:Q4_K_M", "BF16"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	out.Reset()
	if code := localCmd([]string{"search", "Qwen/Qwen3-8B-GGUF", "--ctx", "32K", "--json"}, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	var r localsearch.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Schema != localsearch.Schema || r.Repo == nil || len(r.Repo.Quants) != 3 || r.Repo.TargetCtx != 32768 {
		t.Fatalf("%s", out.String())
	}
	// Q4_K_M and Q8_0 fit a 5090 with 3 GB used; BF16 (16.4 GB + 4.8 GB of
	// KV cache at 32K) does too; at 64K it wouldn't with 8 GB of RAM.
	for _, q := range r.Repo.Quants {
		if q.Fit.Level != "gpu" || !q.Fit.Agent {
			t.Errorf("%s: %+v", q.Name, q.Fit)
		}
	}
}

func TestLocalSearchUsage(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"search"}, {"search", "x", "--limit", "0"}, {"search", "words", "--rev", "main"}, {"search", "--ctx", "big", "o/r"}, {"search", "o/r", "--rev", "bad!"}, {"search", strings.Repeat("a", 201)}} {
		if code := localCmd(args, &out, &errb); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}
