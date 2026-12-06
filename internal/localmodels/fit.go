package localmodels

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

// Schema is the version of the Report as `afk local models --json`
// prints it.
const Schema = "afk-local-models/1"

// TargetCtx is the context window agent CLIs need: a recipe below it can
// run, but isn't offered for agent work.
const TargetCtx = 64 * 1024

// Statuses of a recipe on this machine, best first.
const (
	Fits       = "fits"  // every check passed (warnings aside)
	Busy       = "busy"  // fits the hardware, but the GPU's memory is in use now
	NeedsSetup = "setup" // fits once something is installed (containers, a driver)
	No         = "no"    // this machine can't run it
)

// Bases: what a recipe's claim rests on.
const (
	Tested   = "tested"   // passed the registry's checks on this card
	Sibling  = "sibling"  // passed them on a sibling card the registry names
	Reported = "reported" // its publisher's numbers; no registry run
	LoadChat = "loadchat" // an older run that checked loading and chat only
	Estimate = "estimate" // AFK's estimate: tested on another card of this kind
)

// Report is which models can run on this machine, per kind of GPU.
type Report struct {
	Schema    string    `json:"schema"`
	Catalog   Meta      `json:"catalog"`
	TargetCtx int       `json:"target_ctx"`
	ReadAt    time.Time `json:"read_at"`
	Groups    []Group   `json:"groups"`
	Notes     []string  `json:"notes,omitempty"`
}

// Group is one kind of GPU on this machine (n identical cards), the
// catalog card it matched, and the recipes for it.
type Group struct {
	GPU   string `json:"gpu"`
	Count int    `json:"count"`
	// Card is the catalog card the GPU matched ("" none); Near the cards
	// an estimate borrowed from when none did.
	Card     string   `json:"card,omitempty"`
	CardName string   `json:"card_name,omitempty"`
	Near     []string `json:"near,omitempty"`
	// Why says, in words, why the GPU has no recipes ("" when it has).
	Why  string `json:"why,omitempty"`
	Fits []Fit  `json:"fits"`
}

// Fit is one recipe checked against this machine.
type Fit struct {
	Key       string  `json:"key"`
	Model     string  `json:"model"`
	ModelName string  `json:"model_name"`
	GoodFor   string  `json:"good_for,omitempty"`
	Engine    string  `json:"engine"`
	Card      string  `json:"card"`
	Setup     string  `json:"setup"`
	Cards     int     `json:"cards"`
	Weights   string  `json:"weights"`
	Format    string  `json:"format,omitempty"`
	SizeGB    float64 `json:"size_gb,omitempty"`
	Ctx       int     `json:"ctx"`
	Seqs      int     `json:"seqs"`
	// TPS is the decode speed the proof measured (0 none).
	TPS       float64 `json:"tps,omitempty"`
	Tools     bool    `json:"tools"`
	Reasoning bool    `json:"reasoning"`
	Vision    bool    `json:"vision"`
	// Runs is "container" or "host".
	Runs      string `json:"runs"`
	Basis     string `json:"basis"`
	BasisText string `json:"basis_text"`
	// Pick is one of the registry's top picks for the setup.
	Pick   bool    `json:"pick"`
	Status string  `json:"status"`
	Checks []Check `json:"checks"`
	// Agent is a recipe fit for agent CLIs: tool calls checked and a
	// context of at least TargetCtx.
	Agent bool `json:"agent"`
}

// Check is one thing checked against this machine.
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // ok, warn, busy, setup, fail, unknown
	Text  string `json:"text"`
}

// Options narrow a report.
type Options struct {
	// All keeps setups that need more cards than this machine has.
	All bool
}

