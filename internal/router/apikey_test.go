package router

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// keyedProbe is a probe of a home where the named CLIs are installed and
// signed in to their plans, with the given variables set and Codex
// answering as said about its sign-in.
func keyedProbe(t *testing.T, env map[string]string, codex string, installed ...string) *Probe {
	t.Helper()
	home := t.TempDir()
	put(t, home, ".claude/.credentials.json", `{"a":{"t":1}}`, 0)
	put(t, home, ".codex/auth.json", `{"a":{"t":1}}`, 0)
	if env["no grok login"] == "" {
		put(t, home, ".grok/auth.json", `{"x":{"t":1}}`, 0)
	}
	put(t, home, ".gemini/antigravity-cli/state.json", "{}", 0)
	return ProbePools(context.Background(), DefaultCatalog(), ProbeEnv{
		Home: home, Getenv: func(k string) string { return env[k] },
		Installed:      func(h string) bool { return contains(installed, h) },
		CodexLoginMode: func(context.Context) string { return codex },
	})
}

// A CLI that takes an API key from a variable bills that key, whatever
// plan it is also signed in to. It is bound to the pay-per-token pool
// and not to its plan, and its plan's row says so in place of a figure.
func TestAVariableWithAnAPIKeyPutsTheCLIOnIt(t *testing.T) {
	all := []string{"claude", "codex", "grok", "agy"}
	p := keyedProbe(t, nil, "chatgpt", all...)
	if len(p.APIKey) != 0 || len(p.Bindings[MeteredPool]) != 0 || !contains(p.Bindings["anthropic-max"], "claude") || !contains(p.Bindings["openai-plus"], "codex") || !contains(p.Bindings["xai-grok"], "grok") {
		t.Fatalf("no key anywhere: keyed %v, bound %v", p.APIKey, p.Bindings)
	}
	for _, tc := range []struct {
		env        map[string]string
		codex      string
		name, pool string
		why        string
	}{
		{map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude", "anthropic-max", "ANTHROPIC_API_KEY is set"},
		{map[string]string{"CODEX_API_KEY": "k"}, "chatgpt", "codex", "openai-plus", "CODEX_API_KEY is set, which codex exec reads"},
		{nil, "apikey", "codex", "openai-plus", "signed in with an API key"},
		// What Codex says of its sign-in is said first.
		{map[string]string{"CODEX_API_KEY": "k"}, "apikey", "codex", "openai-plus", "signed in with an API key"},
		{map[string]string{"XAI_API_KEY": "k", "no grok login": "1"}, "chatgpt", "grok", "xai-grok", "XAI_API_KEY is set"},
	} {
		p := keyedProbe(t, tc.env, tc.codex, all...)
		if p.APIKey[tc.name] != tc.why || len(p.APIKey) != 1 {
			t.Errorf("%v, codex %q: keyed %v, want %s: %q", tc.env, tc.codex, p.APIKey, tc.name, tc.why)
		}
		if !contains(p.Bindings[MeteredPool], tc.name) || contains(p.Bindings[tc.pool], tc.name) || len(p.Bindings[MeteredPool]) != 1 {
			t.Errorf("%v: %s is bound as %v", tc.env, tc.name, p.Bindings)
		}
		g := p.Pools[tc.pool]
		if g.QuotaSource != SourceAPIKey || g.State != "available" || g.UsedPct != nil || g.HeadroomPct != nil || g.UsageNote != APIKeyNote(tc.name, tc.why) {
			t.Errorf("%v: the %s row is %+v", tc.env, tc.pool, g)
		}
		// The other plans are as they were.
		for pool, home := range planHome {
			if home != tc.name && p.Pools[pool].QuotaSource == SourceAPIKey {
				t.Errorf("%v: %s is shown on a key too", tc.env, pool)
			}
		}
		// No sign-in alert: the CLI is not signed out of what it runs on.
		for _, a := range p.AuthAlerts {
			if m, _ := a.(map[string]any); m["pool"] == tc.pool {
				t.Errorf("%v: a sign-in alert for %s: %v", tc.env, tc.pool, m)
			}
		}
	}
}

// What is not a key in use: Grok's variable while Grok has a sign-in
// saved (the sign-in wins), a variable of a CLI that isn't installed, a
// blank variable, another vendor's variable, and Codex giving no answer.
func TestWhatDoesNotPutACLIOnAnAPIKey(t *testing.T) {
	all := []string{"claude", "codex", "grok", "agy"}
	for name, p := range map[string]*Probe{
		"grok's key with a saved sign-in":   keyedProbe(t, map[string]string{"XAI_API_KEY": "k"}, "chatgpt", all...),
		"a key for a CLI not installed":     keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "codex", "grok"),
		"a blank variable":                  keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": " ", "CODEX_API_KEY": ""}, "chatgpt", all...),
		"variables no manifest names":       keyedProbe(t, map[string]string{"OPENAI_API_KEY": "k", "GEMINI_API_KEY": "k", "ANTHROPIC_AUTH_TOKEN": "k"}, "chatgpt", all...),
		"codex with no answer on its login": keyedProbe(t, nil, "", all...),
	} {
		if len(p.APIKey) != 0 || len(p.Bindings[MeteredPool]) != 0 {
			t.Errorf("%s: keyed %v, bound %v", name, p.APIKey, p.Bindings[MeteredPool])
		}
		for pool := range planHome {
			if p.Pools[pool].QuotaSource == SourceAPIKey {
				t.Errorf("%s: %s is shown on a key", name, pool)
			}
		}
	}
}

