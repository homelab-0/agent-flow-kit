package hw

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// UseSchema is the version of the Use record as `afk local gpu --json`
// prints it.
const UseSchema = "afk-gpu-use/1"

// Use is what the GPUs are doing now: how busy each is over a few reads,
// and which programs hold its memory. It is what tells a GPU AFK may
// load a model on from one a game or another program is using.
type Use struct {
	Schema string    `json:"schema"`
	ReadAt time.Time `json:"read_at"`
	// Samples is how many times each GPU's utilization was read, over
	// SpanMS milliseconds.
	Samples int      `json:"samples"`
	SpanMS  int64    `json:"span_ms"`
	GPUs    []GPUUse `json:"gpus"`
	// Notes are things that couldn't be read and why.
	Notes []string `json:"notes,omitempty"`
}

// GPUUse is one GPU as read now. The embedded GPU is the first read; its
// Util is that read's figure.
type GPUUse struct {
	GPU
	// UtilAvg and UtilMax are over the samples that read utilization
	// (UtilReads of them); both are 0 when UtilReads is 0.
	UtilAvg   int `json:"util_avg"`
	UtilMax   int `json:"util_max"`
	UtilReads int `json:"util_reads"`
	// Procs are the programs holding the GPU, where ProcsKnown: a source
	// listed them (an empty list then means none). ProcsSource names it.
	Procs       []GPUProc `json:"procs"`
	ProcsKnown  bool      `json:"procs_known"`
	ProcsSource string    `json:"procs_source,omitempty"`
	// ProcsPartial is a list that can't show every program (the kernel
	// shows another user's programs only to root).
	ProcsPartial bool `json:"procs_partial,omitempty"`
	// Unlisted is the memory in use that no listed program accounts for
	// (the driver, the desktop, programs the source can't see), where
	// UnlistedKnown.
	Unlisted      int64 `json:"unlisted,omitempty"`
	UnlistedKnown bool  `json:"unlisted_known,omitempty"`
}

// GPUProc is one program holding a GPU.
type GPUProc struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	// Kind is "compute", "graphics" or "compute+graphics" where the
	// source says ("" otherwise).
	Kind     string `json:"kind,omitempty"`
	Mem      int64  `json:"mem,omitempty"`
	MemKnown bool   `json:"mem_known"`
	// Util is the share of the GPU's cores it used over the source's
	// own short sample, where UtilKnown (nvidia-smi pmon only).
	Util      int  `json:"util,omitempty"`
	UtilKnown bool `json:"util_known,omitempty"`
}

// ReadUse reads the GPUs, then their utilization samples-1 more times,
// gap apart, and lists the programs on each. samples below 1 is 1. ctx
// ending stops the sampling early with what was read.
func ReadUse(ctx context.Context, e Env, samples int, gap time.Duration) Use {
	if samples < 1 {
		samples = 1
	}
	e.Quick, e.util = true, true
	u := Use{Schema: UseSchema}
	start := time.Now()
	if e.Now != nil {
		u.ReadAt = e.Now().UTC()
	}
	gpus, notes := probeGPUs(ctx, e)
	u.Notes = append(u.Notes, notes...)
	u.GPUs = make([]GPUUse, len(gpus))
	sums := make([]int, len(gpus))
	for i, g := range gpus {
		u.GPUs[i] = GPUUse{GPU: g, Procs: []GPUProc{}}
		if g.UtilKnown {
			sums[i], u.GPUs[i].UtilMax, u.GPUs[i].UtilReads = g.Util, g.Util, 1
		}
	}
	u.Samples = 1
	cards := amdCards(e)
	for s := 1; s < samples && len(gpus) > 0; s++ {
		select {
		case <-ctx.Done():
		case <-time.After(gap):
		}
		if ctx.Err() != nil {
			break
		}
		for i, r := range readUtil(ctx, e, gpus, cards) {
			if !r.ok {
				continue
			}
			sums[i] += r.util
			u.GPUs[i].UtilMax = max(u.GPUs[i].UtilMax, r.util)
			u.GPUs[i].UtilReads++
		}
		u.Samples++
	}
	u.SpanMS = time.Since(start).Milliseconds()
	for i := range u.GPUs {
		if n := u.GPUs[i].UtilReads; n > 0 {
			u.GPUs[i].UtilAvg = (sums[i] + n/2) / n
		}
	}
	u.Notes = append(u.Notes, listProcs(ctx, e, u.GPUs)...)
	// Used memory read again after the programs were listed, so the
	// remainder compares figures of the same moment.
	fresh := usedNow(ctx, e, gpus, cards)
	for i := range u.GPUs {
		if f := fresh[i]; f.ok {
			u.GPUs[i].VRAMUsed = f.used
			unlisted(&u.GPUs[i])
		}
	}
	u.Notes = uniq(u.Notes)
	if u.GPUs == nil {
		u.GPUs = []GPUUse{}
	}
	return u
}

