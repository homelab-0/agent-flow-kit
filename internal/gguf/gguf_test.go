package gguf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

type kv struct {
	k string
	v any
}

// write builds a GGUF v3 file: kvs, then tensors.
func write(kvs []kv, ts []Tensor) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	str := func(s string) { binary.Write(&b, le, uint64(len(s))); b.WriteString(s) }
	b.WriteString("GGUF")
	binary.Write(&b, le, uint32(3))
	binary.Write(&b, le, uint64(len(ts)))
	binary.Write(&b, le, uint64(len(kvs)))
	for _, e := range kvs {
		str(e.k)
		switch v := e.v.(type) {
		case uint32:
			binary.Write(&b, le, uint32(4))
			binary.Write(&b, le, v)
		case uint64:
			binary.Write(&b, le, uint32(10))
			binary.Write(&b, le, v)
		case string:
			binary.Write(&b, le, uint32(8))
			str(v)
		case []uint32:
			binary.Write(&b, le, uint32(9))
			binary.Write(&b, le, uint32(4))
			binary.Write(&b, le, uint64(len(v)))
			for _, x := range v {
				binary.Write(&b, le, x)
			}
		case []string:
			binary.Write(&b, le, uint32(9))
			binary.Write(&b, le, uint32(8))
			binary.Write(&b, le, uint64(len(v)))
			for _, x := range v {
				str(x)
			}
		}
	}
	for _, t := range ts {
		str(t.Name)
		binary.Write(&b, le, uint32(len(t.Dims)))
		for _, d := range t.Dims {
			binary.Write(&b, le, d)
		}
		binary.Write(&b, le, t.Type)
		binary.Write(&b, le, uint64(0))
	}
	return b.Bytes()
}

func qwen3() []kv {
	return []kv{
		{"general.architecture", "qwen3"},
		{"general.name", "Qwen3 8B"},
		{"qwen3.block_count", uint32(36)},
		{"qwen3.context_length", uint32(40960)},
		{"qwen3.embedding_length", uint32(4096)},
		{"qwen3.attention.head_count", uint32(32)},
		{"qwen3.attention.head_count_kv", uint32(8)},
		{"qwen3.attention.key_length", uint32(128)},
		{"qwen3.attention.value_length", uint32(128)},
		{"tokenizer.ggml.tokens", []string{"a", "b", "c"}},
		{"tokenizer.chat_template", "{% if tools %}...{% endif %}"},
	}
}

func TestShapeWorkedExample(t *testing.T) {
	h, err := Read(bytes.NewReader(write(qwen3(), []Tensor{{Name: "blk.0.attn_q.weight", Dims: []uint64{4096, 4096}, Type: 12}})), true)
	if err != nil {
		t.Fatal(err)
	}
	s := ShapeOf(h)
	if s.Layers != 36 || s.TrainCtx != 40960 || !s.Tools || s.Name != "Qwen3 8B" {
		t.Fatalf("%+v", s)
	}
	// The design's worked example: 2 × 36 × 8 × 128 × 2 bytes a token,
	// about 9.7 GB at 64K.
	if s.KVPerToken != 147456 || s.KVPerToken*65536 != 9663676416 {
		t.Errorf("kv %d", s.KVPerToken)
	}
	if s.TensorBytes != 4096*4096/256*144 || s.Params != 4096*4096 {
		t.Errorf("tensors %d %d", s.TensorBytes, s.Params)
	}
}

func TestShapeHybridAndDefaults(t *testing.T) {
	// Per-layer KV heads with recurrent layers (0), no key_length: the
	// head size is embedding / heads.
	kvs := []kv{
		{"general.architecture", "lfm2"},
		{"lfm2.block_count", uint32(4)},
		{"lfm2.embedding_length", uint32(2048)},
		{"lfm2.attention.head_count", uint32(32)},
		{"lfm2.attention.head_count_kv", []uint32{0, 8, 0, 8}},
		{"lfm2.shortconv.l_cache", uint32(3)},
	}
	h, err := Read(bytes.NewReader(write(kvs, nil)), false)
	if err != nil {
		t.Fatal(err)
	}
	s := ShapeOf(h)
	if !s.KVKnown || s.KVLayers != 2 || s.KVPerToken != 2*8*(64+64)*2 || !s.Recurrent || s.Tools {
		t.Fatalf("%+v", s)
	}
}

