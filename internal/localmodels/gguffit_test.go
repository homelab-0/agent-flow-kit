package localmodels

import (
	"math"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/gguf"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

func forgeGGUF() hw.Machine {
	return hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "nvidia", Name: "RTX 5090", Counts: true, VRAMKnown: true, UsedKnown: true, VRAMTotal: 32607 << 20, VRAMUsed: 3 << 30}},
		Memory: hw.Memory{Total: 91 << 30, Available: 80 << 30, AvailableKnown: true},
	}
}

func qwen3_8b() gguf.Shape {
	return gguf.Shape{Arch: "qwen3", Layers: 36, TrainCtx: 131072, KVPerToken: 147456, KVKnown: true, KVLayers: 36, Tools: true, HasTemplate: true}
}

func TestFitGGUFWorkedExample(t *testing.T) {
	// The design's worked example: 5.2 GB + 9.7 GB at 64K + 0.6 GB,
	// about 15.5 GB, on a 5090 with the desktop using 3 GB.
	f := FitGGUF(qwen3_8b(), 5_200_000_000, forgeGGUF(), TargetCtx)
	if f.Level != OnGPU || !f.Agent || f.Ctx != 65536 {
		t.Fatalf("%+v", f)
	}
	if gb := float64(f.Need) / 1e9; gb < 15.4 || gb > 15.6 {
		t.Errorf("need %.2f GB", gb)
	}
	if f.MaxCtx < 65536 {
		t.Errorf("max ctx %d", f.MaxCtx)
	}
}

func TestFitGGUFLevels(t *testing.T) {
	m := forgeGGUF()
	// 30 GB of weights: past the GPU, within GPU + RAM.
	f := FitGGUF(qwen3_8b(), 30<<30, m, TargetCtx)
	if f.Level != CPUOffload || f.Agent || f.MaxCtx != 0 {
		t.Errorf("cpu: %+v", f)
	}
	// 200 GB: too big.
	if f := FitGGUF(qwen3_8b(), 200<<30, m, TargetCtx); f.Level != TooBig {
		t.Errorf("too big: %+v", f)
	}
	// 22 GB: on the GPU only at a shorter context.
	f = FitGGUF(qwen3_8b(), 22<<30, m, TargetCtx)
	if f.Level != CPUOffload || f.MaxCtx < 4096 || f.MaxCtx >= 65536 || !strings.Contains(f.Text, "fits up to") {
		t.Errorf("shorter: %+v", f)
	}
	// A mixture of experts whose experts are 80% of it: 40 GB on the
	// GPU wouldn't fit, 8 GB beside 32 GB of experts in RAM does.
	moe := qwen3_8b()
	moe.Experts, moe.ExpertsUsed, moe.TensorBytes, moe.ExpertBytes = 128, 8, 100, 80
	if f := FitGGUF(moe, 40<<30, m, TargetCtx); f.Level != ExpertsCPU || !f.Agent {
		t.Errorf("experts: %+v", f)
	}
	// A short-trained model is checked at what it was trained for, and
	// isn't for agents.
	short := qwen3_8b()
	short.TrainCtx = 8192
	if f := FitGGUF(short, 1<<30, m, TargetCtx); f.Ctx != 8192 || f.Agent || f.Level != OnGPU {
		t.Errorf("short: %+v", f)
	}
	// No tools in the template: fits, not for agents.
	nt := qwen3_8b()
	nt.Tools = false
	if f := FitGGUF(nt, 1<<30, m, TargetCtx); f.Agent || len(f.Notes) == 0 {
		t.Errorf("no tools: %+v", f)
	}
	// An unsizable header.
	if f := FitGGUF(gguf.Shape{}, 1<<30, m, TargetCtx); f.Level != Unknown {
		t.Errorf("unknown: %+v", f)
	}
	// Apple silicon: one pool of memory.
	mac := hw.Machine{GPUs: []hw.GPU{{Vendor: "apple", Counts: true, Unified: true}}, Memory: hw.Memory{Available: 40 << 30, AvailableKnown: true}}
	if f := FitGGUF(qwen3_8b(), 5<<30, mac, TargetCtx); f.Level != OnGPU || f.GPUFree != 38<<30 {
		t.Errorf("unified: %+v", f)
	}
	// No GPU: the CPU.
	cpu := hw.Machine{Memory: hw.Memory{Available: 40 << 30, AvailableKnown: true}}
	if f := FitGGUF(qwen3_8b(), 5<<30, cpu, TargetCtx); f.Level != CPUOffload || !strings.Contains(f.Text, "CPU") {
		t.Errorf("cpu only: %+v", f)
	}
}