// unlisted works out the memory no listed program accounts for, when
// the GPU's used memory and every listed program's memory are known.
func unlisted(g *GPUUse) {
	if !g.ProcsKnown || !g.VRAMKnown || !g.UsedKnown || g.Unified {
		return
	}
	var sum int64
	for _, p := range g.Procs {
		if !p.MemKnown {
			return
		}
		sum += p.Mem
	}
	// Listed memory above what the GPU says is in use means some of it
	// counted twice (memory shared between programs): no figure then.
	if sum > g.VRAMUsed {
		return
	}
	g.Unlisted, g.UnlistedKnown = g.VRAMUsed-sum, true
}

type usedRead struct {
	used int64
	ok   bool
}

// usedNow reads each GPU's used memory once more, in gpus' order (NVIDIA
// through nvidia-smi as total less free, AMD from sysfs); ok is false
// where it couldn't be read again.
func usedNow(ctx context.Context, e Env, gpus []GPU, cards map[string]string) []usedRead {
	out := make([]usedRead, len(gpus))
	var nv map[string]int64
	for i, g := range gpus {
		switch {
		case g.Vendor == "nvidia" && g.Source == "nvidia-smi" && g.VRAMKnown:
			if nv == nil {
				nv = nvidiaUsed(ctx, e)
			}
			k := pciKey(g.PCI)
			if k == "" {
				k = "#" + strconv.Itoa(g.Index)
			}
			if v, ok := nv[k]; ok {
				out[i] = usedRead{v, true}
			}
		case g.Vendor == "amd" && g.VRAMKnown:
			if dir, ok := cards[pciKey(g.PCI)]; ok {
				if v, ok := readInt(e, dir+"mem_info_vram_used"); ok {
					out[i] = usedRead{v, true}
				}
			}
		}
	}
	return out
}

// nvidiaUsed asks nvidia-smi for every GPU's used memory (total less
// free, as the probe counts it), keyed as nvidiaUtil keys.
func nvidiaUsed(ctx context.Context, e Env) map[string]int64 {
	out := map[string]int64{}
	if e.Run == nil {
		return out
	}
	b, err := e.Run(ctx, "nvidia-smi", "--query-gpu=index,pci.bus_id,memory.total,memory.free", "--format=csv,noheader,nounits")
	if err != nil {
		return out
	}
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Split(ln, ",")
		if len(f) < 4 {
			continue
		}
		total, ok1 := mib(f[2])
		free, ok2 := mib(f[3])
		if !ok1 || !ok2 || free > total {
			continue
		}
		if k := pciKey(strings.TrimSpace(f[1])); k != "" {
			out[k] = total - free
		}
		out["#"+strings.TrimSpace(f[0])] = total - free
	}
	return out
}

type utilRead struct {
	util int
	ok   bool
}

// readUtil reads each GPU's utilization once more, in gpus' order.
func readUtil(ctx context.Context, e Env, gpus []GPU, cards map[string]string) []utilRead {
	out := make([]utilRead, len(gpus))
	var nv map[string]int // by PCI address, and "#index"
	var apple *appleRead
	for i, g := range gpus {
		switch g.Vendor {
		case "nvidia":
			if g.Source != "nvidia-smi" {
				continue
			}
			if nv == nil {
				nv = nvidiaUtil(ctx, e)
			}
			k := pciKey(g.PCI)
			if k == "" {
				k = "#" + strconv.Itoa(g.Index)
			}
			if v, ok := nv[k]; ok {
				out[i] = utilRead{v, true}
			}
		case "amd":
			if dir, ok := cards[pciKey(g.PCI)]; ok {
				v, ok := amdBusy(e, dir)
				out[i] = utilRead{v, ok}
			}
		case "apple":
			if apple == nil {
				a, _ := appleAccel(ctx, e)
				apple = &a
			}
			out[i] = utilRead{apple.util, apple.utilOK}
		}
	}
	return out
}

