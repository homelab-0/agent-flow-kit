package router

import (
	"strings"
	"testing"
)

func rulesRouter() *Router {
	probe := &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}, "codex": {Installed: true}, "opencode": {Installed: true}}, Pools: map[string]Pool{}}
	return &Router{Catalog: DefaultCatalog(), Probe: probe}
}

func TestUseKeepsOnlyWhatItNames(t *testing.T) {
	r := rulesRouter()
	in := Input{Stage: "build", Risk: "medium"}
	free := r.Select(in)
	if free.IsFallback() || len(free.Rules) != 0 {
		t.Fatalf("without rules: %+v", free)
	}
	for _, cli := range []string{"claude", "codex"} {
		in.Rules = []Rule{{Name: "only " + cli, Use: []string{cli}}}
		got := r.Select(in)
		if got.IsFallback() || got.Harness != cli {
			t.Fatalf("use %s picked %s / %s", cli, got.Harness, got.Model)
		}
		if len(got.Rules) != 1 || got.Rules[0].Name != "only "+cli || got.Rules[0].Source != "config" || got.Rules[0].Removed == 0 {
			t.Errorf("use %s: effects %+v", cli, got.Rules)
		}
	}
	// A pool id names one pool.
	in.Rules = []Rule{{Name: "chatgpt plan", Use: []string{"openai-plus"}}}
	if got := r.Select(in); got.EntitlementPool != "openai-plus" {
		t.Errorf("use openai-plus picked pool %s", got.EntitlementPool)
	}
}

func TestNeverDropsWhatItNames(t *testing.T) {
	r := rulesRouter()
	in := Input{Stage: "build", Risk: "medium"}
	first := r.Select(in)
	in.Rules = []Rule{{Name: "not that one", Never: []string{first.Harness}}}
	second := r.Select(in)
	if second.IsFallback() || second.Harness == first.Harness {
		t.Fatalf("never %s still picked %s", first.Harness, second.Harness)
	}
	// A class names every route of that kind: with plans ruled out
	// nothing on a paid sign-in is left.
	noPlans := []Rule{{Name: "no plans", Never: []string{RulePlan}}}
	if got := r.Select(Input{Stage: "research", Risk: "low", Rules: noPlans}); !got.IsFallback() && !got.IsFree {
		t.Fatalf("never plan picked %s / %s on %s", got.Harness, got.Model, got.EntitlementPool)
	}
	// When rules leave nothing, each says what it removed.
	in.Rules = []Rule{{Name: "no claude", Project: true, Never: []string{"claude"}}, {Name: "no codex", Never: []string{"codex"}}, {Name: "no opencode", Never: []string{"opencode"}}}
	none := r.Select(in)
	if !none.IsFallback() {
		t.Fatalf("every CLI ruled out, yet picked %s / %s", none.Harness, none.Model)
	}
	if len(none.Rules) != 3 || none.Rules[0].Removed == 0 || none.Rules[1].Removed == 0 || none.Rules[0].Source != "project" {
		t.Fatalf("effects %+v", none.Rules)
	}
	if got := RulesText(none.Rules); !strings.Contains(got, `this project's rule "no claude"`) || !strings.Contains(got, `the rule "no codex"`) {
		t.Errorf("text %q", got)
	}
}

// A rule can only take routes away: whatever the rules, the pick is one
// the router would have had without them.
func TestRulesNeverAddARoute(t *testing.T) {
	r := rulesRouter()
	r.Probe.Harnesses["codex"] = HarnessState{Installed: false}
	in := Input{Stage: "build", Risk: "medium", Rules: []Rule{{Name: "codex only", Use: []string{"codex"}}}}
	if got := r.Select(in); !got.IsFallback() {
		t.Fatalf("codex isn't installed, yet use codex picked %s / %s", got.Harness, got.Model)
	}
	// A name nothing answers to keeps nothing.
	in.Rules = []Rule{{Name: "typo", Use: []string{"cluade"}}}
	if got := r.Select(in); !got.IsFallback() {
		t.Fatalf("an unknown name picked %s", got.Harness)
	}
}

