package hw

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// forgeLike is a Linux machine with one RTX 5090 and an AMD integrated
// GPU, as Josh's PC reads.
func forgeLike(t *testing.T) (Env, *[]string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home", "dev")
	w := func(p, s string) {
		t.Helper()
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("proc/cpuinfo", strings.Repeat("processor\t: 0\nmodel name\t: AMD Ryzen 9 9950X3D 16-Core Processor\nflags\t\t: fpu sse avx2 avx512f avx_vnni\nphysical id\t: 0\ncore id\t\t: 0\n\n", 1)+
		"processor\t: 1\nmodel name\t: AMD Ryzen 9 9950X3D 16-Core Processor\nphysical id\t: 0\ncore id\t\t: 1\n\n")
	w("sys/devices/system/cpu/online", "0-7\n")
	w("sys/devices/system/cpu/present", "0-7\n")
	w("proc/meminfo", "MemTotal:       95420000 kB\nMemFree:        52000000 kB\nMemAvailable:   79900000 kB\n")
	w("proc/self/cgroup", "0::/user.slice/user-1000.slice/session-1.scope\n")
	w("sys/fs/cgroup/user.slice/cpu.max", "max 100000\n")
	// card0: simpledrm (no PCI slot); card1: the NVIDIA card; card2: the
	// AMD iGPU with 512 MiB of its own.
	w("sys/class/drm/card0/device/vendor", "0x0000\n")
	w("sys/class/drm/card0/device/uevent", "DRIVER=simple-framebuffer\n")
	w("sys/class/drm/card1/device/vendor", "0x10de\n")
	w("sys/class/drm/card1/device/uevent", "DRIVER=nvidia\nPCI_SLOT_NAME=0000:01:00.0\n")
	w("sys/class/drm/card2/device/vendor", "0x1002\n")
	w("sys/class/drm/card2/device/uevent", "DRIVER=amdgpu\nPCI_SLOT_NAME=0000:78:00.0\n")
	w("sys/class/drm/card2/device/mem_info_vram_total", "536870912\n")
	w("sys/class/drm/card2/device/mem_info_vram_used", "41943040\n")
	w("sys/class/drm/card2-DP-1/status", "connected\n")
	w("var/lib/ollama/blobs/x", "")
	w("etc/cdi/nvidia.yaml", "cdiVersion: 0.6.0\n")
	if err := os.MkdirAll(filepath.Join(home, ".cache", "huggingface"), 0o755); err != nil {
		t.Fatal(err)
	}
	var ran []string
	tools := map[string]bool{"nvidia-smi": true, "lspci": true, "docker": true, "podman": true}
	e := Env{
		GOOS: "linux", GOARCH: "amd64", Root: root, Home: home,
		Getenv: func(string) string { return "" },
		LookPath: func(n string) (string, error) {
			if tools[n] {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		},
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, name+" "+strings.Join(args, " "))
			switch {
			case name == "nvidia-smi" && len(args) == 0:
				return []byte("+---\n| NVIDIA-SMI 620.73.04   KMD Version: 620.73.04   CUDA UMD Version: 13.5 |\n"), nil
			case name == "nvidia-smi":
				return []byte("0, NVIDIA GeForce RTX 5090, 32607, 3006, 620.73.04, 12.0, 00000000:01:00.0\n"), nil
			case name == "lspci" && args[len(args)-1] == "0000:78:00.0":
				return []byte(`78:00.0 "VGA compatible controller" "Advanced Micro Devices, Inc. [AMD/ATI]" "Granite Ridge [Radeon 610M]" -rc5 "Micro-Star" "Device 7e51"` + "\n"), nil
			}
			return nil, errors.New("unexpected " + name)
		},
		Statfs: func(p string) (int64, int64, uint64, error) {
			return 2300 << 30, 2500 << 30, 1, nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC) },
	}
	return e, &ran
}