// nvidiaUtil asks nvidia-smi for every GPU's utilization, keyed by PCI
// address and by "#index".
func nvidiaUtil(ctx context.Context, e Env) map[string]int {
	out := map[string]int{}
	if e.Run == nil {
		return out
	}
	b, err := e.Run(ctx, "nvidia-smi", "--query-gpu=index,pci.bus_id,utilization.gpu", "--format=csv,noheader,nounits")
	if err != nil {
		return out
	}
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Split(ln, ",")
		if len(f) < 3 {
			continue
		}
		v, ok := percent(f[2])
		if !ok {
			continue
		}
		if k := pciKey(strings.TrimSpace(f[1])); k != "" {
			out[k] = v
		}
		out["#"+strings.TrimSpace(f[0])] = v
	}
	return out
}

// amdCards maps each amdgpu card's PCI address to its sysfs device
// folder ("/sys/class/drm/card1/device/").
func amdCards(e Env) map[string]string {
	out := map[string]string{}
	ents, err := os.ReadDir(e.path("/sys/class/drm"))
	if err != nil {
		return out
	}
	for _, d := range ents {
		if !cardRe.MatchString(d.Name()) {
			continue
		}
		dev := "/sys/class/drm/" + d.Name() + "/device/"
		if v, _ := e.read(dev + "vendor"); strings.ToLower(strings.TrimSpace(v)) != pciAMD {
			continue
		}
		ue, _ := e.read(dev + "uevent")
		if k := pciKey(ueventValue(ue, "PCI_SLOT_NAME")); k != "" {
			out[k] = dev
		}
	}
	return out
}

// listProcs fills in the programs on each GPU: nvidia-smi for NVIDIA
// cards, the kernel's DRM fdinfo for AMD ones. Apple's GPU has no list
// a user can read.
func listProcs(ctx context.Context, e Env, gpus []GPUUse) []string {
	var notes []string
	hasNV, hasAMD := false, false
	for _, g := range gpus {
		hasNV = hasNV || (g.Vendor == "nvidia" && g.Source == "nvidia-smi")
		hasAMD = hasAMD || g.Vendor == "amd"
	}
	if hasNV {
		procs, src, ok := nvidiaProcs(ctx, e)
		// pmon cuts names short ("1Passw", "renderD128 --cr"): the
		// kernel has the program's own.
		if e.GOOS == "linux" {
			for i := range procs {
				if c, ok := e.read("/proc/" + strconv.Itoa(procs[i].PID) + "/comm"); ok && strings.TrimSpace(c) != "" {
					procs[i].Name = clean(c)
				}
			}
		}
		if !ok {
			notes = append(notes, "nvidia-smi didn't list the programs on the NVIDIA GPUs, so who is using them is unknown")
		}
		for i := range gpus {
			g := &gpus[i]
			if g.Vendor != "nvidia" || g.Source != "nvidia-smi" || !ok {
				continue
			}
			g.ProcsKnown, g.ProcsSource = true, src
			k := pciKey(g.PCI)
			for _, p := range procs {
				if (p.pci != "" && p.pci == k) || (p.pci == "" && p.index == g.Index) {
					g.Procs = append(g.Procs, p.GPUProc)
				}
			}
			sortProcs(g.Procs)
		}
	}
	amdNone := false
	if hasAMD && e.GOOS == "linux" {
		shared := map[string]bool{}
		for _, g := range gpus {
			if g.Vendor == "amd" && (g.Integrated || g.Unified) {
				shared[pciKey(g.PCI)] = true
			}
		}
		procs, partial := amdProcs(ctx, e, shared)
		for i := range gpus {
			g := &gpus[i]
			if g.Vendor != "amd" {
				continue
			}
			ps, ok := procs[pciKey(g.PCI)]
			if !ok {
				// No program's figures for this card: none uses it, or
				// the kernel doesn't give them. AFK can't tell which.
				amdNone = true
				continue
			}
			g.ProcsKnown, g.ProcsSource, g.ProcsPartial = true, "/proc fdinfo", partial
			g.Procs = append(g.Procs, ps...)
			sortProcs(g.Procs)
		}
		if amdNone {
			notes = append(notes, "no program's GPU figures were readable for an AMD GPU (none uses it, or the kernel is older than 5.19), so who is using it is unknown")
		}
	}
	return notes
}

