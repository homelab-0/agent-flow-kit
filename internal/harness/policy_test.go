package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The CLIs whose own sign-in is a subscription plan each link their
// vendor's policy page, with the day the link was checked.
func TestPlanCLIsLinkTheirVendorsPolicy(t *testing.T) {
	for _, n := range []string{"claude", "codex", "grok", "agy"} {
		m, ok := ManifestFor(n)
		if !ok || !strings.HasPrefix(m.PolicyURL, "https://") {
			t.Errorf("%s: policy_url %q", n, m.PolicyURL)
		}
		if _, err := time.Parse("2006-01-02", m.PolicyChecked); err != nil {
			t.Errorf("%s: policy_checked %q", n, m.PolicyChecked)
		}
		if err := m.validate(n + ".toml"); err != nil {
			t.Error(err)
		}
	}
}

func TestPolicyURLIsAPlainHTTPSAddress(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://example.com/terms":      true,
		"":                               true,
		"http://example.com/terms":       false,
		"https://":                       false,
		"https://user@example.com/terms": false,
		"https://example.com/a b":        false,
		"https://example.com/\x1b[31m":   false,
		"example.com/terms":              false,
	} {
		err := Manifest{Name: "x", PolicyURL: u}.validate("x.toml")
		if (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "x.toml: policy_url must be an https address") {
			t.Errorf("%q: %v", u, err)
		}
	}
	if err := (Manifest{Name: "x", PolicyChecked: "2026-12-04\nmore"}).validate("x.toml"); err == nil || !strings.Contains(err.Error(), "policy_checked is one line") {
		t.Errorf("%v", err)
	}
}

func TestAnOverrideCanSetThePolicyLink(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\npolicy_url = \"https://example.com/mine\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	was, _ := ManifestFor("claude")
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	m, _ := ManifestFor("claude")
	if m.PolicyURL != "https://example.com/mine" || m.PolicyChecked != was.PolicyChecked || was.PolicyChecked == "" {
		t.Errorf("%q %q", m.PolicyURL, m.PolicyChecked)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\npolicy_url = \"https://example.com/mine\"\npolicy_checked = \"2027-01-02\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	if m, _ = ManifestFor("claude"); m.PolicyChecked != "2027-01-02" {
		t.Errorf("policy_checked %q", m.PolicyChecked)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\npolicy_url = \"http://example.com\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err == nil || !strings.Contains(err.Error(), "policy_url") {
		t.Errorf("%v", err)
	}
}
