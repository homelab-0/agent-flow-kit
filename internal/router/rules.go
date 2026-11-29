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
	// Pack names the pack the rule came from (afk pack), if one did.
	Pack string
	// Use keeps only the routes it names; Never drops the ones it names.
	// Each entry is a CLI's name (that CLI on its own sign-in), a pool
	// id, or a class.
	Use, Never []string
}

// RuleEffect is what a rule did to one routing question.
type RuleEffect struct {
	Name   string `json:"name"`
	Source string `json:"source"` // "config", "project" or "pack"
	// Pack names the pack a "pack" rule came from.
	Pack  string   `json:"pack,omitempty"`
	Use   []string `json:"use,omitempty"`
	Never []string `json:"never,omitempty"`
	// Removed is how many routes that were otherwise usable the rule
	// took out.
	Removed int `json:"removed"`
	// Unsure is how many of those it took out because AFK couldn't tell
	// which sign-in they run on, not because they are what it names.
	Unsure int `json:"unsure,omitempty"`
}

// ruleSubject is what a rule is checked against: one candidate route.
type ruleSubject struct {
	harness, pool, class string
	// unsure says AFK can't tell which plan or price the route runs on:
	// only the CLI is known. A rule that might be about such a route
	// stops it (Rule.stopsUnknown).
	unsure bool
	// either says the route is one of these and AFK can't tell which (a
	// CLI that is on its plan or on an API key, and didn't say). A rule
	// lets it through only when it lets every one of them through.
	either []ruleSubject
}

// known says AFK can tell what the route is.
func (s ruleSubject) known() bool { return !s.unsure && len(s.either) == 0 }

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
	if len(s.either) > 0 {
		for _, alt := range s.either {
			if !ru.allows(alt) {
				return false
			}
		}
		return true
	}
	if s.unsure {
		return !ru.stopsUnknown(s.harness)
	}
	if s.named(ru.Never) {
		return false
	}
	return len(ru.Use) == 0 || s.named(ru.Use)
}

// cantTell reports whether the rule stops the subject only because AFK
// doesn't know what the route is: there is something it could be that
// the rule would let through.
func (ru Rule) cantTell(s ruleSubject) bool {
	if ru.allows(s) {
		return false
	}
	if len(s.either) > 0 {
		for _, alt := range s.either {
			if ru.allows(alt) {
				return true
			}
		}
		return false
	}
	if !s.unsure || contains(ru.Never, s.harness) {
		return false
	}
	if len(ru.Use) == 0 || contains(ru.Use, s.harness) {
		return true
	}
	// use names only CLIs, and not this one: it is stopped whatever it
	// runs on. A class or a pool in use is something it might be.
	for _, t := range ru.Use {
		if t != "" && !contains(probeHarnesses, t) {
			return true
		}
	}
	return false
}

// ruleTally counts what each rule removed in one Select.
type ruleTally struct {
	rules           []Rule
	removed, unsure []int
}

func newRuleTally(rules []Rule) *ruleTally {
	return &ruleTally{rules: rules, removed: make([]int, len(rules)), unsure: make([]int, len(rules))}
}

// allows checks a candidate against every rule. A candidate more than
// one rule would drop counts for each of them.
func (t *ruleTally) allows(s ruleSubject) bool {
	ok := true
	for i, ru := range t.rules {
		if !ru.allows(s) {
			t.removed[i]++
			if ru.cantTell(s) {
				t.unsure[i]++
			}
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
		switch {
		case ru.Project:
			src = "project"
		case ru.Pack != "":
			src = "pack"
		}
		out[i] = RuleEffect{Name: ru.Name, Source: src, Pack: ru.Pack, Use: ru.Use, Never: ru.Never, Removed: t.removed[i], Unsure: t.unsure[i]}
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
		case probe != nil && OnExtra(probe.Pools[c.EntitlementPool]):
			// A spent plan's extra usage is billed beyond the plan.
			s.class = RuleMetered
		case loginUnknown(probe, c.Harness, c.EntitlementPool):
			s = planOrKey(s)
		}
	}
	return s
}

// planOrKey is a CLI that is on its plan or on an API key, when it
// didn't say which: it is one of the two and nothing else, so only a rule
// that tells them apart stops it.
func planOrKey(plan ruleSubject) ruleSubject {
	return ruleSubject{harness: plan.harness, either: []ruleSubject{
		plan,
		{harness: plan.harness, pool: "api-metered", class: RuleMetered},
	}}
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
			return s, s.known()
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
	case pool == "":
		return s, false
	case loginUnknown(r.Probe, harness, pool):
		return planOrKey(ruleSubject{harness: harness, pool: pool, class: RulePlan}), false
	case onAPIKey(r.Probe, harness):
		s.pool, s.class = "api-metered", RuleMetered
	case r.Probe != nil && planHome[pool] == harness && OnExtra(r.Probe.Pools[pool]):
		s.pool, s.class = pool, RuleMetered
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
	s, _ := r.pinSubject(harness, model)
	for _, ru := range rules {
		if !ru.allows(s) {
			return ru.Name, ru.cantTell(s)
		}
	}
	return "", false
}

// HeldRuledOut names the rule that stops a route AFK already holds ("" when
// none does): the route of a conversation, which is launched again as it
// was first chosen and so doesn't go through Select. The route is
// described by its own launch class, pool and cost class, so a gateway
// route is a gateway route to a rule and a local one is local.
func (r *Router) HeldRuledOut(harness, launchClass, pool, costClass string, rules []Rule) string {
	if len(rules) == 0 {
		return ""
	}
	s := r.subjectFor(Candidate{Harness: harness, LaunchClass: launchClass, EntitlementPool: pool, CostClass: costClass}, r.Probe)
	for _, ru := range rules {
		if !ru.allows(s) {
			return ru.Name
		}
	}
	return ""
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
		switch e.Source {
		case "project":
			who = "this project's rule"
		case "pack":
			who = "the " + e.Pack + " pack's rule"
		}
		n := "routes"
		if e.Removed == 1 {
			n = "route"
		}
		unsure := ""
		switch {
		case e.Unsure == e.Removed && e.Removed == 1:
			unsure = ", because AFK can't tell which sign-in it runs on"
		case e.Unsure == e.Removed:
			unsure = ", because AFK can't tell which sign-in they run on"
		case e.Unsure > 0:
			unsure = fmt.Sprintf(", %d of them because AFK can't tell which sign-in they run on", e.Unsure)
		}
		parts = append(parts, fmt.Sprintf("%s %q (%d %s%s)", who, e.Name, e.Removed, n, unsure))
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