func sortProcs(ps []GPUProc) {
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Mem != ps[j].Mem {
			return ps[i].Mem > ps[j].Mem
		}
		return ps[i].PID < ps[j].PID
	})
}

type nvProc struct {
	GPUProc
	pci   string // pciKey, "" when the source gives an index
	index int
}

// nvidiaProcs lists the programs on NVIDIA GPUs. nvidia-smi pmon gives
// graphics programs (a game, the desktop) as well as compute ones, with
// each one's share of the cores; where it fails, the compute programs
// alone come from --query-compute-apps.
func nvidiaProcs(ctx context.Context, e Env) ([]nvProc, string, bool) {
	if e.Run == nil {
		return nil, "", false
	}
	if b, err := e.Run(ctx, "nvidia-smi", "pmon", "-c", "1", "-s", "um"); err == nil {
		if ps, ok := parsePmon(string(b)); ok {
			return ps, "nvidia-smi pmon", true
		}
	}
	b, err := e.Run(ctx, "nvidia-smi", "--query-compute-apps=gpu_bus_id,pid,used_memory,process_name", "--format=csv,noheader,nounits")
	if err != nil {
		return nil, "", false
	}
	return parseComputeApps(string(b)), "nvidia-smi (compute programs only)", true
}

// parsePmon reads `nvidia-smi pmon -c 1 -s um`. Its first comment line
// names the columns, which differ between drivers; a "-" is a figure it
// doesn't have. The command name is the last column. ok is false when
// the header isn't there.
func parsePmon(s string) ([]nvProc, bool) {
	var cols []string
	var out []nvProc
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		if strings.HasPrefix(ln, "#") {
			if cols == nil {
				cols = strings.Fields(strings.TrimPrefix(ln, "#"))
			}
			continue
		}
		if cols == nil {
			continue
		}
		f := strings.Fields(ln)
		if len(f) < len(cols) {
			continue
		}
		// A name with spaces spills into more fields: they are the last
		// column's.
		f = append(f[:len(cols)-1:len(cols)-1], strings.Join(f[len(cols)-1:], " "))
		var p nvProc
		p.index = -1
		ok := true
		for i, c := range cols {
			v := f[i]
			switch strings.ToLower(c) {
			case "gpu":
				n, err := strconv.Atoi(v)
				if err != nil {
					ok = false
				}
				p.index = n
			case "pid":
				n, err := strconv.Atoi(v)
				if err != nil || n <= 0 {
					ok = false
				}
				p.PID = n
			case "type":
				p.Kind = pmonKind(v)
			case "sm":
				// "-" is a program with no work in pmon's sample.
				if v == "-" {
					p.Util, p.UtilKnown = 0, true
				} else {
					p.Util, p.UtilKnown = percent(v)
				}
			case "fb":
				if m, good := mib(v); good {
					p.Mem, p.MemKnown = m, true
				}
			case "command":
				p.Name = clean(v)
			}
		}
		if ok {
			out = append(out, p)
		}
	}
	return out, cols != nil
}

func pmonKind(t string) string {
	switch strings.ToUpper(t) {
	case "C":
		return "compute"
	case "G":
		return "graphics"
	case "C+G", "G+C":
		return "compute+graphics"
	}
	return ""
}

// parseComputeApps reads --query-compute-apps=gpu_bus_id,pid,used_memory,
// process_name. The name can hold commas, so it is everything after
// the third.
func parseComputeApps(s string) []nvProc {
	var out []nvProc
	for _, ln := range strings.Split(s, "\n") {
		f := strings.SplitN(strings.TrimSpace(ln), ",", 4)
		if len(f) < 4 {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(f[1]))
		if err != nil || pid <= 0 {
			continue
		}
		p := nvProc{pci: pciKey(strings.TrimSpace(f[0])), index: -1}
		p.PID, p.Kind = pid, "compute"
		// The executable's path ("[Insufficient Permissions]" when the
		// driver won't say): a path can hold spaces (LM Studio's).
		name := strings.TrimSpace(f[3])
		if strings.HasPrefix(name, "[") {
			name = ""
		}
		p.Name = clean(filepath.Base(name))
		if name == "" {
			p.Name = "(name not given)"
		}
		if m, ok := mib(f[2]); ok {
			p.Mem, p.MemKnown = m, true
		}
		out = append(out, p)
	}
	return out
}

