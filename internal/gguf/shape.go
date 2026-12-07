package gguf

import (
	"math"
	"regexp"
	"strings"
)

// Shape is what a model's header says about its size in memory.
type Shape struct {
	Arch   string `json:"arch"`
	Name   string `json:"name,omitempty"`
	Layers int    `json:"layers"`
	// TrainCtx is the context the model was trained for (0 unknown).
	TrainCtx int `json:"train_ctx,omitempty"`
	// KVPerToken is the bytes of llama.cpp's default (f16) KV cache per
	// token of context, over all layers; 0 when the header doesn't say
	// enough to work it out (KVKnown false).
	KVPerToken int64 `json:"kv_per_token"`
	KVKnown    bool  `json:"kv_known"`
	// KVLayers is how many layers keep a KV cache (hybrid models keep
	// none in their recurrent layers).
	KVLayers int `json:"kv_layers"`
	// SlidingWindow is the attention window of the layers that have one
	// (0 none). They are counted at the full context, so the estimate
	// is high for them.
	SlidingWindow int `json:"sliding_window,omitempty"`
	// Recurrent says some layers keep a recurrent state instead of a KV
	// cache; it is small and fixed, and not counted.
	Recurrent bool `json:"recurrent,omitempty"`
	// MLA says the file was converted for DeepSeek's multi-head latent
	// attention, which llama.cpp caches as a compressed latent.
	MLA bool `json:"mla,omitempty"`
	// Experts and ExpertsUsed are a mixture of experts' count and how
	// many run per token (0 for a dense model).
	Experts     int `json:"experts,omitempty"`
	ExpertsUsed int `json:"experts_used,omitempty"`
	// Params is the parameter count, from the tensor table (0 unknown,
	// or a split file, whose first part holds only some tensors).
	Params int64 `json:"params,omitempty"`
	// TensorBytes is the tensors' size in this file, ExpertBytes the
	// experts' share of it (both 0 when a type's size is unknown).
	TensorBytes int64 `json:"tensor_bytes,omitempty"`
	ExpertBytes int64 `json:"expert_bytes,omitempty"`
	// Tools says the chat template handles tools (it names them); a
	// model whose template doesn't can't drive an agent CLI.
	Tools        bool `json:"tools"`
	HasTemplate  bool `json:"has_template"`
	SplitCount   int  `json:"split_count,omitempty"`
	FileTypeCode int  `json:"file_type,omitempty"`
}

// ShapeOf works out the model's shape from its header.
func ShapeOf(h *Header) Shape {
	s := Shape{Arch: Clean(h.Arch(), 64), Name: Clean(h.String("general.name"), 128)}
	// Counts no real model has are read as unknown: a file may say
	// anything.
	count := func(most uint64) func(uint64, bool) int {
		return func(v uint64, ok bool) int {
			if !ok || v > most {
				return 0
			}
			return int(v)
		}
	}
	s.Layers = count(4096)(h.ArchUint("block_count"))
	s.TrainCtx = count(1 << 26)(h.ArchUint("context_length"))
	s.SlidingWindow = count(1 << 26)(h.ArchUint("attention.sliding_window"))
	s.Experts = count(1 << 16)(h.ArchUint("expert_count"))
	s.ExpertsUsed = count(1 << 16)(h.ArchUint("expert_used_count"))
	s.SplitCount = count(1 << 16)(h.Uint("split.count"))
	s.FileTypeCode = count(1 << 16)(h.Uint("general.file_type"))
	if _, ok := h.ArchUint("full_attention_interval"); ok {
		s.Recurrent = true
	}
	if _, ok := h.ArchUint("ssm.state_size"); ok {
		s.Recurrent = true
	}
	if _, ok := h.ArchUint("shortconv.l_cache"); ok {
		s.Recurrent = true
	}
	tmpl := h.String("tokenizer.chat_template")
	s.HasTemplate = tmpl != ""
	s.Tools = templateUsesTools(tmpl)
	s.KVPerToken, s.KVLayers, s.KVKnown = kvPerToken(h, s.Layers)
	s.MLA = hasKey(h, "attention.key_length_mla")
	// Sums are checked: a total that won't fit in an int64 is unknown.
	known, paramsKnown := true, true
	add := func(sum *int64, v uint64) bool {
		if v > math.MaxInt64 || *sum > math.MaxInt64-int64(v) {
			return false
		}
		*sum += int64(v)
		return true
	}
	for _, t := range h.Tensors {
		e, sane := t.Elements()
		if !sane || !add(&s.Params, e) {
			paramsKnown = false
		}
		b, ok := t.Bytes()
		if !ok || !add(&s.TensorBytes, b) {
			known = false
			continue
		}
		if IsExpert(t.Name) && !add(&s.ExpertBytes, b) {
			known = false
		}
	}
	if !known {
		s.TensorBytes, s.ExpertBytes = 0, 0
	}
	if s.SplitCount > 1 || !paramsKnown {
		s.Params = 0 // the part read holds only some of the tensors, or a count was off
	}
	return s
}

