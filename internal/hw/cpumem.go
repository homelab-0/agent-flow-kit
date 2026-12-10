package hw

import (
	"context"
	"runtime"
	"strconv"
	"strings"
)

// cpuFeatures are the /proc/cpuinfo flags worth naming, in the words
// shown for them.
var cpuFeatures = []struct{ flag, name string }{
	{"avx2", "avx2"},
	{"avx512f", "avx512f"},
	{"avx_vnni", "avx_vnni"},
	{"amx_tile", "amx"},
}

func probeCPU(ctx context.Context, e Env) CPU {
	c := CPU{Threads: runtime.NumCPU(), Source: "runtime"}
	switch e.GOOS {
	case "linux":
		linuxCPU(e, &c)
	case "darwin":
		darwinCPU(ctx, e, &c)
	}
	return c
}

func linuxCPU(e Env, c *CPU) {
	// The kernel's lists and the cgroup quota don't depend on cpuinfo.
	if s, ok := e.read("/sys/devices/system/cpu/online"); ok {
		c.Online = countList(s)
	}
	if s, ok := e.read("/sys/devices/system/cpu/present"); ok {
		c.Present = countList(s)
	}
	if q, ok := cgroupCPU(e); ok {
		c.Limit = q
	}
	info, ok := e.read("/proc/cpuinfo")
	if !ok {
		return
	}
	c.Source = "/proc/cpuinfo"
	cores := map[string]bool{}
	var phys, flags string
	for _, ln := range strings.Split(info, "\n") {
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name", "Model":
			if c.Model == "" {
				c.Model = clean(v)
			}
		case "flags", "Features":
			if flags == "" {
				flags = v
			}
		case "physical id":
			phys = v
		case "core id":
			cores[phys+"/"+v] = true
		}
	}
	c.Cores = len(cores)
	have := map[string]bool{}
	for _, f := range strings.Fields(flags) {
		have[f] = true
	}
	for _, f := range cpuFeatures {
		if have[f.flag] {
			c.Features = append(c.Features, f.name)
		}
	}
}

// countList counts the CPUs in a kernel list such as "0-7,16-23".
func countList(s string) int {
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		if part == "" {
			continue
		}
		a, b, isRange := strings.Cut(part, "-")
		lo, err := strconv.Atoi(a)
		if err != nil {
			return 0
		}
		hi := lo
		if isRange {
			if hi, err = strconv.Atoi(b); err != nil || hi < lo {
				return 0
			}
		}
		n += hi - lo + 1
	}
	return n
}

// cgroupDirs are this process's cgroup v2 folder and its parents, the
// innermost first: a limit on any of them applies.
func cgroupDirs(e Env) []string {
	s, ok := e.read("/proc/self/cgroup")
	if !ok {
		return nil
	}
	var rel string
	for _, ln := range strings.Split(s, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(ln), "0::"); ok {
			rel = p
			break
		}
	}
	if rel == "" {
		return nil
	}
	var out []string
	for {
		out = append(out, "/sys/fs/cgroup"+strings.TrimSuffix(rel, "/"))
		if rel == "/" || rel == "" {
			return out
		}
		i := strings.LastIndexByte(rel, '/')
		if i <= 0 {
			rel = "/"
		} else {
			rel = rel[:i]
		}
	}
}

// cgroupCPU is the tightest cpu.max quota on this process, in CPUs.
func cgroupCPU(e Env) (float64, bool) {
	best, found := 0.0, false
	for _, d := range cgroupDirs(e) {
		s, ok := e.read(d + "/cpu.max")
		if !ok {
			continue
		}
		f := strings.Fields(s)
		if len(f) != 2 || f[0] == "max" {
			continue
		}
		quota, err1 := strconv.ParseFloat(f[0], 64)
		period, err2 := strconv.ParseFloat(f[1], 64)
		if err1 != nil || err2 != nil || quota <= 0 || period <= 0 {
			continue
		}
		if q := quota / period; !found || q < best {
			best, found = q, true
		}
	}
	return best, found
}

