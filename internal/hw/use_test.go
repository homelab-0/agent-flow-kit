package hw

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pmonOut is nvidia-smi pmon -c 1 -s um as a 620 driver prints it: a
// desktop, a game and an engine on GPU 0, and an idle line.
const pmonOut = `# gpu         pid   type     sm    mem    enc    dec    jpg    ofa     fb   ccpm    command
# Idx           #    C/G      %      %      %      %      %      %     MB     MB    name
    0       1830     G      2      1      -      -      -      -    412      0    Xorg
    0       4411   C+G     61     30      -      -      -      -   6020      0    Game Main.exe
    0       9001     C      -      -      -      -      -      -   5300      0    ollama
    1          -     -      -      -      -      -      -      -      -      -    -
`

// freeAfter is the free MiB nvidia-smi gives when asked again after the
// programs are listed.
var freeAfter = "17607"

func useEnv(t *testing.T, utils []string, pmon string, pmonErr error) (Env, *[]string) {
	t.Helper()
	e, ran := forgeLike(t)
	run := e.Run
	n := 0
	e.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch {
		case name == "nvidia-smi" && len(args) > 0 && args[0] == "pmon":
			*ran = append(*ran, name+" "+strings.Join(args, " "))
			return []byte(pmon), pmonErr
		case name == "nvidia-smi" && len(args) > 0 && strings.HasPrefix(args[0], "--query-gpu=index,pci.bus_id,utilization.gpu"):
			*ran = append(*ran, name+" "+strings.Join(args, " "))
			n++
			return []byte("0, 00000000:01:00.0, " + utils[n] + "\n"), nil
		case name == "nvidia-smi" && len(args) > 0 && args[0] == "--query-gpu=index,pci.bus_id,memory.total,memory.free":
			*ran = append(*ran, name+" "+strings.Join(args, " "))
			return []byte("0, 00000000:01:00.0, 32607, " + freeAfter + "\n"), nil
		case name == "nvidia-smi" && len(args) > 0 && strings.HasPrefix(args[0], "--query-gpu="):
			*ran = append(*ran, name+" "+strings.Join(args, " "))
			return []byte("0, NVIDIA GeForce RTX 5090, 32607, 15000, 620.73.04, 12.0, 00000000:01:00.0, 17607, " + utils[0] + "\n"), nil
		case name == "nvidia-smi" && len(args) > 0 && strings.HasPrefix(args[0], "--query-compute-apps="):
			*ran = append(*ran, name+" "+strings.Join(args, " "))
			return []byte("00000000:01:00.0, 9001, 5300, /usr/local/bin/ollama\n00000000:01:00.0, 77, 100, [Insufficient Permissions]\n00000000:01:00.0, 78, 100, /opt/LM Studio/lms\n"), nil
		}
		return run(ctx, name, args...)
	}
	return e, ran
}

func TestReadUseNVIDIA(t *testing.T) {
	e, _ := useEnv(t, []string{"10", "70", "40"}, pmonOut, nil)
	u := ReadUse(context.Background(), e, 3, time.Millisecond)
	if u.Schema != UseSchema || u.Samples != 3 {
		t.Fatalf("schema %q samples %d", u.Schema, u.Samples)
	}
	var g *GPUUse
	for i := range u.GPUs {
		if u.GPUs[i].Vendor == "nvidia" {
			g = &u.GPUs[i]
		}
	}
	if g == nil {
		t.Fatal("no NVIDIA GPU")
	}
	if g.UtilReads != 3 || g.UtilAvg != 40 || g.UtilMax != 70 || g.Util != 10 {
		t.Errorf("util reads %d avg %d max %d first %d", g.UtilReads, g.UtilAvg, g.UtilMax, g.Util)
	}
	if !g.ProcsKnown || g.ProcsSource != "nvidia-smi pmon" || len(g.Procs) != 3 {
		t.Fatalf("procs %+v", g.Procs)
	}
	// Most memory first; a name with spaces kept whole.
	if p := g.Procs[0]; p.PID != 4411 || p.Name != "Game Main.exe" || p.Kind != "compute+graphics" || p.Mem != 6020<<20 || !p.UtilKnown || p.Util != 61 {
		t.Errorf("first %+v", p)
	}
	if p := g.Procs[2]; p.Name != "Xorg" || p.Kind != "graphics" {
		t.Errorf("last %+v", p)
	}
	// "-" in pmon's sm column is a program that did nothing.
	if p := g.Procs[1]; !p.UtilKnown || p.Util != 0 {
		t.Errorf("idle %+v", p)
	}
	// used 15000 MiB (32607 - 17607 free) less 412+6020+5300.
	if !g.UnlistedKnown || g.Unlisted != (15000-412-6020-5300)<<20 {
		t.Errorf("unlisted %v %d", g.UnlistedKnown, g.Unlisted>>20)
	}
}

