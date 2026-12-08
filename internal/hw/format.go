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
// "shares the machine's memory", "shares the machine's memory, up to
// 45.9 GiB", "unknown".
func (g GPU) Memory() string {
	switch {
	case g.Unified && g.SharedLimit > 0:
		return "shares the machine's memory, up to " + Bytes(g.SharedLimit)
	case g.Unified:
		return "shares the machine's memory"
	case g.VRAMKnown && g.UsedKnown:
		return Bytes(g.VRAMTotal) + " · " + Bytes(max(g.VRAMTotal-g.VRAMUsed, 0)) + " free"
	case g.VRAMKnown:
		return Bytes(g.VRAMTotal)
	}
	return "unknown"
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
