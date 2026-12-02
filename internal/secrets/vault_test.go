package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func forget(v *Vault) {
	keysMu.Lock()
	delete(keys, v.Path)
	keysMu.Unlock()
}

func TestVaultPassphrase(t *testing.T) {
	ctx := context.Background()
	v := VaultAt(t.TempDir())
	t.Cleanup(v.Lock)
	if _, err := v.Get(ctx, "gateway.x"); !errors.Is(err, ErrNoVault) {
		t.Fatalf("no vault: %v", err)
	}
	if err := v.Init(ctx, SealPassphrase, "short"); err == nil {
		t.Fatal("a short passphrase was taken")
	}
	if err := v.Init(ctx, SealPassphrase, "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := v.Init(ctx, SealPassphrase, "correct horse"); err == nil {
		t.Fatal("made twice")
	}
	if err := v.Set(ctx, "gateway.x", "sk-vault-1"); err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, "mcp.gh", "ghp-vault-2"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(v.Path)
	if strings.Contains(string(b), "sk-vault") || strings.Contains(string(b), "correct horse") {
		t.Fatal("a value or the passphrase is in the file")
	}
	if fi, _ := os.Stat(v.Path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if got, err := v.Get(ctx, "gateway.x"); err != nil || got != "sk-vault-1" {
		t.Fatalf("get %q %v", got, err)
	}
	if _, err := v.Get(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}

	// Locked: nothing can be read, and a missing name still says so.
	v.Lock()
	if _, err := v.Get(ctx, "gateway.x"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked: %v", err)
	}
	if v.Unlocked(ctx) {
		t.Error("says open while locked")
	}
	if _, err := v.Unlock("wrong horse", 0); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if _, err := v.Unlock("correct horse", 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := v.Get(ctx, "gateway.x"); got != "sk-vault-1" {
		t.Fatalf("after unlock %q", got)
	}

	// The terminal is asked when nothing else has the key.
	v.Lock()
	asked := 0
	AskPassphrase = func(string) (string, error) { asked++; return "correct horse", nil }
	t.Cleanup(func() { AskPassphrase = nil })
	if got, err := v.Get(ctx, "mcp.gh"); err != nil || got != "ghp-vault-2" || asked != 1 {
		t.Fatalf("asked %d: %q %v", asked, got, err)
	}
	AskPassphrase = nil

	// The kernel keyring keeps it for other processes, where there is one.
	v.Lock()
	if shared, err := v.Unlock("correct horse", time.Hour); err != nil {
		t.Fatal(err)
	} else if shared {
		forget(v)
		if got, err := v.Get(ctx, "gateway.x"); err != nil || got != "sk-vault-1" {
			t.Fatalf("from the kernel keyring: %q %v", got, err)
		}
		if d := v.UnlockedFor(); d <= 50*time.Minute || d > time.Hour {
			t.Errorf("unlocked for %v", d)
		}
		v.Lock()
		if v.Unlocked(ctx) {
			t.Error("lock left the kernel key")
		}
	}

	// A value moved to another name doesn't open: each is bound to its
	// name.
	_, _ = v.Unlock("correct horse", 0)
	var d vaultDoc
	b, _ = os.ReadFile(v.Path)
	_ = json.Unmarshal(b, &d)
	d.Items["mcp.gh"] = d.Items["gateway.x"]
	b, _ = json.Marshal(d)
	_ = os.WriteFile(v.Path, b, 0o600)
	if _, err := v.Get(ctx, "mcp.gh"); err == nil {
		t.Error("a value opened under another name")
	}
	if had, err := v.Delete(ctx, "mcp.gh"); !had || err != nil {
		t.Errorf("delete %v %v", had, err)
	}
	if names, _ := v.Names(); len(names) != 1 || names[0] != "gateway.x" {
		t.Errorf("names %v", names)
	}
}

func TestVaultSystemdCreds(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// A stand-in for systemd-creds that "seals" by copying.
	calls := []string{}
	old := SystemdCreds
	SystemdCreds = func(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		a := args
		if a[0] == "--user" {
			a = a[1:]
		}
		switch a[0] {
		case "encrypt":
			return nil, os.WriteFile(a[3], append([]byte("sealed:"), stdin...), 0o600)
		case "decrypt":
			b, err := os.ReadFile(a[2])
			return []byte(strings.TrimPrefix(string(b), "sealed:")), err
		}
		return nil, errors.New("?")
	}
	t.Cleanup(func() { SystemdCreds = old })
	v := VaultAt(dir)
	if err := v.Init(ctx, SealSystemd, ""); err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, "gateway.x", "sk-sd"); err != nil {
		t.Fatal(err)
	}
	forget(v)
	if got, err := v.Get(ctx, "gateway.x"); err != nil || got != "sk-sd" {
		t.Fatalf("%q %v", got, err)
	}
	if !strings.Contains(calls[len(calls)-1], "decrypt --name=afk-vault") {
		t.Errorf("calls %v", calls)
	}
	if _, err := v.Unlock("x", time.Hour); err == nil {
		t.Error("unlock on a systemd-creds vault")
	}

	// A systemd service gets the key in its credentials folder.
	forget(v)
	SystemdCreds = func(context.Context, []byte, ...string) ([]byte, error) { return nil, errors.New("not here") }
	key, _ := os.ReadFile(filepath.Join(dir, VaultFile+".key.cred"))
	creds := t.TempDir()
	_ = os.WriteFile(filepath.Join(creds, CredName), []byte(strings.TrimPrefix(string(key), "sealed:")), 0o600)
	t.Setenv("CREDENTIALS_DIRECTORY", creds)
	if got, err := v.Get(ctx, "gateway.x"); err != nil || got != "sk-sd" {
		t.Fatalf("from the credentials folder: %q %v", got, err)
	}
}

// A new secret goes where secrets.backend says; one already stored is
// read from where the index says it is.
func TestRoutedBackend(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	v := VaultAt(dir)
	t.Cleanup(v.Lock)
	if err := v.Init(ctx, SealPassphrase, "correct horse"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFK_SECRETS_BACKEND", "vault")
	st := Open(dir)
	if err := st.Set(ctx, "gateway.x", "sk-routed"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.List()
	if len(list) != 1 || list[0].Backend != "vault" {
		t.Fatalf("index %+v", list)
	}
	if got, err := Default().Get(ctx, "gateway.x"); err == nil && got != "sk-routed" {
		t.Errorf("default %q", got)
	}
	// Switching to the keychain doesn't move or hide what the vault has.
	t.Setenv("AFK_SECRETS_BACKEND", "keychain")
	if got, err := st.Get(ctx, "gateway.x"); err != nil || got != "sk-routed" {
		t.Fatalf("after switch %q %v", got, err)
	}
	if NameOf(st.B, "gateway.x") != v.Name() || st.B.Kind() != "keychain" {
		t.Errorf("names %q %q", NameOf(st.B, "gateway.x"), st.B.Kind())
	}
	if had, err := st.Delete(ctx, "gateway.x"); !had || err != nil {
		t.Errorf("delete %v %v", had, err)
	}
	if names, _ := v.Names(); len(names) != 0 {
		t.Errorf("left %v", names)
	}
}

func TestVaultGuards(t *testing.T) {
	ctx := context.Background()
	v := VaultAt(t.TempDir())
	t.Cleanup(v.Lock)
	if err := v.Init(ctx, SealPassphrase, "correct horse"); err != nil {
		t.Fatal(err)
	}
	v.Lock()
	// A write never asks while it holds the locks.
	AskPassphrase = func(string) (string, error) { t.Fatal("asked inside a write"); return "", nil }
	if err := v.Set(ctx, "gateway.x", "sk-1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked write: %v", err)
	}
	AskPassphrase = nil
	tries := 0
	if err := v.OpenForWrite(ctx, func(string) (string, error) { tries++; return "wrong horse", nil }); !errors.Is(err, ErrPassphrase) || tries != 3 {
		t.Fatalf("wrong: %v after %d", err, tries)
	}
	if err := v.OpenForWrite(ctx, func(string) (string, error) { return "correct horse", nil }); err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, "gateway.x", "sk-1"); err != nil {
		t.Fatal(err)
	}
	// Argon2 settings out of range are refused, not run.
	v.Lock()
	var d vaultDoc
	b, _ := os.ReadFile(v.Path)
	_ = json.Unmarshal(b, &d)
	d.Seal.Thr = 0
	b, _ = json.Marshal(d)
	_ = os.WriteFile(v.Path, b, 0o600)
	if _, err := v.Unlock("correct horse", 0); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("threads 0: %v", err)
	}
}

func TestBadBackendSetting(t *testing.T) {
	t.Setenv("AFK_SECRETS_BACKEND", "Vault")
	if err := Pick(t.TempDir()).Set(context.Background(), "x", "y"); err == nil || !strings.Contains(err.Error(), "auto, keychain or vault") {
		t.Fatalf("%v", err)
	}
}