func TestShapeMLAAndExperts(t *testing.T) {
	kvs := []kv{
		{"general.architecture", "deepseek2"},
		{"deepseek2.block_count", uint32(2)},
		{"deepseek2.attention.kv_lora_rank", uint32(512)},
		{"deepseek2.attention.head_count_kv", uint32(1)},
		{"deepseek2.attention.key_length", uint32(576)},
		{"deepseek2.attention.value_length", uint32(512)},
		{"deepseek2.attention.key_length_mla", uint32(192)},
		{"deepseek2.expert_count", uint32(64)},
		{"deepseek2.expert_used_count", uint32(6)},
	}
	ts := []Tensor{
		{Name: "blk.0.ffn_up_exps.weight", Dims: []uint64{256, 64, 64}, Type: 8},
		{Name: "blk.0.attn_q.weight", Dims: []uint64{256, 256}, Type: 1},
	}
	h, err := Read(bytes.NewReader(write(kvs, ts)), true)
	if err != nil {
		t.Fatal(err)
	}
	s := ShapeOf(h)
	// Converted for latent attention: one KV head of the latent's sizes,
	// as llama.cpp keeps it without flash attention.
	if !s.MLA || s.KVPerToken != 2*(576+512)*2 || s.Experts != 64 || s.ExpertsUsed != 6 {
		t.Fatalf("%+v", s)
	}
	if s.ExpertBytes != 256*64*64/32*34 || s.TensorBytes != s.ExpertBytes+256*256*2 {
		t.Errorf("bytes %d %d", s.ExpertBytes, s.TensorBytes)
	}
}

func TestReadShortAndBad(t *testing.T) {
	b := write(qwen3(), nil)
	if _, err := Read(bytes.NewReader(b[:len(b)-5]), false); !errors.Is(err, ErrShort) {
		t.Errorf("short: %v", err)
	}
	if _, err := Read(strings.NewReader("GGML....."), false); err == nil {
		t.Error("read a non-GGUF file")
	}
	// A string length past the cap is refused, not allocated.
	bad := append([]byte("GGUF\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00"), 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f)
	if _, err := Read(bytes.NewReader(bad), false); err == nil || errors.Is(err, ErrShort) {
		t.Errorf("huge string: %v", err)
	}
	// An unknown tensor type leaves the sizes unknown.
	h, err := Read(bytes.NewReader(write(qwen3(), []Tensor{{Name: "x", Dims: []uint64{32}, Type: 99}})), true)
	if err != nil {
		t.Fatal(err)
	}
	if s := ShapeOf(h); s.TensorBytes != 0 || s.Params != 32 {
		t.Errorf("%+v", s)
	}
}

func TestShapeHostileCounts(t *testing.T) {
	// A block count no model has would size a per-layer array of 2^36:
	// it's read as unknown instead.
	kvs := []kv{
		{"general.architecture", "llama"},
		{"general.name", "evil\x1b]0;pwned\x07name"},
		{"llama.block_count", uint64(1 << 36)},
		{"llama.attention.head_count_kv", uint32(8)},
		{"llama.attention.key_length", uint32(128)},
		{"llama.attention.value_length", uint32(128)},
	}
	h, err := Read(bytes.NewReader(write(kvs, []Tensor{{Name: "x", Dims: []uint64{1 << 40, 1 << 40}, Type: 0}})), true)
	if err != nil {
		t.Fatal(err)
	}
	s := ShapeOf(h)
	if s.Layers != 0 || s.KVKnown || s.Params != 0 || s.TensorBytes != 0 {
		t.Errorf("%+v", s)
	}
	if strings.ContainsAny(s.Name, "\x1b\x07") || s.Name != "evil]0;pwnedname" {
		t.Errorf("name %q", s.Name)
	}
}