// cgroupMem is the tightest memory.max above this process, and the
// tightest room left under any limit (memory.max less memory.current).
func cgroupMem(e Env) (limit, room int64, roomKnown, found bool) {
	for _, d := range cgroupDirs(e) {
		s, ok := e.read(d + "/memory.max")
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		if s == "max" {
			continue
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		if !found || n < limit {
			limit, found = n, true
		}
		if c, ok := readInt(e, d+"/memory.current"); ok {
			// Page cache the kernel can drop (a model file just read)
			// counts in memory.current but is free for the taking, as
			// in MemAvailable.
			if st, ok := e.read(d + "/memory.stat"); ok {
				c -= min(statValue(st, "inactive_file"), c)
			}
			r := max(n-c, 0)
			if !roomKnown || r < room {
				room, roomKnown = r, true
			}
		}
	}
	return limit, room, roomKnown, found
}

func probeMemory(ctx context.Context, e Env) Memory {
	var m Memory
	switch e.GOOS {
	case "linux":
		if info, ok := e.read("/proc/meminfo"); ok {
			m.Source = "/proc/meminfo"
			for _, ln := range strings.Split(info, "\n") {
				k, v, ok := strings.Cut(ln, ":")
				if !ok {
					continue
				}
				n, ok := kib(v)
				if !ok {
					continue
				}
				switch strings.TrimSpace(k) {
				case "MemTotal":
					m.Total = n
				case "MemAvailable":
					m.Available, m.AvailableKnown = n, true
				}
			}
		}
		// A container's limit is read even when meminfo isn't.
		if l, room, roomOK, ok := cgroupMem(e); ok && (m.Total == 0 || l < m.Total) {
			m.Limit = l
			if m.Source == "" {
				m.Source = "cgroup memory.max"
			}
			// The machine's free memory is no use past the limit: what
			// is left under it is what a model can have.
			if roomOK && (!m.AvailableKnown || room < m.Available) {
				m.Available, m.AvailableKnown = room, true
			}
		}
	case "darwin":
		if n, ok := sysctlInt(ctx, e, "hw.memsize"); ok {
			m.Total, m.Source = n, "sysctl"
		}
		if a, src, ok := darwinAvailable(ctx, e); ok {
			m.Available, m.AvailableKnown = a, true
			m.Source += ", " + src
		}
	default:
		if e.SysMem != nil {
			if t, a, ok := e.SysMem(); ok {
				m.Total, m.Available, m.AvailableKnown, m.Source = t, a, true, "GlobalMemoryStatusEx"
			}
		}
	}
	return m
}

func kib(v string) (int64, bool) {
	f := strings.Fields(v)
	if len(f) == 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	if len(f) > 1 && strings.EqualFold(f[1], "kB") {
		n <<= 10
	}
	return n, true
}

func sysctl(ctx context.Context, e Env, name string) (string, bool) {
	if e.Run == nil {
		return "", false
	}
	out, err := e.Run(ctx, "sysctl", "-n", name)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func sysctlInt(ctx context.Context, e Env, name string) (int64, bool) {
	s, ok := sysctl(ctx, e, name)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

func darwinCPU(ctx context.Context, e Env, c *CPU) {
	if s, ok := sysctl(ctx, e, "machdep.cpu.brand_string"); ok && s != "" {
		c.Model, c.Source = clean(s), "sysctl"
	}
	if n, ok := sysctlInt(ctx, e, "hw.physicalcpu"); ok {
		c.Cores = int(n)
	}
}

// probeAppleGPU is Apple silicon's GPU, which uses the machine's memory
// as its own. An Intel Mac's GPU isn't listed: AFK has no way to read
// its memory.
func probeAppleGPU(ctx context.Context, e Env) []GPU {
	if e.GOARCH != "arm64" {
		return nil
	}
	name := "Apple GPU"
	if s, ok := sysctl(ctx, e, "machdep.cpu.brand_string"); ok && strings.HasPrefix(s, "Apple") {
		name = clean(s) + " GPU"
	}
	g := GPU{Vendor: "apple", Name: name, Index: -1, Unified: true, Source: "sysctl"}
	// 0 is macOS's own default, a share of memory it doesn't report; a
	// figure is one somebody set (macOS 14 and later).
	if mb, ok := sysctlInt(ctx, e, "iogpu.wired_limit_mb"); ok && mb < 1<<40 {
		g.SharedLimit = mb << 20
	}
	// Only how busy it is: the memory it holds counts in vm_stat's
	// figures already, which is what fit uses.
	if !e.Quick || e.util {
		if a, ok := appleAccel(ctx, e); ok {
			g.Util, g.UtilKnown = a.util, a.utilOK
		}
	}
	return []GPU{g}
}

// darwinAvailable is the pages vm_stat says macOS has no current use
// for: free and inactive ones, and where vm_stat lists them the
// speculative ones (read ahead and not yet used; vm_stat leaves them out
// of "free", though the kernel counts them free). Purgeable pages are not
// added: they sit on the other lists already. macOS has no figure of its
// own for what new work can have, so the source names the pages counted.
func darwinAvailable(ctx context.Context, e Env) (int64, string, bool) {
	if e.Run == nil {
		return 0, "", false
	}
	out, err := e.Run(ctx, "vm_stat")
	if err != nil {
		return 0, "", false
	}
	return parseVMStat(string(out))
}

// parseVMStat reads vm_stat's page size and the page counts
// darwinAvailable names. Free and inactive must be there; speculative
// is counted when it is.
func parseVMStat(s string) (int64, string, bool) {
	var page int64
	counts := map[string]int64{}
	for i, ln := range strings.Split(s, "\n") {
		if i == 0 {
			_, rest, ok := strings.Cut(ln, "page size of ")
			if !ok {
				return 0, "", false
			}
			f := strings.Fields(rest)
			if len(f) == 0 {
				return 0, "", false
			}
			n, err := strconv.ParseInt(f[0], 10, 64)
			if err != nil || n <= 0 || n > 1<<30 {
				return 0, "", false
			}
			page = n
			continue
		}
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		switch k = strings.TrimSpace(k); k {
		case "Pages free", "Pages inactive", "Pages speculative":
			n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(v), "."), 10, 64)
			if err != nil || n < 0 || n > (1<<60)/page {
				return 0, "", false
			}
			if _, dup := counts[k]; dup {
				return 0, "", false
			}
			counts[k] = n
		}
	}
	free, okF := counts["Pages free"]
	inactive, okI := counts["Pages inactive"]
	if !okF || !okI {
		return 0, "", false
	}
	pages, src := free+inactive, "vm_stat free + inactive"
	if n, ok := counts["Pages speculative"]; ok {
		pages += n
		src += " + speculative"
	}
	return pages * page, src + " pages", true
}

// statValue is one "key value" line of a cgroup stat file (0 if absent).
func statValue(s, key string) int64 {
	for _, ln := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), " "); ok && k == key {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}