// A CLI on an API key runs its plan's models per token. The router takes
// such a route only when pay-per-token routes are allowed, and the route
// then says what it is: no plan, no headroom.
func TestRoutesOfACLIOnAnAPIKeyArePayPerToken(t *testing.T) {
	p := keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude")
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}}
	if got := r.Select(in); !got.IsFallback() {
		t.Fatalf("pay-per-token routes are off, and the router picked %s / %s (%s on %s)", got.Harness, got.Model, got.CostClass, got.EntitlementPool)
	}
	in.AllowMetered = true
	got := r.Select(in)
	if got.IsFallback() || got.Harness != "claude" || got.CostClass != MeteredPool || got.EntitlementPool != MeteredPool {
		t.Fatalf("with them allowed: %+v", got)
	}
	if got.PoolQuotaSource != SourceAPIKey || got.PoolHeadroomPct != nil || got.PoolUsedPct != nil || got.PoolUsageNote != APIKeyNote("claude", "ANTHROPIC_API_KEY is set") || got.IsFree {
		t.Errorf("the route doesn't say it is on a key: %+v", got)
	}
	if r.OnAPIKey("claude") != "ANTHROPIC_API_KEY is set" || r.OnAPIKey("codex") != "" {
		t.Errorf("OnAPIKey: claude %q, codex %q", r.OnAPIKey("claude"), r.OnAPIKey("codex"))
	}
	// A pin of any model there is paid by the key.
	if pool := r.PoolFor("claude", "sonnet"); pool != MeteredPool {
		t.Errorf("PoolFor a catalog model: %q", pool)
	}
	if pool := r.PoolFor("claude", "a-model-not-in-the-catalog"); pool != MeteredPool {
		t.Errorf("PoolFor an unlisted model: %q", pool)
	}
	// A run kept off the CLI's own sign-in is kept off it with a key
	// set too: the key is a way that sign-in is paid for, not another
	// sign-in. Leaving out another CLI's pool changes nothing.
	in.ExcludePools = []string{"anthropic-max"}
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("kept off claude's sign-in, and routed to %s / %s on %s", got.Harness, got.Model, got.EntitlementPool)
	}
	in.ExcludePools = []string{"openai-plus", "xai-grok", "antigravity-pool"}
	if got := r.Select(in); got.IsFallback() || got.Harness != "claude" || got.EntitlementPool != MeteredPool {
		t.Errorf("with the other plans left out: %+v", got)
	}
	// The other CLIs' plan routes are plan routes still.
	p = keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude", "codex")
	r = &Router{Catalog: DefaultCatalog(), Probe: p}
	got = r.Select(Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}})
	if got.IsFallback() || got.Harness != "codex" || got.CostClass != "subscription" || got.EntitlementPool != "openai-plus" {
		t.Errorf("codex on its plan beside claude on a key: %+v", got)
	}
	if pool := r.PoolFor("codex", "gpt-6-astra"); pool != "openai-plus" {
		t.Errorf("PoolFor codex: %q", pool)
	}
}