func TestProbeForgeLike(t *testing.T) {
	e, _ := forgeLike(t)
	m := Probe(context.Background(), e)
	if m.Schema != Schema || m.OS != "linux" {
		t.Fatalf("header: %+v", m)
	}
	if len(m.GPUs) != 2 {
		t.Fatalf("want 2 GPUs (the NVIDIA card once, the AMD iGPU), got %+v", m.GPUs)
	}
	nv := m.GPUs[0]
	if nv.Vendor != "nvidia" || nv.Name != "NVIDIA GeForce RTX 5090" || nv.VRAMTotal != 32607<<20 || nv.VRAMUsed != 3006<<20 || !nv.Counts {
		t.Errorf("nvidia: %+v", nv)
	}
	if nv.CUDA != "13.5" || nv.Driver != "620.73.04" || nv.Compute != "12.0" || nv.Index != 0 {
		t.Errorf("nvidia details: %+v", nv)
	}
	amd := m.GPUs[1]
	if amd.Vendor != "amd" || amd.Name != "AMD Granite Ridge [Radeon 610M]" || amd.Counts || amd.VRAMTotal != 512<<20 || !strings.Contains(amd.Why, "under 4 GiB") {
		t.Errorf("amd iGPU should be listed and not counted: %+v", amd)
	}
	if best, ok := Best(m.GPUs); !ok || best.Name != nv.Name {
		t.Errorf("best: %+v %v", best, ok)
	}
	if m.CPU.Model != "AMD Ryzen 9 9950X3D 16-Core Processor" || m.CPU.Cores != 2 || m.CPU.Online != 8 || m.CPU.Present != 8 {
		t.Errorf("cpu: %+v", m.CPU)
	}
	if strings.Join(m.CPU.Features, ",") != "avx2,avx512f,avx_vnni" {
		t.Errorf("features: %v", m.CPU.Features)
	}
	if m.CPU.Limit != 0 {
		t.Errorf("cpu.max of max is no limit: %v", m.CPU.Limit)
	}
	if m.Memory.Total != 95420000<<10 || !m.Memory.AvailableKnown || m.Memory.Available != 79900000<<10 || m.Memory.Source != "/proc/meminfo" {
		t.Errorf("memory: %+v", m.Memory)
	}
	// Every folder sits on the one filesystem (Statfs says so), so one
	// disk, its folders named.
	if len(m.Disks) != 1 {
		t.Fatalf("disks: %+v", m.Disks)
	}
	d := m.Disks[0]
	if d.Paths[0] != e.Home || !contains(d.Paths, "/var/lib/ollama") || !contains(d.Labels, "Hugging Face cache") {
		t.Errorf("disk: %+v", d)
	}
	if contains(d.Paths, filepath.Join(e.Home, ".ollama", "models")) {
		t.Errorf("a folder that doesn't exist is listed: %+v", d)
	}
	if m.Containers.Docker == "" || m.Containers.Podman == "" || m.Containers.GPU != "CDI spec /etc/cdi/nvidia.yaml" {
		t.Errorf("containers: %+v", m.Containers)
	}
	if len(m.Notes) != 0 {
		t.Errorf("notes: %v", m.Notes)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestNVIDIACardWithoutTool(t *testing.T) {
	e, _ := forgeLike(t)
	look := e.LookPath
	e.LookPath = func(n string) (string, error) {
		if n == "nvidia-smi" {
			return "", errors.New("not found")
		}
		return look(n)
	}
	m := Probe(context.Background(), e)
	var nv *GPU
	for i := range m.GPUs {
		if m.GPUs[i].Vendor == "nvidia" {
			nv = &m.GPUs[i]
		}
	}
	if nv == nil || nv.VRAMKnown || nv.Counts || nv.Why != "its memory is unknown" {
		t.Fatalf("an NVIDIA card nvidia-smi can't read is listed with its memory unknown: %+v", m.GPUs)
	}
	if len(m.Notes) != 1 || !strings.Contains(m.Notes[0], "nvidia-smi") {
		t.Errorf("notes: %v", m.Notes)
	}
	if !strings.HasPrefix(nv.Name, "NVIDIA GPU (") {
		t.Errorf("name without lspci's answer: %q", nv.Name)
	}
}

func TestNVIDIASmiFails(t *testing.T) {
	e, _ := forgeLike(t)
	run := e.Run
	e.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "nvidia-smi" {
			return nil, errors.New("exit status 9\nNVIDIA-SMI has failed")
		}
		return run(ctx, name, args...)
	}
	m := Probe(context.Background(), e)
	if len(m.Notes) != 1 || !strings.Contains(m.Notes[0], "didn't answer (exit status 9)") {
		t.Errorf("one note, nvidia-smi's own: %v", m.Notes)
	}
}

func TestParseNVIDIA(t *testing.T) {
	gs := parseNVIDIA("0, NVIDIA GB10, [N/A], [N/A], 580.95, 12.1, 0000000F:01:00.0\n1, Tesla T4, 15360, 0, 550.1, 7.5, [N/A]\n\ngarbage\n")
	if len(gs) != 2 {
		t.Fatalf("%+v", gs)
	}
	if !gs[0].Unified || gs[0].VRAMKnown {
		t.Errorf("GB10 shares system memory: %+v", gs[0])
	}
	judge(&gs[0])
	if !gs[0].Counts {
		t.Errorf("a unified GPU counts")
	}
	if gs[1].VRAMTotal != 15360<<20 || gs[1].PCI != "" {
		t.Errorf("T4: %+v", gs[1])
	}
	// memory.free, when given, sets used so the free figure is the
	// driver's own (it holds back a reserve neither figure counts).
	g := parseNVIDIA("0, NVIDIA GeForce RTX 5090, 32607, 2772, 620.73.04, 12.0, 00000000:01:00.0, 29355\n")
	if g[0].VRAMTotal-g[0].VRAMUsed != 29355<<20 {
		t.Errorf("free from memory.free: %d", (g[0].VRAMTotal-g[0].VRAMUsed)>>20)
	}
	// An [N/A] total on a part not known to share memory stays unknown.
	g = parseNVIDIA("0, NVIDIA RTX A6000, [N/A], [N/A], 550.1, 8.6, 0000:01:00.0\n")
	judge(&g[0])
	if g[0].Unified || g[0].VRAMKnown || g[0].Counts {
		t.Errorf("an unknown [N/A] card isn't guessed as unified: %+v", g[0])
	}
	if c := clean(strings.Repeat("é", 100)); utf8.RuneCountInString(c) != 80 || !utf8.ValidString(c) {
		t.Errorf("clean cuts by character: %q", c)
	}
	if parseCUDA("| NVIDIA-SMI 550.1  Driver Version: 550.1  CUDA Version: 12.4 |") != "12.4" {
		t.Error("old header")
	}
	if g := parseNVIDIA("0, \x1b[31mEvil\x07, 100, 1\n"); g[0].Name != "[31mEvil" {
		t.Errorf("control characters are dropped: %q", g[0].Name)
	}
}

func TestCgroupLimits(t *testing.T) {
	e, _ := forgeLike(t)
	w := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(e.Root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.Root, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("sys/fs/cgroup/user.slice/user-1000.slice/cpu.max", "400000 100000\n")
	w("sys/fs/cgroup/user.slice/cpu.max", "200000 100000\n")
	w("sys/fs/cgroup/user.slice/user-1000.slice/session-1.scope/memory.max", "8589934592\n")
	w("sys/fs/cgroup/user.slice/user-1000.slice/session-1.scope/memory.current", "6442450944\n")
	w("sys/fs/cgroup/user.slice/user-1000.slice/session-1.scope/memory.stat", "anon 4294967296\nfile 2147483648\ninactive_file 1073741824\n")
	w("sys/fs/cgroup/memory.max", "max\n")
	m := Probe(context.Background(), e)
	if !m.Memory.AvailableKnown || m.Memory.Available != 3<<30 {
		t.Errorf("available is what is left under the limit, droppable cache counted free: %v", m.Memory.Available)
	}
	if m.CPU.Limit != 2 {
		t.Errorf("the tightest quota wins: %v", m.CPU.Limit)
	}
	if m.Memory.Limit != 8<<30 {
		t.Errorf("memory limit: %v", m.Memory.Limit)
	}
	if !strings.Contains(m.Memory.Summary(), "limited to 8.0 GiB") || !strings.Contains(m.CPU.Summary(), "limited to 2.0 CPUs") {
		t.Errorf("summaries: %q / %q", m.Memory.Summary(), m.CPU.Summary())
	}
}

func TestCountList(t *testing.T) {
	for in, want := range map[string]int{"0-7": 8, "0-7,16-23\n": 16, "0": 1, "": 0, "3-1": 0, "x": 0} {
		if got := countList(in); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

func TestDarwin(t *testing.T) {
	e := Env{GOOS: "darwin", GOARCH: "arm64",
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name == "vm_stat" {
				return []byte(vmStat), nil
			}
			switch args[len(args)-1] {
			case "hw.memsize":
				return []byte("68719476736\n"), nil
			case "machdep.cpu.brand_string":
				return []byte("Apple M3 Max\n"), nil
			case "hw.physicalcpu":
				return []byte("16\n"), nil
			}
			return nil, errors.New("no")
		},
		LookPath: func(string) (string, error) { return "", errors.New("no") },
	}
	m := Probe(context.Background(), e)
	if len(m.GPUs) != 1 || m.GPUs[0].Name != "Apple M3 Max GPU" || !m.GPUs[0].Unified || !m.GPUs[0].Counts {
		t.Fatalf("gpus: %+v", m.GPUs)
	}
	if m.GPUs[0].Memory() != "shared with the machine" || m.GPUs[0].Shared() != "uses the machine's memory, up to a share macOS doesn't report" {
		t.Errorf("memory: %q", m.GPUs[0].Memory())
	}
	// vm_stat's free, inactive and speculative pages, 16 KiB each.
	if want := int64(120000+900000+8000) * 16384; m.Memory.Total != 64<<30 || !m.Memory.AvailableKnown || m.Memory.Available != want || m.Memory.Source != "sysctl, vm_stat free + inactive + speculative pages" {
		t.Errorf("memory: %+v, want %d available", m.Memory, want)
	}
	if m.GPUs[0].SharedLimit != 0 {
		t.Errorf("no limit was set: %+v", m.GPUs[0])
	}
	if m.CPU.Model != "Apple M3 Max" || m.CPU.Cores != 16 {
		t.Errorf("cpu: %+v", m.CPU)
	}
}

func TestNoGPU(t *testing.T) {
	e := Env{GOOS: "linux", Root: t.TempDir(), LookPath: func(string) (string, error) { return "", errors.New("no") }}
	m := Probe(context.Background(), e)
	if m.GPUs == nil || len(m.GPUs) != 0 || m.Disks == nil {
		t.Errorf("empty lists, not null: %+v", m)
	}
	if _, ok := Best(m.GPUs); ok {
		t.Error("no best GPU")
	}
	if m.Memory.Summary() != "unknown" {
		t.Errorf("memory with nothing read: %q", m.Memory.Summary())
	}
}

func TestFormat(t *testing.T) {
	for n, want := range map[int64]string{512 << 20: "512 MiB", 32607 << 20: "31.8 GiB", 2300 << 30: "2.2 TiB", 100: "100 B"} {
		if got := Bytes(n); got != want {
			t.Errorf("%d: %q want %q", n, got, want)
		}
	}
	g := GPU{VRAMTotal: 32 << 30, VRAMUsed: 3 << 30, VRAMKnown: true, UsedKnown: true, Driver: "1", CUDA: "13.5", Compute: "12.0"}
	if g.Memory() != "32.0 GiB · 29.0 GiB free" || g.Detail() != "driver 1 · CUDA 13.5 · compute 12.0" {
		t.Errorf("%q %q", g.Memory(), g.Detail())
	}
	if ShortName("NVIDIA GeForce RTX 5090") != "RTX 5090" {
		t.Error("short name")
	}
}

func TestDiskSubvolumesAndHangs(t *testing.T) {
	e, _ := forgeLike(t)
	// btrfs subvolumes: different device ids, same pool.
	e.Statfs = func(p string) (int64, int64, uint64, error) {
		if strings.HasSuffix(p, "ollama") {
			return 2300 << 30, 2500 << 30, 2, nil
		}
		return 2300 << 30, 2500 << 30, 1, nil
	}
	if d := Probe(context.Background(), e).Disks; len(d) != 1 {
		t.Errorf("one pool is one row: %+v", d)
	}
	_, _, _, err := statfsWithin(func(string) (int64, int64, uint64, error) {
		time.Sleep(time.Second)
		return 0, 0, 0, nil
	}, "/x", 20*time.Millisecond)
	if err == nil {
		t.Error("a hung disk read gives up")
	}
}

func TestSecondNVIDIACardNotListed(t *testing.T) {
	e, _ := forgeLike(t)
	// sysfs has a second NVIDIA card that nvidia-smi didn't list.
	dir := filepath.Join(e.Root, "sys/class/drm/card9/device")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "vendor"), []byte("0x10de\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "uevent"), []byte("PCI_SLOT_NAME=0000:02:00.0\n"), 0o644)
	m := Probe(context.Background(), e)
	n := 0
	for _, g := range m.GPUs {
		if g.Vendor == "nvidia" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("the 5090 once, and the unlisted card with unknown memory: %+v", m.GPUs)
	}
	if pciKey("00000000:01:00.0") != pciKey("0000:01:00.0") {
		t.Error("PCI domains of both widths match")
	}
}

func TestCPUListsWithoutCpuinfo(t *testing.T) {
	e, _ := forgeLike(t)
	_ = os.Remove(filepath.Join(e.Root, "proc/cpuinfo"))
	_ = os.Remove(filepath.Join(e.Root, "proc/meminfo"))
	for p, v := range map[string]string{"sys/devices/system/cpu/online": "0-3\n", "sys/fs/cgroup/memory.max": "4294967296\n"} {
		full := filepath.Join(e.Root, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte(v), 0o644)
	}
	m := Probe(context.Background(), e)
	if m.CPU.Online != 4 {
		t.Errorf("online without cpuinfo: %+v", m.CPU)
	}
	if m.Memory.Limit != 4<<30 {
		t.Errorf("memory limit without meminfo: %+v", m.Memory)
	}
}

func TestUnlistedNVIDIAWithoutAddresses(t *testing.T) {
	e, _ := forgeLike(t)
	run := e.Run
	e.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "nvidia-smi" && len(args) > 0 {
			return []byte("0, NVIDIA GeForce RTX 5090, 32607, 3006, 620.73.04, 12.0, [N/A]\n"), nil
		}
		return run(ctx, name, args...)
	}
	dir := filepath.Join(e.Root, "sys/class/drm/card9/device")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vendor"), []byte("0x10de\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "uevent"), []byte("PCI_SLOT_NAME=0000:02:00.0\n"), 0o644)
	m := Probe(context.Background(), e)
	found := false
	for _, n := range m.Notes {
		if strings.Contains(n, "the other 1 can't be told apart") {
			found = true
		}
	}
	if !found {
		t.Errorf("an uncountable second card is reported: %v", m.Notes)
	}
}

