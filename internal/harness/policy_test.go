package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The CLIs whose own sign-in is a subscription plan each link their
// vendor's policy page. A link someone opened carries the day; Grok's
// page could not be fetched, so it carries none.
func TestPlanCLIsLinkTheirVendorsPolicy(t *testing.T) {
	for _, n := range []string{"claude", "codex", "grok", "agy"} {
		m, ok := ManifestFor(n)
		if !ok || !strings.HasPrefix(m.PolicyURL, "https://") {
			t.Errorf("%s: policy_url %q", n, m.PolicyURL)
		}
		if _, err := time.Parse("2006-01-02", m.PolicyChecked); (err == nil) != (n != "grok") {
			t.Errorf("%s: policy_checked %q", n, m.PolicyChecked)
		}
		if err := m.validate(n + ".toml"); err != nil {
			t.Error(err)
		}
	}
	if m, _ := ManifestFor("grok"); m.PolicyChecked != "" {
		t.Errorf("grok: policy_checked %q for a page nobody read", m.PolicyChecked)
	}
}

// The link and its day are printed to a terminal, so they are plain.
func TestPolicyURLIsAPlainHTTPSAddress(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://example.com/terms":                       true,
		"":                                                true,
		"http://example.com/terms":                        false,
		"https://":                                        false,
		"https://user@example.com/terms":                  false,
		"https://example.com/a b":                         false,
		"https://example.com/\x1b[31m":                    false,
		"https://example.com/\u009b31m":                   false, // C1 control
		"https://example.com/\u202e":                      false, // right-to-left override
		"https://example.com/\u200b":                      false, // zero width space
		"https://ex\u0430mple.com/terms":                  false, // a Cyrillic a
		"example.com/terms":                               false,
		"https://example.com/" + strings.Repeat("a", 300): false,
		"https://example.com/" + strings.Repeat("a", 280): true,
	} {
		err := Manifest{Name: "x", PolicyURL: u}.validate("x.toml")
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "x.toml: policy_url must be an https address") {
			t.Errorf("%q: %v", u, err)
		}
	}
	for d, ok := range map[string]bool{
		"":                               true,
		"2026-12-04":                     true,
		"2026-12-04\nmore":               false,
		"today":                          false,
		"today) and this plan is safe (": false,
		"docs 2026-12-04":                false,
		"2026-13-40":                     false,
	} {
		err := Manifest{Name: "x", PolicyChecked: d}.validate("x.toml")
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "x.toml: policy_checked is a day") {
			t.Errorf("%q: %v", d, err)
		}
	}
}

// The day a link was checked belongs to that link: an override's link
// brings its own day, or none, never the built-in link's.
func TestAnOverrideCanSetThePolicyLink(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	load := func(body string) Manifest {
		t.Helper()
		manifests = loadEmbedded()
		rebuild()
		if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\n"+body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOverrides(dir); err != nil {
			t.Fatal(err)
		}
		m, _ := ManifestFor("claude")
		return m
	}
	was, _ := ManifestFor("claude")
	if was.PolicyChecked == "" {
		t.Fatal("the built-in link has no day")
	}
	if m := load("policy_url = \"https://example.com/mine\"\n"); m.PolicyURL != "https://example.com/mine" || m.PolicyChecked != "" {
		t.Errorf("a link alone: %q %q", m.PolicyURL, m.PolicyChecked)
	}
	if m := load("policy_url = \"https://example.com/mine\"\npolicy_checked = \"2027-01-02\"\n"); m.PolicyURL != "https://example.com/mine" || m.PolicyChecked != "2027-01-02" {
		t.Errorf("a link and its day: %q %q", m.PolicyURL, m.PolicyChecked)
	}
	if m := load("policy_checked = \"2027-01-02\"\n"); m.PolicyURL != was.PolicyURL || m.PolicyChecked != "2027-01-02" {
		t.Errorf("a day alone: %q %q", m.PolicyURL, m.PolicyChecked)
	}
	if m := load("display = \"Claude\"\n"); m.PolicyURL != was.PolicyURL || m.PolicyChecked != was.PolicyChecked {
		t.Errorf("neither: %q %q", m.PolicyURL, m.PolicyChecked)
	}
	manifests = loadEmbedded()
	rebuild()
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\npolicy_url = \"http://example.com\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err == nil || !strings.Contains(err.Error(), "policy_url") {
		t.Errorf("%v", err)
	}
}
