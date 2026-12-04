package harness

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	writeExe(t, p, `printf 'You are not authenticated.\n\nDefault model: default\n'`)
	if got := check(t, e, "grok"); got.State != AuthSignedOut || !got.Known {
		t.Fatalf("signed-out grok: %+v", got)
	}
}

// A saved login the CLI says it can't use has expired or was revoked,
// and discovery says so (Grok 2.0.9 with a run-out token).
func TestExpiredSavedLogin(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "grok"), `case "$1" in --version) echo "grok 2.0.9";; models) echo "You are not authenticated.";; esac`)
	writeFile(t, filepath.Join(e.Home, ".grok", "auth.json"), `{"https://auth.x.ai::x":{"key":"k"}}`)
	r := Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	g := find(r, "grok")
	if g.Auth != AuthSignedOut || !g.AuthExpired || !strings.Contains(g.AuthNote, "expired") {
		t.Fatalf("grok with a run-out login: %+v", g)
	}
	_ = os.Remove(filepath.Join(e.Home, ".grok", "auth.json"))
	r = Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	if g := find(r, "grok"); g.Auth != AuthSignedOut || g.AuthExpired {
		t.Fatalf("grok never signed in isn't expired: %+v", g)
	}
}

// A bare non-zero exit can be any failure, so a CLI judged by its exit
// code alone isn't called expired; one whose check gives no answer
// isn't either.
func TestExpiredNeedsAReadAnswer(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "codex"), `case "$1" in --version) echo "codex-cli 1.0.0";; *) exit 1;; esac`)
	writeFile(t, filepath.Join(e.Home, ".codex", "auth.json"), `{"tokens":{"id":"x"}}`)
	writeExe(t, filepath.Join(bin, "grok"), `case "$1" in --version) echo "grok 2.0.9";; models) echo "something else";; esac`)
	writeFile(t, filepath.Join(e.Home, ".grok", "auth.json"), `{"https://auth.x.ai::x":{"key":"k"}}`)
	r := Discover(context.Background(), e, Options{VersionTimeout: time.Second, StatusTimeout: 3 * time.Second})
	if c := find(r, "codex"); c.Auth != AuthSignedOut || c.AuthExpired {
		t.Fatalf("codex's non-zero exit was read as an expired login: %+v", c)
	}
	if g := find(r, "grok"); g.AuthExpired || g.Auth != AuthOK {
		t.Fatalf("grok with no readable answer: %+v", g)
	}
}

// A kept answer about Grok's login must not outlive a new login.
func TestGrokLoginMarkChangesWithANewLogin(t *testing.T) {
	e, _ := signInEnv(t)
	a, _ := Lookup("grok")
	f := filepath.Join(e.Home, ".grok", "auth.json")
	writeFile(t, f, `{"old":"k"}`)
	before := LoginMark(e, a)
	writeFile(t, f, `{"new login":"longer"}`)
	if after := LoginMark(e, a); after == before {
		t.Fatalf("grok's login mark didn't change after a new login: %q", after)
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
	if c := find(r, "copilot"); c.Auth != AuthOK || c.AuthVia != "" || c.AuthChecked != AuthByEnv {
		t.Fatalf("copilot with GH_TOKEN: %+v", c)
	}
}

func TestKimiSignIn(t *testing.T) {
	e, _ := testEnv(t)
	a := mustLookup(t, "kimi")
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("no credentials folder: %s", st)
	}
	writeFile(t, filepath.Join(e.Home, ".kimi-code", "credentials", "kimi-code.json"), `{}`)
	if st, _ := a.auth(e); st != AuthSignedOut {
		t.Fatalf("an empty {} login file: %s", st)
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
	writeFile(t, filepath.Join(other, "config.toml"), "[providers.x]\napi_key_env = \"X_KEY\"\n")
	if st, _ := a.auth(e); st != AuthUnknown {
		t.Fatalf("a provider keyed from a variable: %s", st)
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
	writeFile(t, settings, `{"selectedAuthType":"openai"}`)
	if st, _ := a.auth(e); st != AuthOK {
		t.Fatalf("older top-level selectedAuthType: %s", st)
	}
	writeFile(t, settings, `{}`)
	e.Getenv = func(k string) string {
		if k == "OPENAI_API_KEY" {
			return "set"
		}
		return ""
	}
	if st, _ := a.auth(e); st != AuthUnknown {
		t.Fatalf("only OPENAI_API_KEY: %s", st)
	}
	e.Getenv = func(string) string { return "" }
	writeFile(t, settings, `{not json`)
	if st, _ := a.auth(e); st != AuthUnknown {
		t.Fatalf("unreadable settings: %s", st)
	}
}

// A yes read from the output needs exit 0: a command that failed partway
// may have printed it first. A no counts from any exit.
func TestReadStatusYesNeedsExitZero(t *testing.T) {
	words := Auth{Status: []string{"x", "y"}, SignedIn: []string{"Logged in"}, SignedOut: []string{"Not logged in"}}
	if st, known := ReadStatus(words, 1, []byte("Logged in, then the network failed")); known || st == AuthOK {
		t.Fatalf("yes with exit 1: %s %v", st, known)
	}
	if st, known := ReadStatus(words, 1, []byte("Not logged in")); !known || st != AuthSignedOut {
		t.Fatalf("no with exit 1: %s %v", st, known)
	}
	js := Auth{Status: []string{"x", "y"}, StatusJSON: "isAuthenticated"}
	if st, known := ReadStatus(js, 0, []byte("warning: old config\n{\"isAuthenticated\":true}\n")); !known || st != AuthOK {
		t.Fatalf("JSON after a warning line: %s %v", st, known)
	}
	if st, known := ReadStatus(js, 0, []byte("{\"isAuthenticated\":false}\n{\"warning\":\"stderr\"}\n")); !known || st != AuthSignedOut {
		t.Fatalf("JSON with a second object from stderr: %s %v", st, known)
	}
	if st, known := ReadStatus(js, 0, []byte("warning: old config\n{\n  \"isAuthenticated\": true\n}\n")); !known || st != AuthOK {
		t.Fatalf("pretty JSON after a warning line: %s %v", st, known)
	}
	plain := Auth{Status: []string{"x", "y"}}
	if st, _ := ReadStatus(plain, 0, nil); st != AuthOK {
		t.Fatalf("exit 0: %s", st)
	}
	if st, _ := ReadStatus(plain, 2, nil); st != AuthSignedOut {
		t.Fatalf("exit 2: %s", st)
	}
}

// A CLI that exits but leaves a child holding its output still answered.
func TestStatusAnswerWithALeftoverChild(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "devin"), `echo "Logged in (via Devin)"; sleep 5 &`)
	if got := check(t, e, "devin"); got.State != AuthOK || !got.Known {
		t.Fatalf("devin with a leftover child: %+v", got)
	}
}

