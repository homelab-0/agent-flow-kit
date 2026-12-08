package localstore

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestQuantName(t *testing.T) {
	for in, want := range map[string]string{
		"Qwen3-8B-Q4_K_M.gguf":                  "Q4_K_M",
		"Qwen3-0.6B-Q8_0.gguf":                  "Q8_0",
		"gpt-oss-20b-mxfp4.gguf":                "MXFP4",
		"Qwen3-30B-A3B-UD-Q4_K_XL.gguf":         "UD-Q4_K_XL",
		"Llama-3.2-1B-Instruct-IQ4_XS.gguf":     "IQ4_XS",
		"model-f16.gguf":                        "F16",
		"Q4_K_M/Big-Q4_K_M-00001-of-00003.gguf": "Q4_K_M",
		"BF16/Big-00001-of-00002.gguf":          "BF16",
		"plain.gguf":                            "",
	} {
		if got := QuantName(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestQuants(t *testing.T) {
	qs := Quants([]HFFile{
		{Path: "README.md", Size: 1},
		{Path: "m-Q8_0.gguf", Size: 800},
		{Path: "m-Q4_K_M.gguf", Size: 400},
		{Path: "mmproj-m-f16.gguf", Size: 100},
		{Path: "Q6_K/m-Q6_K-00002-of-00002.gguf", Size: 300},
		{Path: "Q6_K/m-Q6_K-00001-of-00002.gguf", Size: 300},
		// A split with a part missing isn't a model.
		{Path: "BF16/m-BF16-00001-of-00003.gguf", Size: 500},
		{Path: "BF16/m-BF16-00003-of-00003.gguf", Size: 500},
	})
	var got []string
	for _, q := range qs {
		got = append(got, q.Name+"="+strconv.FormatInt(q.Bytes, 10)+":"+strconv.Itoa(len(q.Files)))
	}
	if s := strings.Join(got, " "); s != "Q4_K_M=400:1 Q6_K=600:2 Q8_0=800:1" {
		t.Errorf("%s", s)
	}
	if qs[1].Files[0] != "Q6_K/m-Q6_K-00001-of-00002.gguf" {
		t.Errorf("parts out of order: %v", qs[1].Files)
	}
}

// tinyGGUF is a GGUF header with a long vocabulary in front of the
// values that matter, so a short read can't reach them.
func tinyGGUF(vocab int) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	str := func(s string) { binary.Write(&b, le, uint64(len(s))); b.WriteString(s) }
	u32 := func(k string, v uint32) { str(k); binary.Write(&b, le, uint32(4)); binary.Write(&b, le, v) }
	b.WriteString("GGUF")
	binary.Write(&b, le, uint32(3))
	binary.Write(&b, le, uint64(0))
	binary.Write(&b, le, uint64(4))
	str("tokenizer.ggml.tokens")
	binary.Write(&b, le, uint32(9))
	binary.Write(&b, le, uint32(8))
	binary.Write(&b, le, uint64(vocab))
	for i := 0; i < vocab; i++ {
		str("tok" + strconv.Itoa(i))
	}
	str("general.architecture")
	binary.Write(&b, le, uint32(8))
	str("llama")
	u32("llama.block_count", 2)
	u32("llama.attention.head_count_kv", 4)
	return b.Bytes()
}

func TestHeaderReadsMoreWhenShort(t *testing.T) {
	body := tinyGGUF(20000)
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/o/m-GGUF/resolve/main/m-Q4_K_M.gguf" {
			http.NotFound(w, r)
			return
		}
		ranges = append(ranges, r.Header.Get("Range"))
		var end int
		if _, err := strings.NewReader(strings.TrimPrefix(r.Header.Get("Range"), "bytes=0-")).Read(nil); err == nil {
			end, _ = strconv.Atoi(strings.TrimPrefix(r.Header.Get("Range"), "bytes=0-"))
		}
		if end+1 < len(body) {
			w.WriteHeader(http.StatusPartialContent)
			w.Write(body[:end+1])
			return
		}
		w.Write(body)
	}))
	defer srv.Close()
	old, oldL := HFBase, HeaderReadLimits
	HFBase, HeaderReadLimits = srv.URL, []int64{1024, 1 << 20}
	defer func() { HFBase, HeaderReadLimits = old, oldL }()
	h, err := Header(context.Background(), srv.Client(), "o/m-GGUF", "main", "m-Q4_K_M.gguf", "")
	if err != nil {
		t.Fatal(err)
	}
	if h.Arch() != "llama" || len(ranges) != 2 || ranges[0] != "bytes=0-1023" {
		t.Errorf("%q %v", h.Arch(), ranges)
	}
	if _, err := Header(context.Background(), srv.Client(), "o/m-GGUF", "main", "../x.gguf", ""); err == nil {
		t.Error("read an odd path")
	}
}

