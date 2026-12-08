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

// variants are words that make a different card when they follow a
// card's name: an "RTX 2080 SUPER" is not the registry's RTX 2080, nor
// an Apple "M4 Pro" (or Max, Ultra) its M4.
var variants = []string{"ti", "super", "xtx", "xt", "gre", "laptop", "mobile", "maxq", "d", "pro", "max", "ultra"}

// gpuNames are the names a GPU may be. lspci names AMD cards by chip with
// the cards it is sold as: "Navi 48 [Radeon RX 9070/9070 XT/9070 GRE]" is
// any of three, each tried in full.
func gpuNames(name string) []string {
	open, close := strings.Index(name, "["), strings.LastIndex(name, "]")
	if open < 0 || close < open {
		return []string{norm(name)}
	}
	alts := strings.Split(name[open+1:close], "/")
	// The words before the first alternative's number ("Radeon RX") go in
	// front of the ones that left them out ("9070 XT").
	prefix := ""
	if f := strings.Fields(alts[0]); len(f) > 0 {
		for i, w := range f {
			if w != "" && w[0] >= '0' && w[0] <= '9' {
				prefix = strings.Join(f[:i], " ")
				break
			}
		}
	}
	var out []string
	for i, a := range alts {
		a = strings.TrimSpace(a)
		if i > 0 && prefix != "" && a != "" && a[0] >= '0' && a[0] <= '9' {
			a = prefix + " " + a
		}
		if n := norm(a); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// matchLen is the longest of the card's names found in n with no
// variant word after it (0 none).
func matchLen(id string, c Card, n string) int {
	mob := mobileWord.MatchString(n)
	best := 0
	for _, x := range cardNames(id, c) {
		if x == "" || mobileWord.MatchString(x) != mob {
			continue
		}
		at := strings.Index(n, x)
		if at < 0 {
			continue
		}
		rest := n[at+len(x):]
		variant := false
		for _, v := range variants {
			if strings.HasPrefix(rest, v) && !strings.HasSuffix(x, v) {
				variant = true
				break
			}
		}
		if !variant {
			best = max(best, len(x))
		}
	}
	return best
}

// gpuGB is a GPU's memory in GB as the catalog counts it (GiB). A GPU
// that uses the machine's memory is the size of the machine, as the
// catalog's unified cards are, whatever small part is its own.
func gpuGB(g hw.GPU, m hw.Machine) float64 {
	if g.Unified && m.Memory.Total > 0 {
		return float64(m.Memory.Total) / (1 << 30)
	}
	if g.VRAMKnown && g.VRAMTotal > 0 {
		return float64(g.VRAMTotal) / (1 << 30)
	}
	return 0
}

// memoryClose is whether a GPU's memory is the card's. A card that uses
// the machine's memory as its own shows less than its size (firmware
// and the GPU keep some), so it gets a tenth of slack.
func memoryClose(c Card, gb float64) bool {
	if gb == 0 {
		return false
	}
	slack := 2.0
	if c.Match.UnifiedMemory {
		slack = max(slack, c.VRAMGB/10)
	}
	return math.Abs(c.VRAMGB-gb) <= slack
}

// MatchCard is the catalog card for a GPU, or "". Ambiguous lists the
// cards it could be when its name fits more than one equally well (an
// AMD chip sold as several cards), and then the card is "".
func MatchCard(cat *Catalog, g hw.GPU, m hw.Machine) (card string, ambiguous []string) {
	gb := gpuGB(g, m)
	type hit struct {
		id   string
		l    int
		diff float64
	}
	names := gpuNames(g.Name)
	var hits []hit
	for id, c := range cat.Cards {
		// A GPU that borrows the machine's memory is as large as the
		// machine: only a card of that kind is the same thing.
		if !sameVendor(g.Vendor, c) || !memoryClose(c, gb) || g.Integrated && !cardUnified(id, c) {
			continue
		}
		l := 0
		for _, n := range names {
			if len(names) > 1 {
				// One of several cards: only a whole name counts.
				for _, x := range cardNames(id, c) {
					if x == n {
						l = max(l, len(x))
					}
				}
				continue
			}
			l = max(l, matchLen(id, c, n))
		}
		if l == 0 {
			continue
		}
		hits = append(hits, hit{id, l, math.Abs(c.VRAMGB - gb)})
	}
	if len(hits) == 0 {
		return "", nil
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
	if len(names) > 1 {
		// Several names fit: the closest memory decides, and a tie stays
		// unknown rather than guessed.
		best := hits[0].diff
		for _, h := range hits {
			if h.diff < best {
				best = h.diff
			}
		}
		var same []string
		for _, h := range hits {
			if h.diff == best {
				same = append(same, h.id)
			}
		}
		if len(same) > 1 {
			sort.Strings(same)
			return "", same
		}
		return same[0], nil
	}
	return hits[0].id, nil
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
	switch g.Vendor {
	case "nvidia":
		if arch = computeArch(g.Compute); arch == "" {
			return nil
		}
	case "apple":
	default:
		// AMD and Intel images are built per GPU generation, which AFK
		// doesn't read yet: no estimate rather than a wrong one.
		return nil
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
		// Of cards as large, the one with the most recipes.
		if na, nb := len(a.Picks)+len(a.More), len(b.Picks)+len(b.More); na != nb {
			return na > nb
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
	return c.Match.UnifiedMemory || c.Vendor == "apple" || c.Backend == "metal" || strings.Contains(id, "spark")
}