// CheckMachine checks the catalog against the machine.
func CheckMachine(cat *Catalog, meta Meta, m hw.Machine, o Options) Report {
	r := Report{Schema: Schema, Catalog: meta, TargetCtx: TargetCtx, ReadAt: m.ReadAt}
	type key struct{ name, card string }
	var order []key
	groups := map[key]*Group{}
	used := map[key]int64{}
	for _, g := range m.GPUs {
		if !g.Counts {
			continue
		}
		card := MatchCard(cat, g, m)
		k := key{g.Name, card}
		gr := groups[k]
		if gr == nil {
			gr = &Group{GPU: g.Name, Card: card}
			if card != "" {
				gr.CardName = cat.Cards[card].Name
			}
			groups[k] = gr
			order = append(order, k)
		}
		gr.Count++
		// The busiest card decides whether a recipe has room now.
		if g.UsedKnown {
			used[k] = max(used[k], g.VRAMUsed)
		}
	}
	for _, k := range order {
		gr := groups[k]
		var g hw.GPU
		for _, x := range m.GPUs {
			if x.Name == k.name && x.Counts {
				g = x
				if x.VRAMUsed == used[k] {
					break
				}
			}
		}
		if gr.Card != "" {
			gr.Fits = setupFits(cat, gr.Card, gr.Count, g, m, o, false)
		} else {
			gr.Near = nearCards(cat, g, m)
			for _, id := range gr.Near {
				gr.Fits = append(gr.Fits, setupFits(cat, id, 1, g, m, Options{}, true)...)
			}
			gr.Fits = dedupe(gr.Fits)
			switch {
			case len(gr.Near) == 0 && g.Vendor == "nvidia" && computeArch(g.Compute) == "":
				gr.Why = "the registry has no card named like it, and its generation is unknown, so AFK can't borrow recipes from a card like it"
			case len(gr.Near) == 0:
				gr.Why = "the registry has no card named like it, and no card of its kind with as little memory"
			}
		}
		sortFits(gr.Fits)
		r.Groups = append(r.Groups, *gr)
	}
	if len(r.Groups) == 0 {
		r.Notes = append(r.Notes, "No GPU here counts for local models, so there is nothing to match against the catalog. CPU-only recipes aren't checked yet.")
	}
	return r
}

// setupFits are the recipes of a card's setups that a machine with n of
// the card can use (all of them with All), checked.
func setupFits(cat *Catalog, card string, n int, g hw.GPU, m hw.Machine, o Options, estimate bool) []Fit {
	c := cat.Cards[card]
	var out []Fit
	for _, s := range c.Setups {
		machines := max(s.Machines, 1)
		if machines > 1 || (s.Cards > n && !o.All) {
			continue
		}
		picks := map[string]bool{}
		for _, k := range s.Picks {
			picks[k] = true
		}
		for _, k := range append(append([]string{}, s.Picks...), s.More...) {
			rec, ok := cat.Recipes[k]
			if !ok {
				continue
			}
			f := checkRecipe(cat, k, rec, s, n, g, m, estimate)
			f.Pick = picks[k]
			out = append(out, f)
		}
	}
	return out
}