func TestSearchGGUF(t *testing.T) {
	var q string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.RawQuery
		w.Write([]byte(`[{"id":"o/a-GGUF","downloads":10,"likes":2,"gated":false,"lastModified":"2026-11-01T00:00:00.000Z","pipeline_tag":"text-generation"},
			{"id":"o/b-GGUF","downloads":5,"gated":"auto"},{"id":"../x"},{"id":"o/p","private":true}]`))
	}))
	defer srv.Close()
	old := HFBase
	HFBase = srv.URL
	defer func() { HFBase = old }()
	rs, err := SearchGGUF(context.Background(), srv.Client(), "qwen3 8b", 5, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].ID != "o/a-GGUF" || rs[0].Gated || !rs[1].Gated || rs[0].Updated.IsZero() {
		t.Errorf("%+v", rs)
	}
	if !strings.Contains(q, "filter=gguf") || !strings.Contains(q, "search=qwen3+8b") || !strings.Contains(q, "limit=5") {
		t.Errorf("query %s", q)
	}
	if _, err := SearchGGUF(context.Background(), srv.Client(), " ", 5, ""); err == nil {
		t.Error("searched for nothing")
	}
}

func TestQuantsDropsAnOverflowingSplit(t *testing.T) {
	files := []HFFile{
		{Path: "m-Q8_0-00001-of-00002.gguf", Size: math.MaxInt64},
		{Path: "m-Q8_0-00002-of-00002.gguf", Size: math.MaxInt64},
		{Path: "m-Q4_K_M.gguf", Size: 100},
		{Path: "m-Q2_K.gguf", Size: -5},
	}
	qs := Quants(files)
	if len(qs) != 1 || qs[0].Name != "Q4_K_M" || qs[0].Bytes != 100 {
		t.Fatalf("quants = %+v, want only Q4_K_M", qs)
	}
}

// A draft head in its own folder and an old copy aren't quantizations
// of the model, and don't hide the real ones.
func TestQuantsSkipSideFiles(t *testing.T) {
	qs := Quants([]HFFile{
		{Path: "Qwen4-35B-A3B-Q8_0.gguf", Size: 30},
		{Path: "Qwen4-35B-A3B-BF16.gguf", Size: 70},
		{Path: "MTP/mtp-Qwen4-35B-A3B-Q8_0.gguf", Size: 2},
		{Path: "MTP/mtp-Qwen4-35B-A3B-BF16.gguf", Size: 3},
		{Path: "Qwen4-35B-A3B-Q8_0_Old.gguf", Size: 31},
		{Path: "Bold-Model-Q4_K_M.gguf", Size: 10},
	})
	var got []string
	for _, q := range qs {
		got = append(got, q.Files[0])
	}
	if strings.Join(got, " ") != "Bold-Model-Q4_K_M.gguf Qwen4-35B-A3B-Q8_0.gguf Qwen4-35B-A3B-BF16.gguf" {
		t.Errorf("quants: %v", got)
	}
}

// A repo whose only models sit in a folder that reads as a side one
// still shows them.
func TestQuantsKeepOnlySideFiles(t *testing.T) {
	qs := Quants([]HFFile{
		{Path: "draft/Model-Q4_K_M.gguf", Size: 10},
		{Path: "draft/mmproj-Model-f16.gguf", Size: 1},
	})
	if len(qs) != 1 || qs[0].Files[0] != "draft/Model-Q4_K_M.gguf" {
		t.Errorf("quants: %+v", qs)
	}
}
