package localmodels

import (
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// The card matching follows the registry's own SDK: names are compared
// lower-cased without vendor words and punctuation, a laptop GPU only
// matches a laptop card, the longest name wins, and the memory must be
// within 2 GB of the card's.

var (
	trademarks = regexp.MustCompile(`\((r|tm)\)`)
	vendorWord = regexp.MustCompile(`geforce|nvidia|amd|radeon|intel|graphics|[^a-z0-9]`)
	mobileWord = regexp.MustCompile(`laptop|mobile|maxq`)
)

func norm(s string) string {
	s = trademarks.ReplaceAllString(strings.ToLower(s), "")
	return vendorWord.ReplaceAllString(s, "")
}

func cardNames(id string, c Card) []string {
	return append([]string{norm(c.Name), norm(id)}, c.Match.Names...)
}

// matchLen is the longest of the card's names found in n (0 none).
func matchLen(id string, c Card, n string) int {
	mob := mobileWord.MatchString(n)
	best := 0
	for _, x := range cardNames(id, c) {
		if x != "" && mobileWord.MatchString(x) == mob && strings.Contains(n, x) {
			best = max(best, len(x))
		}
	}
	return best
}

// gpuGB is a GPU's memory in GB as the catalog counts it (GiB).
func gpuGB(g hw.GPU, m hw.Machine) float64 {
	if g.VRAMKnown && g.VRAMTotal > 0 {
		return float64(g.VRAMTotal) / (1 << 30)
	}
	if g.Unified && m.Memory.Total > 0 {
		return float64(m.Memory.Total) / (1 << 30)
	}
	return 0
}

// MatchCard is the catalog card for a GPU, or "".
func MatchCard(cat *Catalog, g hw.GPU, m hw.Machine) string {
	n := norm(g.Name)
	gb := gpuGB(g, m)
	type hit struct {
		id   string
		l    int
		diff float64
	}
	var hits []hit
	for id, c := range cat.Cards {
		if !sameVendor(g.Vendor, c) {
			continue
		}
		l := matchLen(id, c, n)
		if l == 0 {
			continue
		}
		diff := math.Abs(c.VRAMGB - gb)
		if gb == 0 || diff > 2 {
			continue
		}
		hits = append(hits, hit{id, l, diff})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].l != hits[j].l {
			return hits[i].l > hits[j].l
		}
		if hits[i].diff != hits[j].diff {
			return hits[i].diff < hits[j].diff
		}
		return hits[i].id < hits[j].id
	})
	if len(hits) == 0 {
		return ""
	}
	return hits[0].id
}

func sameVendor(v string, c Card) bool {
	return v == "" || c.Vendor == "" || v == c.Vendor
}

// arch is an NVIDIA card's generation, from its catalog id, or "" when
// it isn't known. Weights built for one generation (NVFP4 on Blackwell)
// don't run on an older one, so an estimate only borrows recipes from
// cards of the GPU's own generation.
func cardArch(id string) string {
	switch {
	case strings.HasPrefix(id, "rtx-50"), strings.Contains(id, "blackwell"), strings.HasPrefix(id, "dgx-spark"), strings.HasPrefix(id, "rtx-spark"):
		return "blackwell"
	case strings.HasPrefix(id, "rtx-40"), strings.Contains(id, "-ada-"), strings.HasPrefix(id, "l4-"):
		return "ada"
	case strings.HasPrefix(id, "rtx-30"), strings.HasPrefix(id, "rtx-a"):
		return "ampere"
	case strings.HasPrefix(id, "rtx-20"), strings.HasPrefix(id, "gtx-16"):
		return "turing"
	case strings.HasPrefix(id, "gtx-10"):
		return "pascal"
	case strings.HasPrefix(id, "tesla-v100"):
		return "volta"
	case strings.HasPrefix(id, "h100"), strings.HasPrefix(id, "h200"):
		return "hopper"
	}
	return ""
}

// computeArch is the generation for NVIDIA's compute capability.
func computeArch(cc string) string {
	major, minor, _ := strings.Cut(cc, ".")
	switch major {
	case "10", "11", "12":
		return "blackwell"
	case "9":
		return "hopper"
	case "8":
		if minor == "9" {
			return "ada"
		}
		return "ampere"
	case "7":
		if minor == "5" {
			return "turing"
		}
		return "volta"
	case "6":
		return "pascal"
	}
	return ""
}

// nearCards are the cards an estimate borrows from for a GPU the
// catalog doesn't have: the same vendor (and, for NVIDIA, the same
// generation), a laptop card only for a laptop GPU, no more memory than
// the GPU has, the largest first. At most two.
func nearCards(cat *Catalog, g hw.GPU, m hw.Machine) []string {
	gb := gpuGB(g, m)
	if gb == 0 {
		return nil
	}
	mob := mobileWord.MatchString(norm(g.Name))
	arch := ""
	if g.Vendor == "nvidia" {
		if arch = computeArch(g.Compute); arch == "" {
			return nil
		}
	}
	var ids []string
	for id, c := range cat.Cards {
		if c.Vendor != g.Vendor || c.VRAMGB > gb+0.5 || mobileWord.MatchString(norm(c.Name)+id) != mob {
			continue
		}
		if g.Unified != cardUnified(id, c) {
			continue
		}
		if arch != "" && cardArch(id) != arch {
			continue
		}
		if len(c.Picks)+len(c.More) == 0 {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := cat.Cards[ids[i]], cat.Cards[ids[j]]
		if a.VRAMGB != b.VRAMGB {
			return a.VRAMGB > b.VRAMGB
		}
		return ids[i] < ids[j]
	})
	if len(ids) > 2 {
		ids = ids[:2]
	}
	return ids
}

// cardUnified is a card whose memory is the machine's (Apple silicon,
// the GB10 Spark boxes).
func cardUnified(id string, c Card) bool {
	return c.Vendor == "apple" || c.Backend == "metal" || strings.Contains(id, "spark")
}