func TestFitGGUFRefusesBadWeights(t *testing.T) {
	for _, w := range []int64{-2, math.MaxInt64} {
		if f := FitGGUF(qwen3_8b(), w, forgeGGUF(), TargetCtx); f.Level != Unknown || f.Agent {
			t.Errorf("weights %d: %+v", w, f)
		}
	}
}

// Free GPU memory counted from the total (usage unread) makes a fit
// that leans on it unknown, and a split file's partial tensor table places no
// experts.
func TestFitGGUFUnmeasuredAndSplit(t *testing.T) {
	m := forgeGGUF()
	m.GPUs[0].UsedKnown = false
	f := FitGGUF(qwen3_8b(), 5_200_000_000, m, TargetCtx)
	if f.Level != Unknown || f.Agent || !strings.Contains(f.Text, "if the GPU were idle") || !f.GPUUnread || f.MaxCtx != 0 {
		t.Errorf("unmeasured: %+v", f)
	}
	noKV := qwen3_8b()
	noKV.KVKnown = false
	if f := FitGGUF(noKV, 1<<30, m, TargetCtx); f.Level != Unknown || !f.GPUUnread {
		t.Errorf("unmeasured, no KV: %+v", f)
	}
	if f := FitGGUF(qwen3_8b(), 200<<30, m, TargetCtx); f.Level != TooBig {
		t.Errorf("unmeasured too big: %+v", f)
	}
	moe := qwen3_8b()
	moe.Experts, moe.ExpertsUsed, moe.TensorBytes, moe.ExpertBytes, moe.SplitCount = 128, 8, 100, 80, 2
	if f := FitGGUF(moe, 40<<30, forgeGGUF(), TargetCtx); f.Level == ExpertsCPU {
		t.Errorf("split experts placed: %+v", f)
	}
}

// A Mac's GPU uses the machine's memory: what is free of it is the
// GPU's, held to a wired limit when one is set.
func TestFitGGUFUnified(t *testing.T) {
	mac := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "apple", Name: "Apple M4 Max GPU", Counts: true, Unified: true}},
		Memory: hw.Memory{Total: 64 << 30, Available: 40 << 30, AvailableKnown: true},
	}
	f := FitGGUF(qwen3_8b(), 5_200_000_000, mac, TargetCtx)
	if f.Level != OnGPU || !f.Agent || f.GPUFree != 38<<30 || f.RAMFree != 0 || !f.Unified || f.Capacity != 62<<30 || f.Reserve != 2<<30 {
		t.Fatalf("mac: %+v", f)
	}
	// macOS's own cap on the GPU isn't reported: the verdict says so.
	if n := strings.Join(f.Notes, "|"); !strings.Contains(n, "macOS holds the GPU to a share") {
		t.Errorf("mac notes: %q", n)
	}
	// A limit somebody set, with the GPU's use of it unread: not known
	// until a load.
	lim := mac
	lim.GPUs = []hw.GPU{{Vendor: "apple", Name: "Apple M4 Max GPU", Counts: true, Unified: true, SharedLimit: 48 << 30}}
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, lim, TargetCtx); f.Level != Unknown || f.Agent || !f.GPUUnread || !strings.HasPrefix(f.Text, "if the GPU were idle") {
		t.Errorf("limit, use unread: %+v", f)
	}
	// Free memory not read: no verdict, rather than a guess.
	unread := mac
	unread.Memory = hw.Memory{Total: 64 << 30}
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, unread, TargetCtx); f.Level != Unknown || strings.Contains(f.Text, "0 B") {
		t.Errorf("unread: %+v", f)
	}
	// An integrated GPU that may take 16 GiB, 2 of them in use: the
	// model is past that, and the rest of it goes to the CPU.
	apu := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "amd", Name: "Radeon 890M", Counts: true, Unified: true, Integrated: true, SharedLimit: 16 << 30, SharedUsed: 2 << 30, SharedUsedKnown: true}},
		Memory: hw.Memory{Total: 64 << 30, Available: 40 << 30, AvailableKnown: true},
	}
	f = FitGGUF(qwen3_8b(), 5_200_000_000, apu, TargetCtx)
	if f.Level != CPUOffload || f.GPUFree != 14<<30 || f.RAMFree != 25<<30 {
		t.Errorf("apu: %+v", f)
	}
	if f := FitGGUF(qwen3_8b(), 2<<30, apu, 16384); f.Level != OnGPU {
		t.Errorf("apu small: %+v", f)
	}
	// Experts kept off the GPU still come out of the one pool: the rest
	// of the model leaves the GPU's share half empty, so it all fits.
	moe := qwen3_8b()
	moe.Experts, moe.ExpertsUsed, moe.TensorBytes, moe.ExpertBytes = 128, 8, 100, 80
	if f := FitGGUF(moe, 30<<30, apu, 16384); f.Level != ExpertsCPU {
		t.Errorf("apu experts: %+v", f)
	}
	// Past the pool it doesn't.
	if f := FitGGUF(moe, 40<<30, apu, 16384); f.Level == ExpertsCPU || f.Level == OnGPU {
		t.Errorf("apu experts past the pool: %+v", f)
	}
}

