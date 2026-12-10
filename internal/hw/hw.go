// Package hw reads the machine AFK runs on: its GPUs and their memory, the
// CPU, system memory, free disk where models are kept, and whether
// containers can reach the GPU. It is what the Local tab and `afk local
// hw` show, and what later decides which local models fit.
//
// Every figure is read from the machine, and says where it was read
// (nvidia-smi, /proc/meminfo, sysfs, ...). A figure no source gave is
// left unknown; nothing here is estimated. The package needs no cgo: it
// runs the vendors' own tools and reads the files the OS keeps.
package hw

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Schema is the version of the Machine record as `afk local hw --json`
// prints it.
const Schema = "afk-machine/1"

// MinModelVRAM is the least memory of its own a GPU needs to count for
// local models. Below it (an integrated GPU's carve-out, say) a GPU is
// listed but not counted.
const MinModelVRAM = 4 << 30

// Machine is everything read about this machine.
type Machine struct {
	Schema string `json:"schema"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	// ReadAt is when it was read.
	ReadAt     time.Time  `json:"read_at"`
	GPUs       []GPU      `json:"gpus"`
	CPU        CPU        `json:"cpu"`
	Memory     Memory     `json:"memory"`
	Disks      []Disk     `json:"disks"`
	Containers Containers `json:"containers"`
	// Notes are things the probe could not read and why, in words.
	Notes []string `json:"notes,omitempty"`
}

// GPU is one graphics card or accelerator.
type GPU struct {
	Vendor string `json:"vendor"` // nvidia, amd, intel, apple
	Name   string `json:"name"`
	// Index is the vendor tool's index (nvidia-smi's), -1 when it has none.
	Index int    `json:"index"`
	PCI   string `json:"pci,omitempty"`
	// VRAMTotal and VRAMUsed are bytes of the GPU's own memory; both are
	// 0 when VRAMKnown is false.
	VRAMTotal int64 `json:"vram_total,omitempty"`
	VRAMUsed  int64 `json:"vram_used,omitempty"`
	VRAMKnown bool  `json:"vram_known"`
	// UsedKnown is whether VRAMUsed was read (sysfs and nvidia-smi give
	// it; not every source does).
	UsedKnown bool `json:"used_known"`
	// Unified is a GPU that uses system memory as its own (Apple
	// silicon, NVIDIA GB10): its memory is the machine's RAM.
	Unified bool `json:"unified,omitempty"`
	// SharedLimit is how much of the machine's memory a unified GPU may
	// use, in bytes, where the OS says (an AMD integrated GPU's GTT
	// size, macOS's iogpu.wired_limit_mb when someone set it); 0 when
	// it wasn't read. SharedUsed is how much of that is in use, where
	// SharedUsedKnown.
	SharedLimit     int64 `json:"shared_limit,omitempty"`
	SharedUsed      int64 `json:"shared_used,omitempty"`
	SharedUsedKnown bool  `json:"shared_used_known,omitempty"`
	// Util is how busy the GPU was when read, in percent (nvidia-smi's
	// utilization.gpu, amdgpu's gpu_busy_percent, macOS's IOAccelerator
	// "Device Utilization %"), where UtilKnown. It is one moment's
	// figure: ReadUse samples it a few times.
	Util      int  `json:"util,omitempty"`
	UtilKnown bool `json:"util_known,omitempty"`
	// Integrated is a GPU built into the CPU that borrows system memory
	// (an AMD or Intel one). It counts only when no GPU with memory of
	// its own does.
	Integrated bool   `json:"integrated,omitempty"`
	Driver     string `json:"driver,omitempty"`
	CUDA       string `json:"cuda,omitempty"`
	// Compute is NVIDIA's compute capability ("12.0").
	Compute string `json:"compute,omitempty"`
	// Counts is whether the GPU counts for local models: enough memory
	// of its own (MinModelVRAM), or unified memory. A GPU whose memory
	// is unknown doesn't count.
	Counts bool `json:"counts"`
	// Why says why a GPU doesn't count, in words ("" when it does).
	Why    string `json:"why,omitempty"`
	Source string `json:"source"`
}

// CPU is the processor as this process sees it.
type CPU struct {
	Model string `json:"model,omitempty"`
	// Threads is how many CPUs this process may run on; Cores the
	// physical cores among the online ones (0 unknown).
	Threads int `json:"threads"`
	Cores   int `json:"cores,omitempty"`
	// Online and Present come from the kernel's own lists: CPUs that are
	// on, and CPUs the machine has (0 unknown). Present above Online
	// means some are switched off or not given to this machine.
	Online  int `json:"online,omitempty"`
	Present int `json:"present,omitempty"`
	// Limit is a container's CPU quota in CPUs (0 none).
	Limit float64 `json:"limit,omitempty"`
	// Features are the vector instructions that matter for running
	// models on the CPU: avx2, avx512f, avx_vnni, amx.
	Features []string `json:"features,omitempty"`
	Source   string   `json:"source"`
}

// Memory is the machine's RAM.
type Memory struct {
	Total int64 `json:"total,omitempty"`
	// Available is what the OS says new work can use without swapping
	// (Linux MemAvailable); AvailableKnown is false where the OS gives
	// no such figure.
	Available      int64 `json:"available,omitempty"`
	AvailableKnown bool  `json:"available_known"`
	// Limit is a container's memory limit (0 none).
	Limit  int64  `json:"limit,omitempty"`
	Source string `json:"source"`
}

// Disk is the free space on one filesystem, with the folders of interest
// on it.
type Disk struct {
	// Paths are the folders on this filesystem, first the one that
	// names it; Labels say what each is for, in the same order.
	Paths  []string `json:"paths"`
	Labels []string `json:"labels"`
	Free   int64    `json:"free"`
	Total  int64    `json:"total"`
	Source string   `json:"source"`
}

// Containers is whether containers can run models here.
type Containers struct {
	Docker string `json:"docker,omitempty"` // its path, "" when not found
	Podman string `json:"podman,omitempty"`
	// GPU is what shows containers can be given an NVIDIA GPU: the
	// NVIDIA container toolkit's command or a CDI spec ("" none found).
	GPU string `json:"gpu,omitempty"`
}

// Env is what the probe reads the machine through; tests replace it.
type Env struct {
	GOOS, GOARCH string
	// Quick skips nvidia-smi's second call (the CUDA version) for callers
	// that only want a GPU's name and memory.
	Quick bool
	// util asks quick probes for how busy each GPU is too (ReadUse).
	util bool
	// Root is prefixed to /proc, /sys and /etc paths ("" the real ones).
	Root string
	Home string
	// Run runs a command and returns its standard output.
	Run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	LookPath func(string) (string, error)
	Getenv   func(string) string
	// Statfs gives free and total bytes of the filesystem holding a
	// path, and an id that is the same for paths on the same one.
	Statfs func(path string) (free, total int64, dev uint64, err error)
	// MemTotal and MemAvail read system memory where there is no
	// /proc/meminfo (Windows); nil elsewhere.
	SysMem func() (total, avail int64, ok bool)
	// Adapters lists the display adapters Windows has present, with the
	// memory each driver reports; nil elsewhere.
	Adapters func() []Adapter
	// AMDFusion asks the amdgpu driver whether a card (its render node
	// under /dev/dri) is built into the CPU; ok is false when the driver
	// couldn't be asked. nil where there is no such driver.
	AMDFusion func(node string) (fusion, ok bool)
	Now       func() time.Time
}

// DefaultEnv reads the real machine.
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	return Env{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Home: home,
		Run:       run,
		LookPath:  exec.LookPath,
		Getenv:    os.Getenv,
		Statfs:    statfs,
		SysMem:    sysMem,
		Adapters:  adapters,
		AMDFusion: amdFusion,
		Now:       time.Now,
	}
}

// cmdTimeout bounds each vendor tool: nvidia-smi on a busy machine can
// take a second.
const cmdTimeout = 4 * time.Second

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	// A child that keeps the pipe open must not outlive the timeout.
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func (e Env) path(p string) string {
	if e.Root == "" {
		return p
	}
	return filepath.Join(e.Root, p)
}

func (e Env) read(p string) (string, bool) {
	b, err := os.ReadFile(e.path(p))
	if err != nil {
		return "", false
	}
	return string(b), true
}

// Probe reads the whole machine.
func Probe(ctx context.Context, e Env) Machine {
	m := Machine{Schema: Schema, OS: e.GOOS, Arch: e.GOARCH}
	if e.Now != nil {
		m.ReadAt = e.Now().UTC()
	}
	var notes []string
	m.GPUs, notes = probeGPUs(ctx, e)
	m.Notes = append(m.Notes, notes...)
	m.CPU = probeCPU(ctx, e)
	m.Memory = probeMemory(ctx, e)
	m.Disks = probeDisks(e)
	m.Containers = probeContainers(e)
	if m.GPUs == nil {
		m.GPUs = []GPU{}
	}
	if m.Disks == nil {
		m.Disks = []Disk{}
	}
	return m
}

// GPUs reads only the GPUs: what routing's card label needs, without
// the rest.
func GPUs(ctx context.Context, e Env) []GPU {
	g, _ := probeGPUs(ctx, e)
	return g
}

func probeGPUs(ctx context.Context, e Env) ([]GPU, []string) {
	var out []GPU
	var notes []string
	nv, note := probeNVIDIA(ctx, e)
	out = append(out, nv...)
	if note != "" {
		notes = append(notes, note)
	}
	switch e.GOOS {
	case "linux":
		pci, n := probeSysfsGPUs(ctx, e, nv)
		out = append(out, pci...)
		// When nvidia-smi itself failed its note already says why the
		// NVIDIA cards have no memory figure.
		if note == "" {
			notes = append(notes, n...)
		}
	case "darwin":
		out = append(out, probeAppleGPU(ctx, e)...)
	case "windows":
		out = append(out, probeWindowsGPUs(e, nv)...)
	}
	for i := range out {
		judge(&out[i])
	}
	judgeIntegrated(out)
	notes = uniq(notes)
	// The GPUs that count first, the most memory first.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Counts != out[j].Counts {
			return out[i].Counts
		}
		return out[i].VRAMTotal > out[j].VRAMTotal
	})
	return out, notes
}

// judge decides whether a GPU counts for local models, and says why not.
func judge(g *GPU) {
	switch {
	case g.Unified:
		g.Counts = true
	case !g.VRAMKnown:
		g.Counts, g.Why = false, "its memory is unknown"
	case g.VRAMTotal < MinModelVRAM:
		g.Counts, g.Why = false, "under 4 GiB of memory of its own, so not used for models"
	default:
		g.Counts = true
	}
}

// integratedWhy is why an integrated GPU beside a real card isn't used.
const integratedWhy = "an integrated GPU that borrows system memory; AFK doesn't count it beside a GPU with memory of its own"

// judgeIntegrated leaves integrated GPUs out when a GPU with memory of
// its own counts: that one is what a model is sized for.
func judgeIntegrated(gpus []GPU) {
	own := false
	for _, g := range gpus {
		if g.Counts && !g.Integrated {
			own = true
		}
	}
	if !own {
		return
	}
	for i := range gpus {
		if gpus[i].Integrated && gpus[i].Counts {
			gpus[i].Counts, gpus[i].Why = false, integratedWhy
		}
	}
}

// Best is the GPU that counts with the most memory, and whether there is
// one.
func Best(gs []GPU) (GPU, bool) {
	var best GPU
	ok := false
	for _, g := range gs {
		if g.Counts && (!ok || g.VRAMTotal > best.VRAMTotal) {
			best, ok = g, true
		}
	}
	return best, ok
}

// ShortName is a GPU's name without the vendor's words: "NVIDIA GeForce
// RTX 5090" is "RTX 5090".
func ShortName(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"NVIDIA ", "GeForce ", "AMD ", "Radeon(TM) ", "Intel(R) "} {
		s = strings.TrimPrefix(s, p)
	}
	return s
}

// uniq keeps the first of each note, in order.
func uniq(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