func TestRuleClassesDontOverlap(t *testing.T) {
	yes := true
	for _, tc := range []struct {
		c      Candidate
		cclass string
		free   bool
		class  string
		cli    string
	}{
		{Candidate{Harness: "claude", LaunchClass: "claude-native", EntitlementPool: "anthropic-max"}, "subscription", false, RulePlan, "claude"},
		{Candidate{Harness: "opencode", EntitlementPool: "opencode-free", IsFree: &yes}, "free", true, RuleFree, "opencode"},
		// A local or a gateway model runs through claude, but it is not
		// "claude" to a rule: that name means Claude's own sign-in.
		{Candidate{Harness: "claude", LaunchClass: LocalLaunch, EntitlementPool: LocalPool, IsFree: &yes}, "local", true, RuleLocal, ""},
		{Candidate{Harness: "claude", LaunchClass: "claude-gateway", RequiresGateway: true, EntitlementPool: "litellm-local"}, "free", true, RuleGateway, ""},
		{Candidate{Harness: "claude", EntitlementPool: "anthropic-api"}, "api-metered", false, RuleMetered, "claude"},
	} {
		s := subjectOf(tc.c, tc.cclass, tc.free)
		if s.class != tc.class || s.harness != tc.cli {
			t.Errorf("%s/%s: class %q cli %q, want %q %q", tc.c.Harness, tc.c.LaunchClass, s.class, s.harness, tc.class, tc.cli)
		}
		n := 0
		for _, cl := range RuleClasses {
			if s.named([]string{cl}) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s/%s is in %d classes", tc.c.Harness, tc.c.LaunchClass, n)
		}
	}
	local := subjectOf(Candidate{Harness: "claude", LaunchClass: LocalLaunch, EntitlementPool: LocalPool}, "local", true)
	if (Rule{Never: []string{"claude"}}).allows(local) != true || (Rule{Use: []string{"claude"}}).allows(local) != false {
		t.Error("claude named a local model")
	}
}

func TestAPinIsRuledOutToo(t *testing.T) {
	r := rulesRouter()
	rules := []Rule{{Name: "no codex here", Never: []string{"codex"}}, {Name: "paid plans only", Use: []string{RulePlan}}}
	if got, unsure := r.RuledOut("codex", "gpt-6-astra", rules); got != "no codex here" || unsure {
		t.Errorf("codex pin: %q unsure=%v", got, unsure)
	}
	if got, _ := r.RuledOut("claude", "sonnet", rules); got != "" {
		t.Errorf("claude pin ruled out by %q", got)
	}
	if got, _ := r.RuledOut("claude", "sonnet", nil); got != "" {
		t.Errorf("no rules: %q", got)
	}
}

// A pin is the same route to a rule as the one Select would have offered:
// a free model the CLI reported is free, pinned or not.
func TestAPinnedFreeModelIsFreeToARule(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{
		"opencode": {Installed: true, ModelsKnown: true, Models: []string{"opencode/big-pickle-free"}},
	}, Pools: map[string]Pool{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	never := []Rule{{Name: "client code stays on paid plans", Never: []string{RuleFree}}}

	base := r.Select(Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{"opencode"}})
	if base.IsFallback() || base.Model != "opencode/big-pickle-free" {
		t.Fatalf("without the rule the router picked %+v", base)
	}
	if got := r.Select(Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{"opencode"}, Rules: never}); !got.IsFallback() {
		t.Fatalf("the router kept the free route: %+v", got)
	}
	for _, rules := range [][]Rule{
		never,
		{{Name: "paid only", Use: []string{RulePlan}}},
		{{Name: "no OpenCode free tier", Never: []string{"opencode-free"}}},
	} {
		if name, unsure := r.RuledOut("opencode", "opencode/big-pickle-free", rules); name != rules[0].Name || unsure {
			t.Errorf("%q let the pinned free model through (got %q, unsure=%v)", rules[0].Name, name, unsure)
		}
	}
	// A free model the CLI didn't list is still known by its name.
	r.Probe = &Probe{Harnesses: map[string]HarnessState{"opencode": {Installed: true}}, Pools: map[string]Pool{}}
	if name, _ := r.RuledOut("opencode", "opencode/other-free", never); name == "" {
		t.Error("an unlisted opencode free model passed never=[free]")
	}
	if name, _ := r.RuledOut("opencode", "opencode/other-free", []Rule{{Name: "free only", Use: []string{RuleFree}}}); name != "" {
		t.Errorf("use=[free] stopped a free model: %q", name)
	}
}

