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
	if got := r.RuledOut("codex", "gpt-6-astra", rules); got != "no codex here" {
		t.Errorf("codex pin: %q", got)
	}
	if got := r.RuledOut("claude", "sonnet", rules); got != "" {
		t.Errorf("claude pin ruled out by %q", got)
	}
	if got := r.RuledOut("claude", "sonnet", nil); got != "" {
		t.Errorf("no rules: %q", got)
	}
}
