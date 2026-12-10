package tui

import (
	"fmt"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// The Local tab: this machine, for running models on it. Its first view
// is the hardware as read from the machine; every figure says where it
// was read, and one nothing could read says unknown.

// localItem is one selectable row of the Local tab.
type localItem struct {
	kind string // gpu, cpu, memory, disk, containers
	gpu  hw.GPU
	disk hw.Disk
}

func localItems(m *hw.Machine) []localItem {
	var out []localItem
	for _, g := range m.GPUs {
		out = append(out, localItem{kind: "gpu", gpu: g})
	}
	out = append(out, localItem{kind: "cpu"}, localItem{kind: "memory"})
	for _, d := range m.Disks {
		out = append(out, localItem{kind: "disk", disk: d})
	}
	return append(out, localItem{kind: "containers"})
}

func (p *Panel) localLines(w int) ([]line, line) {
	t := p.theme
	m := p.data.local
	items := localItems(m)
	sel := min(p.sel[TabLocal], len(items)-1)
	out := []line{t.subtabs(localViews, localMachineView), nil}
	out = append(out, t.groupHead("GPUs", len(m.GPUs)))
	if len(m.GPUs) == 0 {
		out = append(out, line{sg(t.Dim, "   none found: nvidia-smi, the kernel's GPU list and sysctl showed none")})
	}
	nameW := 12
	for _, g := range m.GPUs {
		nameW = max(nameW, min(len(g.Name)+2, 34))
	}
	i := 0
	for _, g := range m.GPUs {
		st, use := "ok", "counts for models"
		if !g.Counts {
			st, use = "", "not counted"
		}
		if b := g.Busy(); b != "" {
			use = b + " · " + use
		}
		row := line{sg(t.Plain, " "), t.dot(st), sg(t.Plain, " "+col(g.Name, nameW)), sg(t.Plain, col(g.Memory(), 26)), sg(t.Dim, use)}
		out = append(out, p.selRow(row, i, w))
		i++
	}
	out = append(out, nil, line{sg(t.Accent.Bold(true), " THIS MACHINE")})
	cpu := m.CPU.Summary()
	if m.CPU.Model != "" {
		cpu = m.CPU.Model + " · " + cpu
	}
	out = append(out, p.selRow(line{sg(t.Plain, " "+col("CPU", 12)), sg(t.Plain, cpu)}, i, w))
	i++
	out = append(out, p.selRow(line{sg(t.Plain, " "+col("Memory", 12)), sg(t.Plain, m.Memory.Summary())}, i, w))
	i++
	for n, d := range m.Disks {
		label := ""
		if n == 0 {
			label = "Disk"
		}
		out = append(out, p.selRow(line{sg(t.Plain, " "+col(label, 12)), sg(t.Plain, hw.Bytes(d.Free)+" free of "+hw.Bytes(d.Total)), sg(t.Dim, "  "+d.Paths[0])}, i, w))
		i++
	}
	if len(m.Disks) == 0 {
		out = append(out, line{sg(t.Plain, "  "+col("Disk", 12)), sg(t.Dim, unknownText)})
	}
	out = append(out, p.selRow(line{sg(t.Plain, " "+col("Containers", 12)), sg(t.Plain, containersLine(m.Containers))}, i, w))

	out = append(out, nil)
	out = append(out, p.localDetail(m, items[sel], w-2)...)
	for _, n := range m.Notes {
		out = append(out, nil)
		out = append(out, t.wrapField("note", n, w-2)...)
	}
	out = append(out, nil, line{sg(t.Dim, " Every figure is read from this machine; none is estimated.")})
	return out, line{sg(t.Key, "↑↓"), sg(t.Dim, " move  ")}
}

// localDetail is the selected row in full: where each figure came from.
func (p *Panel) localDetail(m *hw.Machine, it localItem, w int) []line {
	t := p.theme
	var out []line
	switch it.kind {
	case "gpu":
		g := it.gpu
		out = append(out, t.field("gpu", sg(t.Bold, g.Name)))
		if sh := g.Shared(); sh != "" {
			out = append(out, t.wrapField("memory", sh, w)...)
		} else {
			out = append(out, t.field("memory", sg(t.Plain, g.Memory())))
		}
		if b := g.Busy(); b != "" {
			out = append(out, t.field("busy", sg(t.Plain, fmt.Sprintf("%d%% when read", g.Util)), sg(t.Dim, " · afk local gpu says who is using it")))
		}
		if d := g.Detail(); d != "" {
			out = append(out, t.field("details", sg(t.Plain, d)))
		}
		if g.PCI != "" {
			out = append(out, t.field("pci", sg(t.Plain, g.PCI)))
		}
		if g.Counts {
			why := "it has 4 GiB or more of its own memory"
			if g.Unified {
				why = "it uses the machine's memory as its own"
			}
			out = append(out, t.wrapField("models", "counts: "+why, w)...)
		} else {
			out = append(out, t.wrapField("models", "not counted: "+g.Why, w)...)
		}
		out = append(out, t.field("read from", sg(t.Dim, g.Source)))
	case "cpu":
		c := m.CPU
		if c.Model != "" {
			out = append(out, t.field("cpu", sg(t.Bold, c.Model)))
		}
		out = append(out, t.field("threads", sg(t.Plain, fmt.Sprint(c.Threads)), sg(t.Dim, " this process may run on")))
		if c.Cores > 0 {
			out = append(out, t.field("cores", sg(t.Plain, fmt.Sprint(c.Cores))))
		}
		if c.Present > 0 && c.Online > 0 {
			out = append(out, t.field("online", sg(t.Plain, fmt.Sprintf("%d of %d CPUs", c.Online, c.Present))))
		}
		if c.Limit > 0 {
			out = append(out, t.field("limit", sg(t.Plain, fmt.Sprintf("%.1f CPUs (cgroup cpu.max)", c.Limit))))
		}
		feat := "none of avx2, avx512f, avx_vnni, amx"
		if len(c.Features) > 0 {
			feat = strings.Join(c.Features, ", ")
		}
		out = append(out, t.field("features", sg(t.Plain, feat)))
		out = append(out, t.field("read from", sg(t.Dim, c.Source)))
	case "memory":
		mem := m.Memory
		total, avail := unknownText, unknownText
		if mem.Total > 0 {
			total = hw.Bytes(mem.Total)
		}
		if mem.AvailableKnown {
			avail = hw.Bytes(mem.Available)
		}
		out = append(out, t.field("total", sg(t.Plain, total)))
		out = append(out, t.field("available", sg(t.Plain, avail)))
		if mem.Limit > 0 {
			out = append(out, t.field("limit", sg(t.Plain, hw.Bytes(mem.Limit)+" (cgroup memory.max)")))
		}
		src := mem.Source
		if src == "" {
			src = unknownText
		}
		out = append(out, t.field("read from", sg(t.Dim, src)))
	case "disk":
		d := it.disk
		out = append(out, t.field("free", sg(t.Plain, hw.Bytes(d.Free)+" of "+hw.Bytes(d.Total))))
		for n, path := range d.Paths {
			label := ""
			if n == 0 {
				label = "folders"
			}
			out = append(out, t.field(label, sg(t.Plain, path), sg(t.Dim, "  "+d.Labels[n])))
		}
		out = append(out, t.field("read from", sg(t.Dim, d.Source)))
	case "containers":
		c := m.Containers
		for _, x := range [][2]string{{"docker", c.Docker}, {"podman", c.Podman}} {
			v := "not found"
			if x[1] != "" {
				v = x[1]
			}
			out = append(out, t.field(x[0], sg(t.Plain, v)))
		}
		g := "none found (no nvidia-ctk, nvidia-container-cli or CDI spec)"
		if c.GPU != "" {
			g = c.GPU
		}
		out = append(out, t.wrapField("gpu", g, w)...)
	}
	return out
}

func containersLine(c hw.Containers) string {
	var p []string
	if c.Docker != "" {
		p = append(p, "docker")
	}
	if c.Podman != "" {
		p = append(p, "podman")
	}
	if len(p) == 0 {
		return "no docker or podman found"
	}
	s := strings.Join(p, ", ")
	if c.GPU != "" {
		s += " · NVIDIA container support found"
	}
	return s
}