func checkRecipe(cat *Catalog, key string, rec Recipe, s Setup, n int, g hw.GPU, m hw.Machine, estimate bool) Fit {
	l := rec.Launch
	md := cat.Models[rec.Model]
	f := Fit{
		Key: key, Model: rec.Model, ModelName: md.Name, GoodFor: md.GoodFor, Engine: engineKind(rec.Engine),
		Card: rec.Card, Setup: s.Label, Cards: max(s.Cards, 1), Weights: rec.Weights,
		Ctx: l.Ctx, Seqs: l.Seqs, Reasoning: md.Reasoning, Vision: l.Vision, Runs: "container",
	}
	if f.ModelName == "" {
		f.ModelName = rec.Model
	}
	if b, ok := cat.Builds[rec.Weights]; ok {
		f.Format, f.SizeGB = b.Format, b.SizeGB
	}
	if l.Kind == "host" || l.Image == nil {
		f.Runs = "host"
	}
	var p Proof
	if len(rec.Proof) > 0 {
		p = rec.Proof[0]
	}
	if p.TPS != nil {
		f.TPS = *p.TPS
	}
	gates := strings.Fields(p.Gates)
	f.Tools = contains(gates, "tools")
	f.Basis, f.BasisText = basis(p, gates, cat.Cards[rec.Card].Name, estimate)

	add := func(name, state, text string) { f.Checks = append(f.Checks, Check{name, state, text}) }
	// The card.
	cardName := cat.Cards[rec.Card].Name
	switch {
	case estimate:
		add("card", "warn", fmt.Sprintf("tested on %s (%.0f GB), not on %s: AFK's estimate", cardName, cat.Cards[rec.Card].VRAMGB, g.Name))
	case f.Cards > n:
		add("cards", "fail", fmt.Sprintf("needs %d × %s; this machine has %d", f.Cards, cardName, n))
	default:
		add("card", "ok", fmt.Sprintf("%s matches the registry's %s", g.Name, cardName))
	}
	// Room on the GPU now.
	if g.UsedKnown && g.VRAMTotal > 0 {
		free := g.VRAMTotal - g.VRAMUsed
		if frac, flag := memFraction(l.Args); frac > 0 {
			need := int64(frac * float64(g.VRAMTotal))
			if free < need {
				add("gpu memory", "busy", fmt.Sprintf("needs %s of the card free (%s %s); %s free now, other programs use %s", hw.Bytes(need), flag, trimFloat(frac), hw.Bytes(free), hw.Bytes(g.VRAMUsed)))
			} else {
				add("gpu memory", "ok", fmt.Sprintf("needs %s of the card free (%s %s); %s free now", hw.Bytes(need), flag, trimFloat(frac), hw.Bytes(free)))
			}
		} else if g.VRAMUsed > 1<<30 {
			add("gpu memory", "warn", fmt.Sprintf("other programs use %s of the card; the recipe ran on an empty one", hw.Bytes(g.VRAMUsed)))
		} else {
			add("gpu memory", "ok", fmt.Sprintf("%s free", hw.Bytes(free)))
		}
	}
	// The CUDA driver.
	if l.MinCUDA != nil {
		want := *l.MinCUDA
		switch {
		case g.Vendor != "nvidia":
		case g.CUDA == "":
			add("cuda", "unknown", fmt.Sprintf("needs a driver for CUDA %s or newer; the driver's CUDA version wasn't read", trimFloat(want)))
		case versionLess(g.CUDA, want):
			add("cuda", "setup", fmt.Sprintf("needs a driver for CUDA %s or newer; this one is for CUDA %s", trimFloat(want), g.CUDA))
		default:
			add("cuda", "ok", fmt.Sprintf("needs CUDA %s; the driver is for %s", trimFloat(want), g.CUDA))
		}
	}
	// System memory.
	needs := Needs{}
	if l.Needs != nil {
		needs = *l.Needs
	}
	if needs.HostRAMGB > 0 {
		want := int64(needs.HostRAMGB * (1 << 30))
		have, known := m.Memory.Available, m.Memory.AvailableKnown
		if m.Memory.Limit > 0 && (!known || m.Memory.Limit < have) {
			have, known = m.Memory.Limit, true
		}
		switch {
		case !known:
			add("memory", "unknown", fmt.Sprintf("needs %s of free memory; how much is free wasn't read", hw.Bytes(want)))
		case have < want:
			state := "busy"
			if m.Memory.Total > 0 && m.Memory.Total < want {
				state = "fail"
			}
			add("memory", state, fmt.Sprintf("needs %s of free memory; %s is free", hw.Bytes(want), hw.Bytes(have)))
		default:
			add("memory", "ok", fmt.Sprintf("needs %s of free memory; %s is free", hw.Bytes(want), hw.Bytes(have)))
		}
	}
	if needs.CPUs > 0 {
		have := m.CPU.Threads
		if m.CPU.Limit > 0 {
			have = min(have, int(m.CPU.Limit))
		}
		if have > 0 && have < needs.CPUs {
			add("cpus", "fail", fmt.Sprintf("needs %d CPUs; %d here", needs.CPUs, have))
		} else if have > 0 {
			add("cpus", "ok", fmt.Sprintf("needs %d CPUs; %d here", needs.CPUs, have))
		}
	}
	// Disk for the weights: the recipe's own figure, else the weights' size.
	diskGB := needs.DiskGB
	if diskGB == 0 {
		diskGB = f.SizeGB
	}
	if diskGB > 0 {
		want := int64(diskGB * (1 << 30))
		if d, ok := homeDisk(m); !ok {
			add("disk", "unknown", fmt.Sprintf("needs %s for the weights; free space in the home folder wasn't read", hw.Bytes(want)))
		} else if d.Free < want {
			add("disk", "fail", fmt.Sprintf("needs %s for the weights; %s free in %s", hw.Bytes(want), hw.Bytes(d.Free), d.Paths[0]))
		} else {
			add("disk", "ok", fmt.Sprintf("needs %s for the weights; %s free in %s", hw.Bytes(want), hw.Bytes(d.Free), d.Paths[0]))
		}
	} else {
		add("disk", "unknown", "the registry gives no size for these weights")
	}
	if needs.FastStorage != "" {
		add("storage", "unknown", fmt.Sprintf("reads its weights while serving, so they must be on a local %s drive; AFK doesn't read drive types yet", strings.ToUpper(needs.FastStorage)))
	}
	// How it runs.
	if f.Runs == "container" {
		switch {
		case m.Containers.Docker == "" && m.Containers.Podman == "":
			add("containers", "setup", "runs in a container; no docker or podman found")
		case l.Backend == "nvidia" && m.Containers.GPU == "":
			add("containers", "setup", "runs in a container; no way found to give containers the GPU (NVIDIA container toolkit)")
		default:
			add("containers", "ok", "runs in a container: "+containerNames(m.Containers))
		}
	} else if os := hostOS(l); os != "" && os != m.OS {
		add("host", "fail", fmt.Sprintf("runs a program built for %s; this machine runs %s", osName(os), osName(m.OS)))
	} else {
		add("host", "ok", "runs a program on this machine")
	}
	// What agent CLIs need.
	if f.Tools {
		add("tools", "ok", "tool calls passed the registry's check")
	} else {
		add("tools", "warn", "tool calls weren't checked, so agent CLIs aren't sent to it")
	}
	if l.Ctx < TargetCtx {
		add("context", "warn", fmt.Sprintf("%s context, under the %s agent CLIs need", ctxText(l.Ctx), ctxText(TargetCtx)))
	} else {
		add("context", "ok", ctxText(l.Ctx)+" context")
	}
	f.Agent = f.Tools && l.Ctx >= TargetCtx
	f.Status = status(f.Checks)
	return f
}