func TestReadUseNamesFromKernel(t *testing.T) {
	e, _ := useEnv(t, []string{"1"}, "# gpu pid type sm fb command\n# Idx # C/G % MB name\n 0 4242 G - 80 1Passw\n", nil)
	if err := os.MkdirAll(filepath.Join(e.Root, "proc", "4242"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.Root, "proc", "4242", "comm"), []byte("1password\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u := ReadUse(context.Background(), e, 1, 0)
	for _, g := range u.GPUs {
		if g.Vendor == "nvidia" && (len(g.Procs) != 1 || g.Procs[0].Name != "1password") {
			t.Errorf("procs %+v", g.Procs)
		}
	}
}

func TestReadUseUnlistedFromFreshRead(t *testing.T) {
	// A model unloaded while the reads ran: the remainder uses the used
	// memory read after the list, not the first read's.
	old := freeAfter
	freeAfter = "20607" // 12000 MiB used now
	t.Cleanup(func() { freeAfter = old })
	e, _ := useEnv(t, []string{"10"}, pmonOut, nil)
	u := ReadUse(context.Background(), e, 1, 0)
	for _, g := range u.GPUs {
		if g.Vendor == "nvidia" && (!g.UnlistedKnown || g.Unlisted != (12000-412-6020-5300)<<20 || g.VRAMUsed != 12000<<20) {
			t.Errorf("unlisted %d used %d", g.Unlisted>>20, g.VRAMUsed>>20)
		}
	}
}

func TestReadUseFallsBackToComputeApps(t *testing.T) {
	e, _ := useEnv(t, []string{"5"}, "", errors.New("pmon not supported"))
	u := ReadUse(context.Background(), e, 1, 0)
	for _, g := range u.GPUs {
		if g.Vendor != "nvidia" {
			continue
		}
		if !g.ProcsKnown || !strings.Contains(g.ProcsSource, "compute programs only") || len(g.Procs) != 3 {
			t.Fatalf("procs %+v source %q", g.Procs, g.ProcsSource)
		}
		if p := g.Procs[0]; p.Name != "ollama" || p.PID != 9001 || p.Mem != 5300<<20 {
			t.Errorf("proc %+v", p)
		}
		if g.Procs[1].Name != "(name not given)" || g.Procs[2].Name != "lms" {
			t.Errorf("names %q %q", g.Procs[1].Name, g.Procs[2].Name)
		}
		if g.UtilReads != 1 || g.UtilAvg != 5 {
			t.Errorf("one read: %d %d", g.UtilReads, g.UtilAvg)
		}
		return
	}
	t.Fatal("no NVIDIA GPU")
}

func TestReadUseNoProcsList(t *testing.T) {
	e, _ := useEnv(t, []string{"[N/A]"}, "", errors.New("no"))
	run := e.Run
	e.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "nvidia-smi" && len(args) > 0 && strings.HasPrefix(args[0], "--query-compute-apps=") {
			return nil, errors.New("no")
		}
		return run(ctx, name, args...)
	}
	u := ReadUse(context.Background(), e, 1, 0)
	for _, g := range u.GPUs {
		if g.Vendor == "nvidia" && (g.ProcsKnown || g.UtilKnown || g.UtilReads != 0 || g.UnlistedKnown) {
			t.Errorf("nothing should be known: %+v", g)
		}
	}
	if !contains(u.Notes, "nvidia-smi didn't list the programs on the NVIDIA GPUs, so who is using them is unknown") {
		t.Errorf("notes %q", u.Notes)
	}
}

func TestReadUseAMD(t *testing.T) {
	e, _ := useEnv(t, []string{"0", "0"}, pmonOut, nil)
	w := func(p, s string) {
		t.Helper()
		full := filepath.Join(e.Root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, p string) {
		t.Helper()
		full := filepath.Join(e.Root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, full); err != nil {
			t.Fatal(err)
		}
	}
	w("sys/class/drm/card2/device/gpu_busy_percent", "37\n")
	// pid 500: two files of one client on the iGPU and a second client.
	link("/dev/dri/renderD129", "proc/500/fd/7")
	link("/dev/dri/renderD129", "proc/500/fd/8")
	link("/dev/dri/renderD129", "proc/500/fd/9")
	link("/tmp/x", "proc/500/fd/3")
	info := "pos:\t0\nflags:\t02\ndrm-driver:\tamdgpu\ndrm-pdev:\t0000:78:00.0\ndrm-client-id:\t%s\ndrm-memory-vram:\t%s KiB\n"
	w("proc/500/fdinfo/7", strings.Replace(strings.Replace(info, "%s", "11", 1), "%s", "2048", 1))
	w("proc/500/fdinfo/8", strings.Replace(strings.Replace(info, "%s", "11", 1), "%s", "2048", 1))
	w("proc/500/fdinfo/9", strings.Replace(strings.Replace(info, "%s", "12", 1), "%s", "1024", 1))
	w("proc/500/comm", "comfyui\n")
	u := ReadUse(context.Background(), e, 2, time.Millisecond)
	for _, g := range u.GPUs {
		if g.Vendor != "amd" {
			continue
		}
		if !g.UtilKnown || g.Util != 37 || g.UtilReads != 2 || g.UtilAvg != 37 {
			t.Errorf("util %+v", g)
		}
		if !g.ProcsKnown || len(g.Procs) != 1 || g.Procs[0].Mem != 3072<<10 || g.Procs[0].Name != "comfyui" || g.Procs[0].PID != 500 {
			t.Errorf("procs %+v", g.Procs)
		}
		// used 40 MiB, listed 3 MiB.
		if !g.UnlistedKnown || g.Unlisted != 41943040-3072<<10 {
			t.Errorf("unlisted %d", g.Unlisted)
		}
		return
	}
	t.Fatal("no AMD GPU")
}

func TestReadUseAMDNoFigures(t *testing.T) {
	// A kernel without the standard fdinfo keys (or nobody on the card):
	// who uses it is unknown, never "none".
	e, _ := useEnv(t, []string{"0"}, pmonOut, nil)
	u := ReadUse(context.Background(), e, 1, 0)
	for _, g := range u.GPUs {
		if g.Vendor == "amd" && (g.ProcsKnown || g.UnlistedKnown) {
			t.Errorf("AMD list should be unknown: %+v", g)
		}
	}
	if !strings.Contains(strings.Join(u.Notes, "\n"), "older than 5.19") {
		t.Errorf("notes %q", u.Notes)
	}
}

func TestUnlistedOverCount(t *testing.T) {
	g := GPUUse{GPU: GPU{VRAMKnown: true, UsedKnown: true, VRAMUsed: 100}, ProcsKnown: true, Procs: []GPUProc{{Mem: 80, MemKnown: true}, {Mem: 80, MemKnown: true}}}
	unlisted(&g)
	if g.UnlistedKnown {
		t.Error("shared memory counted twice must not give a figure")
	}
}

func TestParsePmonOldDriver(t *testing.T) {
	// Older drivers have fewer columns and no fb with -s u alone.
	ps, ok := parsePmon("# gpu        pid  type    sm   mem   enc   dec   command\n# Idx          #   C/G     %     %     %     %   name\n    0      77     C    12     3     -     -   python3\n")
	if !ok || len(ps) != 1 || ps[0].PID != 77 || ps[0].MemKnown || ps[0].Util != 12 || ps[0].Name != "python3" || ps[0].index != 0 {
		t.Fatalf("%+v %v", ps, ok)
	}
	if _, ok := parsePmon("Failed to initialize NVML\n"); ok {
		t.Error("no header must not be a list")
	}
}

func TestParseIOAccel(t *testing.T) {
	s := `+-o AGXAcceleratorG13X  <class AGXAcceleratorG13X, id 0x100000441>
    {
      "PerformanceStatistics" = {"In use system memory (driver)"=0,"Alloc system memory"=1234,"Tiler Utilization %"=4,"Renderer Utilization %"=8,"Device Utilization %"=9,"In use system memory"=987654}
    }`
	a, ok := parseIOAccel(s)
	if !ok || a.util != 9 {
		t.Fatalf("%+v %v", a, ok)
	}
	if _, ok := parseIOAccel("nothing"); ok {
		t.Error("no figure")
	}
}

func TestPercent(t *testing.T) {
	for in, want := range map[string]int{"0": 0, " 55 ": 55, "100 %": 100} {
		if v, ok := percent(in); !ok || v != want {
			t.Errorf("%q: %d %v", in, v, ok)
		}
	}
	for _, in := range []string{"[N/A]", "-", "101", "-3", ""} {
		if _, ok := percent(in); ok {
			t.Errorf("%q should not read", in)
		}
	}
}

func TestBusyText(t *testing.T) {
	if (GPU{}).Busy() != "" {
		t.Error("unknown")
	}
	if s := (GPU{Util: 0, UtilKnown: true}).Busy(); s != "busy 0%" {
		t.Error(s)
	}
}