// A model the catalog doesn't list still runs on the CLI's own sign-in,
// so a rule about that plan holds for it.
func TestAPinnedModelTheCatalogDoesNotListIsOnItsCLIsPlan(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"claude": {Installed: true}}, Pools: map[string]Pool{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	rules := []Rule{{Name: "keep off the Max plan", Never: []string{"anthropic-max"}}}
	for _, m := range []string{"sonnet", "haiku", "claude-opus-5-5", "opus[1m]"} {
		if name, unsure := r.RuledOut("claude", m, rules); name == "" || unsure {
			t.Errorf("never=[anthropic-max] let claude / %s through (unsure=%v)", m, unsure)
		}
		if name, _ := r.RuledOut("claude", m, []Rule{{Name: "no free", Never: []string{RuleFree, RuleLocal, RuleGateway}}}); name != "" {
			t.Errorf("claude / %s on its plan was stopped by %q", m, name)
		}
		if name, _ := r.RuledOut("claude", m, []Rule{{Name: "plans", Use: []string{RulePlan}}}); name != "" {
			t.Errorf("use=[plan] stopped claude / %s", m)
		}
	}
}

// When AFK can't tell what a pinned route costs, a rule about price or
// plan stops it and says so; a rule about another CLI doesn't.
func TestAPinAFKCannotClassifyIsStoppedByAnyRuleItMightBreak(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"pi": {Installed: true}, "opencode": {Installed: true}}, Pools: map[string]Pool{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	for _, tc := range []struct {
		name          string
		harness, mdl  string
		rule          Rule
		stops, unsure bool
	}{
		{"a class", "pi", "some-model", Rule{Never: []string{RuleFree}}, true, true},
		{"metered", "opencode", "openrouter/x", Rule{Never: []string{RuleMetered}}, true, true},
		{"a pool", "pi", "some-model", Rule{Never: []string{"anthropic-max"}}, true, true},
		{"use of a class", "pi", "some-model", Rule{Use: []string{RulePlan}}, true, true},
		{"the CLI itself", "pi", "some-model", Rule{Never: []string{"pi"}}, true, false},
		{"another CLI", "pi", "some-model", Rule{Never: []string{"codex"}}, false, false},
		{"local and gateway", "pi", "some-model", Rule{Never: []string{RuleLocal, RuleGateway}}, false, false},
		{"use of the CLI", "pi", "some-model", Rule{Use: []string{"pi", "claude"}}, false, false},
	} {
		tc.rule.Name = tc.name
		name, unsure := r.RuledOut(tc.harness, tc.mdl, []Rule{tc.rule})
		if (name != "") != tc.stops || unsure != tc.unsure {
			t.Errorf("%s: stopped=%v unsure=%v, want %v %v", tc.name, name != "", unsure, tc.stops, tc.unsure)
		}
	}
}

// Codex signed in with an API key bills per token: to a rule it is
// metered, not a plan, routed or pinned.
func TestACLIOnAnAPIKeyIsMeteredToARule(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"codex": {Installed: true}}, Pools: map[string]Pool{},
		Bindings: map[string][]string{"api-metered": {"codex"}}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	if got := r.Select(Input{Stage: "build", Risk: "medium"}); got.IsFallback() || got.Harness != "codex" {
		t.Fatalf("without a rule: %+v", got)
	}
	for _, rules := range [][]Rule{
		{{Name: "nothing billed per token", Never: []string{RuleMetered}}},
		{{Name: "paid plans only", Use: []string{RulePlan}}},
	} {
		if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: rules}); !got.IsFallback() {
			t.Errorf("%q let through %s / %s", rules[0].Name, got.Harness, got.Model)
		}
		if name, unsure := r.RuledOut("codex", "gpt-6-astra", rules); name == "" || unsure {
			t.Errorf("%q let the pin through (unsure=%v)", rules[0].Name, unsure)
		}
		if name, _ := r.RuledOut("codex", "a-model-not-in-the-catalog", rules); name == "" {
			t.Errorf("%q let a pin of an unlisted model through", rules[0].Name)
		}
	}
	if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: []Rule{{Name: "codex only", Use: []string{"codex"}}}}); got.IsFallback() {
		t.Error("a rule that names the CLI no longer matches it on an API key")
	}
}
