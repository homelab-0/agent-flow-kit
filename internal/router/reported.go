package router

import (
	"regexp"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
)

// A CLI that reported its models (HarnessState.ModelsKnown) is routed
// from that list: a catalog model it didn't list is not offered on it,
// and a model it listed that the catalog doesn't know is offered without
// a benchmark score. A CLI that reported nothing is routed from the
// catalog alone, as before.

// planPool is the plan pool each CLI's own models draw on.
var planPool = map[string]string{
	"claude": "anthropic-max", "codex": "openai-plus", "grok": "xai-grok",
	"agy": "antigravity-pool", "opencode": "opencode-free",
}

// reEffortTier is the effort tier some CLIs put at the end of a model
// name (Antigravity: gemini-4-hydrogen-high).
var reEffortTier = regexp.MustCompile(`-(minimal|low|medium|high|xhigh|max)$`)

// baseModel is a reported model name without its effort tier, and the
// tier ("" when it has none).
func baseModel(name string) (base, effort string) {
	if m := reEffortTier.FindStringSubmatch(name); m != nil {
		return strings.TrimSuffix(name, m[0]), m[1]
	}
	return name, ""
}

// modelReported says whether a CLI's reported list has the model: by its
// name, or by its name with an effort tier.
func modelReported(list []string, model string) bool {
	want, _ := baseModel(model)
	for _, m := range list {
		if m == model {
			return true
		}
		if b, _ := baseModel(m); b == want {
			return true
		}
	}
	return false
}

// native reports whether a candidate runs on its CLI's own account (not
// through a gateway or a local engine), so that CLI's list covers it.
func native(c Candidate) bool {
	return !c.RequiresGateway && c.LaunchClass != LocalLaunch && !strings.HasSuffix(c.LaunchClass, "-gateway")
}

// OpenCodeCost joins an exact provider/model ID to the CLI's report.
// Price evidence alone never enables a model that isn't listed.
func (p *Probe) OpenCodeCost(id string) string {
	if p == nil || p.OpenCodePrices == nil {
		return modelprice.Unknown
	}
	hs := p.Harnesses["opencode"]
	if !hs.ModelsKnown || !contains(hs.Models, id) {
		return modelprice.Unknown
	}
	return p.OpenCodePrices.Cost(id, p.now())
}

// withReported applies what the CLIs reported to the candidates: it drops
// the native ones their CLI didn't list and adds the listed models no
// candidate covers.
func withReported(cands []Candidate, probe *Probe) []Candidate {
	if probe == nil {
		return cands
	}
	// What each CLI listed: its models without their effort tier, in
	// order, and the tiers listed for each.
	type listed struct {
		order   []string
		efforts map[string][]string
	}
	lists := map[string]listed{}
	for _, h := range probeHarnesses {
		hs := probe.Harnesses[h]
		if !hs.ModelsKnown {
			continue
		}
		l := listed{efforts: map[string][]string{}}
		for _, m := range hs.Models {
			b, e := baseModel(m)
			if h == "opencode" {
				b, e = m, ""
			} // provider IDs can end in a literal effort word
			if _, seen := l.efforts[b]; !seen {
				l.order = append(l.order, b)
				l.efforts[b] = nil
			}
			if e != "" && !contains(l.efforts[b], e) {
				l.efforts[b] = append(l.efforts[b], e)
			}
		}
		lists[h] = l
	}
	out := make([]Candidate, 0, len(cands))
	covered := map[string]bool{} // harness + "\x00" + base model
	for _, c := range cands {
		hs := probe.Harnesses[c.Harness]
		// Legacy discovery files and the built-in catalog cannot establish
		// the current price of a provider served by OpenCode.
		if native(c) && c.Harness == "opencode" && probe.OpenCodePrices != nil {
			if probe.OpenCodeCost(c.Model) != modelprice.Free {
				continue
			}
			free := true
			c.IsFree, c.CostClass, c.EntitlementPool = &free, "free", "opencode-free"
		}
		if native(c) && hs.ModelsKnown && !modelReported(hs.Models, c.Model) {
			continue
		}
		if native(c) {
			b, _ := baseModel(c.Model)
			if c.Harness == "opencode" {
				b = c.Model
			}
			covered[c.Harness+"\x00"+b] = true
			// A catalog model is offered only at the tiers its CLI
			// listed for it, never at one the plan doesn't have.
			if tiers := lists[c.Harness].efforts[b]; len(tiers) > 0 {
				c = atListedTiers(c, tiers)
			}
		}
		out = append(out, c)
	}
	for _, h := range probeHarnesses {
		pool := planPool[h]
		l, ok := lists[h]
		if !ok || pool == "" {
			continue
		}
		efforts, order := l.efforts, l.order
		// A CLI that names effort tiers in its model names sets the
		// effort that way only: its models without a tier have none.
		tiered := false
		for _, e := range efforts {
			tiered = tiered || len(e) > 0
		}
		for _, b := range order {
			if covered[h+"\x00"+b] {
				continue
			}
			// OpenCode lists the models of every provider it is set up
			// with, and its list carries no price. Only its own free
			// models are known to be free; the rest are not offered,
			// since AFK can't tell what they cost.
			if h == "opencode" && probe.OpenCodeCost(b) != modelprice.Free {
				continue
			}
			if tiered && efforts[b] == nil {
				efforts[b] = []string{}
			}
			c := Candidate{
				ID: h + ":" + b, Harness: h, LaunchClass: h + "-native", EntitlementPool: pool,
				Model: b, CanonicalModel: b, ModelFamily: FamilyOf(b), Effort: "medium", SupportedEfforts: efforts[b],
				Benchmarks: map[string]Benchmark{}, unrated: true,
			}
			if pool == "opencode-free" {
				free := true
				c.CostClass, c.IsFree = "free", &free
			}
			switch {
			case c.SupportedEfforts != nil && len(c.SupportedEfforts) == 0:
				c.Effort = ""
			case len(c.SupportedEfforts) > 0 && !contains(c.SupportedEfforts, "medium"):
				c.Effort = c.SupportedEfforts[0]
			}
			out = append(out, c)
		}
	}
	return out
}

