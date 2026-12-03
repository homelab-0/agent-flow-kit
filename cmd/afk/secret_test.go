package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

func TestIsSecretCommand(t *testing.T) {
	for _, argv := range [][]string{{"secret"}, {"secrets"}, {"secret", "--json"}, {"secret", "set", "x"}, {"secret", "rm", "x"}, {"secret", "test", "op://a/b"}} {
		if !isSecretCommand(argv) {
			t.Errorf("%q isn't the command", argv)
		}
	}
	for _, argv := range [][]string{{"secret", "santa", "ideas"}, {"secrets", "of", "the", "universe"}, {"secret", "list", "the", "leaks"}, {"secret", "delete", "this"}, {"keys"}, {}} {
		if isSecretCommand(argv) {
			t.Errorf("%q is a prompt", argv)
		}
	}
}

func TestSecretCLI(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFor(home, func(string) string { return "" })
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, []byte("[gateway.ai-api]\nurl = \"https://gw.example\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &secrets.Store{B: &secrets.Memory{}, Index: filepath.Join(home, "state", secrets.IndexFile)}
	run := func(in string, tty bool, args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		sio := secretIO{
			in:         strings.NewReader(in),
			inTerm:     func() bool { return tty },
			readHidden: func() (string, error) { return in, nil },
		}
		code := secretRun(args, st, home, paths, sio, &out, &errb)
		return out.String(), errb.String(), code
	}
	// Piped in, and written to the gateway's key row.
	out, errs, code := run("sk-live-0001\n", false, "set", "gateway.ai-api", "--for", "gateway.ai-api.key")
	if code != 0 || strings.Contains(out+errs, "sk-live") || !strings.Contains(out, "gateway.ai-api.key = afk:gateway.ai-api") {
		t.Fatalf("set: %d %q %q", code, out, errs)
	}
	if b, _ := os.ReadFile(paths.Config); strings.Contains(string(b), "sk-live") || !strings.Contains(string(b), `key = "afk:gateway.ai-api"`) {
		t.Errorf("config:\n%s", b)
	}
	// Listed by name, with who uses it, never the value.
	out, _, code = run("", false)
	if code != 0 || !strings.Contains(out, "gateway.ai-api") || !strings.Contains(out, "used by gateway.ai-api.key") || strings.Contains(out, "sk-live") {
		t.Errorf("ls: %q", out)
	}
	out, _, _ = run("", false, "ls", "--json")
	if !strings.Contains(out, `"name":"gateway.ai-api"`) || strings.Contains(out, "sk-live") {
		t.Errorf("ls --json: %s", out)
	}
	// Typed at a terminal, without echo.
	out, errs, code = run("sk-live-0002", true, "rotate", "gateway.ai-api")
	if code != 0 || strings.Contains(out+errs, "sk-live") || !strings.Contains(errs, "isn't shown") {
		t.Errorf("rotate: %d %q %q", code, out, errs)
	}
	if v, _ := st.Get(t.Context(), "gateway.ai-api"); v != "sk-live-0002" {
		t.Errorf("rotated to %q", v)
	}
	if _, errs, code = run("x", false, "rotate", "gateway.nothing"); code == 0 || !strings.Contains(errs, "afk secret set gateway.nothing") {
		t.Errorf("rotate of nothing: %d %q", code, errs)
	}
	// test reads a name or any reference and never prints the value.
	out, errs, code = run("", false, "test", "gateway.ai-api")
	if code != 0 || !strings.Contains(out, "afk:gateway.ai-api · ok") || strings.Contains(out+errs, "sk-live") {
		t.Errorf("test: %d %q %q", code, out, errs)
	}
	if _, errs, code = run("", false, "test", "afk:gateway.none"); code == 0 || !strings.Contains(errs, "isn't in AFK's secret store") {
		t.Errorf("test missing: %d %q", code, errs)
	}
	// Bad input.
	if _, _, code = run("", false, "set", "Bad Name"); code == 0 {
		t.Error("a bad name was accepted")
	}
	if _, _, code = run("\n", false, "set", "gateway.x"); code == 0 {
		t.Error("an empty value was accepted")
	}
	if _, _, code = run("v", false, "set", "gateway.x", "--for", "route.prefer"); code == 0 {
		t.Error("--for a setting that isn't a key was accepted")
	}
	if _, _, code = run("v", false, "set", "gateway.x", "--value", "v"); code != 2 {
		t.Error("an unknown option was accepted")
	}
	if _, _, code = run("", false, "ls", "the", "places"); code != 2 {
		t.Error("ls took names")
	}
	// rm keeps a key a setting uses unless forced, then says what still
	// points at it.
	if _, errs, code := run("", false, "rm", "gateway.ai-api"); code != 1 || !strings.Contains(errs, "--force") {
		t.Errorf("rm of a used key: %d %q", code, errs)
	}
	out, _, code = run("", false, "rm", "gateway.ai-api", "--force")
	if code != 0 || !strings.Contains(out, "deleted") || !strings.Contains(out, "Still referenced by gateway.ai-api.key") {
		t.Errorf("rm: %d %q", code, out)
	}
	if _, err := st.Get(t.Context(), "gateway.ai-api"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("after rm: %v", err)
	}
	if out, _, _ = run("", false, "rm", "gateway.ai-api"); !strings.Contains(out, "nothing stored") {
		t.Errorf("second rm: %q", out)
	}
	// An MCP server's bearer counts as a user too.
	if err := os.WriteFile(filepath.Join(paths.Dir, "mcp.toml"), []byte("[[server]]\nname = \"gh\"\nurl = \"https://gh.example/mcp\"\nbearer = \"afk:mcp.gh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := run("tok-gh-123", false, "set", "mcp.gh"); code != 0 {
		t.Fatal("set mcp.gh")
	}
	if _, errs, code := run("", false, "rm", "mcp.gh"); code != 1 || !strings.Contains(errs, "mcp server gh") {
		t.Errorf("rm of an MCP token: %d %q", code, errs)
	}
	if _, errs, code := run("", false, "ls", "--force"); code != 2 || !strings.Contains(errs, "goes with rm") {
		t.Errorf("--force on ls: %d %q", code, errs)
	}
}

// A value of the longest length still reads with a CRLF after it.
func TestReadSecretValueCRLF(t *testing.T) {
	long := strings.Repeat("k", secrets.MaxValue)
	sio := secretIO{in: strings.NewReader(long + "\r\n"), inTerm: func() bool { return false }}
	if v, err := readSecretValue(sio, "x", &bytes.Buffer{}); err != nil || v != long {
		t.Errorf("%d %v", len(v), err)
	}
	sio.in = strings.NewReader(long + "kkk")
	if _, err := readSecretValue(sio, "x", &bytes.Buffer{}); err == nil {
		t.Error("too long accepted")
	}
}

// Keys kept in a variable or a file move into the store, their settings
// point at it, and doctor says what is left; no value is ever printed.
func TestSecretImportAndDoctor(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFor(home, func(string) string { return "" })
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(home, "evals.key")
	if err := os.WriteFile(keyFile, []byte("ev-secret-9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORK_GW_KEY", "sk-work-7")
	body := "[gateway.work]\nurl = \"https://gw.example\"\nkey = \"env:WORK_GW_KEY\"\n" +
		"[gateway.gone]\nurl = \"https://gone.example\"\nkey = \"env:AFK_TEST_NOT_SET\"\n" +
		"[bench.custom.evals]\nurl = \"https://evals.example/b.json\"\nkey = \"file:" + keyFile + "\"\nkey_header = \"x-key\"\n"
	if err := os.WriteFile(paths.Config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &secrets.Store{B: &secrets.Memory{}, Index: filepath.Join(home, "state", secrets.IndexFile)}
	run := func(args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		code := secretRun(args, st, home, paths, secretIO{inTerm: func() bool { return false }}, &out, &errb)
		return out.String(), errb.String(), code
	}
	// Doctor before: two plain keys noted, one that doesn't resolve.
	out, _, code := run("doctor")
	if code != 1 || !strings.Contains(out, "FAIL gateway.gone.key") || !strings.Contains(out, "afk secret import gateway.work.key") || strings.Contains(out, "sk-work") || strings.Contains(out, "ev-secret") {
		t.Fatalf("doctor: %d\n%s", code, out)
	}
	// Import one setting, then the rest; the one that can't be read is
	// reported and left alone.
	out, errs, code := run("import", "gateway.work.key")
	if code != 0 || !strings.Contains(out, "afk:gateway.work") || strings.Contains(out+errs, "sk-work") {
		t.Fatalf("import one: %d %q %q", code, out, errs)
	}
	out, errs, code = run("import")
	if code != 1 || !strings.Contains(out, "afk:bench.evals") || !strings.Contains(errs, "gateway.gone.key") || strings.Contains(out+errs, "ev-secret") {
		t.Fatalf("import all: %d %q %q", code, out, errs)
	}
	b, _ := os.ReadFile(paths.Config)
	if !strings.Contains(string(b), `key = "afk:gateway.work"`) || !strings.Contains(string(b), `key = "afk:bench.evals"`) || !strings.Contains(string(b), "env:AFK_TEST_NOT_SET") {
		t.Errorf("config:\n%s", b)
	}
	if v, _ := st.Get(t.Context(), "bench.evals"); v != "ev-secret-9" {
		t.Errorf("stored %q", v)
	}
	// A different key already stored under the name is never replaced.
	_ = st.Set(t.Context(), "gateway.gone", "other")
	t.Setenv("AFK_TEST_NOT_SET", "now-set")
	if _, errs, code := run("import", "gateway.gone.key"); code != 1 || !strings.Contains(errs, "different key") {
		t.Errorf("clash: %d %q", code, errs)
	}
	if v, _ := st.Get(t.Context(), "gateway.gone"); v != "other" {
		t.Errorf("replaced: %q", v)
	}
	// Doctor after: the imported ones read from the store.
	out, _, _ = run("doctor", "--json")
	if !strings.Contains(out, `"afk:gateway.work"`) || strings.Contains(out, "sk-work") {
		t.Errorf("doctor json: %s", out)
	}
	// An MCP server reached through a gateway has its bearer checked.
	mcpToml := filepath.Join(paths.Dir, "mcp.toml")
	if err := os.WriteFile(mcpToml, []byte("[[server]]\nname = \"gh\"\nvia = \"work\"\nbearer = \"afk:mcp.gh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := run("doctor"); !strings.Contains(out, "FAIL mcp gh bearer") {
		t.Errorf("doctor mcp: %s", out)
	}
	// An mcp.toml that doesn't load is a failure, not silence.
	if err := os.WriteFile(mcpToml, []byte("[[server]]\nname = \"gh\"\nvia = \"nowhere\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, code := run("doctor"); code != 1 || !strings.Contains(out, "FAIL mcp.toml") {
		t.Errorf("doctor broken mcp.toml: %d %s", code, out)
	}
}

func TestSecretVaultCommands(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFor(home, func(string) string { return "" })
	state := filepath.Join(home, "state")
	t.Setenv("AFK_SECRETS_BACKEND", "vault")
	st := secrets.Open(state)
	t.Cleanup(secrets.VaultAt(state).Lock)
	run := func(in string, args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		sio := secretIO{in: strings.NewReader(in), inTerm: func() bool { return false }}
		code := secretRun(args, st, home, paths, sio, &out, &errb)
		return out.String(), errb.String(), code
	}
	if out, _, code := run("", "where"); code != 0 || !strings.Contains(out, "not made") {
		t.Fatalf("where before: %d %q", code, out)
	}
	if _, errs, code := run("sk-v\n", "set", "gateway.v"); code != 1 || !strings.Contains(errs, "afk secret vault init") {
		t.Fatalf("set with no vault: %d %q", code, errs)
	}
	if out, errs, code := run("correct horse\n", "vault", "init", "--seal", "passphrase"); code != 0 || !strings.Contains(out, "Made AFK's encrypted vault") {
		t.Fatalf("init: %d %q %q", code, out, errs)
	}
	if out, errs, code := run("sk-vault-77\n", "set", "gateway.v"); code != 0 || !strings.Contains(out, "encrypted vault") || strings.Contains(out+errs, "sk-vault") {
		t.Fatalf("set: %d %q %q", code, out, errs)
	}
	if _, _, code := run("", "lock"); code != 0 {
		t.Fatal("lock")
	}
	if _, errs, code := run("", "test", "gateway.v"); code != 1 || !strings.Contains(errs, "afk secret unlock") {
		t.Fatalf("test locked: %d %q", code, errs)
	}
	if _, errs, code := run("wrong horse\n", "unlock"); code != 1 || !strings.Contains(errs, "doesn't open") {
		t.Fatalf("unlock wrong: %d %q", code, errs)
	}
	if _, _, code := run("x\n", "unlock", "--ttl", "5s"); code != 2 {
		t.Fatalf("a ttl under a minute: %d", code)
	}
	// With a kernel keyring the vault opens for later commands; without
	// one, unlock says so.
	out, errs, code := run("correct horse\n", "unlock", "--ttl", "10m")
	if code == 0 {
		if out, errs, code := run("", "test", "gateway.v"); code != 0 {
			t.Fatalf("test after unlock: %d %q %q", code, out, errs)
		}
		if out, _, _ := run("", "where", "--json"); !strings.Contains(out, `"state":"open"`) {
			t.Errorf("where json: %s", out)
		}
	} else if !strings.Contains(errs, "no kernel keyring") {
		t.Fatalf("unlock: %d %q %q", code, out, errs)
	}
}
