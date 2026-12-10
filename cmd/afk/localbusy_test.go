package main

import (
	"context"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

func busyGPU(util, reads int, procs []hw.GPUProc, owners []localengine.Owner) gpuNow {
	g := gpuNow{GPUUse: hw.GPUUse{UtilAvg: util, UtilReads: reads, Procs: procs, ProcsKnown: procs != nil}, Owners: owners}
	g.GPU.VRAMTotal, g.GPU.VRAMUsed, g.GPU.VRAMKnown, g.GPU.UsedKnown = 32<<30, 20<<30, true, true
	g.Others = others(g)
	return g
}

var (
	ownOther  = localengine.Owner{Kind: localengine.OwnerOther, Label: "another program"}
	ownEngine = localengine.Owner{Kind: "engine", Label: "Ollama, not started by AFK"}
	ownVLLM   = localengine.Owner{Kind: "afk", Label: "afk-x, run by AFK"}
)

func TestOthersUtilAndRoom(t *testing.T) {
	no := func() bool { return false }
	yes := func() bool { return true }
	// Each program's figure, capped by the GPU's average.
	g := busyGPU(60, 4, []hw.GPUProc{
		{PID: 1, Name: "game.exe", Util: 70, UtilKnown: true, Mem: 6 << 30, MemKnown: true},
		{PID: 2, Name: "ollama", Util: 5, UtilKnown: true, Mem: 10 << 30, MemKnown: true},
	}, []localengine.Owner{ownOther, ownEngine})
	if u, ok, why := othersUtil(g, yes); !ok || u != 60 || why != "game.exe 70%" {
		t.Errorf("per program: %d %v %q", u, ok, why)
	}
	// 32 total - 20 used + 10 Ollama holds.
	if room, ok := gpuRoom(g); !ok || room != 22<<30 {
		t.Errorf("room %d %v", room>>30, ok)
	}
	// Ollama read holding more than the card's use now: it let go (and
	// something else may have taken it) between the reads.
	used := g.VRAMUsed
	g.VRAMUsed = 8 << 30
	if _, ok := gpuRoom(g); ok {
		t.Error("room from reads that disagree")
	}
	g.VRAMUsed = used
	// vLLM keeps what it took: its memory isn't room.
	g.Owners = []localengine.Owner{ownOther, ownVLLM}
	if room, ok := gpuRoom(g); !ok || room != 12<<30 {
		t.Errorf("room beside vLLM %d %v", room>>30, ok)
	}
	// A list that hides other users' programs: room unknown.
	g.ProcsPartial = true
	if _, ok := gpuRoom(g); ok {
		t.Error("room from a partial list")
	}
	// No per-program figures: the GPU's average, unless an engine is on
	// it or an AFK run uses a local model.
	g = busyGPU(55, 4, []hw.GPUProc{{PID: 1, Name: "blender", MemKnown: true, Mem: 1 << 30}}, []localengine.Owner{ownOther})
	if u, ok, why := othersUtil(g, no); !ok || u != 55 || why != "blender" {
		t.Errorf("whole card: %d %v %q", u, ok, why)
	}
	if _, ok, _ := othersUtil(g, yes); ok {
		t.Error("counted AFK's own run as another program's")
	}
	// Every program listed, only the engine on it: nobody else.
	g = busyGPU(55, 4, []hw.GPUProc{{PID: 2, Name: "ollama"}}, []localengine.Owner{ownEngine})
	if u, ok, _ := othersUtil(g, no); !ok || u != 0 {
		t.Errorf("engine alone: %d %v", u, ok)
	}
	// A list that leaves graphics programs out: the engine's share and
	// a game's can't be told apart.
	g.ProcsSource, g.ProcsPartial = "compute programs only", true
	g.Others = others(g)
	if _, ok, _ := othersUtil(g, no); ok {
		t.Error("counted an engine's use as another program's")
	}
	if _, ok := gpuRoom(g); ok {
		t.Error("room with an engine's memory unknown")
	}
	// Programs not listed (macOS): the average, with that said.
	g = busyGPU(40, 4, nil, nil)
	if u, ok, why := othersUtil(g, no); !ok || u != 40 || why != "which programs isn't known" {
		t.Errorf("unlisted: %d %v %q", u, ok, why)
	}
	if _, ok := gpuRoom(g); ok {
		t.Error("room without a program list")
	}
	g.GPU.Unified = true
	if _, ok := gpuRoom(g); ok {
		t.Error("room on unified memory")
	}
	// Nothing read.
	if _, ok, _ := othersUtil(busyGPU(0, 0, nil, nil), no); ok {
		t.Error("no reads")
	}
}

func TestGPUBusyKeptAndMax(t *testing.T) {
	reads := 0
	oldRead, oldRuns := busyRead, busyAFKRuns
	t.Cleanup(func() { busyRead, busyAFKRuns = oldRead, oldRuns; busyKept.at, busyKept.b = time.Time{}, nil })
	busyKept.at = time.Time{}
	busyAFKRuns = func() bool { return false }
	busyRead = func(context.Context) gpuNowView {
		reads++
		return gpuNowView{GPUs: []gpuNow{busyGPU(10, 4, nil, nil), busyGPU(80, 4, nil, nil)}}
	}
	b := gpuBusy(context.Background())
	if b == nil || !b.Busy() || b.Util != 80 || b.RoomKnown {
		t.Fatalf("%+v", b)
	}
	// Another AFK process finds the read kept.
	dir := t.TempDir()
	oldPath := busyPath
	busyPath = func() string { return dir + "/gpu-busy.json" }
	t.Cleanup(func() { busyPath = oldPath })
	busyKeepFile(b)
	if got, _, ok := busyFile(); !ok || got.Util != 80 {
		t.Errorf("kept file: %+v %v", got, ok)
	}
	busyPath = oldPath
	if gpuBusy(context.Background()) != b || reads != 1 {
		t.Errorf("read again within %s: %d", busyKeep, reads)
	}
	busyKept.at = time.Now().Add(-busyKeep)
	busyRead = func(context.Context) gpuNowView { reads++; return gpuNowView{} }
	if gpuBusy(context.Background()) != nil || reads != 2 {
		t.Error("no GPU read")
	}
}

// A GPU in the CPU beside a discrete one: its desktop use doesn't count.
func TestGPUBusySkipsIntegrated(t *testing.T) {
	oldRead, oldRuns := busyRead, busyAFKRuns
	t.Cleanup(func() { busyRead, busyAFKRuns = oldRead, oldRuns; busyKept.at, busyKept.b = time.Time{}, nil })
	busyKept.at = time.Time{}
	busyAFKRuns = func() bool { return false }
	igpu := busyGPU(90, 4, nil, nil)
	igpu.GPU.Integrated = true
	dgpu := busyGPU(5, 4, []hw.GPUProc{}, []localengine.Owner{})
	busyRead = func(context.Context) gpuNowView { return gpuNowView{GPUs: []gpuNow{igpu, dgpu}} }
	b := gpuBusy(context.Background())
	if b == nil || b.Busy() || !b.RoomKnown || b.Room != 12<<30 || b.Total != 32<<30 {
		t.Fatalf("%+v", b)
	}
	// A cut-short read is no read.
	busyKept.at = time.Time{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if gpuBusy(ctx) != nil {
		t.Error("used a cut-short read")
	}
}