func status(cs []Check) string {
	s := Fits
	rank := map[string]int{Fits: 0, Busy: 1, NeedsSetup: 2, No: 3}
	for _, c := range cs {
		var to string
		switch c.State {
		case "fail":
			to = No
		case "setup":
			to = NeedsSetup
		case "busy":
			to = Busy
		default:
			continue
		}
		if rank[to] > rank[s] {
			s = to
		}
	}
	return s
}

func basis(p Proof, gates []string, card string, estimate bool) (string, string) {
	at := ""
	if p.At != nil && *p.At != "" {
		at = ", " + *p.At
	}
	full := contains(gates, "tools") && contains(gates, "context")
	var b, text string
	switch {
	case p.Reported:
		src := p.On
		if src == "" {
			src = "its publisher"
		}
		b, text = Reported, "reported by "+src+"; no registry run"
	case p.Legacy || !full:
		checked := "nothing"
		if len(gates) > 0 {
			checked = strings.Join(gates, ", ")
		}
		b, text = LoadChat, "an older run checked "+checked+at
	case p.Proxy != "":
		b, text = Sibling, "tested on "+p.Proxy+at
	default:
		b, text = Tested, "tested on this card"+at
	}
	if estimate {
		// The claim is about another card: say which, and what it rests
		// on there.
		there := strings.Replace(text, "this card", "it", 1)
		return Estimate, "AFK estimate from " + card + " (" + there + ")"
	}
	return b, text
}