// scoreReported gives a model a CLI reported, which the catalog has no
// candidate for, the scores the leaderboards list for it by name, as a
// gateway model of known identity gets them. They are measured scores
// only: a kind of task the boards didn't score stays unrated.
func (r *Router) scoreReported(cands []Candidate) []Candidate {
	if r.Catalog == nil || len(r.Catalog.Models) == 0 {
		return cands
	}
	boards := indexBoards(r.Catalog.Models)
	for i, c := range cands {
		if !c.unrated || !native(c) {
			continue
		}
		sm, ok := boards.find(modelKey(c.Model))
		// The suffix describes the offer. Only remove it for a confirmed
		// OpenCode offer, after trying the literal leaderboard ID.
		if !ok && c.Harness == "opencode" && c.CostClass == modelprice.Free && strings.HasSuffix(c.Model, "-free") {
			sm, ok = boards.find(modelKey(strings.TrimSuffix(c.Model, "-free")))
		}
		if ok {
			c.Benchmarks, c.unrated, c.measuredOnly = sm.Benchmarks, false, true
			cands[i] = c
		}
	}
	return cands
}

// atListedTiers narrows a candidate's efforts to the tiers its CLI
// listed, and moves its default effort onto one of them.
func atListedTiers(c Candidate, tiers []string) Candidate {
	sup := c.SupportedEfforts
	if sup == nil {
		sup = defaultEffort
	}
	var keep []string
	for _, e := range sup {
		if contains(tiers, e) {
			keep = append(keep, e)
		}
	}
	if len(keep) == 0 {
		keep = append(keep, tiers...)
	}
	c.SupportedEfforts = keep
	if !contains(keep, c.Effort) {
		c.Effort = keep[0]
		if contains(keep, "medium") {
			c.Effort = "medium"
		}
	}
	return c
}

// FamilyOf guesses a model's maker from its name, for cross-family
// review and for telling a race's two vendors apart; "" when the name doesn't say.
func FamilyOf(model string) string {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case strings.HasPrefix(m, "claude"), strings.HasPrefix(m, "sonnet"), strings.HasPrefix(m, "opus"), strings.HasPrefix(m, "haiku"):
		return "anthropic"
	case strings.HasPrefix(m, "gpt"), strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"), strings.HasPrefix(m, "codex"):
		return "openai"
	case strings.HasPrefix(m, "gemini"):
		return "google"
	case strings.HasPrefix(m, "grok"):
		return "xai"
	}
	return ""
}

// Inventory includes display-only entries for provider models the CLI
// reports but AFK cannot safely offer for automatic routing.
func (r *Router) Inventory(allowMetered bool) []Candidate {
	out := r.AllCandidates(allowMetered)
	if r.Probe == nil {
		return out
	}
	seen := map[string]bool{}
	for _, c := range out {
		if native(c) {
			seen[c.Harness+"\x00"+c.Model] = true
		}
	}
	for _, h := range harness.Names() {
		if planPool[h] != "" && h != "opencode" {
			continue
		}
		hs := r.Probe.Harnesses[h]
		if !hs.ModelsKnown {
			continue
		}
		for _, model := range hs.Models {
			key := h + "\x00" + model
			if seen[key] {
				continue
			}
			seen[key] = true
			cost := modelprice.Unknown
			if h == "opencode" {
				cost = r.Probe.OpenCodeCost(model)
			}
			out = append(out, Candidate{Harness: h, Model: model, CanonicalModel: model, LaunchClass: h + "-native", CostClass: cost, unrated: true, pinOnly: true})
		}
	}
	return r.scoreReported(out)
}

// InventoryCost is the same account classification used by route rules.
func (r *Router) InventoryCost(c Candidate) (cost, reason string) {
	if c.pinOnly {
		return c.CostClass, "reported only · no automatic route"
	}
	s := r.subjectFor(c, r.Probe)
	if !s.known() {
		return modelprice.Unknown, "login unknown"
	}
	if s.class == RuleGateway && c.CostClass == MeteredPool {
		return RuleMetered, "gateway"
	}
	return s.class, ""
}