func hasKey(h *Header, key string) bool { _, ok := h.Meta[h.Arch()+"."+key]; return ok }

// kvPerToken is llama.cpp's f16 KV cache per token: for each layer with
// KV heads, heads × (key size + value size) × 2 bytes. A file converted
// for latent attention (DeepSeek's MLA) says one KV head with the
// latent's sizes, which this counts as llama.cpp keeps it without flash
// attention; an older conversion of the same model says its full heads.
// A hybrid whose recurrent layers sit between attention layers at a
// fixed interval (Qwen3-Next) keeps a cache only in every interval-th.
func kvPerToken(h *Header, layers int) (int64, int, bool) {
	if layers <= 0 {
		return 0, 0, false
	}
	kv, ok := h.PerLayer("attention.head_count_kv", layers)
	if !ok {
		if hasKey(h, "attention.head_count_kv") {
			return 0, 0, false // there, but not a count AFK could read
		}
		// No KV head count means as many as attention heads.
		kv, ok = h.PerLayer("attention.head_count", layers)
	}
	if !ok {
		return 0, 0, false
	}
	heads, _ := h.PerLayer("attention.head_count", layers)
	emb, _ := h.ArchUint("embedding_length")
	kLen, kOK := h.ArchUint("attention.key_length")
	vLen, vOK := h.ArchUint("attention.value_length")
	every, _ := h.ArchUint("full_attention_interval")
	var total int64
	n := 0
	for i, k := range kv {
		if k > 1<<12 {
			return 0, 0, false // not a head count AFK believes
		}
		if k == 0 || every > 1 && (i+1)%int(every) != 0 {
			continue
		}
		kl, vl := kLen, vLen
		if !kOK || !vOK {
			if heads == nil || heads[i] == 0 || emb == 0 {
				return 0, 0, false
			}
			d := emb / heads[i]
			if !kOK {
				kl = d
			}
			if !vOK {
				vl = d
			}
		}
		if kl > 1<<16 || vl > 1<<16 {
			return 0, 0, false
		}
		total += int64(k) * int64(kl+vl) * 2
		n++
	}
	return total, n, n > 0
}

// templateTagRE is one Jinja statement or expression ({% %} or {{ }});
// comments ({# #}) and plain text aren't.
var templateTagRE = regexp.MustCompile(`(?s)\{[{%].*?[}%]\}`)

// templateCommentRE is a Jinja comment; templateStringRE a quoted string
// in a tag. Neither uses tools.
var (
	// templateKeyRE is a subscript by a quoted name, message['tool_calls'],
	// which reads a field like .tool_calls.
	templateKeyRE     = regexp.MustCompile(`\[\s*["']([A-Za-z_][A-Za-z0-9_]*)["']\s*\]`)
	templateCommentRE = regexp.MustCompile(`(?s)\{#.*?#\}`)
	templateStringRE  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
)

// templateUsesTools says a chat template renders tools: a tag of it uses
// tools or tool calls. A word in a comment or the plain text doesn't
// count.
func templateUsesTools(tmpl string) bool {
	tmpl = templateCommentRE.ReplaceAllString(tmpl, "")
	for _, t := range templateTagRE.FindAllString(tmpl, -1) {
		t = templateKeyRE.ReplaceAllString(t, ".$1")
		t = templateStringRE.ReplaceAllString(t, `""`)
		if strings.Contains(t, "tools") || strings.Contains(t, "tool_call") {
			return true
		}
	}
	return false
}
