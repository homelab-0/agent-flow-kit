package harness

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Every CLI AFK knows has a sign-in check of some kind: its own status
// command, a login it keeps on disk, or a variable it reads. Without one
// the Harnesses tab says "not reported" for a CLI that is signed in and
// working, which is how Copilot, Cursor and Kimi slipped through. A new
// harness must come with a check, or this fails.
func TestEveryHarnessHasASignInCheck(t *testing.T) {
	for _, a := range All() {
		if a.auth == nil && len(a.Manifest.Auth.Status) < 2 {
			t.Errorf("%s has no sign-in check: add auth.status to its manifest or an entry in authChecks", a.Name)
		}
	}
}

func signInEnv(t *testing.T) (Env, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	return testEnv(t)
}

func check(t *testing.T, e Env, name string) SignInAnswer {
	t.Helper()
	return StatusCheck(context.Background(), e, mustLookup(t, name), 3*time.Second)
}

// Cursor exits 0 signed in or not, so only its JSON field counts.
func TestStatusJSONReadsTheField(t *testing.T) {
	e, bin := signInEnv(t)
	p := filepath.Join(bin, "cursor-agent")
	writeExe(t, p, `echo '{"status":"unauthenticated","isAuthenticated":false,"message":"Not logged in"}'`)
	if got := check(t, e, "cursor"); got.State != AuthSignedOut || !got.Known {
		t.Fatalf("signed out cursor: %+v", got)
	}
	writeExe(t, p, `echo '{"status":"authenticated","isAuthenticated":true}'`)
	if got := check(t, e, "cursor"); got.State != AuthOK || !got.Known {
		t.Fatalf("signed in cursor: %+v", got)
	}
	writeExe(t, p, `echo 'something else'`)
	if got := check(t, e, "cursor"); got.Known {
		t.Fatalf("unreadable output was taken as an answer: %+v", got)
	}
}

// Devin exits 0 either way; "Not logged in" holds "Logged in", so the
// signed-out words are tried first.
func TestStatusWordsSignedOutFirst(t *testing.T) {
	e, bin := signInEnv(t)
	p := filepath.Join(bin, "devin")
	writeExe(t, p, `echo "Not logged in. Run devin auth login to authenticate."`)
	if got := check(t, e, "devin"); got.State != AuthSignedOut || !got.Known {
		t.Fatalf("signed out devin: %+v", got)
	}
	writeExe(t, p, `echo "Logged in (via Devin)"`)
	if got := check(t, e, "devin"); got.State != AuthOK || !got.Known {
		t.Fatalf("signed in devin: %+v", got)
	}
}

// Grok only has a yes to read; anything else leaves its login file to
// decide.
func TestStatusWordsOnlyAYes(t *testing.T) {
	e, bin := signInEnv(t)
	p := filepath.Join(bin, "grok")
	writeExe(t, p, `echo "You are logged in with grok.com."; echo grok-5`)
	if got := check(t, e, "grok"); got.State != AuthOK || !got.Known {
		t.Fatalf("signed in grok: %+v", got)
	}
	writeExe(t, p, `echo "please sign in" >&2; exit 1`)
	if got := check(t, e, "grok"); got.Known {
		t.Fatalf("grok said no known words: %+v", got)
	}
}

// Copilot falls back to gh's login: gh's yes is "signed in via gh", and
// gh's no says nothing about Copilot's own keychain login.
func TestStatusViaGH(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "copilot"), `exit 0`)
	gh := filepath.Join(bin, "gh")
	writeExe(t, gh, `exit 0`)
	if got := check(t, e, "copilot"); got.State != AuthOK || !got.Known || got.Via != "gh" {
		t.Fatalf("copilot on gh: %+v", got)
	}
	writeExe(t, gh, `exit 1`)
	if got := check(t, e, "copilot"); got.Known {
		t.Fatalf("gh's no was taken as copilot's: %+v", got)
	}

	r := Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	if c := find(r, "copilot"); c.Auth != AuthUnknown || c.AuthNote == "" {
		t.Fatalf("copilot with gh signed out: %+v", c)
	}
	writeExe(t, gh, `exit 0`)
	r = Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	if c := find(r, "copilot"); c.Auth != AuthOK || c.AuthChecked != AuthByStatus || c.AuthVia != "gh" {
		t.Fatalf("copilot with gh signed in: %+v", c)
	}
}

// A token variable comes first in Copilot's order, so gh isn't asked.
func TestCopilotTokenVariableWins(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "copilot"), `exit 0`)
	writeExe(t, filepath.Join(bin, "gh"), `exit 0`)
	e.Getenv = func(k string) string {
		if k == "GH_TOKEN" {
			return "set"
		}
		return ""
	}
	r := Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	if c := find(r, "copilot"); c.Auth != AuthOK || c.AuthVia != "" || c.AuthChecked != AuthByFile {
		t.Fatalf("copilot with GH_TOKEN: %+v", c)
	}
}

func TestKimiSignIn(t *testing.T) {
	e, _ := testEnv(t)
	a := mustLookup(t, "kimi")
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("no credentials folder: %s", st)
	}
	writeFile(t, filepath.Join(e.Home, ".kimi-code", "credentials", "kimi-code.json"), `{"x":1}`)
	if st, _ := a.auth(e); st != AuthOK {
		t.Fatalf("with a login: %s", st)
	}
	other := filepath.Join(e.Home, "kh")
	writeFile(t, filepath.Join(other, "credentials", "mcp", "x.json"), `{}`)
	e.Getenv = func(k string) string {
		if k == "KIMI_CODE_HOME" {
			return other
		}
		return ""
	}
	// Only a login file counts; an MCP server's folder isn't one.
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("KIMI_CODE_HOME with only MCP credentials: %s", st)
	}
}

func TestQwenSignIn(t *testing.T) {
	e, _ := testEnv(t)
	a := mustLookup(t, "qwen")
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("nothing set up: %s", st)
	}
	settings := filepath.Join(e.Home, ".qwen", "settings.json")
	writeFile(t, settings, `{"mcpServers":{}}`)
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("no auth type: %s", st)
	}
	writeFile(t, settings, `{"security":{"auth":{"selectedType":"qwen-oauth"}}}`)
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("qwen-oauth without its login: %s", st)
	}
	writeFile(t, filepath.Join(e.Home, ".qwen", "oauth_creds.json"), `{"access_token":"x"}`)
	if st, _ := a.auth(e); st != AuthOK {
		t.Fatalf("qwen-oauth with its login: %s", st)
	}
	writeFile(t, filepath.Join(e.Home, ".qwen", "oauth_creds.json"), `{}`)
	writeFile(t, settings, `{"security":{"auth":{"selectedType":"openai"}}}`)
	if st, why := a.auth(e); st != AuthOK || why == "" {
		t.Fatalf("openai set up: %s %q", st, why)
	}
	writeFile(t, settings, `{not json`)
	if st, _ := a.auth(e); st != AuthUnknown {
		t.Fatalf("unreadable settings: %s", st)
	}
}