const vmStat = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                              120000.
Pages active:                           1500000.
Pages inactive:                          900000.
Pages speculative:                         8000.
Pages throttled:                              0.
Pages wired down:                        400000.
Pages purgeable:                          30000.
"Translation faults":                 123456789.
`

// A wired limit somebody set is what the GPU may use; without vm_stat
// free memory stays unread.
func TestDarwinLimitAndNoVMStat(t *testing.T) {
	e := Env{GOOS: "darwin", GOARCH: "arm64",
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "sysctl" {
				return nil, errors.New("not here")
			}
			switch args[len(args)-1] {
			case "hw.memsize":
				return []byte("34359738368\n"), nil
			case "iogpu.wired_limit_mb":
				return []byte("24576\n"), nil
			case "machdep.cpu.brand_string":
				return []byte("Apple M4 Pro\n"), nil
			}
			return nil, errors.New("no")
		},
		LookPath: func(string) (string, error) { return "", errors.New("no") },
	}
	m := Probe(context.Background(), e)
	if m.Memory.AvailableKnown || m.Memory.Source != "sysctl" {
		t.Errorf("memory: %+v", m.Memory)
	}
	g := m.GPUs[0]
	if g.SharedLimit != 24<<30 || g.SharedUsedKnown || g.Memory() != "shared · up to 24.0 GiB" || g.Shared() != "may take up to 24.0 GiB of the machine's memory" || !g.Counts {
		t.Errorf("gpu: %+v %q %q", g, g.Memory(), g.Shared())
	}
}

func TestVMStatBad(t *testing.T) {
	for _, s := range []string{"", "Pages free: 1.\n", "Mach Virtual Memory Statistics: (page size of 0 bytes)\nPages free: 1.\n",
		"Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 1.\nPages inactive: x.\n",
		"Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 1.\n",
		"Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 1.\nPages inactive: 1.\nPages free: 2.\n",
		"Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 1.\nPages inactive: 1.\nPages speculative: -3.\n"} {
		if n, _, ok := parseVMStat(s); ok {
			t.Errorf("%q read as %d", s, n)
		}
	}
}

// An older vm_stat without a speculative line still reads, and says what
// it counted.
func TestVMStatNoSpeculative(t *testing.T) {
	n, src, ok := parseVMStat("Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: 10.\nPages inactive: 5.\nPages purgeable: 99.\n")
	if !ok || n != 15*4096 || src != "vm_stat free + inactive pages" {
		t.Errorf("%d %q %v", n, src, ok)
	}
}

// An AMD integrated GPU borrows system memory up to its GTT size: it
// counts when it is the only GPU, and not beside a card with its own.
// Every amdgpu card has a GTT size, so only the driver saying the GPU
// is part of the CPU makes it one.
func TestAMDIntegrated(t *testing.T) {
	e, _ := forgeLike(t)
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
	w("sys/class/drm/card2/device/drm/renderD129/dev", "226:129\n")
	fusion, asked := true, true
	e.AMDFusion = func(node string) (bool, bool) {
		if node != "renderD129" {
			t.Errorf("asked about %q", node)
		}
		return fusion, asked
	}
	w("sys/class/drm/card2/device/mem_info_gtt_total", "49283072000\n")
	w("sys/class/drm/card2/device/mem_info_gtt_used", "1073741824\n")
	m := Probe(context.Background(), e)
	var amd GPU
	for _, g := range m.GPUs {
		if g.Vendor == "amd" {
			amd = g
		}
	}
	if !amd.Unified || !amd.Integrated || amd.SharedLimit != 49283072000 || !amd.SharedUsedKnown || amd.SharedUsed != 1<<30 {
		t.Fatalf("amd: %+v", amd)
	}
	if amd.Counts || amd.Why != integratedWhy {
		t.Errorf("beside the RTX it isn't used: %+v", amd)
	}
	// Alone, it is what models run on.
	if err := os.RemoveAll(filepath.Join(e.Root, "sys/class/drm/card1")); err != nil {
		t.Fatal(err)
	}
	e.LookPath = func(n string) (string, error) {
		if n == "lspci" {
			return "/usr/bin/lspci", nil
		}
		return "", errors.New("no")
	}
	m = Probe(context.Background(), e)
	if len(m.GPUs) != 1 || !m.GPUs[0].Counts || m.GPUs[0].Memory() != "shared · up to 45.9 GiB" ||
		m.GPUs[0].Shared() != "512 MiB of its own · may take up to 45.9 GiB of the machine's memory, 1.0 GiB of it in use" {
		t.Fatalf("alone: %+v %q", m.GPUs, m.GPUs[0].Shared())
	}
	// A small discrete card has a GTT size too: the driver says it isn't
	// part of the CPU, and it stays a 512 MiB card. So does one the
	// driver couldn't be asked about.
	for _, c := range [][2]bool{{false, true}, {true, false}} {
		fusion, asked = c[0], c[1]
		m = Probe(context.Background(), e)
		if g := m.GPUs[0]; g.Unified || g.Integrated || g.SharedLimit != 0 || g.Counts || g.Memory() != "512 MiB · 472 MiB free" {
			t.Errorf("fusion %v asked %v: %+v", fusion, asked, g)
		}
		// Only a driver that couldn't be asked leaves a note.
		if said := strings.Contains(strings.Join(m.Notes, "|"), "couldn't ask the amdgpu driver"); said == asked {
			t.Errorf("fusion %v asked %v: notes %q", fusion, asked, m.Notes)
		}
	}
}

func TestWindowsAdapters(t *testing.T) {
	ads := []Adapter{
		{Name: "AMD Radeon RX 7900 XTX", HardwareID: `PCI\VEN_1002&DEV_744C&SUBSYS_0E3B1002&REV_C8`, Memory: 24 << 30},
		{Name: "Intel(R) UHD Graphics 770", HardwareID: `PCI\VEN_8086&DEV_4680`, Memory: 1 << 30},
		{Name: "NVIDIA GeForce RTX 4090", HardwareID: `PCI\VEN_10DE&DEV_2684`, Memory: 24 << 30},
		{Name: "Microsoft Remote Display Adapter", HardwareID: `RdpIdd_IndirectDisplay`},
	}
	e := Env{GOOS: "windows", GOARCH: "amd64", Adapters: func() []Adapter { return ads },
		LookPath: func(string) (string, error) { return "", errors.New("no") }}
	g := GPUs(context.Background(), e)
	if len(g) != 3 {
		t.Fatalf("gpus: %+v", g)
	}
	byV := map[string]GPU{}
	for _, x := range g {
		byV[x.Vendor] = x
	}
	if a := byV["amd"]; !a.Counts || a.VRAMTotal != 24<<30 || a.UsedKnown || a.Source != "Windows display driver" {
		t.Errorf("amd: %+v", a)
	}
	if n := byV["nvidia"]; !n.Counts || n.Name != "NVIDIA GeForce RTX 4090" {
		t.Errorf("nvidia without nvidia-smi: %+v", n)
	}
	if i := byV["intel"]; i.Counts {
		t.Errorf("intel 1 GiB: %+v", i)
	}
	// With nvidia-smi's list the NVIDIA adapter isn't listed twice.
	if got := probeWindowsGPUs(e, []GPU{{Vendor: "nvidia"}}); len(got) != 2 {
		t.Errorf("with nvidia-smi: %+v", got)
	}
}
