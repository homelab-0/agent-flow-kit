package harness

import "testing"

// Which variable puts a CLI's run on an API key, from the manifests. Only
// whether it is set counts, and Grok uses its key only with no sign-in
// saved.
func TestAPIKeyVar(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	for _, tc := range []struct {
		name  string
		env   map[string]string
		saved bool
		want  string
	}{
		{"claude", map[string]string{"ANTHROPIC_API_KEY": "k"}, true, "ANTHROPIC_API_KEY"},
		{"claude", map[string]string{"ANTHROPIC_API_KEY": "k"}, false, "ANTHROPIC_API_KEY"},
		{"claude", map[string]string{"ANTHROPIC_API_KEY": "  "}, true, ""},
		{"claude", map[string]string{"OPENAI_API_KEY": "k", "XAI_API_KEY": "k"}, true, ""},
		{"claude", nil, true, ""},
		{"codex", map[string]string{"CODEX_API_KEY": "k"}, true, "CODEX_API_KEY"},
		// Codex's documentation names no fixed OPENAI_API_KEY variable.
		{"codex", map[string]string{"OPENAI_API_KEY": "k"}, true, ""},
		{"grok", map[string]string{"XAI_API_KEY": "k"}, false, "XAI_API_KEY"},
		{"grok", map[string]string{"XAI_API_KEY": "k"}, true, ""},
		{"agy", map[string]string{"GEMINI_API_KEY": "k", "GOOGLE_API_KEY": "k"}, false, ""},
		{"no-such-cli", map[string]string{"ANTHROPIC_API_KEY": "k"}, false, ""},
	} {
		if got := APIKeyVar(tc.name, env(tc.env), tc.saved); got != tc.want {
			t.Errorf("%s with %v (a saved sign-in: %v): %q, want %q", tc.name, tc.env, tc.saved, got, tc.want)
		}
	}
	if got := APIKeyVar("claude", nil, false); got != "" {
		t.Errorf("no environment to ask: %q", got)
	}
	// Every manifest that names a variable says what that was checked
	// against, and uses a way of counting it that APIKeyVar knows.
	for _, a := range All() {
		au := a.Manifest.Auth
		if len(au.APIKeyEnv) == 0 {
			if au.APIKeyWhen != "" {
				t.Errorf("%s: api_key_when with no api_key_env", a.Name)
			}
			continue
		}
		if au.APIKeyChecked == "" || (au.APIKeyWhen != "" && au.APIKeyWhen != "signed-out") {
			t.Errorf("%s: api_key_checked %q, api_key_when %q", a.Name, au.APIKeyChecked, au.APIKeyWhen)
		}
	}
}