var procDirRe = regexp.MustCompile(`^[0-9]+$`)

// amdProcs lists the programs holding amdgpu cards from the kernel's
// per-file DRM figures (/proc/<pid>/fdinfo, drm-memory-vram, and
// drm-memory-gtt for a card in shared, built into the CPU), keyed by
// the card's PCI address. A program with several files on one card is
// listed once, its clients' memory added up. partial is true when some
// program's files couldn't be read (another user's).
func amdProcs(ctx context.Context, e Env, shared map[string]bool) (map[string][]GPUProc, bool) {
	out := map[string][]GPUProc{}
	ents, err := os.ReadDir(e.path("/proc"))
	if err != nil {
		return out, true
	}
	partial := false
	// A client's file can be shared with a child (fork) or passed to
	// another program: its memory counts once, for the first program
	// read with it.
	type key struct{ pci, client string }
	seen := map[key]bool{}
	for _, d := range ents {
		if !procDirRe.MatchString(d.Name()) {
			continue
		}
		if ctx.Err() != nil {
			return out, true
		}
		pid, _ := strconv.Atoi(d.Name())
		fdDir := e.path("/proc/" + d.Name() + "/fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			partial = partial || os.IsPermission(err)
			continue
		}
		mem := map[string]int64{}
		has := map[string]bool{}
		for _, fd := range fds {
			if t, err := os.Readlink(filepath.Join(fdDir, fd.Name())); err != nil || !strings.HasPrefix(t, "/dev/dri/") {
				continue
			}
			info, ok := e.read("/proc/" + d.Name() + "/fdinfo/" + fd.Name())
			if !ok {
				continue
			}
			f := fdinfo(info)
			if f["drm-driver"] != "amdgpu" {
				continue
			}
			k := key{pciKey(f["drm-pdev"]), f["drm-client-id"]}
			if k.pci == "" {
				continue
			}
			// Kernels before the standard keys (5.19) don't say which
			// card or how much: such a program can't be listed.
			if _, ok := f["drm-memory-vram"]; !ok || k.client == "" {
				continue
			}
			has[k.pci] = true
			if seen[k] {
				continue
			}
			seen[k] = true
			mem[k.pci] += drmSize(f["drm-memory-vram"])
			// A GPU built into the CPU keeps most of its memory in
			// system memory (GTT).
			if shared[k.pci] {
				mem[k.pci] += drmSize(f["drm-memory-gtt"])
			}
		}
		if len(has) == 0 {
			continue
		}
		name, _ := e.read("/proc/" + d.Name() + "/comm")
		for pci := range has {
			out[pci] = append(out[pci], GPUProc{PID: pid, Name: clean(name), Mem: mem[pci], MemKnown: true})
		}
	}
	return out, partial
}

// fdinfo reads "key:\tvalue" lines.
func fdinfo(s string) map[string]string {
	out := map[string]string{}
	for _, ln := range strings.Split(s, "\n") {
		if k, v, ok := strings.Cut(ln, ":"); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// drmSize reads a DRM fdinfo size ("1234 KiB", "5 MiB"), 0 when
// unreadable.
func drmSize(s string) int64 {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	n, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	unit := int64(1)
	if len(f) > 1 {
		switch f[1] {
		case "KiB":
			unit = 1 << 10
		case "MiB":
			unit = 1 << 20
		case "GiB":
			unit = 1 << 30
		}
	}
	return n * unit
}

type appleRead struct {
	util   int
	utilOK bool
}

var appleUtilRe = regexp.MustCompile(`"Device Utilization %"\s*=\s*([0-9]+)`)

// appleAccel reads how busy Apple silicon's GPU is from the
// IOAccelerator's PerformanceStatistics, which ioreg shows without root.
func appleAccel(ctx context.Context, e Env) (appleRead, bool) {
	var a appleRead
	if e.Run == nil {
		return a, false
	}
	b, err := e.Run(ctx, "ioreg", "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	if err != nil {
		return a, false
	}
	return parseIOAccel(string(b))
}

func parseIOAccel(s string) (appleRead, bool) {
	var a appleRead
	if m := appleUtilRe.FindStringSubmatch(s); m != nil {
		a.util, a.utilOK = percent(m[1])
	}
	return a, a.utilOK
}
