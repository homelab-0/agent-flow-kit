package hw

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var cardRe = regexp.MustCompile(`^card[0-9]+$`)

// PCI vendor ids.
const (
	pciAMD    = "0x1002"
	pciIntel  = "0x8086"
	pciNVIDIA = "0x10de"
)

// probeSysfsGPUs lists the GPUs the Linux kernel has (/sys/class/drm),
// for AMD and Intel cards and for NVIDIA cards nvidia-smi didn't list.
// amdgpu gives each card's memory; other drivers leave it unknown.
//
// nv is what nvidia-smi listed: a card it listed (matched by PCI
// address) is skipped. When one of them has no address, every NVIDIA
// card is taken as listed, since none can be told apart.
func probeSysfsGPUs(ctx context.Context, e Env, nv []GPU) ([]GPU, []string) {
	listed := map[string]bool{}
	allListed := false
	for _, g := range nv {
		if a := pciKey(g.PCI); a != "" {
			listed[a] = true
		} else {
			allListed = true
		}
	}
	ents, err := os.ReadDir(e.path("/sys/class/drm"))
	if err != nil {
		return nil, nil
	}
	var names []string
	for _, d := range ents {
		if cardRe.MatchString(d.Name()) {
			names = append(names, d.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool { return cardNum(names[i]) < cardNum(names[j]) })
	var out []GPU
	var notes []string
	seen := map[string]bool{}
	kernelNV := 0
	for _, c := range names {
		dev := "/sys/class/drm/" + c + "/device/"
		vendor, ok := e.read(dev + "vendor")
		if !ok {
			continue
		}
		vendor = strings.ToLower(strings.TrimSpace(vendor))
		ue, _ := e.read(dev + "uevent")
		slot := ueventValue(ue, "PCI_SLOT_NAME")
		if slot == "" || seen[slot] {
			continue // not a PCI card (simpledrm), or a second node of one
		}
		seen[slot] = true
		g := GPU{Index: -1, PCI: strings.ToLower(slot), Source: "sysfs"}
		switch vendor {
		case pciAMD:
			g.Vendor = "amd"
			g.Util, g.UtilKnown = amdBusy(e, dev)
			if t, ok := readInt(e, dev+"mem_info_vram_total"); ok && t > 0 {
				g.VRAMTotal, g.VRAMKnown = t, true
				if u, ok := readInt(e, dev+"mem_info_vram_used"); ok {
					g.VRAMUsed, g.UsedKnown = u, true
				}
				// A GPU built into the CPU has a small carve-out of its
				// own and borrows the rest from system memory, up to the
				// driver's GTT size. Every amdgpu card has a GTT size,
				// so only the driver's own word says which one this is.
				if gtt, ok := readInt(e, dev+"mem_info_gtt_total"); ok && t < MinModelVRAM && gtt >= MinModelVRAM {
					switch fusion, asked := amdIntegrated(e, dev); {
					case fusion:
						g.Unified, g.Integrated, g.SharedLimit = true, true, gtt
						if u, ok := readInt(e, dev+"mem_info_gtt_used"); ok {
							g.SharedUsed, g.SharedUsedKnown = u, true
						}
					case !asked:
						notes = append(notes, "AFK couldn't ask the amdgpu driver whether the AMD GPU at "+strings.ToLower(slot)+" is part of the CPU (can this user open its render node under /dev/dri?), so it is read as a card with only its own memory")
					}
				}
			}
		case pciIntel:
			g.Vendor = "intel"
		case pciNVIDIA:
			if allListed {
				kernelNV++
				continue // can't tell it from the listed ones
			}
			if listed[pciKey(slot)] {
				continue // nvidia-smi listed it, with its memory
			}
			g.Vendor = "nvidia"
			if len(nv) > 0 {
				// The driver works for the others: in a container given
				// some of the host's GPUs, sysfs still shows them all.
				notes = append(notes, "an NVIDIA GPU nvidia-smi doesn't list is present (not given to this container?), so its memory is unknown")
			} else {
				notes = append(notes, "an NVIDIA GPU is present but nvidia-smi didn't list it (is the NVIDIA driver installed?), so its memory is unknown")
			}
		default:
			continue
		}
		g.Name = pciName(ctx, e, slot, g.Vendor)
		out = append(out, g)
	}
	// Without PCI addresses from nvidia-smi a card it didn't list can't
	// be named, but it can be counted.
	if allListed && kernelNV > len(nv) {
		notes = append(notes, fmt.Sprintf("the kernel shows %d NVIDIA GPUs but nvidia-smi lists %d without PCI addresses, so the other %d can't be told apart and aren't listed", kernelNV, len(nv), kernelNV-len(nv)))
	}
	return out, notes
}

// amdIntegrated asks the driver whether the card at dev is built into
// the CPU, through its render node; asked is false when the driver
// couldn't be asked.
func amdIntegrated(e Env, dev string) (fusion, asked bool) {
	if e.AMDFusion == nil {
		return false, false
	}
	ents, err := os.ReadDir(e.path(dev + "drm"))
	if err != nil {
		return false, false
	}
	for _, d := range ents {
		if strings.HasPrefix(d.Name(), "renderD") {
			f, ok := e.AMDFusion(d.Name())
			return ok && f, ok
		}
	}
	return false, false
}

func cardNum(s string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(s, "card"))
	return n
}

func ueventValue(s, key string) string {
	for _, ln := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(ln), key+"="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// amdBusy is how busy amdgpu says the card is now, in percent
// (gpu_busy_percent; not every card or kernel has it).
func amdBusy(e Env, dev string) (int, bool) {
	s, ok := e.read(dev + "gpu_busy_percent")
	if !ok {
		return 0, false
	}
	return percent(s)
}

func readInt(e Env, p string) (int64, bool) {
	s, ok := e.read(p)
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n, err == nil && n >= 0
}

var vendorWord = map[string]string{"amd": "AMD", "intel": "Intel", "nvidia": "NVIDIA"}

// pciName is the card's name from lspci's database ("AMD Granite Ridge
// [Radeon Graphics]"), or the vendor and slot when lspci isn't there.
func pciName(ctx context.Context, e Env, slot, vendor string) string {
	fallback := vendorWord[vendor] + " GPU (" + slot + ")"
	if e.LookPath == nil || e.Run == nil {
		return fallback
	}
	if _, err := e.LookPath("lspci"); err != nil {
		return fallback
	}
	out, err := e.Run(ctx, "lspci", "-mm", "-s", slot)
	if err != nil {
		return fallback
	}
	f := quoted(string(out))
	// slot "class" "vendor" "device" ...
	if len(f) < 3 || f[2] == "" {
		return fallback
	}
	return clean(vendorWord[vendor] + " " + f[2])
}

// quoted returns the quoted fields of lspci -mm's line, in order.
func quoted(s string) []string {
	s, _, _ = strings.Cut(s, "\n")
	var out []string
	for {
		i := strings.IndexByte(s, '"')
		if i < 0 {
			return out
		}
		s = s[i+1:]
		j := strings.IndexByte(s, '"')
		if j < 0 {
			return out
		}
		out = append(out, s[:j])
		s = s[j+1:]
	}
}

// pciKey is a PCI address in one form: nvidia-smi writes the domain
// with eight digits (00000000:01:00.0), the kernel with four.
func pciKey(a string) string {
	a = strings.ToLower(strings.TrimSpace(a))
	dom, rest, ok := strings.Cut(a, ":")
	if !ok {
		return ""
	}
	n, err := strconv.ParseUint(dom, 16, 32)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%04x:%s", n, rest)
}
