package hw

import "strings"

// Adapter is a display adapter as Windows lists it.
type Adapter struct {
	Name string
	// HardwareID is its first hardware id ("PCI\VEN_1002&DEV_7550&...").
	HardwareID string
	// Memory is the driver's HardwareInformation.qwMemorySize: the
	// adapter's own memory in bytes (0 when the driver gives none).
	Memory int64
}

// probeWindowsGPUs lists the AMD and Intel adapters Windows has, with
// the memory their drivers report, and the NVIDIA ones when nvidia-smi
// listed none. Windows gives no figure for memory in use here.
func probeWindowsGPUs(e Env, nv []GPU) []GPU {
	if e.Adapters == nil {
		return nil
	}
	var out []GPU
	for _, a := range e.Adapters() {
		id := strings.ToUpper(a.HardwareID)
		g := GPU{Name: clean(a.Name), Index: -1, Source: "Windows display driver"}
		switch {
		case strings.Contains(id, "VEN_1002"):
			g.Vendor = "amd"
		case strings.Contains(id, "VEN_8086"):
			g.Vendor = "intel"
		case strings.Contains(id, "VEN_10DE"):
			if len(nv) > 0 {
				continue // nvidia-smi listed it, with its memory in use
			}
			g.Vendor = "nvidia"
		default:
			continue // a remote or basic display adapter
		}
		if g.Name == "" {
			g.Name = vendorWord[g.Vendor] + " GPU"
		}
		if a.Memory > 0 {
			g.VRAMTotal, g.VRAMKnown = a.Memory, true
		}
		out = append(out, g)
	}
	return out
}
