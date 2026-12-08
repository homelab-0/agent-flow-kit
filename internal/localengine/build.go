package localengine

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// Build is the llama.cpp build for this machine: which GPU backend, and
// why. llama.app's installer probes the GPU itself (CUDA, then ROCm, then
// Vulkan, then CPU); AFK says which one this machine should get and
// tells the installer to skip the ones before it that don't fit.
type Build struct {
	Backend string `json:"backend"` // cuda, rocm, vulkan, metal, cpu
	Why     string `json:"why"`
	// Skip are the installer's SKIP_* switches AFK sets so it lands on
	// Backend.
	Skip []string `json:"skip,omitempty"`
	// Installed is the backend the install that is here got, as the
	// installer's probes left it ("" unknown).
	Installed string `json:"installed,omitempty"`
}

// BackendName is a backend in words.
func BackendName(b string) string {
	switch b {
	case "cuda":
		return "CUDA"
	case "rocm":
		return "ROCm"
	case "vulkan":
		return "Vulkan"
	case "metal":
		return "Metal"
	case "cpu":
		return "CPU"
	}
	return b
}

// ChooseBuild picks the llama.cpp build for m.
func ChooseBuild(m hw.Machine, goos string) Build {
	if goos == "darwin" {
		for _, g := range m.GPUs {
			if g.Vendor == "apple" {
				return Build{Backend: "metal", Why: "Apple silicon (" + g.Name + ") runs llama.cpp on Metal"}
			}
		}
		return Build{Backend: "cpu", Why: "an Intel Mac: llama.app's installer has Metal builds for Apple silicon only", Skip: []string{"SKIP_CUDA", "SKIP_ROCM", "SKIP_VULKAN"}}
	}
	// A GPU too small for models still decides nothing alone; one whose
	// memory couldn't be read is taken as it is (the installer probes it
	// anyway). Only a vendor that isn't here at all is skipped.
	var nv, amd, other *hw.GPU
	has := map[string]bool{}
	for i := range m.GPUs {
		g := &m.GPUs[i]
		has[g.Vendor] = true
		if !g.Counts && (g.Integrated || g.VRAMKnown && !g.Unified) {
			continue
		}
		switch g.Vendor {
		case "nvidia":
			if nv == nil {
				nv = g
			}
		case "amd":
			if amd == nil {
				amd = g
			}
		default:
			if other == nil {
				other = g
			}
		}
	}
	var skip []string
	if !has["nvidia"] {
		skip = append(skip, "SKIP_CUDA")
	}
	if !has["amd"] {
		skip = append(skip, "SKIP_ROCM")
	}
	switch {
	case nv != nil:
		why := "the " + hw.ShortName(nv.Name) + " is an NVIDIA GPU"
		var parts []string
		if nv.Compute != "" {
			parts = append(parts, "compute "+nv.Compute)
		}
		if nv.CUDA != "" {
			parts = append(parts, "its driver supports CUDA "+nv.CUDA)
		}
		if len(parts) > 0 {
			why += " (" + strings.Join(parts, "; ") + ")"
		}
		return Build{Backend: "cuda", Why: why, Skip: skip}
	case amd != nil && amd.Integrated:
		return Build{Backend: "vulkan", Why: "the " + hw.ShortName(amd.Name) + " is built into the CPU and runs llama.cpp through Vulkan; the installer tries ROCm first and falls back to it", Skip: skip}
	case amd != nil:
		return Build{Backend: "rocm", Why: "the " + hw.ShortName(amd.Name) + " is an AMD GPU; the installer falls back to Vulkan when ROCm doesn't run", Skip: skip}
	case other != nil:
		return Build{Backend: "vulkan", Why: "the " + hw.ShortName(other.Name) + " runs llama.cpp through Vulkan", Skip: skip}
	case len(m.GPUs) > 0:
		// Only small GPUs: the installer still decides, so nothing of
		// theirs is skipped.
		return Build{Backend: "cpu", Why: "no GPU here has 4 GiB or more of its own memory, so models run on the CPU; the installer may still pick a GPU build, which offloads what fits", Skip: skip}
	}
	return Build{Backend: "cpu", Why: "AFK found no GPU here", Skip: append(skip, "SKIP_VULKAN")}
}

// installedBackend reads which backend llama.app's installer most likely
// settled on (shown as read from its files, not as certain).
// It keeps the probe of each backend it tried in ~/.llama-app and stops
// at the first that runs, so a CUDA probe alone means CUDA, and a ROCm
// probe beside it (and no Vulkan one) means ROCm. Anything after that
// can't be told from the files.
func installedBackend(e Env) string {
	dir := filepath.Join(e.Home, ".llama-app")
	has := func(n string) bool {
		_, err := os.Stat(filepath.Join(dir, n+"-probe"))
		return err == nil
	}
	switch {
	case e.GOOS == "darwin":
	case has("cuda") && !has("rocm") && !has("vulkan"):
		return "cuda"
	case has("rocm") && !has("vulkan"):
		return "rocm"
	}
	return ""
}
