package router

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/modelprice"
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
	probe.OpenCodePrices = &modelprice.Snapshot{Checked: probe.now(), Models: map[string]string{"opencode/big-pickle-free": "free"}}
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
	// A suffix without price evidence cannot authorize a free-only route.
	r.Probe = &Probe{Harnesses: map[string]HarnessState{"opencode": {Installed: true}}, Pools: map[string]Pool{}}
	if name, _ := r.RuledOut("opencode", "opencode/other-free", never); name == "" {
		t.Error("an unlisted opencode free model passed never=[free]")
	}
	if name, _ := r.RuledOut("opencode", "opencode/other-free", []Rule{{Name: "free only", Use: []string{RuleFree}}}); name == "" {
		t.Error("unverified name passed the free-only rule")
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
		// OpenCode and Pi take any provider: a model AFK doesn't know may
		// well be a local one or one behind a gateway.
		{"local", "opencode", "ollama/qwen3-coder", Rule{Never: []string{RuleLocal}}, true, true},
		{"gateway", "opencode", "openrouter/anthropic/claude-sonnet", Rule{Never: []string{RuleGateway}}, true, true},
		{"local on pi", "pi", "lmstudio/qwen", Rule{Never: []string{RuleLocal}}, true, true},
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
	// It is a pay-per-token route with no rule at all: picked only when
	// those are allowed, and then it says what it is.
	if got := r.Select(Input{Stage: "build", Risk: "medium"}); !got.IsFallback() {
		t.Fatalf("pay-per-token routes are off, and the router picked %s / %s (%s)", got.Harness, got.Model, got.CostClass)
	}
	got := r.Select(Input{Stage: "build", Risk: "medium", AllowMetered: true})
	if got.IsFallback() || got.Harness != "codex" || got.CostClass != MeteredPool || got.EntitlementPool != MeteredPool || got.PoolQuotaSource != SourceAPIKey || got.PoolHeadroomPct != nil {
		t.Fatalf("with pay-per-token routes allowed: %+v", got)
	}
	for _, rules := range [][]Rule{
		{{Name: "nothing billed per token", Never: []string{RuleMetered}}},
		{{Name: "paid plans only", Use: []string{RulePlan}}},
	} {
		if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: rules, AllowMetered: true}); !got.IsFallback() {
			t.Errorf("%q let through %s / %s", rules[0].Name, got.Harness, got.Model)
		}
		if name, unsure := r.RuledOut("codex", "gpt-6-astra", rules); name == "" || unsure {
			t.Errorf("%q let the pin through (unsure=%v)", rules[0].Name, unsure)
		}
		if name, _ := r.RuledOut("codex", "a-model-not-in-the-catalog", rules); name == "" {
			t.Errorf("%q let a pin of an unlisted model through", rules[0].Name)
		}
	}
	if got := r.Select(Input{Stage: "build", Risk: "medium", AllowMetered: true, Rules: []Rule{{Name: "codex only", Use: []string{"codex"}}}}); got.IsFallback() {
		t.Error("a rule that names the CLI no longer matches it on an API key")
	}
}

// OpenCode can run another vendor's model, and the catalog files that
// model under the vendor's plan. AFK can't see how OpenCode pays for it,
// so the router never offers it, and a pin of it is no plan route.
func TestAPinOnAnotherVendorsPlanIsNotTakenForThePlan(t *testing.T) {
	probe := &Probe{
		Harnesses: map[string]HarnessState{"opencode": {Installed: true}, "grok": {Installed: true}},
		Pools:     map[string]Pool{},
		// What a probe writes: opencode only ever on its own free pool.
		Bindings: map[string][]string{"opencode-free": {"opencode"}, "xai-grok": {"grok"}},
	}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	if got := r.Select(Input{Stage: "build", Risk: "medium", OnlyHarnesses: []string{"opencode"}}); !got.IsFallback() && got.Model == "xai/grok-4.5" {
		t.Fatalf("the router offers it: %+v", got)
	}
	for _, rules := range [][]Rule{
		{{Name: "nothing billed per token", Never: []string{RuleMetered}}},
		{{Name: "paid plans only", Use: []string{RulePlan}}},
	} {
		for _, model := range []string{"xai/grok-4.5", "xai/grok-4.6"} {
			if name, unsure := r.RuledOut("opencode", model, rules); name == "" || !unsure {
				t.Errorf("%q and a pin of opencode / %s: %q unsure=%v", rules[0].Name, model, name, unsure)
			}
		}
	}
	// Grok CLI itself, signed in, is on its plan.
	if name, _ := r.RuledOut("grok", "grok-4.5", []Rule{{Name: "plans", Use: []string{RulePlan}}}); name != "" {
		t.Errorf("grok on its own plan is stopped by %q", name)
	}
	// A rule that names OpenCode still decides it.
	if name, _ := r.RuledOut("opencode", "xai/grok-4.5", []Rule{{Name: "oc", Use: []string{"opencode"}}}); name != "" {
		t.Errorf("use = [opencode] stops opencode: %q", name)
	}
}

