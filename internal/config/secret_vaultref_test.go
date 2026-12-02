package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

func TestParseVaultRef(t *testing.T) {
	m, p, f, err := ParseVaultRef("vault://secret/ai/gateway#key")
	if err != nil || m != "secret" || p != "ai/gateway" || f != "key" {
		t.Fatalf("%q %q %q %v", m, p, f, err)
	}
	for _, bad := range []string{"vault://secret#key", "vault://secret/ai", "vault:///ai#k", "vault://s/../x#k", "vault://s/a b#k"} {
		if _, err := ParseSecretRef(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if r, err := ParseSecretRef("vault://kv/x#k"); err != nil || r.String() != "vault://kv/x#k" {
		t.Errorf("%v %v", r, err)
	}
}

// fakeVault answers KV v2 reads for one token, and AppRole and Kubernetes
// sign-ins that hand that token out.
func fakeVault(t *testing.T) (*httptest.Server, *int32) {
	logins := new(int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/auth/approle/login" || r.URL.Path == "/v1/auth/k8s/login":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if (b["role_id"] == "rid" && b["secret_id"] == "sid-1") || (b["role"] == "afk" && b["jwt"] == "jwt-1") {
				atomic.AddInt32(logins, 1)
				_, _ = w.Write([]byte(`{"auth":{"client_token":"tok-1","lease_duration":600}}`))
				return
			}
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"errors":["invalid credentials"]}`))
		case r.Header.Get("X-Vault-Token") != "tok-1":
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		case r.URL.Path == "/v1/secret/data/ai/gateway":
			if r.Header.Get("X-Vault-Namespace") != "team" {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"key":"sk-from-vault","n":3}}}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"errors":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, logins
}

func vaultHome(t *testing.T, toml string) string {
	home := t.TempDir()
	p := PathsFor(home, func(string) string { return "" }).Config
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestResolveVault(t *testing.T) {
	srv, logins := fakeVault(t)
	ctx := context.Background()
	mem := &secrets.Memory{}
	_ = mem.Set(ctx, "vault", "tok-1")
	ref, _ := ParseSecretRef("vault://secret/ai/gateway#key")

	// A token from AFK's store.
	home := vaultHome(t, "[secrets.vault]\naddr = \""+srv.URL+"\"\nnamespace = \"team\"\nkey = \"afk:vault\"\n")
	env := SecretEnv{Home: home, Getenv: func(string) string { return "" }, Store: mem}
	if v, err := ResolveSecret(ctx, ref, env); err != nil || v != "sk-from-vault" {
		t.Fatalf("token: %q %v", v, err)
	}
	// A field that isn't there, a field that isn't text, a path that isn't.
	for ref, want := range map[string]string{
		"vault://secret/ai/gateway#nope": "no field",
		"vault://secret/ai/gateway#n":    "isn't text",
		"vault://secret/ai/other#key":    "not found",
	} {
		r, _ := ParseSecretRef(ref)
		if _, err := ResolveSecret(ctx, r, env); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", ref, err)
		}
	}

	// VAULT_ADDR and VAULT_TOKEN when config says nothing; a wrong token
	// is refused, and the error never holds it.
	home = vaultHome(t, "")
	vars := map[string]string{"VAULT_ADDR": srv.URL, "VAULT_TOKEN": "tok-wrong", "VAULT_NAMESPACE": "team"}
	env = SecretEnv{Home: home, Getenv: func(k string) string { return vars[k] }}
	if _, err := ResolveSecret(ctx, ref, env); err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "tok-wrong") {
		t.Fatalf("wrong token: %v", err)
	}
	vars["VAULT_TOKEN"] = "tok-1"
	if v, err := ResolveSecret(ctx, ref, env); err != nil || v != "sk-from-vault" {
		t.Fatalf("env token: %q %v", v, err)
	}

	// AppRole: signs in once, then reuses the token while its lease lasts.
	_ = mem.Set(ctx, "vault", "sid-1")
	home = vaultHome(t, "[secrets.vault]\naddr = \""+srv.URL+"\"\nnamespace = \"team\"\nauth = \"approle\"\nrole = \"rid\"\nkey = \"afk:vault\"\n")
	env = SecretEnv{Home: home, Getenv: func(string) string { return "" }, Store: mem}
	for i := 0; i < 2; i++ {
		if v, err := ResolveSecret(ctx, ref, env); err != nil || v != "sk-from-vault" {
			t.Fatalf("approle: %q %v", v, err)
		}
	}
	if *logins != 1 {
		t.Errorf("approle signed in %d times", *logins)
	}

	// Kubernetes, at its own mount.
	jwt := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(jwt, []byte("jwt-1\n"), 0o600)
	home = vaultHome(t, "[secrets.vault]\naddr = \""+srv.URL+"\"\nnamespace = \"team\"\nauth = \"kubernetes\"\nmount = \"k8s\"\nrole = \"afk\"\n")
	env = SecretEnv{Home: home, Getenv: func(k string) string {
		if k == "AFK_VAULT_K8S_TOKEN_FILE" {
			return jwt
		}
		return ""
	}}
	if v, err := ResolveSecret(ctx, ref, env); err != nil || v != "sk-from-vault" {
		t.Fatalf("kubernetes: %q %v", v, err)
	}

	// No server known.
	env = SecretEnv{Home: vaultHome(t, ""), Getenv: func(string) string { return "" }}
	if _, err := ResolveSecret(ctx, ref, env); err == nil || !strings.Contains(err.Error(), "secrets.vault.addr") {
		t.Errorf("no addr: %v", err)
	}
}

// A redirect is never followed: the token would go on to another host.
func TestVaultNoRedirect(t *testing.T) {
	var leaked int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "" {
			atomic.AddInt32(&leaked, 1)
		}
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	ref, _ := ParseSecretRef("vault://secret/ai/gateway#key")
	vars := map[string]string{"VAULT_ADDR": srv.URL, "VAULT_TOKEN": "tok-1"}
	env := SecretEnv{Home: vaultHome(t, ""), Getenv: func(k string) string { return vars[k] }}
	if _, err := ResolveSecret(context.Background(), ref, env); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("redirect: %v", err)
	}
	if leaked != 0 {
		t.Fatal("the token followed the redirect")
	}
}

// AppRole signs in again when the secret_id changes, and after a 403.
func TestVaultSignInAgain(t *testing.T) {
	srv, logins := fakeVault(t)
	ctx := context.Background()
	mem := &secrets.Memory{}
	_ = mem.Set(ctx, "vault", "sid-1")
	ref, _ := ParseSecretRef("vault://secret/ai/gateway#key")
	env := SecretEnv{Home: vaultHome(t, "[secrets.vault]\naddr = \""+srv.URL+"\"\nnamespace = \"team\"\nauth = \"approle\"\nrole = \"rid\"\nkey = \"afk:vault\"\n"), Getenv: func(string) string { return "" }, Store: mem}
	if _, err := ResolveSecret(ctx, ref, env); err != nil {
		t.Fatal(err)
	}
	// A rotated secret_id isn't hidden by the cached token.
	_ = mem.Set(ctx, "vault", "sid-2")
	if _, err := ResolveSecret(ctx, ref, env); err == nil || !strings.Contains(err.Error(), "invalid credentials") {
		t.Fatalf("rotated: %v", err)
	}
	_ = mem.Set(ctx, "vault", "sid-1")
	before := atomic.LoadInt32(logins)
	if _, err := ResolveSecret(ctx, ref, env); err != nil || atomic.LoadInt32(logins) != before {
		t.Fatalf("cached: %v, %d logins", err, atomic.LoadInt32(logins)-before)
	}
}

func TestOnePasswordSignIn(t *testing.T) {
	ctx := context.Background()
	mem := &secrets.Memory{}
	_ = mem.Set(ctx, "onepassword", "ops_token")
	ref, _ := ParseSecretRef("op://Private/gw/key")
	var gotEnv []string
	run := func(c context.Context, name string, args ...string) ([]byte, error) {
		gotEnv = childEnv(c)
		return []byte("sk-op\n"), nil
	}
	for toml, want := range map[string]string{
		"": "",
		"[secrets.onepassword]\nauth = \"app\"\n":                                                                        "",
		"[secrets.onepassword]\nauth = \"service-account\"\nkey = \"afk:onepassword\"\n":                                 "OP_SERVICE_ACCOUNT_TOKEN=ops_token",
		"[secrets.onepassword]\nauth = \"connect\"\nconnect_host = \"http://connect:8080\"\nkey = \"afk:onepassword\"\n": "OP_CONNECT_HOST=http://connect:8080 OP_CONNECT_TOKEN=ops_token",
	} {
		gotEnv = nil
		env := SecretEnv{Home: vaultHome(t, toml), Getenv: func(string) string { return "" }, Store: mem, Run: run}
		v, err := ResolveSecret(ctx, ref, env)
		if err != nil || v != "sk-op" || strings.Join(gotEnv, " ") != want {
			t.Errorf("%q: %q %v env %v", toml, v, err, gotEnv)
		}
		if os.Getenv("OP_SERVICE_ACCOUNT_TOKEN") != "" {
			t.Fatal("the token reached AFK's own environment")
		}
	}
	// A service account with no token anywhere says how to store one.
	env := SecretEnv{Home: vaultHome(t, "[secrets.onepassword]\nauth = \"service-account\"\n"), Getenv: func(string) string { return "" }, Run: run}
	if _, err := ResolveSecret(ctx, ref, env); err == nil || !strings.Contains(err.Error(), "afk secret set onepassword") {
		t.Errorf("no token: %v", err)
	}
}

func TestSecretsSettingsValidate(t *testing.T) {
	for toml, want := range map[string]string{
		"[secrets.vault]\nauth = \"ldap\"\n":                 "secrets.vault.auth",
		"[secrets.vault]\naddr = \"vault.example\"\n":        "not an http(s) URL",
		"[secrets.vault]\nkey = \"vault://kv/x#token\"\n":    "can't be read from Vault or 1Password",
		"[secrets.onepassword]\nkey = \"op://a/b/c\"\n":      "can't be read from Vault or 1Password",
		"[secrets.vault]\nkey = \"op://a/b/c\"\n":            "can't be read from Vault or 1Password",
		"[secrets.onepassword]\nkey = \"vault://kv/x#t\"\n":  "can't be read from Vault or 1Password",
		"[secrets.onepassword]\nkey = \"ops_rawtoken123\"\n": "secrets.onepassword.key",
	} {
		home := vaultHome(t, toml)
		_, err := Load(PathsFor(home, func(string) string { return "" }).Config)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", toml, err)
		}
		if err != nil && strings.Contains(err.Error(), "ops_rawtoken123") {
			t.Error("the error repeats the token")
		}
	}
}
