package mcp

import "testing"

// Adding a server to AFK's section and taking it out again leaves
// config.toml as it was: no blank line is added each sync.
func TestCodexSectionRoundTrip(t *testing.T) {
	orig := "model = \"x\"\n\n" + codexBegin + "\n[mcp_servers.oc]\nurl = \"https://a\"\n" + codexEnd + "\n"
	f := codexFormat{}
	a, err := f.write([]byte(orig), map[string]map[string]any{"e2e": {"command": "afk", "args": []any{"mcp", "serve"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.write(a, nil, []string{"e2e"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%q\n%q", a, b)
	if string(b) != orig {
		t.Errorf("not a round trip")
	}
}
