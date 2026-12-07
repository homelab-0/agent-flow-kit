package localrun

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// driverReservedMiB is about what nvidia-smi counts in a GPU's total that
// CUDA doesn't report.
const driverReservedMiB = 480

// cudaContextMiB is about what a process's CUDA context takes on a GPU.
const cudaContextMiB = 512

// DefaultVLLMMemory is vLLM's own --gpu-memory-utilization default.
const DefaultVLLMMemory = 0.9

// IsVLLM says the recipe runs vLLM's own image, whose server takes
// --gpu-memory-utilization.
func (s Spec) IsVLLM() bool {
	_, ok := VLLMVersion(s.Image)
	return ok
}

// vllmOpt is the value of vLLM option name (or its short form) in args,
// and where it stands; -1 when it isn't there.
func vllmOpt(args []string, names ...string) (string, int, int) {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1], i, 2
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok {
				return v, i, 1
			}
		}
	}
	return "", -1, 0
}

// VLLMMemory is the share of each GPU's memory the recipe asks vLLM for,
// and on how many GPUs (its tensor-parallel size).
func (s Spec) VLLMMemory() (share float64, gpus int) {
	share, gpus = DefaultVLLMMemory, 1
	if v, i, _ := vllmOpt(s.Args, "--gpu-memory-utilization"); i >= 0 {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			share = f
		}
	}
	if v, i, _ := vllmOpt(s.Args, "--tensor-parallel-size", "-tp"); i >= 0 {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			gpus = n
		}
	}
	return share, gpus
}

// SetVLLMMemory makes the recipe ask vLLM for share of each GPU's memory
// instead of what it asks for.
func (s *Spec) SetVLLMMemory(share float64) {
	args := append([]string(nil), s.Args...)
	if _, i, n := vllmOpt(args, "--gpu-memory-utilization"); i >= 0 {
		args = append(args[:i], args[i+n:]...)
	}
	s.Args = append(args, "--gpu-memory-utilization", strconv.FormatFloat(share, 'f', -1, 64))
}

// GPUMem is one NVIDIA GPU's memory as nvidia-smi reads it now.
type GPUMem struct {
	Index    int `json:"index"`
	TotalMiB int `json:"total_mib"`
	FreeMiB  int `json:"free_mib"`
}

// GPUMemory reads each NVIDIA GPU's total and free memory (none when
// nvidia-smi isn't there or doesn't answer).
func GPUMemory(ctx context.Context, r Runner, lookPath func(string) (string, error)) []GPUMem {
	p, err := lookPath("nvidia-smi")
	if err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := r.Out(cctx, p, "--query-gpu=index,memory.total,memory.free", "--format=csv,noheader,nounits")
	if err != nil {
		return nil
	}
	var gs []GPUMem
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(line, ",")
		if len(f) != 3 {
			continue
		}
		var n [3]int
		ok := true
		for i := range f {
			if n[i], err = strconv.Atoi(strings.TrimSpace(f[i])); err != nil {
				ok = false
			}
		}
		if ok {
			gs = append(gs, GPUMem{Index: n[0], TotalMiB: n[1], FreeMiB: n[2]})
		}
	}
	return gs
}

// CheckVLLMMemory says why vLLM would refuse to start now: it wants its
// share of each GPU it uses free at start, and stops when less is.
// Nothing when the recipe isn't vLLM's, nothing could be read, or
// CUDA_VISIBLE_DEVICES picks the GPUs (AFK can't tell which then).
func (s Spec) CheckVLLMMemory(gs []GPUMem, visible string) error {
	if !s.IsVLLM() || len(gs) == 0 || visible != "" {
		return nil
	}
	share, n := s.VLLMMemory()
	for i := 0; i < n && i < len(gs); i++ {
		g := gs[i]
		// vLLM takes its share of the memory CUDA reports, which leaves
		// out what the driver reserves (about 480 MiB of nvidia-smi's
		// total).
		need := int(share * float64(g.TotalMiB-driverReservedMiB))
		// vLLM's own CUDA context takes some of what is free before it
		// measures.
		free := g.FreeMiB - cudaContextMiB
		if free < need {
			most := float64(free)/float64(g.TotalMiB) - 0.01
			hint := "free some GPU memory first"
			if most >= 0.1 {
				hint = fmt.Sprintf("free some GPU memory, or ask for less with --gpu-memory %.2f (or lower; the model and its cache must still fit)", float64(int(most*100))/100)
			}
			return fmt.Errorf("GPU %d has %.1f GiB free of %.1f GiB, and the recipe asks vLLM for %.0f%% of it (%.1f GiB), so vLLM would stop at start; %s",
				g.Index, gib(g.FreeMiB), gib(g.TotalMiB), share*100, gib(need), hint)
		}
	}
	return nil
}

func gib(mib int) float64 { return float64(mib) / 1024 }
