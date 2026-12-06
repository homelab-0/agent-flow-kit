package hw

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// nvidiaQuery is what nvidia-smi is asked for each GPU, in this order.
var nvidiaQuery = "index,name,memory.total,memory.used,driver_version,compute_cap,pci.bus_id"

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
		return nil, "nvidia-smi is installed but didn't answer (" + firstLine(err.Error()) + "), so NVIDIA GPUs aren't listed"
	}
	gpus := parseNVIDIA(string(out))
	if len(gpus) == 0 {
		return nil, ""
	}
	// The CUDA version the driver supports is only in nvidia-smi's own
	// table.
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
// MiB). A GPU whose memory reads [N/A] uses system memory (GB10).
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
			if okU {
				g.VRAMUsed, g.UsedKnown = used, true
			}
		case na(f[2]):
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
		out = append(out, g)
	}
	return out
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

func na(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || strings.EqualFold(s, "[N/A]") || strings.EqualFold(s, "N/A") || strings.HasPrefix(s, "[Not Supported")
}

// clean keeps a name printable: no control characters, at most 80
// characters.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return clean(s)
}
