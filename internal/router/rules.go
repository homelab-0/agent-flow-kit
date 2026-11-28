package router

import (
	"fmt"
	"strings"
)

// Route rules: what the person (or the project they are in) said about
// where work may go. A rule only ever narrows the choice: use keeps the
// routes it names, never drops them. Nothing a rule says can add a route
// the router would not have had, and the router never sets a rule aside
// to find a route.

// The classes a rule can name besides a CLI or a pool.
const (
	RuleFree    = "free"    // a vendor's or a CLI's free tier
	RuleLocal   = "local"   // a model on this machine
	RuleGateway = "gateway" // a model behind a gateway
	RulePlan    = "plan"    // a CLI on its own paid sign-in
	RuleMetered = "metered" // an API billed per token
)

// RuleClasses are the classes a rule can name.
var RuleClasses = []string{RuleFree, RuleLocal, RuleGateway, RulePlan, RuleMetered}

// Rule is one rule that applies to this routing question (its conditions
// already matched).
type Rule struct {
	Name string
	// Project says the rule came from the project's own file, not the
	// person's config.
	Project bool
	// Use keeps only the routes it names; Never drops the ones it names.
	// Each entry is a CLI's name (that CLI on its own sign-in), a pool
	// id, or a class.
	Use, Never []string
}

// RuleEffect is what a rule did to one routing question.
type RuleEffect struct {
	Name   string   `json:"name"`
	Source string   `json:"source"` // "config" or "project"
	Use    []string `json:"use,omitempty"`
	Never  []string `json:"never,omitempty"`
	// Removed is how many routes that were otherwise usable the rule
	// took out.
	Removed int `json:"removed"`
}

// ruleSubject is what a rule is checked against: one candidate route.
type ruleSubject struct {
	harness, pool, class string
	// unsure says AFK can't tell which plan or price the route runs on:
	// only the CLI is known. A rule that might be about such a route
	// stops it (Rule.stopsUnknown).
	unsure bool
}

// subjectOf describes a candidate for the rules. The classes don't
// overlap: a local model is local and a gateway model is gateway,
// whatever they cost, and a CLI's name means that CLI on its own sign-in.
func subjectOf(c Candidate, cclass string, isFree bool) ruleSubject {
	s := ruleSubject{harness: c.Harness, pool: c.EntitlementPool}
	switch {
	case c.LaunchClass == LocalLaunch:
		s.class, s.harness = RuleLocal, ""
	case c.RequiresGateway || strings.HasSuffix(c.LaunchClass, "-gateway"):
		s.class, s.harness = RuleGateway, ""
	case cclass == "api-metered":
		s.class = RuleMetered
	case isFree || cclass == "free":
		s.class = RuleFree
	default:
		s.class = RulePlan
	}
	return s
}

func (s ruleSubject) named(list []string) bool {
	for _, t := range list {
		if t != "" && (t == s.class || t == s.harness || t == s.pool) {
			return true
		}
	}
	return false
}

// allows reports whether the rule lets the subject through.
func (ru Rule) allows(s ruleSubject) bool {
	if s.unsure {
		return !ru.stopsUnknown(s.harness)
	}
	if s.named(ru.Never) {
		return false
	}
	return len(ru.Use) == 0 || s.named(ru.Use)
}

// ruleTally counts what each rule removed in one Select.
type ruleTally struct {
	rules   []Rule
	removed []int
}

func newRuleTally(rules []Rule) *ruleTally {
	return &ruleTally{rules: rules, removed: make([]int, len(rules))}
}

// allows checks a candidate against every rule. A candidate more than
// one rule would drop counts for each of them.
func (t *ruleTally) allows(s ruleSubject) bool {
	ok := true
	for i, ru := range t.rules {
		if !ru.allows(s) {
			t.removed[i]++
			ok = false
		}
	}
	return ok
}

func (t *ruleTally) effects() []RuleEffect {
	if len(t.rules) == 0 {
		return nil
	}
	out := make([]RuleEffect, len(t.rules))
	for i, ru := range t.rules {
		src := "config"
		if ru.Project {
			src = "project"
		}
		out[i] = RuleEffect{Name: ru.Name, Source: src, Use: ru.Use, Never: ru.Never, Removed: t.removed[i]}
	}
	return out
}

// subjectFor is the candidate as the rules see it, with what the probe
// knows about the sign-in it would run on. Select and RuledOut both ask
// here, so a route is the same thing to a rule however it was reached.
func (r *Router) subjectFor(c Candidate, probe *Probe) ruleSubject {
	var pool Pool
	if probe != nil {
		pool = probe.Pools[c.EntitlementPool]
	}
	cclass := c.CostClass
	if cclass == "" {
		cclass = pool.CostClass
	}
	if cclass == "" && r.Catalog != nil {
		cclass = r.Catalog.Pools[c.EntitlementPool].CostClass
	}
	s := subjectOf(c, cclass, c.IsFree != nil && *c.IsFree)
	// A CLI signed in with an API key bills its own models per token,
	// whatever plan the catalog files them under.
	if s.class == RulePlan && native(c) && planHome[c.EntitlementPool] == c.Harness {
		switch {
		case onAPIKey(probe, c.Harness):
			s.class, s.pool = RuleMetered, "api-metered"
		case loginUnknown(probe, c.Harness, c.EntitlementPool):
			s = ruleSubject{harness: c.Harness, unsure: true}
		}
	}
	return s
}

