package hw

import (
	"fmt"
	"strings"
)

// Bytes is a size in binary units, as tools that read memory show it:
// "31.8 GiB", "512 MiB".
func Bytes(n int64) string {
	const (
		ki = 1 << 10
		mi = 1 << 20
		gi = 1 << 30
		ti = 1 << 40
	)
	switch {
	case n >= ti:
		return fmt.Sprintf("%.1f TiB", float64(n)/ti)
	case n >= gi:
		return fmt.Sprintf("%.1f GiB", float64(n)/gi)
	case n >= mi:
		return fmt.Sprintf("%d MiB", n/mi)
	case n >= ki:
		return fmt.Sprintf("%d KiB", n/ki)
	}
	return fmt.Sprintf("%d B", n)
}

// Memory says a GPU's memory in a few words: "31.8 GiB · 28.9 GiB free",
// "shared with the machine" (it uses the machine's memory), "shared · up
// to 45.9 GiB", "unknown".
func (g GPU) Memory() string {
	switch {
	case g.Unified && g.SharedLimit > 0:
		return "shared · up to " + Bytes(g.SharedLimit)
	case g.Unified:
		return "shared with the machine"
	case g.VRAMKnown && g.UsedKnown:
		return Bytes(g.VRAMTotal) + " · " + Bytes(max(g.VRAMTotal-g.VRAMUsed, 0)) + " free"
	case g.VRAMKnown:
		return Bytes(g.VRAMTotal)
	}
	return "unknown"
}

// Busy says how busy the GPU was when read: "busy 12%" ("" when no
// source said).
func (g GPU) Busy() string {
	if !g.UtilKnown {
		return ""
	}
	return fmt.Sprintf("busy %d%%", g.Util)
}

// Detail is a GPU's driver facts: "driver 620.73.04 · CUDA 13.5 ·
// compute 12.0".
func (g GPU) Detail() string {
	var p []string
	if g.Driver != "" {
		p = append(p, "driver "+g.Driver)
	}
	if g.CUDA != "" {
		p = append(p, "CUDA "+g.CUDA)
	}
	if g.Compute != "" {
		p = append(p, "compute "+g.Compute)
	}
	return strings.Join(p, " · ")
}

// Summary says the CPU in one line: "8 cores, 8 threads · avx2,
// avx512f".
func (c CPU) Summary() string {
	var p []string
	switch {
	case c.Cores > 0:
		p = append(p, fmt.Sprintf("%d cores, %d threads", c.Cores, c.Threads))
	default:
		p = append(p, fmt.Sprintf("%d threads", c.Threads))
	}
	if c.Present > c.Online && c.Online > 0 {
		p = append(p, fmt.Sprintf("%d of %d CPUs online", c.Online, c.Present))
	}
	if c.Limit > 0 {
		p = append(p, fmt.Sprintf("limited to %.1f CPUs", c.Limit))
	}
	if len(c.Features) > 0 {
		p = append(p, strings.Join(c.Features, ", "))
	}
	return strings.Join(p, " · ")
}

// Summary says the memory in one line: "91.0 GiB · 76.2 GiB available".
func (m Memory) Summary() string {
	if m.Total == 0 {
		return "unknown"
	}
	s := Bytes(m.Total)
	if m.AvailableKnown {
		s += " · " + Bytes(m.Available) + " available"
	}
	if m.Limit > 0 {
		s += " · limited to " + Bytes(m.Limit)
	}
	return s
}

// Shared says, for a GPU that uses the machine's memory, what was read
// about that in full: the part that is its own, how much of the
// machine's it may take and how much of that it holds now. "" for
// other GPUs.
func (g GPU) Shared() string {
	if !g.Unified {
		return ""
	}
	var p []string
	if g.VRAMKnown && g.VRAMTotal > 0 {
		p = append(p, Bytes(g.VRAMTotal)+" of its own")
	}
	switch {
	case g.SharedLimit > 0 && g.SharedUsedKnown:
		p = append(p, "may take up to "+Bytes(g.SharedLimit)+" of the machine's memory, "+Bytes(g.SharedUsed)+" of it in use")
	case g.SharedLimit > 0:
		p = append(p, "may take up to "+Bytes(g.SharedLimit)+" of the machine's memory")
	case g.Vendor == "apple":
		p = append(p, "uses the machine's memory, up to a share macOS doesn't report")
	default:
		p = append(p, "uses the machine's memory")
	}
	return strings.Join(p, " · ")
}