// Codex is asked whether it is on its plan or an API key. When it gives
// no answer AFK doesn't take it for the plan: a rule about a class or a
// pool stops it, routed or pinned, and a rule that names Codex decides.
func TestCodexWithNoAnswerAboutItsSignInIsNotThePlan(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"codex": {Installed: true}}, Pools: map[string]Pool{},
		Bindings: map[string][]string{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	if got := r.Select(Input{Stage: "build", Risk: "medium"}); got.IsFallback() || got.Harness != "codex" {
		t.Fatalf("without a rule codex still routes: %+v", got)
	}
	for _, rules := range [][]Rule{
		{{Name: "nothing billed per token", Never: []string{RuleMetered}}},
		{{Name: "paid plans only", Use: []string{RulePlan}}},
		{{Name: "not the ChatGPT plan", Never: []string{"openai-plus"}}},
	} {
		if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: rules}); !got.IsFallback() {
			t.Errorf("%q let through %s / %s", rules[0].Name, got.Harness, got.Model)
		}
		for _, model := range []string{"gpt-6-astra", "a-model-not-in-the-catalog"} {
			if name, unsure := r.RuledOut("codex", model, rules); name == "" || !unsure {
				t.Errorf("%q and a pin of codex / %s: %q unsure=%v", rules[0].Name, model, name, unsure)
			}
		}
	}
	byName := []Rule{{Name: "codex only", Use: []string{"codex"}}}
	if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: byName}); got.IsFallback() {
		t.Error("use = [codex] no longer matches codex")
	}
	if name, _ := r.RuledOut("codex", "gpt-6-astra", byName); name != "" {
		t.Errorf("use = [codex] stops the pin: %q", name)
	}
	// With an answer, it is what the answer says.
	probe.Bindings = map[string][]string{"openai-plus": {"codex"}}
	if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: []Rule{{Name: "plans", Use: []string{RulePlan}}}}); got.IsFallback() {
		t.Error("codex on its plan is stopped by use = [plan]")
	}
	// A probe that didn't look at sign-ins at all holds nothing back.
	probe.Bindings = nil
	if name, _ := r.RuledOut("codex", "gpt-6-astra", []Rule{{Name: "plans", Use: []string{RulePlan}}}); name != "" {
		t.Errorf("with no sign-in information: %q", name)
	}
}

// Select and a pin see every route the router can offer the same way.
func TestSelectAndAPinAgree(t *testing.T) {
	hs := map[string]HarnessState{}
	for _, h := range probeHarnesses {
		hs[h] = HarnessState{Installed: true}
	}
	for _, binds := range []map[string][]string{nil, {"api-metered": {"codex"}}, {"openai-plus": {"codex"}}, {}} {
		r := &Router{Catalog: DefaultCatalog(), Probe: &Probe{Harnesses: hs, Pools: map[string]Pool{}, Bindings: binds}}
		for _, c := range withReported(r.candidates(true), r.Probe) {
			if !native(c) || !r.Probe.signedIn(c.Harness, c.EntitlementPool) {
				continue
			}
			want := r.subjectFor(c, r.Probe)
			got, known := r.pinSubject(c.Harness, c.Model)
			if known != want.known() || !reflect.DeepEqual(got, want) {
				t.Errorf("%v: %s / %s: Select sees %+v, the pin %+v (known=%v)", binds, c.Harness, c.Model, want, got, known)
			}
		}
	}
}