func TestOpenCodeAndAgyChecks(t *testing.T) {
	e, bin := signInEnv(t)
	writeExe(t, filepath.Join(bin, "opencode"), `echo "No authenticated integrations"`)
	if got := check(t, e, "opencode"); got.State != AuthSignedOut || !got.Known {
		t.Fatalf("opencode with none: %+v", got)
	}
	writeExe(t, filepath.Join(bin, "agy"), `echo '{"status": "SUCCESS", "quotas": []}'`)
	if got := check(t, e, "agy"); got.State != AuthOK || !got.Known {
		t.Fatalf("agy usage answered: %+v", got)
	}
	writeExe(t, filepath.Join(bin, "agy"), `echo 'error: not signed in' >&2; exit 1`)
	if got := check(t, e, "agy"); got.Known {
		t.Fatalf("agy failing: %+v", got)
	}
}

// Only checks that can say "signed out" are worth starting for the pool
// probe, which keeps nothing else.
func TestCanSayNo(t *testing.T) {
	for name, want := range map[string]bool{
		"claude": true, "codex": true, "kiro": true, "cursor": true, "devin": true, "opencode": true,
		"grok": true, "agy": false, "copilot": false, "pi": false,
	} {
		if got := mustLookup(t, name).CanSayNo(); got != want {
			t.Errorf("%s: CanSayNo = %v, want %v", name, got, want)
		}
	}
}

// An override's new status command comes with its own way of being read;
// the default's JSON field or fallback program doesn't carry over. How
// the answer is read is checked on the merged manifest.
func TestAnOverrideOfTheStatusCheck(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "copilot.toml"), "name = \"copilot\"\n[auth]\nstatus = [\"copilot\", \"whoami\"]\n")
	writeFile(t, filepath.Join(dir, "cursor.toml"), "name = \"cursor\"\n[auth]\nstatus = [\"cursor-agent\", \"whoami\"]\nsigned_out = [\"Not logged in\"]\n")
	writeFile(t, filepath.Join(dir, "devin.toml"), "name = \"devin\"\n[auth]\nsigned_in = [\"Signed in as\"]\n")
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	if m, _ := ManifestFor("copilot"); m.Auth.StatusVia != "" {
		t.Errorf("copilot kept status_via: %+v", m.Auth)
	}
	if m, _ := ManifestFor("cursor"); m.Auth.StatusJSON != "" || len(m.Auth.SignedOut) != 1 {
		t.Errorf("cursor kept status_json: %+v", m.Auth)
	}
	if m, _ := ManifestFor("devin"); len(m.Auth.Status) == 0 || m.Auth.SignedIn[0] != "Signed in as" || m.Auth.SignedOut[0] != "Not logged in" {
		t.Errorf("devin's words over its default status: %+v", m.Auth)
	}
	manifests = loadEmbedded()
	rebuild()
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "cursor.toml"), "name = \"cursor\"\n[auth]\nsigned_in = [\"yes\"]\n")
	if _, err := LoadOverrides(bad); err == nil {
		t.Fatal("words laid over a JSON check were accepted")
	}
}
