package hw

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// nvidiaQuery is what nvidia-smi is asked for each GPU, in this order.
// memory.free and utilization.gpu come last so older parsers of the
// first seven fields still line up. Free, not total minus used, is what a
// model can have: the driver keeps a reserve that neither figure counts
// as used.
var nvidiaQuery = "index,name,memory.total,memory.used,driver_version,compute_cap,pci.bus_id,memory.free,utilization.gpu"

// probeNVIDIA asks nvidia-smi for each NVIDIA GPU. A machine without
// nvidia-smi has no NVIDIA GPUs as far as this goes (sysfs may still
// show one, with its memory unknown). The note says why a present
// nvidia-smi gave nothing.
func probeNVIDIA(ctx context.Context, e Env) ([]GPU, string) {
	if e.LookPath == nil || e.Run == nil {
		return nil, ""
	}
	if _, err := e.LookPath("nvidia-smi"); err != nil {
		return nil, ""
	}
	out, err := e.Run(ctx, "nvidia-smi", "--query-gpu="+nvidiaQuery, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, "nvidia-smi is installed but didn't answer (" + firstLine(err.Error()) + "), so NVIDIA GPUs' memory is unknown"
	}
	gpus := parseNVIDIA(string(out))
	if len(gpus) == 0 {
		return nil, ""
	}
	// The CUDA version the driver supports is only in nvidia-smi's own
	// table. Quick probes (the route card's label) skip the second call.
	if e.Quick {
		return gpus, ""
	}
	if head, err := e.Run(ctx, "nvidia-smi"); err == nil {
		if v := parseCUDA(string(head)); v != "" {
			for i := range gpus {
				gpus[i].CUDA = v
			}
		}
	}
	return gpus, ""
}

// parseNVIDIA reads nvidia-smi's CSV answer to nvidiaQuery (memory in
// MiB). A GPU whose memory reads [N/A] is only taken as sharing system
// memory when it is a part known to do so (GB10, Jetson, Thor);
// otherwise its memory is unknown.
func parseNVIDIA(s string) []GPU {
	var out []GPU
	for _, ln := range strings.Split(s, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		f := strings.Split(ln, ",")
		if len(f) < 4 {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		g := GPU{Vendor: "nvidia", Name: clean(f[1]), Index: -1, Source: "nvidia-smi"}
		if n, err := strconv.Atoi(f[0]); err == nil {
			g.Index = n
		}
		if g.Name == "" {
			continue
		}
		total, okT := mib(f[2])
		used, okU := mib(f[3])
		switch {
		case okT:
			g.VRAMTotal, g.VRAMKnown = total, true
			// Used is what isn't free when nvidia-smi gives free, so the
			// free figure shown is the driver's own.
			if len(f) > 7 {
				if free, ok := mib(f[7]); ok && free <= total {
					g.VRAMUsed, g.UsedKnown = total-free, true
				}
			}
			if !g.UsedKnown && okU {
				g.VRAMUsed, g.UsedKnown = used, true
			}
		case na(f[2]) && unifiedPart(g.Name):
			g.Unified = true
		}
		if len(f) > 4 && !na(f[4]) {
			g.Driver = clean(f[4])
		}
		if len(f) > 5 && !na(f[5]) {
			g.Compute = clean(f[5])
		}
		if len(f) > 6 && !na(f[6]) {
			g.PCI = strings.ToLower(clean(f[6]))
		}
		if len(f) > 8 {
			g.Util, g.UtilKnown = percent(f[8])
		}
		out = append(out, g)
	}
	return out
}

// unifiedPart says whether an NVIDIA part is one that has no memory of
// its own and uses the machine's (DGX Spark's GB10, Jetson, Thor).
func unifiedPart(name string) bool {
	n := strings.ToLower(name)
	for _, k := range []string{"gb10", "jetson", "thor", "orin", "dgx spark"} {
		if strings.Contains(n, k) {
			return true
		}
	}
	return false
}

var cudaRe = regexp.MustCompile(`CUDA (?:UMD )?Version:\s*([0-9]+(?:\.[0-9]+)*)`)

// parseCUDA finds the CUDA version in nvidia-smi's table header.
func parseCUDA(s string) string {
	m := cudaRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return m[1]
}

func mib(s string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n << 20, true
}

// percent reads a whole percentage (0 to 100); ok is false for [N/A]
// or anything out of range.
func percent(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%")))
	if err != nil || n < 0 || n > 100 {
		return 0, false
	}
	return n, true
}

func na(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || strings.EqualFold(s, "[N/A]") || strings.EqualFold(s, "N/A") || strings.HasPrefix(s, "[Not Supported")
}

// clean keeps a name printable: no control characters, at most 80
// characters (runes, so a name never ends in half a character).
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return clean(s)
}
