package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/gguf"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
	"github.com/homelab-0/agent-flow-kit/internal/localsearch"
)

// A small model on a 16 GiB Mac with 3.6 GiB available: the table says
// memory is in use and what fits now, and the line under it gives one
// figure for the shared memory, never "0 B" twice.
func TestPrintSearchRepoSharedMemoryInUse(t *testing.T) {
	mac := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "apple", Name: "Apple M1 Pro GPU", Counts: true, Unified: true}},
		Memory: hw.Memory{Total: 16 << 30, Available: 3865470566, AvailableKnown: true},
	}
	s := gguf.Shape{Arch: "qwen3", Layers: 28, KVKnown: true, KVPerToken: 114688, TrainCtx: 40960, Tools: true, HasTemplate: true}
	r := localsearch.RepoReport{ID: "unsloth/Qwen3-0.6B-GGUF", HeaderFrom: "Qwen3-0.6B-Q4_K_M.gguf", Shape: s, TargetCtx: localmodels.TargetCtx, CheckCtx: 40960}
	q := localsearch.Quant{Fit: localmodels.FitGGUF(s, 397<<20, mac, localmodels.TargetCtx), Pull: "unsloth/Qwen3-0.6B-GGUF:Q4_K_M"}
	q.Name, q.Bytes = "Q4_K_M", 397<<20
	r.Quants = []localsearch.Quant{q}
	var b bytes.Buffer
	printSearchRepo(&b, r)
	out := b.String()
	t.Log("\n" + out)
	for _, want := range []string{"memory in use, fits now up to ", "memory free for the GPU, which uses the machine's: 1.6 GiB", "with nothing else running: 14.0 GiB", "(less a 2.0 GiB reserve)", "note: macOS holds the GPU to a share"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	for _, bad := range []string{"too big", "0 B"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q", bad)
		}
	}
}
