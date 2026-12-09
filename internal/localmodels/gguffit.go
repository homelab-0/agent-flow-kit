package localmodels

import (
	"fmt"
	"math"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/gguf"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// Fit levels for a GGUF model on this machine (an AFK estimate).
const (
	OnGPU      = "gpu"     // weights and KV cache at the context fit in free GPU memory
	ExpertsCPU = "experts" // a mixture of experts' experts in system memory, the rest on the GPU
	CPUOffload = "cpu"     // some layers in system memory: runs, slowly
	TooBig     = "too-big" // more than the machine's GPU and system memory together
	// Busy (fit.go) is also a level here: the machine could hold the model,
	// but not with what is free now.
	Unknown = "unknown" // the header or the machine didn't say enough
)

// EngineOverhead is about what llama.cpp takes on a GPU beside the
// weights and KV cache (its CUDA context and compute buffers): about
// what a fitted formula for GGUF loads found as its error margin.
const EngineOverhead = 600 << 20

// gpuReserve is left free on each GPU: other programs come and go.
const gpuReserve = 512 << 20

// ramReserve is left to the rest of the machine when layers or experts
// go to system memory.
const ramReserve = 4 << 30

// unifiedReserve is left free of the one pool a GPU shares with the
// machine. Linux's available figure already leaves out what other
// programs hold, so this is a margin, not room for them.
const unifiedReserve = 1 << 30

// appleReserve is that margin on a Mac, where the available figure
// counts inactive pages, some of them other programs' that macOS would
// have to compress or swap to hand over.
const appleReserve = 2 << 30

// GGUFFit is how one GGUF model fits this machine at a context (an AFK
// estimate from its header, never a measurement).
type GGUFFit struct {
	Level string `json:"level"`
	// Ctx is the context it was checked at: the target, or less when
	// the model was trained for less.
	Ctx int `json:"ctx"`
	// Weights is the file's size, KV the cache at Ctx, Need the two
	// with the engine's overhead; GPUFree what the GPUs have free less
	// a reserve, RAMFree the same for system memory.
	Weights int64 `json:"weights"`
	KV      int64 `json:"kv"`
	Need    int64 `json:"need"`
	GPUFree int64 `json:"gpu_free"`
	RAMFree int64 `json:"ram_free"`
	// GPUUnread is a GPU whose memory use AFK couldn't read: GPUFree
	// counts all of that GPU as free.
	GPUUnread bool `json:"gpu_unread,omitempty"`
	// Unified says the GPU uses the machine's memory: GPUFree is what
	// of that one pool is free, and RAMFree only what a limit on the GPU
	// leaves to the CPU.
	Unified bool `json:"unified,omitempty"`
	// Reserve is what AFK holds back from that one pool (unified only).
	Reserve int64 `json:"reserve,omitempty"`
	// Capacity is what the machine could give the model with nothing
	// else running: its GPUs' and its own memory, less the reserves (0
	// when that wasn't read).
	Capacity int64 `json:"capacity,omitempty"`
	// FreeUnread says the machine's available memory wasn't read:
	// RAMFree, and on a unified GPU GPUFree, are then 0 for "not known".
	FreeUnread bool `json:"free_unread,omitempty"`
	// NowCtx is, for a Busy fit, the most context that fits in what is
	// free now, GPU and system memory together (0 when under 4K).
	NowCtx int `json:"now_ctx,omitempty"`
	// MaxCtx is the most context that fits on the GPUs (0 none, or
	// unknown, as it is with GPUUnread).
	MaxCtx int `json:"max_ctx,omitempty"`
	// Agent is a model fit to drive an agent CLI: it fits on the GPU
	// (or with experts offloaded) at the target, and its chat template
	// handles tools.
	Agent bool   `json:"agent"`
	Text  string `json:"text"`
	// Notes say where the estimate is rough.
	Notes []string `json:"notes,omitempty"`
}

// FitGGUF checks a GGUF model of shape s, whose files take weights
// bytes, against the machine at target tokens of context.
func FitGGUF(s gguf.Shape, weights int64, m hw.Machine, target int) GGUFFit {
	f := GGUFFit{Ctx: target, Weights: weights}
	if s.TrainCtx > 0 && s.TrainCtx < target {
		f.Ctx = s.TrainCtx
		f.Notes = append(f.Notes, fmt.Sprintf("trained for %s of context, so checked at that", CtxLabel(s.TrainCtx)))
	}
	if s.SlidingWindow > 0 {
		f.Notes = append(f.Notes, "its sliding-window layers are counted at the full context, so it needs less than shown")
	}
	if s.Recurrent {
		f.Notes = append(f.Notes, "its recurrent layers keep a small fixed state that isn't counted")
	}
	gpus, unified, unmeasured := 0, false, false
	var sharedRoom, cards int64 = -1, 0
	appleCap, apple := false, false
	for _, g := range m.GPUs {
		if !g.Counts {
			continue
		}
		if g.Unified {
			unified = true
			apple = apple || g.Vendor == "apple"
			switch {
			case g.SharedLimit > 0:
				// What the GPU may still take of the machine's memory.
				sharedRoom = max(g.SharedLimit-g.SharedUsed, 0)
				if !g.SharedUsedKnown {
					unmeasured = true
				}
			case g.Vendor == "apple":
				appleCap = true
			}
			continue
		}
		if !g.VRAMKnown {
			continue
		}
		cards += max(g.VRAMTotal-gpuReserve, 0)
		free := g.VRAMTotal
		if g.UsedKnown {
			free -= g.VRAMUsed
		} else {
			unmeasured = true
		}
		if free -= gpuReserve; free > 0 {
			f.GPUFree += free
			gpus++
		}
	}
	if m.Memory.AvailableKnown {
		f.RAMFree = max(m.Memory.Available-ramReserve, 0)
	} else {
		f.FreeUnread = true
	}
	// What the machine could give with nothing else running.
	total := m.Memory.Total
	if m.Memory.Limit > 0 && (total == 0 || m.Memory.Limit < total) {
		total = m.Memory.Limit
	}
	reserve := int64(unifiedReserve)
	if apple {
		reserve = appleReserve
	}
	switch {
	case total <= 0:
	case unified:
		f.Capacity = max(total-reserve, 0)
	default:
		f.Capacity = cards + max(total-ramReserve, 0)
	}
	if unified {
		// The GPU uses the machine's memory: one pool, of which the GPU
		// may have a limit of its own; what is past it stays the CPU's.
		f.Unified, f.Reserve = true, reserve
		pool := int64(0)
		if m.Memory.AvailableKnown {
			pool = max(m.Memory.Available-reserve, 0)
		}
		f.GPUFree, gpus = pool, 1
		if sharedRoom >= 0 && sharedRoom < pool {
			f.GPUFree = sharedRoom
		}
		f.RAMFree = pool - f.GPUFree
	}
	f.GPUUnread = unmeasured && gpus > 0
	if !s.KVKnown || s.KVPerToken <= 0 {
		f.Level = Unknown
		f.Text = "the model's header doesn't say enough to size its KV cache"
		return f
	}
	overhead := int64(EngineOverhead) * int64(max(gpus, 1))
	if weights < 0 || weights > math.MaxInt64-overhead {
		f.Level = Unknown
		f.Text = "the model's file sizes are too big for AFK to count"
		return f
	}
	if f.Ctx > 0 && s.KVPerToken > (math.MaxInt64-weights-overhead)/int64(f.Ctx) {
		f.Level = Unknown
		f.Text = "the model's KV cache at this context is too big for AFK to count"
		return f
	}
	f.KV = s.KVPerToken * int64(f.Ctx)
	f.Need = weights + f.KV + overhead
	if gpus > 0 && !f.GPUUnread {
		if room := f.GPUFree - weights - overhead; room > 0 {
			f.MaxCtx = int(min(room/s.KVPerToken, int64(max(s.TrainCtx, target)))) / 1024 * 1024
		}
	}
	ctx := CtxLabel(f.Ctx)
	// Where the experts may go. Beside a card it is system memory; on a
	// GPU that shares the machine's memory it is whatever of the one pool
	// the rest of the model leaves, the GPU's own limit or not.
	expertRoom := f.RAMFree
	if unified {
		expertRoom = f.GPUFree + f.RAMFree - (f.Need - expertShare(s, weights))
	}
	switch {
	case unified && !m.Memory.AvailableKnown:
		f.Level, f.Text = Unknown, "the GPU uses the machine's memory, and AFK couldn't read how much of it is free"
	case gpus == 0 && !m.Memory.AvailableKnown:
		f.Level, f.Text = Unknown, "AFK couldn't read this machine's free memory"
	case gpus > 0 && f.Need <= f.GPUFree:
		f.Level = OnGPU
		f.Text = fmt.Sprintf("fits on the GPU at %s: needs %s of %s free", ctx, hw.Bytes(f.Need), hw.Bytes(f.GPUFree))
	case gpus > 0 && s.Experts > 0 && s.SplitCount <= 1 && s.ExpertBytes > 0 && s.TensorBytes > 0 && m.Memory.AvailableKnown &&
		f.Need-expertShare(s, weights) <= f.GPUFree && expertShare(s, weights) <= expertRoom:
		f.Level = ExpertsCPU
		f.Text = fmt.Sprintf("fits at %s with its experts in system memory (%s there, %s on the GPU); slower", ctx, hw.Bytes(expertShare(s, weights)), hw.Bytes(f.Need-expertShare(s, weights)))
	case m.Memory.AvailableKnown && f.Need <= f.GPUFree+f.RAMFree:
		f.Level = CPUOffload
		if gpus == 0 {
			f.Text = fmt.Sprintf("runs on the CPU at %s: needs %s of %s free memory; slow", ctx, hw.Bytes(f.Need), hw.Bytes(f.RAMFree))
		} else {
			f.Text = fmt.Sprintf("needs %s at %s, more than the GPU's %s free: part runs on the CPU, slowly", hw.Bytes(f.Need), ctx, hw.Bytes(f.GPUFree))
		}
	case !m.Memory.AvailableKnown:
		f.Level, f.Text = Unknown, fmt.Sprintf("needs %s at %s, more than the GPU's %s free; AFK couldn't read system memory", hw.Bytes(f.Need), ctx, hw.Bytes(f.GPUFree))
	case total <= 0:
		// Free memory was read and the model is past it, but not the
		// machine's total: in use or too big can't be told apart.
		f.Level, f.Text = Unknown, fmt.Sprintf("needs %s at %s, more than the %s free now; AFK couldn't read how much memory the machine has", hw.Bytes(f.Need), ctx, hw.Bytes(f.GPUFree+f.RAMFree))
	case f.Need <= f.Capacity:
		// The machine can hold it; what other programs hold now is in
		// the way. Saying "too big" here would be wrong about the model.
		f.Level = Busy
		f.Text = fmt.Sprintf("needs %s at %s: with nothing else running this machine could give it %s, but only %s is free now", hw.Bytes(f.Need), ctx, hw.Bytes(f.Capacity), hw.Bytes(f.GPUFree+f.RAMFree))
	default:
		f.Level = TooBig
		f.Text = fmt.Sprintf("needs %s at %s, more than GPU and system memory together (%s)", hw.Bytes(f.Need), ctx, hw.Bytes(max(f.Capacity, f.GPUFree+f.RAMFree)))
	}
	if f.Level == Busy && !f.GPUUnread {
		// What runs now may be part on the CPU, so this counts both.
		if room := f.GPUFree + f.RAMFree - weights - overhead; room > 0 {
			if n := int(min(room/s.KVPerToken, int64(f.Ctx))) / 1024 * 1024; n >= 4096 && n < f.Ctx {
				f.NowCtx = n
			}
		}
	}
	switch {
	case f.NowCtx > 0:
		f.Text += fmt.Sprintf("; with what is free it fits up to %s of context", CtxLabel(f.NowCtx))
	case f.Level == Busy:
	case f.Level != OnGPU && f.MaxCtx >= 4096 && f.MaxCtx < f.Ctx:
		f.Text += fmt.Sprintf("; on the GPU alone it fits up to %s", CtxLabel(f.MaxCtx))
	}
	f.Agent = (f.Level == OnGPU || f.Level == ExpertsCPU) && s.Tools && f.Ctx >= target
	if unmeasured && gpus > 0 && f.Level != TooBig && f.Level != Busy && f.Level != Unknown {
		// Free GPU memory was counted from the total: a fit that leans on
		// it isn't known until a load measures it.
		f.Level, f.Agent = Unknown, false
		f.Text = "if the GPU were idle: " + f.Text + ". AFK couldn't read how much GPU memory is in use, so this isn't known until a load measures it"
	}
	if unmeasured && gpus > 0 && f.Level == Busy {
		// Still in use at best, but the free figure counts that GPU as idle.
		f.Text += ". AFK couldn't read how much GPU memory is in use, so the free figure counts that GPU as idle"
	}
	switch {
	case appleCap && (f.Level == OnGPU || f.Level == ExpertsCPU):
		f.Notes = append(f.Notes, "macOS holds the GPU to a share of the machine's memory that it doesn't report, so a load is what shows this fits under it")
	case apple && f.Level == Busy:
		f.Notes = append(f.Notes, "macOS holds the GPU to a share of the machine's memory that it doesn't report, and uses some itself, so with other programs closed a load is what shows whether this fits")
	}
	if !s.Tools {
		if s.HasTemplate {
			f.Notes = append(f.Notes, "its chat template doesn't handle tools, so it can't drive an agent CLI")
		} else {
			f.Notes = append(f.Notes, "it has no chat template, so it can't drive an agent CLI")
		}
	}
	return f
}

// expertShare is the experts' part of weights bytes, by their share of
// the tensors in the header AFK read.
func expertShare(s gguf.Shape, weights int64) int64 {
	return int64(float64(weights) * float64(s.ExpertBytes) / float64(s.TensorBytes))
}

// LevelText is a fit level in words, for tables.
func LevelText(l string) string {
	switch l {
	case OnGPU:
		return "fits on GPU"
	case ExpertsCPU:
		return "experts on CPU"
	case CPUOffload:
		return "CPU offload"
	case Busy:
		return "memory in use"
	case TooBig:
		return "too big"
	}
	return strings.ReplaceAll(l, "-", " ")
}

// FreeText says what a fit was checked against, up to an open bracket's
// end: "GPU memory free: X · system memory free: Y (less reserves". On a
// GPU that uses the machine's memory there is one figure, not a zero
// beside it.
func FreeText(f GGUFFit) string {
	if !f.Unified {
		if f.FreeUnread {
			return fmt.Sprintf("GPU memory free: %s · system memory free: unknown (less reserves", hw.Bytes(f.GPUFree))
		}
		return fmt.Sprintf("GPU memory free: %s · system memory free: %s (less reserves", hw.Bytes(f.GPUFree), hw.Bytes(f.RAMFree))
	}
	if f.FreeUnread {
		s := "memory free for the GPU, which uses the machine's: unknown"
		if f.Capacity > 0 {
			s += fmt.Sprintf(" · with nothing else running: %s", hw.Bytes(f.Capacity))
		}
		return s + fmt.Sprintf(" (less a %s reserve", hw.Bytes(f.Reserve))
	}
	s := fmt.Sprintf("memory free for the GPU, which uses the machine's: %s", hw.Bytes(f.GPUFree))
	if f.RAMFree > 0 {
		s += fmt.Sprintf(" · past the GPU's limit, for the CPU: %s", hw.Bytes(f.RAMFree))
	}
	if f.Capacity > 0 {
		s += fmt.Sprintf(" · with nothing else running: %s", hw.Bytes(f.Capacity))
	}
	return s + fmt.Sprintf(" (less a %s reserve", hw.Bytes(f.Reserve))
}