var basisRank = map[string]int{Tested: 0, Sibling: 1, Estimate: 2, LoadChat: 3, Reported: 4}

func sortFits(fs []Fit) {
	rank := map[string]int{Fits: 0, Busy: 1, NeedsSetup: 2, No: 3}
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		if rank[a.Status] != rank[b.Status] {
			return rank[a.Status] < rank[b.Status]
		}
		if a.Cards != b.Cards {
			return a.Cards < b.Cards
		}
		if a.Pick != b.Pick {
			return a.Pick
		}
		return basisRank[a.Basis] < basisRank[b.Basis]
	})
}

// dedupe keeps the first recipe per model and engine (an estimate from
// two cards lists the larger card's first).
func dedupe(fs []Fit) []Fit {
	seen := map[string]bool{}
	var out []Fit
	for _, f := range fs {
		k := f.Model + "|" + f.Engine + "|" + strconv.Itoa(f.Ctx)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
	}
	return out
}

// engineKind is the engine's name from its profile id
// ("sglang-exl3-...@digest" is sglang-exl3).
func engineKind(e string) string {
	e, _, _ = strings.Cut(e, "@")
	for _, k := range []string{"llama.cpp", "sglang-exl3", "tabbyapi", "exllamav3", "sglang", "vllm", "mlx-vlm", "omlx", "mlx"} {
		if e == k || strings.HasPrefix(e, k+"-") {
			return k
		}
	}
	k, _, _ := strings.Cut(e, "-")
	return k
}

// memFraction is the share of the GPU's memory the server takes at
// start, from its arguments (vLLM, SGLang), and the flag that set it.
func memFraction(args []string) (float64, string) {
	for i, a := range args {
		flag, val, ok := strings.Cut(a, "=")
		if flag != "--gpu-memory-utilization" && flag != "--mem-fraction-static" {
			continue
		}
		if !ok && i+1 < len(args) {
			val = args[i+1]
		}
		if v, err := strconv.ParseFloat(val, 64); err == nil && v > 0 && v <= 1 {
			return v, flag
		}
	}
	return 0, ""
}

func homeDisk(m hw.Machine) (hw.Disk, bool) {
	for _, d := range m.Disks {
		for _, l := range d.Labels {
			if l == "home folder" {
				return d, true
			}
		}
	}
	return hw.Disk{}, false
}

// hostOS is the OS a host recipe's program is built for ("" unknown).
func hostOS(l Launch) string {
	if l.Backend == "metal" {
		return "darwin"
	}
	if len(l.Command) > 0 && strings.HasSuffix(strings.ToLower(l.Command[0]), ".exe") {
		return "windows"
	}
	u := strings.ToLower(l.Install)
	switch {
	case strings.Contains(u, "-win-"), strings.Contains(u, "windows"):
		return "windows"
	case strings.Contains(u, "macos"), strings.Contains(u, "darwin"):
		return "darwin"
	case strings.Contains(u, "ubuntu"), strings.Contains(u, "linux"):
		return "linux"
	}
	return ""
}

func osName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return goos
}

func containerNames(c hw.Containers) string {
	var p []string
	if c.Docker != "" {
		p = append(p, "docker")
	}
	if c.Podman != "" {
		p = append(p, "podman")
	}
	return strings.Join(p, ", ")
}

// versionLess is whether a dotted version is below want ("12.9" < 13.0).
func versionLess(v string, want float64) bool {
	maj, min, _ := strings.Cut(v, ".")
	a, err1 := strconv.Atoi(maj)
	b, err2 := strconv.Atoi(strings.SplitN(min+".0", ".", 2)[0])
	if err1 != nil || err2 != nil {
		return false
	}
	wa := int(want)
	wb := int((want-float64(wa))*10 + 0.5)
	return a < wa || (a == wa && b < wb)
}

func trimFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func ctxText(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return strconv.Itoa(n/1024) + "K"
	}
	return strconv.Itoa(n)
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
