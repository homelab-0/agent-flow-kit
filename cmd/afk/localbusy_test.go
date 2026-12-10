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
	ownEngine = localengine.Owner{Kind: "engine", Label: "Ollama"}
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
	// 32 total - 20 used + 10 the engine holds.
	if room, ok := gpuRoom(g); !ok || room != 22<<30 {
		t.Errorf("room %d %v", room>>30, ok)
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
	if gpuBusy(context.Background()) != b || reads != 1 {
		t.Errorf("read again within %s: %d", busyKeep, reads)
	}
	busyKept.at = time.Now().Add(-busyKeep)
	busyRead = func(context.Context) gpuNowView { reads++; return gpuNowView{} }
	if gpuBusy(context.Background()) != nil || reads != 2 {
		t.Error("no GPU read")
	}
}