// loginUnknown reports whether AFK asked which sign-in a CLI is on and
// got no answer. Codex is the one CLI that is asked (its plan or an API
// key): when its own status command is slow, missing or says something
// AFK doesn't know, the probe binds it to neither, and a rule must not
// take it for the plan.
func loginUnknown(probe *Probe, harness, pool string) bool {
	return harness == "codex" && probe != nil && probe.Bindings != nil &&
		!contains(probe.Bindings[pool], harness) && !contains(probe.Bindings["api-metered"], harness)
}

// onAPIKey reports whether the probe found the CLI signed in with an API
// key instead of its plan.
func onAPIKey(probe *Probe, harness string) bool {
	return probe != nil && contains(probe.Bindings["api-metered"], harness)
}

// pinSubject describes a route pinned by hand for the rules: the CLI
// running the model on its own sign-in. known is false when AFK can't
// tell which plan or price that is (a model no catalog entry and no CLI
// list covers, on a CLI with no plan of its own).
func (r *Router) pinSubject(harness, model string) (s ruleSubject, known bool) {
	var cands []Candidate
	if r.Catalog != nil {
		cands = withReported(r.candidates(true), r.Probe)
	}
	for _, c := range cands {
		if c.Harness == harness && (c.Model == model || c.CanonicalModel == model) && native(c) {
			// A CLI running another vendor's model (OpenCode on a Grok
			// model) is on that vendor's plan only when AFK can see it
			// signed in there. Otherwise how it pays is not known.
			if r.Probe != nil && !r.Probe.signedIn(c.Harness, c.EntitlementPool) {
				return ruleSubject{harness: harness, unsure: true}, false
			}
			s = r.subjectFor(c, r.Probe)
			return s, !s.unsure
		}
	}
	s = ruleSubject{harness: harness, unsure: true}
	pool := planPool[harness]
	switch {
	case harness == "opencode":
		// OpenCode's own free models are the only ones of its models
		// whose price is known.
		if !(strings.HasPrefix(model, "opencode/") && strings.HasSuffix(model, "-free")) {
			return s, false
		}
		s.pool, s.class, s.unsure = pool, RuleFree, false
	case pool == "" || loginUnknown(r.Probe, harness, pool):
		return s, false
	case onAPIKey(r.Probe, harness):
		s.pool, s.class = "api-metered", RuleMetered
	default:
		s.pool, s.class = pool, RulePlan
	}
	s.unsure = false
	return s, true
}

// stopsUnknown reports whether the rule stops a route whose plan and
// price AFK can't tell. Only the CLI is known, so a rule that names that
// CLI decides it. A rule that names anything else (a class, a pool) might
// be about it, and that is enough to stop it: OpenCode and Pi take any
// provider, so a model AFK doesn't know may be local, behind a gateway,
// free or billed per token.
func (ru Rule) stopsUnknown(harness string) bool {
	for _, t := range ru.Never {
		if t == harness || (t != "" && !contains(probeHarnesses, t)) {
			return true
		}
	}
	return len(ru.Use) > 0 && !contains(ru.Use, harness)
}

// RuledOut names the rule that stops a CLI running a model on its own
// sign-in ("" when none does), for a route pinned by hand: a pin doesn't
// go through Select, and a rule holds for it all the same. unsure says
// the rule stopped it because AFK can't tell which plan or price the
// route is on, not because it is known to be what the rule names.
func (r *Router) RuledOut(harness, model string, rules []Rule) (name string, unsure bool) {
	if len(rules) == 0 {
		return "", false
	}
	s, known := r.pinSubject(harness, model)
	if !known {
		s = ruleSubject{harness: harness, unsure: true}
	}
	for _, ru := range rules {
		if !ru.allows(s) {
			return ru.Name, s.unsure && !contains(ru.Never, harness)
		}
	}
	return "", false
}

// RulesText names the rules that removed routes, for the no-route
// message: `the rule "client code stays on paid plans" (4 routes)`.
func RulesText(effects []RuleEffect) string {
	var parts []string
	for _, e := range effects {
		if e.Removed == 0 {
			continue
		}
		who := "the rule"
		if e.Source == "project" {
			who = "this project's rule"
		}
		n := "routes"
		if e.Removed == 1 {
			n = "route"
		}
		parts = append(parts, fmt.Sprintf("%s %q (%d %s)", who, e.Name, e.Removed, n))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
