package localrun

import (
	"context"
	"fmt"
	"slices"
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

// vllmShort are vLLM's short option names and the options they stand for
// (vLLM 0.30's engine arguments).
var vllmShort = map[string]string{
	"-q":   "--quantization",
	"-pp":  "--pipeline-parallel-size",
	"-n":   "--nnodes",
	"-r":   "--node-rank",
	"-tp":  "--tensor-parallel-size",
	"-dcp": "--decode-context-parallel-size",
	"-pcp": "--prefill-context-parallel-size",
	"-dp":  "--data-parallel-size",
	"-dpn": "--data-parallel-rank",
	"-dpr": "--data-parallel-start-rank",
	"-dpl": "--data-parallel-size-local",
	"-dpa": "--data-parallel-address",
	"-dpp": "--data-parallel-rpc-port",
	"-dpb": "--data-parallel-backend",
	"-dph": "--data-parallel-hybrid-lb",
	"-dpe": "--data-parallel-external-lb",
	"-dpm": "--data-parallel-multi-port-external-lb",
	"-ep":  "--enable-expert-parallel",
	"-sc":  "--speculative-config",
	"-dc":  "--diffusion-config",
	"-cc":  "--compilation-config",
	"-ac":  "--attention-config",
}

// optName is an option's name as vLLM's parser reads it: up to "=",
// with underscores as hyphens (it takes --gpu_memory_utilization for
// --gpu-memory-utilization), up to a "." (--kv-transfer-config.x sets a
// key of --kv-transfer-config), and a short name as its long one.
func optName(a string) string {
	name, _, _ := strings.Cut(a, "=")
	if strings.HasPrefix(name, "-") {
		name, _, _ = strings.Cut(name, ".")
	}
	if strings.HasPrefix(name, "--") {
		return "--" + strings.ReplaceAll(name[2:], "_", "-")
	}
	if long, ok := vllmShort[name]; ok {
		return long
	}
	return name
}

// optIs says the option name stands for full: it is full, or a prefix of
// it that argparse would take for it.
func optIs(name, full string) bool {
	return name == full || (strings.HasPrefix(name, "--") && len(name) > 3 && strings.HasPrefix(full, name))
}

// vllmOpts are where vLLM option name (in any spelling vLLM takes, or
// its short form) stands in args: its value and how many arguments it
// takes up, last one last (the one vLLM goes by).
func vllmOpts(args []string, names ...string) (vals []string, at []int, width []int) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		name := optName(a)
		if !slices.ContainsFunc(names, func(full string) bool { return optIs(name, optName(full)) }) {
			continue
		}
		if _, v, ok := strings.Cut(a, "="); ok {
			vals, at, width = append(vals, v), append(at, i), append(width, 1)
		} else if i+1 < len(args) {
			vals, at, width = append(vals, args[i+1]), append(at, i), append(width, 2)
			i++
		}
	}
	return vals, at, width
}

func lastOpt(args []string, names ...string) (string, bool) {
	vals, _, _ := vllmOpts(args, names...)
	if len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

// VLLMMemory is the share of each GPU's memory the recipe asks vLLM for,
// and on how many GPUs (its tensor-parallel size).
func (s Spec) VLLMMemory() (share float64, gpus int) {
	share, gpus = DefaultVLLMMemory, 1
	if v, ok := lastOpt(s.Args, "--gpu-memory-utilization"); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && f <= 1 {
			share = f
		}
	}
	if v, ok := lastOpt(s.Args, "--tensor-parallel-size"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			gpus = n
		}
	}
	return share, gpus
}

// SetVLLMMemory makes the recipe ask vLLM for share of each GPU's memory
// instead of what it asks for.
// SetSleepMode starts vLLM so AFK can put it to sleep when idle
// (POST /sleep?level=1: its weights move to system memory and its GPU
// memory is freed) and wake it for the next run: --enable-sleep-mode,
// and VLLM_SERVER_DEV_MODE=1, under which vLLM serves those endpoints.
func (s *Spec) SetSleepMode() {
	if !slices.Contains(s.Args, "--enable-sleep-mode") {
		s.Args = append(s.Args, "--enable-sleep-mode")
	}
	if s.Env == nil {
		s.Env = map[string]string{}
	}
	s.Env["VLLM_SERVER_DEV_MODE"] = "1"
}

