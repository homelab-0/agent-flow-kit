package mcp

import (
	"strings"
	"testing"
)

func TestFoundAndImport(t *testing.T) {
	f := newFixture(t, `
[[server]]
name = "known"
url = "https://known.example/mcp"
`)
	f.write(t, ".claude.json", `{"mcpServers": {
  "known": {"type": "http", "url": "https://known.example/mcp"},
  "github": {"type": "http", "url": "https://api.example/mcp", "headers": {"Authorization": "Bearer ${GH_TOKEN}"}},
  "playwright": {"command": "npx", "args": ["@playwright/mcp@latest"], "env": {"API_KEY": "sk-secret"}},
  "old": {"type": "sse", "url": "https://old.example/sse"},
  "keyed": {"type": "http", "url": "https://k.example/mcp?key=abc"}
}}`)
	f.write(t, ".codex/config.toml", `
[mcp_servers.github]
url = "https://api.example/mcp"
bearer_token_env_var = "GH_TOKEN"

[mcp_servers.playwright]
command = "npx"
args = ["@playwright/mcp@1.0"]
`)
	found, err := f.env.Found(f.targets)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Found{}
	for _, x := range found {
		got[x.Name] = x
	}
	if _, ok := got["known"]; ok {
		t.Error("a server mcp.toml lists was offered for import")
	}
	gh := got["github"]
	if gh.Why != "" || gh.Server.BearerEnv != "GH_TOKEN" || strings.Join(gh.In, ",") != "claude,codex" || gh.Differs {
		t.Errorf("github: %+v", gh)
	}
	pw := got["playwright"]
	if pw.Why != "" || !pw.Differs || strings.Join(pw.Server.Env, ",") != "API_KEY" || len(pw.Left) != 1 || !strings.Contains(pw.Left[0], "value is written") {
		t.Errorf("playwright: %+v", pw)
	}
	if strings.Contains(strings.Join(pw.Left, " "), "sk-secret") {
		t.Error("a secret value was read into the report")
	}
	if got["old"].Why == "" || got["keyed"].Why == "" {
		t.Errorf("sse and keyed urls should not import: %+v %+v", got["old"], got["keyed"])
	}
	if pw.Where() != "npx @playwright/mcp@latest" {
		t.Errorf("where %q", pw.Where())
	}

	done, err := f.env.Import(f.targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(done, ",") != "github,playwright" {
		t.Errorf("imported %v", done)
	}
	toml := f.read(t, ".config/afk/mcp.toml")
	if !strings.Contains(toml, `name = "github"`) || !strings.Contains(toml, `bearer = "env:GH_TOKEN"`) || strings.Contains(toml, "sk-secret") {
		t.Errorf("mcp.toml:\n%s", toml)
	}
	if again, _ := f.env.Found(f.targets); len(again) != 2 {
		t.Errorf("after import only the two that can't import should be left: %+v", again)
	}
	if _, err := f.env.Import(f.targets, []string{"old"}); err == nil {
		t.Error("importing an sse server by name should fail")
	}
}

func TestImportThenSyncAdoptsDefaults(t *testing.T) {
	f := newFixture(t, "")
	f.write(t, ".claude.json", `{"mcpServers": {"context7": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]}}}`)
	if _, err := f.env.Import(f.targets, nil); err != nil {
		t.Fatal(err)
	}
	st, err := f.env.Scan(f.targets)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Rows {
		if r.Name == "context7" && r.Cells["claude"] != Pending {
			t.Errorf("claude's own context7 without a type should be taken on, got %s", r.Cells["claude"])
		}
	}
}

func TestFoundNeverCopiesOrShowsSecretArgs(t *testing.T) {
	for _, args := range [][]string{
		{"-y", "pg-mcp", "postgresql://u:s3cret@db/x"},
		{"--api-key", "sk-live-123"},
		{"--token=abc"},
		{"run", "-e", "GITHUB_TOKEN=ghp_x", "img"},
		{"https://h.example/mcp?key=abc"},
	} {
		raw := map[string]any{"command": "npx"}
		var a []any
		for _, x := range args {
			a = append(a, x)
		}
		raw["args"] = a
		if _, _, err := fromEntry("claude-json", "pg", raw); err == nil {
			t.Errorf("%v was taken", args)
		}
		shown := Found{Server: Server{Command: "npx", Args: hideArgs(args)}}.Where()
		for _, s := range []string{"s3cret", "sk-live", "abc", "ghp_x"} {
			if strings.Contains(shown, s) {
				t.Errorf("%v shown as %q", args, shown)
			}
		}
	}
	for _, args := range [][]string{{"-y", "@modelcontextprotocol/server-github"}, {"--port", "8080"}, {"https://h.example/mcp"}} {
		raw := map[string]any{"command": "npx"}
		var a []any
		for _, x := range args {
			a = append(a, x)
		}
		raw["args"] = a
		if _, _, err := fromEntry("claude-json", "x", raw); err != nil {
			t.Errorf("%v refused: %v", args, err)
		}
	}
	if got := hideURL("https://u:p@h.example/mcp?k=1"); strings.Contains(got, "p@") || strings.Contains(got, "k=1") {
		t.Errorf("%q", got)
	}
}

// Importing from the newer CLIs keeps a token's variable and the url.
func TestFromEntryNewFormats(t *testing.T) {
	c, _, err := fromEntry("grok-toml", "x", map[string]any{"url": "https://a/mcp", "bearer_token_env_var": "TOK"})
	if err != nil || c.Bearer != "env:TOK" {
		t.Errorf("grok: %+v %v", c, err)
	}
	c, _, err = fromEntry("kimi-json", "x", map[string]any{"url": "https://a/mcp", "bearerTokenEnvVar": "TOK"})
	if err != nil || c.Bearer != "env:TOK" {
		t.Errorf("kimi: %+v %v", c, err)
	}
	c, _, err = fromEntry("agy-json", "x", map[string]any{"serverUrl": "https://a/mcp"})
	if err != nil || c.URL != "https://a/mcp" {
		t.Errorf("agy: %+v %v", c, err)
	}
}
