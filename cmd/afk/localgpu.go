package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/localrun"
)

// afk local gpu: what each GPU is doing now and who is using it.

const localGPUUsage = `Usage: afk local gpu [--once] [--json]

Reads how busy each GPU is (three reads a second apart; --once reads
once) and which programs hold it, and says whose each one is: a server
AFK started, a model engine someone else started, or another program (a
game, the desktop, a tool). "Other programs" adds up the last kind.

Sources: nvidia-smi (utilization.gpu, and pmon for the programs with
their memory and share of the cores; where pmon fails, the compute
programs only), amdgpu's gpu_busy_percent and the kernel's per-program
DRM figures (/proc/<pid>/fdinfo; only this user's programs unless run as
root), and macOS's IOAccelerator statistics through ioreg (how busy
only: macOS doesn't say which program uses the GPU). A figure nothing
could read shows as unknown.
`

// GPUNowSchema is the version of `afk local gpu --json`.
const GPUNowSchema = "afk-gpu-now/1"

type gpuNowView struct {
	Schema  string    `json:"schema"`
	ReadAt  time.Time `json:"read_at"`
	Samples int       `json:"samples"`
	SpanMS  int64     `json:"span_ms"`
	GPUs    []gpuNow  `json:"gpus"`
	Notes   []string  `json:"notes,omitempty"`
}

type gpuNow struct {
	hw.GPUUse
	// Owners says whose each of Procs is, in the same order.
	Owners []localengine.Owner `json:"owners"`
	Others othersUse           `json:"others"`
}

// othersUse adds up the programs on a GPU that are neither AFK's nor a
// model engine's. A figure is known only when the GPU's programs were
// listed and each of those programs had it.
type othersUse struct {
	Programs  int   `json:"programs"`
	Util      int   `json:"util,omitempty"`
	UtilKnown bool  `json:"util_known"`
	Mem       int64 `json:"mem,omitempty"`
	MemKnown  bool  `json:"mem_known"`
	// ComputeOnly is a list that left graphics programs out.
	ComputeOnly bool `json:"compute_only,omitempty"`
	// Partial says the list can't show every program (graphics ones left
	// out, or other users' hidden), so the figures are a floor: "at
	// least".
	Partial bool `json:"partial,omitempty"`
}

// readGPUUse reads the GPUs; tests replace it.
var readGPUUse = func(ctx context.Context, samples int, gap time.Duration) hw.Use {
	return hw.ReadUse(ctx, hw.DefaultEnv(), samples, gap)
}

// gpuOwners says whose each program is from AFK's own records; tests
// replace it.
var gpuOwners = func(ps []hw.GPUProc) []localengine.Owner {
	_, e := engineOps()
	var runs []localengine.RunRef
	for _, r := range localrun.Records(e.State) {
		ref := localengine.RunRef{Name: r.Name}
		if r.Runtime.Name == localrun.Native {
			// A record outlives a crash, and the system can give its pid
			// to another program: only the same process counts.
			p, ident, _ := strings.Cut(r.Ref(), " ")
			if pid, err := strconv.Atoi(p); err == nil && pid > 0 && ident != "" && localengine.ProcessIdent(pid) == ident {
				ref.PID = pid
			} else {
				// Its first process is gone: workers that outlived it
				// are still the run's.
				ref.Left = localrun.NativeLeft(r.Ref())
			}
		} else {
			ref.ContainerID = r.ID
		}
		runs = append(runs, ref)
	}
	return localengine.Owners(e.GOOS, localengine.Started(e), runs, ps)
}

// gpuNowWeb is what the web UI shows: one read, kept for five seconds
// and shared, so tabs that open together run nvidia-smi once.
var gpuNowWeb struct {
	sync.Mutex
	at time.Time
	v  gpuNowView
}

func gpuNowCached(ctx context.Context) gpuNowView {
	gpuNowWeb.Lock()
	defer gpuNowWeb.Unlock()
	if !gpuNowWeb.at.IsZero() && time.Since(gpuNowWeb.at) < 5*time.Second {
		return gpuNowWeb.v
	}
	v := gpuNowRead(ctx, 1, 0)
	// A read cut short (the page closed) may lack figures: never kept.
	if ctx.Err() == nil {
		gpuNowWeb.v, gpuNowWeb.at = v, time.Now()
	}
	return v
}

// gpuNowRead reads the GPUs and says whose each program is.
func gpuNowRead(ctx context.Context, samples int, gap time.Duration) gpuNowView {
	u := readGPUUse(ctx, samples, gap)
	v := gpuNowView{Schema: GPUNowSchema, ReadAt: u.ReadAt, Samples: u.Samples, SpanMS: u.SpanMS, Notes: u.Notes, GPUs: []gpuNow{}}
	for _, g := range u.GPUs {
		n := gpuNow{GPUUse: g, Owners: []localengine.Owner{}}
		if len(g.Procs) > 0 {
			n.Owners = gpuOwners(g.Procs)
		}
		n.Others = others(n)
		v.GPUs = append(v.GPUs, n)
	}
	return v
}

func others(g gpuNow) othersUse {
	o := othersUse{ComputeOnly: strings.Contains(g.ProcsSource, "compute programs only")}
	if !g.ProcsKnown {
		return o
	}
	o.Partial = o.ComputeOnly || g.ProcsPartial
	o.UtilKnown, o.MemKnown = true, true
	for i, p := range g.Procs {
		if i >= len(g.Owners) || g.Owners[i].Kind != localengine.OwnerOther {
			continue
		}
		o.Programs++
		if p.UtilKnown {
			o.Util += p.Util
		} else {
			o.UtilKnown = false
		}
		if p.MemKnown {
			o.Mem += p.Mem
		} else {
			o.MemKnown = false
		}
	}
	o.Util = min(o.Util, 100)
	if o.Programs == 0 {
		o.Util, o.Mem = 0, 0
	}
	return o
}

func localGPUCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON, samples := false, 3
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		case "--once":
			samples = 1
		case "-h", "--help", "help":
			fmt.Fprint(stdout, localGPUUsage)
			return 0
		default:
			fmt.Fprintf(stderr, "afk local gpu: unknown option %q\n", a)
			return 2
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v := gpuNowRead(ctx, samples, time.Second)
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			fmt.Fprintln(stderr, "afk:", err)
			return 1
		}
		return 0
	}
	if err := printGPUNow(stdout, v); err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	return 0
}

// busyLine says how busy a GPU was over the reads: "busy 12% · 18% at
// most over 3 reads in 2.0 s".
func busyLine(g hw.GPUUse, samples int, span int64) string {
	switch {
	case g.UtilReads == 0:
		return "how busy: unknown (" + busySourceMissing(g) + ")"
	case g.UtilReads == 1:
		return fmt.Sprintf("busy %d%% (one read)", g.UtilAvg)
	}
	return fmt.Sprintf("busy %d%% on average, %d%% at most, over %d reads in %.1f s", g.UtilAvg, g.UtilMax, g.UtilReads, float64(span)/1000)
}

func busySourceMissing(g hw.GPUUse) string {
	switch g.Vendor {
	case "nvidia":
		if g.Source != "nvidia-smi" {
			return "nvidia-smi isn't installed or didn't list this GPU"
		}
		return "nvidia-smi gave no utilization"
	case "amd":
		return "this card or kernel has no gpu_busy_percent"
	case "apple":
		return "ioreg gave no Device Utilization"
	}
	return "AFK has no reader for this GPU's utilization"
}

func printGPUNow(out io.Writer, v gpuNowView) error {
	w := &errWriter{w: out}
	if len(v.GPUs) == 0 {
		fmt.Fprintln(w, "No GPUs found.")
	}
	for i, g := range v.GPUs {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s (%s)\n", g.Name, g.Source)
		fmt.Fprintf(w, "  %s\n", busyLine(g.GPUUse, v.Samples, v.SpanMS))
		switch {
		case g.Unified:
			fmt.Fprintln(w, "  memory: shared with the machine (afk local hw)")
		case g.VRAMKnown && g.UsedKnown:
			fmt.Fprintf(w, "  memory: %s of %s in use\n", hw.Bytes(g.VRAMUsed), hw.Bytes(g.VRAMTotal))
		default:
			fmt.Fprintln(w, "  memory in use: unknown")
		}
		if !g.ProcsKnown {
			if g.Vendor == "apple" {
				fmt.Fprintln(w, "  programs: macOS doesn't say which program uses the GPU")
			} else {
				fmt.Fprintln(w, "  programs: unknown")
			}
			continue
		}
		if len(g.Procs) == 0 && !g.UnlistedKnown {
			fmt.Fprintf(w, "  programs: none listed (%s)\n", g.ProcsSource)
			continue
		}
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  PID\tPROGRAM\tMEMORY\tCORES\tWHOSE")
		for j, p := range g.Procs {
			mem, cores := "?", "?"
			if p.MemKnown {
				mem = hw.Bytes(p.Mem)
			}
			if p.UtilKnown {
				cores = strconv.Itoa(p.Util) + "%"
			}
			label := ""
			if j < len(g.Owners) {
				label = g.Owners[j].Label
			}
			fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\n", p.PID, p.Name, mem, cores, label)
		}
		if g.UnlistedKnown && g.Unlisted > 0 {
			fmt.Fprintf(tw, "  \tnot listed\t%s\t\tthe driver, the desktop, or programs %s can't see\n", hw.Bytes(g.Unlisted), sourceTool(g.ProcsSource))
		}
		tw.Flush()
		o := g.Others
		switch {
		case o.Programs == 0 && o.Partial:
			fmt.Fprintln(w, "  Other programs: none listed, but the list can't show every program")
		case o.Programs == 0:
			fmt.Fprintln(w, "  Other programs: none")
		default:
			parts := []string{fmt.Sprintf("%d program", o.Programs)}
			if o.Partial {
				parts[0] = "at least " + parts[0]
			}
			if o.Programs != 1 {
				parts[0] += "s"
			}
			if o.UtilKnown {
				parts = append(parts, fmt.Sprintf("%d%% of the cores", o.Util))
			}
			if o.MemKnown {
				parts = append(parts, hw.Bytes(o.Mem))
			}
			fmt.Fprintf(w, "  Other programs: %s\n", strings.Join(parts, ", "))
		}
		if o.ComputeOnly {
			fmt.Fprintln(w, "  nvidia-smi pmon didn't answer, so graphics programs (games, the desktop) aren't listed")
		}
		if g.ProcsPartial {
			fmt.Fprintln(w, "  only this user's programs are listed (the kernel shows others' to root)")
		}
	}
	for _, n := range v.Notes {
		fmt.Fprintf(w, "\nnote: %s\n", n)
	}
	return w.err
}

func sourceTool(src string) string {
	if strings.HasPrefix(src, "nvidia-smi") {
		return "nvidia-smi"
	}
	return "the kernel"
}
