package router

import (
	"context"
	"testing"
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
		{map[string]string{"CODEX_API_KEY": "k"}, "chatgpt", "codex", "openai-plus", "CODEX_API_KEY is set"},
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
