package signin

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

func remote(t *testing.T, cli string) harness.Remote {
	t.Helper()
	m, ok := harness.ManifestFor(cli)
	if !ok || !m.Auth.Remote.Offered() {
		t.Fatalf("%s has no [auth.remote]", cli)
	}
	return m.Auth.Remote
}

// The outputs are the shapes each CLI printed on a test machine
// (2026-12-11), with made-up links and codes.
func TestFindRealShapes(t *testing.T) {
	cases := []struct {
		cli, out, link, code string
	}{
		{"claude",
			"Opening browser to sign in…\nIf the browser didn't open, visit:\nhttps://claude.ai/oauth/authorize?abcDEF123ghiJKL456mnoPQR789stuVWX012yzABCDEFG\nPaste code here if prompted > ",
			"https://claude.ai/oauth/authorize?abcDEF123ghiJKL456mnoPQR789stuVWX012yzABCDEFG", ""},
		{"codex",
			"WARNING: proceeding\n\x1b[1mWelcome to Codex [v0.175.0]\x1b[0m\n\n1. Open this link in your browser and sign in to your account\n   \x1b[94mhttps://auth.openai.com/codex/device\x1b[0m\n\n2. Enter this one-time code \x1b[90m(expires in 15 minutes)\x1b[0m\n   \x1b[94mABCD-EFGH2\x1b[0m\n\nContinue only if you started this login in Codex.\n",
			"https://auth.openai.com/codex/device", "ABCD-EFGH2"},
		{"grok",
			"To sign in, open this URL in your browser:\n  https://accounts.x.ai/oauth2/device?user_code=WXYZ-1234\nConfirm this code in your browser:\n  WXYZ-1234\n\x1b[90mOnly continue with a code you requested.\x1b[0m\nWaiting for authorization...\n",
			"https://accounts.x.ai/oauth2/device?user_code=WXYZ-1234", "WXYZ-1234"},
		{"copilot",
			"To authenticate, visit https://github.com/login/device and enter code 1A2B-3C4D\nWaiting for authorization...\n",
			"https://github.com/login/device", "1A2B-3C4D"},
	}
	for _, c := range cases {
		link, code, ok := Find(remote(t, c.cli), c.out)
		if !ok || link != c.link || code != c.code {
			t.Errorf("%s: got %q %q %v, want %q %q", c.cli, link, code, ok, c.link, c.code)
		}
	}
}

func TestFindRefuses(t *testing.T) {
	claude := remote(t, "claude")
	codex := remote(t, "codex")
	cases := []struct {
		name string
		rem  harness.Remote
		out  string
	}{
		{"other host", claude, "visit:\nhttps://claude.ai.evil.example/oauth/authorize?x\n"},
		{"lookalike path", claude, "visit:\nhttps://claude.ai/oauth/authorize/../x?y\n"},
		{"http", claude, "visit:\nhttp://claude.ai/oauth/authorize?x\n"},
		{"port", claude, "visit:\nhttps://claude.ai:8443/oauth/authorize?x\n"},
		{"userinfo", claude, "visit:\nhttps://me@claude.ai/oauth/authorize?x\n"},
		{"local callback", claude, "visit:\nhttps://claude.ai/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%3A5454%2Fcallback\n"},
		{"cut link", claude, "visit:\nhttps://claude.ai/oauth/authorize?abc"},
		{"device link without code yet", codex, "1. Open\n   https://auth.openai.com/codex/device\n\n2. Enter this one-time code (expires in 15 minutes)\n"},
		{"device code cut", codex, "   https://auth.openai.com/codex/device\n2. Enter this one-time code\n   ABCD-EF"},
		{"device wrong host", codex, "   https://auth.openai.com.example.net/codex/device\n2. Enter this one-time code\n   ABCD-EFGH2\n"},
	}
	for _, c := range cases {
		if link, code, ok := Find(c.rem, c.out); ok {
			t.Errorf("%s: offered %q %q", c.name, link, code)
		}
	}
}

func TestLinkAfterSkipsEarlierLinks(t *testing.T) {
	rem := harness.Remote{Kind: "paste", LinkHosts: []string{"claude.ai"}, LinkAfter: "visit:"}
	out := "Update at https://claude.ai/download now\nvisit:\nhttps://claude.ai/oauth/authorize?z\n"
	link, _, ok := Find(rem, out)
	if !ok || link != "https://claude.ai/oauth/authorize?z" {
		t.Fatalf("got %q %v", link, ok)
	}
}

func TestLastLineMasksCodesBeforeCutting(t *testing.T) {
	l := lastLine{mask: func(s string) string { return scrub(s, remote(t, "codex")) }}
	l.Write([]byte(strings.Repeat("x", 195) + " ABCD-EFGH2\n"))
	if got := l.String(); strings.Contains(got, "ABCD") {
		t.Fatalf("got %q", got)
	}
}

func TestLastLineMasksQueries(t *testing.T) {
	var l lastLine
	l.Write([]byte("one\nError: open https://claude.ai/oauth/authorize?state=secret failed\n\n"))
	if got := l.String(); got != "Error: open https://claude.ai/oauth/authorize?… failed" {
		t.Fatalf("got %q", got)
	}
}

func TestFindOddText(t *testing.T) {
	codex := remote(t, "codex")
	// Lowercasing these would change their length: no panic, and the
	// code is still found after its marker.
	out := "https://auth.openai.com/codex/device \n" + strings.Repeat("\xff", 20) + "İ one-time code\n  ABCD-EFGH2\n"
	if _, code, ok := Find(codex, out); !ok || code != "ABCD-EFGH2" {
		t.Fatalf("got %q %v", code, ok)
	}
	// A code-like word before the link is never the code.
	cp := remote(t, "copilot")
	out = "Copilot CLI v1.0.124 BUILD-2026A\nvisit https://github.com/login/device and enter code WXYZ-1234.\n"
	if _, code, ok := Find(cp, out); !ok || code != "WXYZ-1234" {
		t.Fatalf("got %q %v", code, ok)
	}
}

func TestFindRefusesCallbacksToThisMachine(t *testing.T) {
	claude := remote(t, "claude")
	for _, cb := range []string{"http%3A%2F%2F%5B%3A%3A1%5D%3A5%2Fcb", "http%3A%2F%2FLOCALHOST%3A5%2Fcb", "http%3A%2F%2F127.0.0.2%3A5%2Fcb", "http%3A%2F%2Fa.localhost%2Fcb", "http%3A%2F%2F0.0.0.0%3A5%2Fcb", "http%3A%2F%2F127.1%3A5%2Fcb", "http%3A%2F%2F2130706433%3A5%2Fcb", "http%3A%2F%2F%5B%3A%3A%5D%2Fcb"} {
		if link, _, ok := Find(claude, "https://claude.ai/oauth/authorize?redirect_uri="+cb+"\n"); ok {
			t.Errorf("offered %s", link)
		}
	}
}

func TestClaudeCodeMustBeWhole(t *testing.T) {
	r := remote(t, "claude")
	if r.PasteOK("abc") || r.PasteOK("abc#") || r.PasteOK("a#b c") || !r.PasteOK("abcDEF123#xyz456") {
		t.Fatal("paste_pattern")
	}
}