// A failed run on a CLI's API key sets that key aside, under the key's
// own name: not the plan, and not another CLI's key. A quota failure
// holds for an hour. A sign-in failure on a key from a variable holds
// for an hour too, since no login file's renewal can clear it, and
// Codex signed in with a key is cleared by signing in again.
func TestAFailedRunSetsOneKeyAside(t *testing.T) {
	home := t.TempDir()
	put(t, home, ".claude/.credentials.json", `{"a":{"t":1}}`, 0)
	put(t, home, ".codex/auth.json", `{"a":{"t":1}}`, 0)
	now := time.Now()
	env := map[string]string{"ANTHROPIC_API_KEY": "k"}
	codex := "apikey"
	at := func(d time.Duration) *Router {
		return &Router{Catalog: DefaultCatalog(), Probe: ProbePools(context.Background(), DefaultCatalog(), ProbeEnv{
			Home: home, Getenv: func(k string) string { return env[k] }, Now: now.Add(d),
			Installed:      func(h string) bool { return h == "claude" || h == "codex" },
			CodexLoginMode: func(context.Context) string { return codex },
		})}
	}
	signals := ProbeEnv{Home: home}.SignalsPath()
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, AllowMetered: true}
	only := func(h string) Input { i := in; i.OnlyHarnesses = []string{h}; return i }

	r := at(0)
	if _, aside := r.KeySetAside("claude"); aside || len(r.Probe.KeySetAside) != 0 {
		t.Fatalf("nothing failed yet: %+v", r.Probe.KeySetAside)
	}
	if err := MarkPoolDegraded(signals, KeyedPool("claude"), "429 rate limit exceeded", now); err != nil {
		t.Fatal(err)
	}
	r = at(time.Minute)
	p, aside := r.KeySetAside("claude")
	if !aside || p.State != "exhausted" || !p.SetAside || p.SetAsideUntil == nil || p.CostClass != MeteredPool || p.UsedPct != nil || p.HeadroomPct != nil || p.PoolID != "api-key-claude" {
		t.Fatalf("claude's key after a quota failure: %+v %v", p, aside)
	}
	if got := r.Select(only("claude")); !got.IsFallback() {
		t.Errorf("claude was routed to with its key set aside: %+v", got)
	}
	// Codex's key is another key, and the plans were never marked.
	if got := r.Select(only("codex")); got.IsFallback() || got.EntitlementPool != MeteredPool || got.PoolState != "available" {
		t.Errorf("codex, on its own key: %+v", got)
	}
	if _, aside := r.KeySetAside("codex"); aside {
		t.Error("codex's key was set aside by claude's failure")
	}
	if g := r.Probe.Pools["anthropic-max"]; g.SetAside || g.State != "available" {
		t.Errorf("the plan's row: %+v", g)
	}
	if _, ok := r.Probe.Pools[KeyedPool("claude")]; ok {
		t.Error("the key has a row among the plans")
	}
	// A model named alone isn't served by a CLI whose key is set aside.
	if got := r.ServedBy("sonnet", []string{"claude", "codex"}, true); got["claude"] != "" {
		t.Errorf("ServedBy with the key set aside: %v", got)
	}
	// With the key gone, the plan route is there: it was the key's mark.
	delete(env, "ANTHROPIC_API_KEY")
	if got := at(time.Minute).Select(only("claude")); got.IsFallback() || got.EntitlementPool != "anthropic-max" {
		t.Errorf("on the plan, after the key's failure: %+v", got)
	}
	env["ANTHROPIC_API_KEY"] = "k"
	// After the hour it is tried again.
	if _, aside := at(61 * time.Minute).KeySetAside("claude"); aside {
		t.Error("a quota failure still holds after an hour")
	}

	// A note in the file that says nothing of a failed run (no figure,
	// no sign-in failure) sets nothing aside, as for a plan.
	if err := os.WriteFile(signals, []byte(`{"pools":{"api-key-claude":{"degraded_reason":"a note","updated_epoch":`+itoa64(now.Unix())+`}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := at(time.Minute).Probe.KeySetAside["claude"]; ok {
		t.Error("a signal with no figure set the key aside")
	}
	// A key that was refused. From a variable: an hour.
	if err := MarkPoolDegraded(signals, KeyedPool("claude"), "401 invalid api key", now); err != nil {
		t.Fatal(err)
	}
	if p, aside := at(30 * time.Minute).KeySetAside("claude"); !aside || p.State != "auth_required" || p.SetAsideUntil == nil || *p.SetAsideUntil != now.Add(time.Hour).UTC().Format(time.RFC3339) {
		t.Errorf("a refused key, half an hour on: %+v %v", p, aside)
	}
	if _, aside := at(61 * time.Minute).KeySetAside("claude"); aside {
		t.Error("a refused key from a variable still holds after an hour")
	}
	// Codex signed in with a key: a day, or until it is signed in again.
	if err := MarkPoolDegraded(signals, KeyedPool("codex"), "401 unauthorized", now); err != nil {
		t.Fatal(err)
	}
	if p, aside := at(2 * time.Hour).KeySetAside("codex"); !aside || p.State != "auth_required" {
		t.Errorf("codex's key, two hours on: %+v %v", p, aside)
	}
	later := now.Add(3 * time.Hour)
	if err := os.Chtimes(filepath.Join(home, ".codex", "auth.json"), later, later); err != nil {
		t.Fatal(err)
	}
	if _, aside := at(4 * time.Hour).KeySetAside("codex"); aside {
		t.Error("codex's key is still set aside after signing in again")
	}
}

// With a key set, a model named alone is not served by that CLI while
// pay-per-token routes are off. It is with them on, and on the plan.
func TestServedByLeavesOutACLIOnAnAPIKey(t *testing.T) {
	p := keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude", "codex")
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	inst := []string{"claude", "codex"}
	if got := r.ServedBy("sonnet", inst, false); len(got) != 0 {
		t.Errorf("pay-per-token off: %v", got)
	}
	if got := r.ServedBy("sonnet", inst, true); got["claude"] == "" {
		t.Errorf("pay-per-token on: %v", got)
	}
	r = &Router{Catalog: DefaultCatalog(), Probe: keyedProbe(t, nil, "chatgpt", "claude", "codex")}
	if got := r.ServedBy("sonnet", inst, false); got["claude"] == "" {
		t.Errorf("on the plan: %v", got)
	}
}

// KeyedServing names the CLIs a key alone keeps a model from: the keyed
// CLI for its own models, and no CLI for a model nobody serves, another
// CLI's model, or a gateway model that only runs on the keyed CLI.
func TestKeyedServing(t *testing.T) {
	inst := []string{"claude", "codex"}
	cat := DefaultCatalog()
	var gwModel string
	for _, c := range cat.Candidates {
		if c.RequiresGateway && c.Harness == "claude" {
			gwModel = c.Model
		}
	}
	if gwModel == "" {
		t.Fatal("the catalog has no gateway model on claude")
	}
	r := &Router{Catalog: cat, Probe: keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", inst...)}
	if got := r.KeyedServing("sonnet", inst); len(got) != 1 || got[0] != "claude" {
		t.Errorf("claude's own model: %v", got)
	}
	if got := r.KeyedServing("sonnet", []string{"codex"}); len(got) != 0 {
		t.Errorf("claude not installed: %v", got)
	}
	// By the model's canonical name too, as ServedBy takes it.
	canon := ""
	for _, c := range cat.Candidates {
		if c.Harness == "claude" && !c.RequiresGateway && c.CanonicalModel != "" && c.CanonicalModel != c.Model {
			canon = c.CanonicalModel
		}
	}
	if canon == "" {
		t.Fatal("the catalog has no claude model with a canonical name of its own")
	}
	if got := r.KeyedServing(canon, inst); len(got) != 1 || got[0] != "claude" {
		t.Errorf("by canonical name %s: %v", canon, got)
	}
	for _, m := range []string{"no-such-model", "gpt-6-astra", gwModel} {
		if got := r.KeyedServing(m, inst); len(got) != 0 {
			t.Errorf("%s: %v", m, got)
		}
	}
	both := &Router{Catalog: cat, Probe: keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k", "CODEX_API_KEY": "k"}, "chatgpt", inst...)}
	if got := both.KeyedServing("gpt-6-astra", inst); len(got) != 1 || got[0] != "codex" {
		t.Errorf("codex's own model, both on keys: %v", got)
	}
	plan := &Router{Catalog: cat, Probe: keyedProbe(t, nil, "chatgpt", inst...)}
	if got := plan.KeyedServing("sonnet", inst); len(got) != 0 {
		t.Errorf("on the plan: %v", got)
	}
}

// A gateway or local route on Claude Code is not the CLI's own sign-in,
// so a key in ANTHROPIC_API_KEY leaves it as it was: routed with
// pay-per-token off, and not pay-per-token to a rule.
func TestAKeyLeavesGatewayAndLocalRoutesAlone(t *testing.T) {
	p := keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude")
	cat := DefaultCatalog()
	var gwModel string
	for _, c := range cat.Candidates {
		if c.RequiresGateway {
			gwModel = c.Model
		}
	}
	p.Harnesses["gateway"] = HarnessState{Installed: true, Online: true, Models: []string{gwModel}}
	gw := p.Pools["litellm-local"]
	gw.State = "available"
	p.Pools["litellm-local"] = gw
	r := &Router{Catalog: cat, Probe: p}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, GatewayURL: "http://gw:4000"}
	if got := r.Select(in); !got.IsFallback() && got.LaunchClass == "claude-gateway" {
		t.Fatal("auto-routed a gateway with unknown cost")
	}
	r.Gateway.Cost = GatewayCostFree
	got := r.Select(in)
	if got.IsFallback() || got.Harness != "claude" || got.LaunchClass != "claude-gateway" || got.EntitlementPool != "litellm-local" || got.CostClass == MeteredPool || got.PoolQuotaSource == SourceAPIKey {
		t.Fatalf("the gateway route with claude on a key: %+v", got)
	}
	in.Rules = []Rule{{Name: "nothing billed per token", Never: []string{RuleMetered}}}
	if got := r.Select(in); got.IsFallback() || got.LaunchClass != "claude-gateway" {
		t.Errorf("a rule against pay-per-token took the gateway route: %+v", got)
	}
	// The key set aside by a failed run is the key's business too.
	p.KeySetAside = map[string]Pool{"claude": {State: "exhausted", SetAside: true}}
	in.Rules = nil
	if got := r.Select(in); got.IsFallback() || got.LaunchClass != "claude-gateway" || got.PoolState != "available" {
		t.Errorf("the gateway route with claude's key set aside: %+v", got)
	}
	p.Local = []LocalEngine{{Engine: "ollama", URL: "http://127.0.0.1:11434", Models: []string{"qwen3-coder"}}}
	p.Pools[LocalPool] = localPool(p.Local)
	in = Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, OnlyPool: LocalPool}
	if got := r.Select(in); got.IsFallback() || got.LaunchClass != LocalLaunch || got.CostClass == MeteredPool || got.PoolQuotaSource == SourceAPIKey {
		t.Errorf("the local route with claude on a key: %+v", got)
	}
}

// The shared pay-per-token pool's state is an API model's. A failure on
// it doesn't set aside a CLI's own key.
func TestTheSharedMeteredPoolDoesNotSetAKeyAside(t *testing.T) {
	p := keyedProbe(t, map[string]string{"ANTHROPIC_API_KEY": "k"}, "chatgpt", "claude")
	mp := p.Pools[MeteredPool]
	mp.PoolID, mp.State, mp.SetAside, mp.CostClass = MeteredPool, "exhausted", true, MeteredPool
	p.Pools[MeteredPool] = mp
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, AllowMetered: true}
	if got := r.Select(in); got.IsFallback() || got.Harness != "claude" || got.EntitlementPool != MeteredPool {
		t.Errorf("claude's key, with the shared pool set aside: %+v", got)
	}
	// Its own key set aside still keeps it out.
	p.KeySetAside = map[string]Pool{"claude": {State: "exhausted", SetAside: true}}
	if got := r.Select(in); !got.IsFallback() && got.Harness == "claude" {
		t.Errorf("claude's own key set aside, and routed there: %+v", got)
	}
}

// A model the gateway lists that the catalog doesn't know can be pinned
// and runs through the gateway, but routing never picks it: AFK can't tell
// what it is or what it costs upstream. An embedding model is never one.
func TestGatewayModelsTheCatalogDoesntKnow(t *testing.T) {
	p := keyedProbe(t, nil, "chatgpt", "claude")
	p.Harnesses["gateway"] = HarnessState{Installed: true, Online: true, Models: []string{"dub-text", "nomic-embed-text", "whisper-1"}}
	gw := p.Pools["litellm-local"]
	gw.State = "available"
	p.Pools["litellm-local"] = gw
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	keep := func(want string) func(string, string) bool {
		return func(m, _ string) bool { return m == want }
	}
	in := Input{Stage: "build", Risk: "medium", Round: 1, Surfaces: []string{"code"}, GatewayURL: "http://gw:4000", OnlyHarnesses: []string{"claude"}, KeepModel: keep("dub-text"), Pinned: true}
	got := r.Select(in)
	if got.IsFallback() || got.Model != "dub-text" || got.LaunchClass != "claude-gateway" || got.EntitlementPool != "litellm-local" || got.BenchmarkBasis != BasisUnrated {
		t.Fatalf("dub-text pinned: %+v", got)
	}
	// AFK can't tell what it costs, so it isn't called free.
	if got.CostClass != CostUnknown || got.IsFree {
		t.Errorf("an unknown gateway model's cost: class %q, free %v", got.CostClass, got.IsFree)
	}
	in.KeepModel = keep("nomic-embed-text")
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("an embedding model was offered: %+v", got)
	}
	in.KeepModel, in.Pinned = keep("dub-text"), false
	if got := r.Select(in); !got.IsFallback() {
		t.Errorf("an unknown gateway model was picked unpinned: %+v", got)
	}
	// Not even with every plan spent.
	for id, pl := range p.Pools {
		if planHome[id] != "" {
			pl.State = "exhausted"
			p.Pools[id] = pl
		}
	}
	in.KeepModel = nil
	if got := r.Select(in); got.Model == "dub-text" || got.Model == "whisper-1" {
		t.Errorf("routing picked an unknown gateway model: %+v", got)
	}
	if got := r.ServedBy("whisper-1", []string{"claude"}, false); got["claude"] != "whisper-1" {
		t.Errorf("served by: %v", got)
	}
}

// A model a CLI runs on its own sign-in is served by that CLI, even when
// the gateway lists it too.
func TestServedByPrefersTheCLIsOwnSignIn(t *testing.T) {
	p := keyedProbe(t, nil, "chatgpt", "claude", "codex")
	p.Harnesses["gateway"] = HarnessState{Installed: true, Online: true, Models: []string{"gpt-6.1-sol"}}
	r := &Router{Catalog: DefaultCatalog(), Probe: p}
	got := r.ServedBy("gpt-6.1-sol", []string{"claude", "codex"}, false)
	if len(got) != 1 || got["codex"] == "" {
		t.Errorf("gpt-6.1-sol: %v", got)
	}
}