func (s *Spec) SetVLLMMemory(share float64) {
	_, at, width := vllmOpts(s.Args, "--gpu-memory-utilization")
	var args []string
	for i := 0; i < len(s.Args); i++ {
		if k := slices.Index(at, i); k >= 0 {
			i += width[k] - 1
			continue
		}
		args = append(args, s.Args[i])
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
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, ",")
		if len(f) != 3 {
			return nil // a GPU AFK can't read might be the one with room
		}
		var n [3]int
		ok := true
		for i := range f {
			if n[i], err = strconv.Atoi(strings.TrimSpace(f[i])); err != nil {
				ok = false
			}
		}
		if !ok {
			return nil // "[N/A]", say: then the check isn't made
		}
		gs = append(gs, GPUMem{Index: n[0], TotalMiB: n[1], FreeMiB: n[2]})
	}
	return gs
}

// CheckVLLMMemory says why vLLM would refuse to start now: it wants its
// share of each GPU it uses free at start, and stops when less is.
// Which GPUs CUDA hands it can't be told from nvidia-smi's order (CUDA
// puts the fastest first, and CUDA_VISIBLE_DEVICES picks by that order
// or by UUID), so it refuses only when fewer GPUs than the run uses have
// room: a refusal is never wrong, though a run on a GPU CUDA_VISIBLE_DEVICES
// picks may still find it full. Nothing when the recipe isn't vLLM's or
// nothing could be read.
func (s Spec) CheckVLLMMemory(gs []GPUMem, visible string) error {
	if !s.IsVLLM() || len(gs) == 0 {
		return nil
	}
	share, n := s.VLLMMemory()
	if k := visibleCount(visible); k > 0 && k < n {
		n = k
	}
	if n > len(gs) {
		n = len(gs)
	}
	room, best := 0, -1
	bestFree := 0
	for i, g := range gs {
		// vLLM takes its share of the memory CUDA reports, which leaves
		// out what the driver reserves (about 480 MiB of nvidia-smi's
		// total), and its own CUDA context takes some of what is free
		// before it measures.
		need := int(share * float64(g.TotalMiB-driverReservedMiB))
		free := g.FreeMiB - cudaContextMiB
		if free >= need {
			room++
		} else if best < 0 || free-need > bestFree {
			best, bestFree = i, free-need
		}
	}
	if room >= n || best < 0 {
		return nil
	}
	g := gs[best]
	need := int(share * float64(g.TotalMiB-driverReservedMiB))
	most := float64(g.FreeMiB-cudaContextMiB)/float64(g.TotalMiB) - 0.01
	hint := "free some GPU memory first"
	if most >= 0.1 {
		hint = fmt.Sprintf("free some GPU memory, or ask for less with --gpu-memory %.2f (or lower; the model and its cache must still fit)", float64(int(most*100))/100)
	}
	where := fmt.Sprintf("GPU %d has", g.Index)
	if len(gs) > 1 {
		where = fmt.Sprintf("%d of %d GPUs have room; GPU %d has", room, len(gs), g.Index)
	}
	return fmt.Errorf("%s %.1f GiB free of %.1f GiB, and the recipe asks vLLM for %.0f%% of each GPU it uses (%.1f GiB here), so vLLM would stop at start; %s",
		where, gib(g.FreeMiB), gib(g.TotalMiB), share*100, gib(need), hint)
}

// visibleCount is how many GPUs CUDA_VISIBLE_DEVICES leaves (0 when it
// isn't set).
func visibleCount(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	return len(strings.Split(v, ","))
}

func gib(mib int) float64 { return float64(mib) / 1024 }
