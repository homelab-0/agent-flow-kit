package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

func fakeGPU(t *testing.T, u hw.Use) *int {
	t.Helper()
	oldRead, oldOwners := readGPUUse, gpuOwners
	var samples int
	readGPUUse = func(_ context.Context, n int, _ time.Duration) hw.Use { samples = n; return u }
	gpuOwners = func(ps []hw.GPUProc) []localengine.Owner {
		out := make([]localengine.Owner, len(ps))
		for i, p := range ps {
			switch p.Name {
			case "ollama":
				out[i] = localengine.Owner{Kind: localengine.OwnerEngine, Label: "Ollama, not started by AFK"}
			default:
				out[i] = localengine.Owner{Kind: localengine.OwnerOther, Label: "another program (graphics)"}
			}
		}
		return out
	}
	t.Cleanup(func() { readGPUUse, gpuOwners = oldRead, oldOwners })
	return &samples
}

func forgeUse() hw.Use {
	g := hw.GPUUse{GPU: hw.GPU{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5090", Source: "nvidia-smi", VRAMTotal: 32607 << 20, VRAMUsed: 15000 << 20, VRAMKnown: true, UsedKnown: true, Util: 10, UtilKnown: true},
		UtilAvg: 40, UtilMax: 70, UtilReads: 3, ProcsKnown: true, ProcsSource: "nvidia-smi pmon",
		Procs: []hw.GPUProc{
			{PID: 4411, Name: "Game", Kind: "compute+graphics", Mem: 6020 << 20, MemKnown: true, Util: 61, UtilKnown: true},
			{PID: 9001, Name: "ollama", Kind: "compute", Mem: 5300 << 20, MemKnown: true, Util: 0, UtilKnown: true},
			{PID: 1830, Name: "Xorg", Kind: "graphics", Mem: 412 << 20, MemKnown: true, Util: 2, UtilKnown: true},
		},
		Unlisted: 3268 << 20, UnlistedKnown: true}
	apple := hw.GPUUse{GPU: hw.GPU{Vendor: "apple", Name: "Apple M1 Pro GPU", Source: "sysctl", Unified: true, Util: 9, UtilKnown: true}, UtilAvg: 9, UtilMax: 9, UtilReads: 1, Procs: []hw.GPUProc{}}
	return hw.Use{Schema: hw.UseSchema, Samples: 3, SpanMS: 2100, GPUs: []hw.GPUUse{g, apple}}
}

func TestLocalGPUText(t *testing.T) {
	n := fakeGPU(t, forgeUse())
	out, errs, code := runLocal("gpu")
	if code != 0 || errs != "" {
		t.Fatalf("code %d: %s", code, errs)
	}
	if *n != 3 {
		t.Errorf("samples %d", *n)
	}
	for _, want := range []string{
		"NVIDIA GeForce RTX 5090 (nvidia-smi)",
		"busy 40% on average, 70% at most, over 3 reads in 2.1 s",
		"memory: 14.6 GiB of 31.8 GiB in use",
		"4411  Game",
		"Ollama, not started by AFK",
		"not listed  3.2 GiB",
		"Other programs: 2 programs, 63% of the cores, 6.3 GiB",
		"Apple M1 Pro GPU (sysctl)",
		"busy 9% (one read)",
		"macOS doesn't say which program uses the GPU",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLocalGPUJSONOnce(t *testing.T) {
	n := fakeGPU(t, forgeUse())
	out, _, code := runLocal("gpu", "--once", "--json")
	if code != 0 || *n != 1 {
		t.Fatalf("code %d samples %d", code, *n)
	}
	var v gpuNowView
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Schema != GPUNowSchema || len(v.GPUs) != 2 {
		t.Fatalf("%+v", v)
	}
	g := v.GPUs[0]
	if len(g.Owners) != 3 || g.Owners[1].Kind != "engine" || !g.Others.UtilKnown || g.Others.Util != 63 || g.Others.Mem != 6432<<20 || g.Others.Programs != 2 {
		t.Errorf("gpu %+v", g)
	}
	if a := v.GPUs[1]; a.ProcsKnown || a.Others.UtilKnown || a.Others.MemKnown || a.Owners == nil {
		t.Errorf("apple %+v", a)
	}
	if !strings.Contains(out, `"procs_source": "nvidia-smi pmon"`) {
		t.Error("JSON keeps the GPU's fields flat")
	}
}

func TestLocalGPUPartialList(t *testing.T) {
	u := forgeUse()
	u.GPUs[0].ProcsSource = "nvidia-smi (compute programs only)"
	u.GPUs[0].Procs = u.GPUs[0].Procs[1:2] // ollama only
	fakeGPU(t, u)
	out, _, _ := runLocal("gpu", "--once")
	if !strings.Contains(out, "Other programs: none listed, but the list can't show every program") || !strings.Contains(out, "graphics programs (games, the desktop) aren't listed") {
		t.Errorf("partial list said as complete:\n%s", out)
	}
	u.GPUs[0].Procs = append(u.GPUs[0].Procs, hw.GPUProc{PID: 5, Name: "comfy", Mem: 1 << 30, MemKnown: true})
	fakeGPU(t, u)
	if out, _, _ := runLocal("gpu", "--once"); !strings.Contains(out, "Other programs: at least 1 program") {
		t.Errorf("floor not said:\n%s", out)
	}
}

func TestLocalGPUBadOption(t *testing.T) {
	fakeGPU(t, forgeUse())
	if _, errs, code := runLocal("gpu", "--watch"); code != 2 || !strings.Contains(errs, `unknown option "--watch"`) {
		t.Errorf("%d %q", code, errs)
	}
	if out, _, code := runLocal("gpu", "--help"); code != 0 || !strings.Contains(out, "Usage: afk local gpu") {
		t.Errorf("%d %q", code, out)
	}
}
