package gguf

import "strings"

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
	// MLA says the model caches a compressed latent (DeepSeek's
	// multi-head latent attention).
	MLA bool `json:"mla,omitempty"`
	// Experts and ExpertsUsed are a mixture of experts' count and how
	// many run per token (0 for a dense model).
	Experts     int `json:"experts,omitempty"`
	ExpertsUsed int `json:"experts_used,omitempty"`
	// Params is the parameter count, from the tensor table (0 unknown).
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
	s := Shape{Arch: h.Arch(), Name: h.String("general.name")}
	if n, ok := h.ArchUint("block_count"); ok {
		s.Layers = int(n)
	}
	if n, ok := h.ArchUint("context_length"); ok {
		s.TrainCtx = int(n)
	}
	if n, ok := h.ArchUint("attention.sliding_window"); ok {
		s.SlidingWindow = int(n)
	}
	if n, ok := h.ArchUint("expert_count"); ok {
		s.Experts = int(n)
	}
	if n, ok := h.ArchUint("expert_used_count"); ok {
		s.ExpertsUsed = int(n)
	}
	if n, ok := h.Uint("split.count"); ok {
		s.SplitCount = int(n)
	}
	if n, ok := h.Uint("general.file_type"); ok {
		s.FileTypeCode = int(n)
	}
	if _, ok := h.ArchUint("ssm.state_size"); ok {
		s.Recurrent = true
	}
	if _, ok := h.ArchUint("shortconv.l_cache"); ok {
		s.Recurrent = true
	}
	tmpl := h.String("tokenizer.chat_template")
	s.HasTemplate = tmpl != ""
	s.Tools = strings.Contains(tmpl, "tools") || strings.Contains(tmpl, "tool_call")
	s.KVPerToken, s.KVLayers, s.KVKnown = kvPerToken(h, s.Layers)
	s.MLA = hasKey(h, "attention.kv_lora_rank")
	known := true
	for _, t := range h.Tensors {
		s.Params += int64(t.Elements())
		b, ok := t.Bytes()
		if !ok {
			known = false
			continue
		}
		s.TensorBytes += int64(b)
		if IsExpert(t.Name) {
			s.ExpertBytes += int64(b)
		}
	}
	if !known {
		s.TensorBytes, s.ExpertBytes = 0, 0
	}
	return s
}

func hasKey(h *Header, key string) bool { _, ok := h.Meta[h.Arch()+"."+key]; return ok }

// kvPerToken is llama.cpp's f16 KV cache per token: for each layer with
// KV heads, heads × (key size + value size) × 2 bytes; with latent
// attention, (latent rank + rope size) × 2 bytes per layer.
func kvPerToken(h *Header, layers int) (int64, int, bool) {
	if layers <= 0 {
		return 0, 0, false
	}
	if rank, ok := h.ArchUint("attention.kv_lora_rank"); ok {
		rope, _ := h.ArchUint("rope.dimension_count")
		return int64(layers) * int64(rank+rope) * 2, layers, true
	}
	kv, ok := h.PerLayer("attention.head_count_kv", layers)
	if !ok {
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
	var total int64
	n := 0
	for i, k := range kv {
		if k == 0 {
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
		total += int64(k) * int64(kl+vl) * 2
		n++
	}
	return total, n, n > 0
}