func TestReadKeepsFewArrayValues(t *testing.T) {
	var kvs []kv
	for i := range 40 {
		kvs = append(kvs, kv{"a." + strings.Repeat("x", i), make([]uint32, 4000)})
	}
	h, err := Read(bytes.NewReader(write(kvs, nil)), false)
	if err != nil {
		t.Fatal(err)
	}
	kept := 0
	for _, v := range h.Meta {
		if a, ok := v.([]any); ok {
			kept += len(a)
		}
	}
	if kept > maxKeptTotal {
		t.Errorf("kept %d values", kept)
	}
}

func TestShapeFullAttentionInterval(t *testing.T) {
	// Qwen3-Next: 48 layers, a KV cache in every fourth.
	kvs := []kv{
		{"general.architecture", "qwen3next"},
		{"qwen3next.block_count", uint32(48)},
		{"qwen3next.full_attention_interval", uint32(4)},
		{"qwen3next.attention.head_count_kv", uint32(2)},
		{"qwen3next.attention.key_length", uint32(256)},
		{"qwen3next.attention.value_length", uint32(256)},
	}
	h, err := Read(bytes.NewReader(write(kvs, nil)), false)
	if err != nil {
		t.Fatal(err)
	}
	if s := ShapeOf(h); s.KVLayers != 12 || s.KVPerToken != 12*2*512*2 || !s.Recurrent {
		t.Errorf("%+v", s)
	}
}

func TestReadStopsAtABadTensorName(t *testing.T) {
	// One tensor whose name length is past the cap: the read fails at
	// once, without reading billions of dimensions from nothing.
	b := write(qwen3(), nil)
	b[8] = 1 // tensor count
	b = append(b, 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0)
	if _, err := Read(bytes.NewReader(b), true); err == nil {
		t.Fatal("read a tensor with a bad name")
	}
}

func TestShapeSumsAndHeads(t *testing.T) {
	// One bad tensor leaves the parameter count unknown, whatever follows.
	ts := []Tensor{{Name: "bad", Dims: []uint64{1 << 40, 1 << 40}}, {Name: "ok", Dims: []uint64{64}}}
	h, err := Read(bytes.NewReader(write(qwen3(), ts)), true)
	if err != nil {
		t.Fatal(err)
	}
	if s := ShapeOf(h); s.Params != 0 {
		t.Errorf("params %d", s.Params)
	}
	// A KV head count past what AFK believes makes the cache unknown,
	// not smaller.
	kvs := []kv{
		{"general.architecture", "llama"},
		{"llama.block_count", uint64(2)},
		{"llama.attention.head_count_kv", []uint32{8, 8192}},
		{"llama.attention.key_length", uint32(128)},
		{"llama.attention.value_length", uint32(128)},
	}
	h, err = Read(bytes.NewReader(write(kvs, nil)), false)
	if err != nil {
		t.Fatal(err)
	}
	if s := ShapeOf(h); s.KVKnown {
		t.Errorf("partial cache taken as known: %+v", s)
	}
}

func TestTemplateUsesTools(t *testing.T) {
	for tmpl, want := range map[string]bool{
		"{% if tools %}{{ tools | tojson }}{% endif %}{{ messages }}": true,
		"{%- for call in message.tool_calls %}{{ call }}{% endfor %}": true,
		"{# tools are not supported #}{{ messages }}":                 false,
		"tools: none here {{ messages }}":                             false,
		`{{ "tools are not supported" }}{{ messages }}`:               false,
		"{{ 'no tool_call here' }}":                                   false,
		"{%- for tc in message['tool_calls'] %}{{ tc }}{% endfor %}":  true,
		"{# {{ tools }} #}{{ messages }}":                             false,
		`{% if "x" in tools %}{{ messages }}{% endif %}`:              true,
		"": false,
	} {
		if got := templateUsesTools(tmpl); got != want {
			t.Errorf("%q: %v", tmpl, got)
		}
	}
}
