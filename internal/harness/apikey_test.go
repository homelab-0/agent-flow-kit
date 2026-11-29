package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
		if au.APIKeyChecked == "" || (au.APIKeyWhen != "" && au.APIKeyWhen != "always" && au.APIKeyWhen != "signed-out") {
			t.Errorf("%s: api_key_checked %q, api_key_when %q", a.Name, au.APIKeyChecked, au.APIKeyWhen)
		}
	}
}

// Codex reads its key variable in codex exec only, and the manifest says
// so, so that AFK can say it.
func TestAPIKeyRuns(t *testing.T) {
	if got := APIKeyRuns("codex"); got != "codex exec" {
		t.Errorf("codex: %q", got)
	}
	if got := APIKeyRuns("claude") + APIKeyRuns("grok") + APIKeyRuns("no-such-cli"); got != "" {
		t.Errorf("the others: %q", got)
	}
}

// A manifest of your own changes which variables count: another one, none
// at all (an empty list), and when a saved sign-in wins.
func TestAnOverrideOfTheAPIKeyVariables(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := func(k string) string {
		return map[string]string{"ANTHROPIC_API_KEY": "k", "CODEX_API_KEY": "k", "OPENAI_API_KEY": "k", "XAI_API_KEY": "k"}[k]
	}
	write("claude.toml", "name = \"claude\"\n[auth]\napi_key_env = []\n")
	write("codex.toml", "name = \"codex\"\n[auth]\napi_key_env = [\"OPENAI_API_KEY\"]\napi_key_when = \"signed-out\"\napi_key_runs = \"codex\"\napi_key_checked = \"by hand\"\n")
	write("grok.toml", "name = \"grok\"\n[auth]\napi_key_when = \"always\"\n")
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	if got := APIKeyVar("claude", env, true); got != "" {
		t.Errorf("claude with api_key_env = []: %q", got)
	}
	if got := APIKeyVar("codex", env, false); got != "OPENAI_API_KEY" {
		t.Errorf("codex with another variable: %q", got)
	}
	if got := APIKeyVar("codex", env, true); got != "" {
		t.Errorf("codex, signed-out only, with a saved sign-in: %q", got)
	}
	if m, _ := ManifestFor("codex"); m.Auth.APIKeyRuns != "codex" || m.Auth.APIKeyChecked != "by hand" || len(m.Auth.Login) == 0 {
		t.Errorf("codex's auth after the override: %+v", m.Auth)
	}
	if got := APIKeyVar("grok", env, true); got != "XAI_API_KEY" {
		t.Errorf("grok with api_key_when = always and a saved sign-in: %q", got)
	}
	// An override that says nothing of keys leaves them as shipped.
	manifests = loadEmbedded()
	rebuild()
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "claude.toml"), []byte("name = \"claude\"\n[auth]\nerrors = [\"nope\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(other); err != nil {
		t.Fatal(err)
	}
	if got := APIKeyVar("claude", env, true); got != "ANTHROPIC_API_KEY" {
		t.Errorf("claude with an override that names no key variable: %q", got)
	}
	// Values that aren't what the fields take are refused when read.
	for body, want := range map[string]string{
		"api_key_when = \"sometimes\"":    "auth.api_key_when is always or signed-out",
		"api_key_env = [\"not a name\"]":  "auth.api_key_env takes names of variables",
		"api_key_runs = \"codex\\nexec\"": "auth.api_key_runs is one line",
	} {
		bad := t.TempDir()
		if err := os.WriteFile(filepath.Join(bad, "claude.toml"), []byte("name = \"claude\"\n[auth]\n"+body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOverrides(bad); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
}