// Codex that gave no answer about its sign-in is on its plan or on an API
// key, and nothing else. Only a rule that tells those two apart stops
// it: one about free tiers, local models or another vendor's plan can't
// be about it.
func TestCodexWithNoAnswerIsOnlyStoppedByARuleThatTellsPlanFromKey(t *testing.T) {
	probe := &Probe{Harnesses: map[string]HarnessState{"codex": {Installed: true}}, Pools: map[string]Pool{},
		Bindings: map[string][]string{}}
	r := &Router{Catalog: DefaultCatalog(), Probe: probe}
	for _, rules := range [][]Rule{
		{{Name: "client code stays on paid plans", Never: []string{RuleFree, RuleLocal, RuleGateway}}},
		{{Name: "no free tiers", Never: []string{RuleFree}}},
		{{Name: "nothing local", Never: []string{RuleLocal}}},
		{{Name: "not Claude's plan", Never: []string{"anthropic-max"}}},
		{{Name: "plan or metered, both fine", Use: []string{RulePlan, RuleMetered}}},
	} {
		got := r.Select(Input{Stage: "build", Risk: "medium", AllowMetered: true, Rules: rules})
		if got.IsFallback() || got.Harness != "codex" {
			t.Errorf("%q removed codex, which is none of the things it names: %+v", rules[0].Name, got.Rules)
		}
		for _, model := range []string{"gpt-6-astra", "a-model-not-in-the-catalog"} {
			if name, _ := r.RuledOut("codex", model, rules); name != "" {
				t.Errorf("%q stops a pin of codex / %s", name, model)
			}
		}
	}
	// A rule that does tell them apart stops it, and the routes it took
	// out are counted as ones AFK couldn't place.
	got := r.Select(Input{Stage: "build", Risk: "medium", Rules: []Rule{{Name: "paid plans only", Use: []string{RulePlan}}}})
	if !got.IsFallback() || len(got.Rules) != 1 || got.Rules[0].Removed == 0 || got.Rules[0].Unsure != got.Rules[0].Removed {
		t.Fatalf("use = [plan] with no answer from codex: %+v", got.Rules)
	}
	if text := RulesText(got.Rules); !strings.Contains(text, "can't tell which sign-in") {
		t.Errorf("the no-route text doesn't say why: %s", text)
	}
	// A rule that stops Codex on either sign-in is not a matter of not
	// knowing, for a pin or for routing.
	only := []Rule{{Name: "only Claude", Use: []string{"claude"}}}
	if name, unsure := r.RuledOut("codex", "gpt-6-astra", only); name == "" || unsure {
		t.Errorf("use = [claude] and a pin of codex: %q unsure=%v", name, unsure)
	}
	if got := r.Select(Input{Stage: "build", Risk: "medium", Rules: only}); !got.IsFallback() || got.Rules[0].Unsure != 0 {
		t.Errorf("use = [claude]: %+v", got.Rules)
	}
	if text := RulesText([]RuleEffect{{Name: "x", Removed: 3, Unsure: 1}}); !strings.Contains(text, "3 routes, 1 of them because") {
		t.Errorf("a mixed count reads: %s", text)
	}
}

// A pin of a model AFK knows nothing about, on a CLI that takes any
// provider: "can't tell" is said only when there is something the route
// could be that the rule would let through.
func TestAnUnknownPinIsOnlyCalledUnknownWhenThatIsWhyItStops(t *testing.T) {
	r := rulesRouter()
	for _, c := range []struct {
		rule   Rule
		unsure bool
	}{
		{Rule{Name: "plans", Use: []string{RulePlan}}, true},
		{Rule{Name: "no free", Never: []string{RuleFree}}, true},
		{Rule{Name: "claude or plans", Use: []string{"claude", RulePlan}}, true},
		{Rule{Name: "only claude", Use: []string{"claude"}}, false},
		{Rule{Name: "never opencode", Never: []string{"opencode"}}, false},
	} {
		name, unsure := r.RuledOut("opencode", "some/model-nobody-lists", []Rule{c.rule})
		if name == "" || unsure != c.unsure {
			t.Errorf("%q: stopped by %q, unsure=%v, want unsure=%v", c.rule.Name, name, unsure, c.unsure)
		}
	}
}

// Codex can keep its login in the system's keyring, with no auth.json.
// It is still asked how it is signed in, and its answer is what the
// rules go by.
func TestCodexWithoutALoginFileIsStillAskedHowItIsSignedIn(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[string]string{"chatgpt": "openai-plus", "apikey": "api-metered"} {
		cat := DefaultCatalog()
		probe := ProbePools(context.Background(), cat, ProbeEnv{
			Home: home, Getenv: func(string) string { return "" }, Now: time.Unix(1764158400, 0),
			Installed:      func(h string) bool { return h == "codex" },
			CodexLoginMode: func(context.Context) string { return mode },
			SignedIn:       func(context.Context, string) (bool, bool) { return true, true },
		})
		if !contains(probe.Bindings[want], "codex") {
			t.Errorf("codex said %s and is bound to %v", mode, probe.Bindings)
		}
		r := &Router{Catalog: cat, Probe: probe}
		got := r.Select(Input{Stage: "build", Risk: "medium", Rules: []Rule{{Name: "paid plans only", Use: []string{RulePlan}}}})
		if (mode == "chatgpt") == got.IsFallback() {
			t.Errorf("codex said %s, and use = [plan] gave %+v", mode, got)
		}
	}
	// A Codex that isn't installed is asked nothing.
	asked := false
	ProbePools(context.Background(), DefaultCatalog(), ProbeEnv{
		Home: home, Getenv: func(string) string { return "" }, Now: time.Unix(1764158400, 0),
		Installed:      func(string) bool { return false },
		CodexLoginMode: func(context.Context) string { asked = true; return "chatgpt" },
	})
	if asked {
		t.Error("a codex that isn't installed was asked how it is signed in")
	}
}