// A 16 GiB Mac with most of its memory in use: a small model the machine
// has room for reads "memory in use" with the context that fits now, and
// never "too big"; one past the machine itself still does.
func TestFitGGUFUnifiedBusy(t *testing.T) {
	mac := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "apple", Name: "Apple M1 Pro GPU", Counts: true, Unified: true}},
		Memory: hw.Memory{Total: 16 << 30, Available: 3865470566, AvailableKnown: true}, // 3.6 GiB
	}
	small := gguf.Shape{Arch: "qwen3", Layers: 28, KVKnown: true, KVPerToken: 114688, TrainCtx: 40960, Tools: true, HasTemplate: true}
	f := FitGGUF(small, 397<<20, mac, TargetCtx)
	if f.Level != Busy || f.Agent || f.Ctx != 40960 || !f.Unified || f.Capacity != 14<<30 {
		t.Fatalf("busy: %+v", f)
	}
	if f.GPUFree != 3865470566-2<<30 || f.RAMFree != 0 {
		t.Errorf("free: %+v", f)
	}
	if f.NowCtx < 4096 || f.NowCtx >= f.Ctx || f.NowCtx != f.MaxCtx {
		t.Errorf("max ctx: %+v", f)
	}
	for _, want := range []string{"this machine could give it 14.0 GiB", "is free now", "fits up to " + CtxLabel(f.NowCtx)} {
		if !strings.Contains(f.Text, want) {
			t.Errorf("text %q lacks %q", f.Text, want)
		}
	}
	if n := strings.Join(f.Notes, "|"); !strings.Contains(n, "macOS holds the GPU to a share") {
		t.Errorf("notes: %q", n)
	}
	if LevelText(f.Level) != "memory in use" {
		t.Errorf("label: %q", LevelText(f.Level))
	}
	// At a context that fits in what is free, it fits.
	if f := FitGGUF(small, 397<<20, mac, 4096); f.Level != OnGPU || f.Ctx != 4096 {
		t.Errorf("4K: %+v", f)
	}
	// More than the machine has: too big, whatever is free.
	if f := FitGGUF(small, 20<<30, mac, TargetCtx); f.Level != TooBig || !strings.Contains(f.Text, "14.0 GiB") {
		t.Errorf("too big: %+v", f)
	}
	// A card with memory of its own, full of something else: the same.
	pc := forgeGGUF()
	pc.GPUs[0].VRAMUsed, pc.GPUs[0].UsedKnown = pc.GPUs[0].VRAMTotal, true
	pc.Memory.Available = 5 << 30
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, pc, TargetCtx); f.Level != Busy || f.Unified || f.Capacity == 0 {
		t.Errorf("pc busy: %+v", f)
	}
	// The card's use unread: still in use at best, and the text says the
	// free figure counts the card as idle.
	pc.GPUs[0].UsedKnown = false
	pc.Memory.Available = 5 << 30
	if f := FitGGUF(qwen3_8b(), 60<<30, pc, TargetCtx); f.Level != Busy || !f.GPUUnread || !strings.Contains(f.Text, "counts that GPU as idle") {
		t.Errorf("pc busy, unread: %+v", f)
	}
	// The machine's total unread: in use or too big can't be told apart.
	noTotal := mac
	noTotal.Memory.Total = 0
	if f := FitGGUF(small, 397<<20, noTotal, TargetCtx); f.Level != Unknown || f.Capacity != 0 || !strings.Contains(f.Text, "couldn't read how much memory") {
		t.Errorf("no total: %+v", f)
	}
	// No GPU, memory in use.
	cpu := hw.Machine{Memory: hw.Memory{Total: 64 << 30, Available: 6 << 30, AvailableKnown: true}}
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, cpu, TargetCtx); f.Level != Busy || f.Capacity != 60<<30 {
		t.Errorf("cpu busy: %+v", f)
	}
	// A container's limit is the machine.
	cpu.Memory.Limit = 16 << 30
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, cpu, TargetCtx); f.Level != TooBig || f.Capacity != 12<<30 {
		t.Errorf("container: %+v", f)
	}
	// An AMD integrated GPU keeps the 1 GiB margin.
	apu := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "amd", Counts: true, Unified: true, Integrated: true, SharedLimit: 16 << 30, SharedUsedKnown: true}},
		Memory: hw.Memory{Total: 32 << 30, Available: 4 << 30, AvailableKnown: true},
	}
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, apu, TargetCtx); f.Level != Busy || f.Reserve != 1<<30 || f.Capacity != 31<<30 || len(f.Notes) != 0 {
		t.Errorf("apu busy: %+v", f)
	}
	// A limit so low the reserve leaves nothing is still a total that
	// was read: too big, not unknown.
	cpu.Memory.Limit, cpu.Memory.Available = 2<<30, 1<<30
	if f := FitGGUF(qwen3_8b(), 5_200_000_000, cpu, TargetCtx); f.Level != TooBig || f.Capacity != 0 {
		t.Errorf("small container: %+v", f)
	}
	// Beside a card, what fits now counts system memory too: an idle
	// 8 GiB card and 12 GiB available hold more context than the card.
	small8 := hw.Machine{
		GPUs:   []hw.GPU{{Vendor: "nvidia", Counts: true, VRAMKnown: true, UsedKnown: true, VRAMTotal: 8 << 30}},
		Memory: hw.Memory{Total: 64 << 30, Available: 12 << 30, AvailableKnown: true},
	}
	f = FitGGUF(qwen3_8b(), 5<<30, small8, 131072)
	if f.Level != Busy || f.NowCtx <= f.MaxCtx || f.NowCtx >= f.Ctx || !strings.Contains(f.Text, "fits up to "+CtxLabel(f.NowCtx)) {
		t.Errorf("now ctx beside a card: %+v", f)
	}
	if got := FitGGUF(qwen3_8b(), 5<<30, small8, f.NowCtx); got.Level != CPUOffload && got.Level != OnGPU {
		t.Errorf("at now ctx: %+v", got)
	}
	// Available memory unread on a Mac: said, not shown as zero.
	unread := mac
	unread.Memory.AvailableKnown, unread.Memory.Available = false, 0
	f = FitGGUF(small, 397<<20, unread, TargetCtx)
	if !f.FreeUnread || strings.Contains(FreeText(f), "0 B") || !strings.Contains(FreeText(f), "unknown") {
		t.Errorf("free unread: %+v %q", f, FreeText(f))
	}
}
