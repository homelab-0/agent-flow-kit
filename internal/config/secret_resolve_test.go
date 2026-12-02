package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

func TestResolveSecret(t *testing.T) {
	home := t.TempDir()
	key := filepath.Join(home, "k")
	if err := os.WriteFile(key, []byte("  s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ran []string
	e := SecretEnv{
		Home:   home,
		Getenv: func(k string) string { return map[string]string{"GW": "from-env"}[k] },
		Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append([]string{name}, args...)
			return []byte("from-cmd\n"), nil
		},
	}
	get := func(s string) (string, error) {
		ref, err := ParseSecretRef(s)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		return ResolveSecret(context.Background(), ref, e)
	}
	for in, want := range map[string]string{
		"env:GW":          "from-env",
		"file:" + key:     "s3cret",
		"file:~/k":        "s3cret",
		"cmd:pass show x": "from-cmd",
		"op://v/i/f":      "from-cmd",
	} {
		if v, err := get(in); err != nil || v != want {
			t.Errorf("%s: %q %v", in, v, err)
		}
	}
	if _, err := get("env:NOPE"); err == nil || !strings.Contains(err.Error(), "$NOPE") {
		t.Errorf("unset: %v", err)
	}
	if _, err := get("file:~/missing"); err == nil || !strings.Contains(err.Error(), "file:~/missing") {
		t.Errorf("missing: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(key, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := get("file:" + key); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("readable by others: %v", err)
		}
		if _, err := get("cmd:pass show x"); err != nil || strings.Join(ran, " ") != "sh -c pass show x" {
			t.Errorf("cmd ran %q: %v", ran, err)
		}
	}
	e.Run = func(context.Context, string, ...string) ([]byte, error) { return []byte(" \n"), nil }
	if _, err := get("cmd:true"); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("empty: %v", err)
	}
}

func TestResolveAFKReference(t *testing.T) {
	ctx := context.Background()
	m := &secrets.Memory{}
	if err := m.Set(ctx, "gateway.gw", "sk-1"); err != nil {
		t.Fatal(err)
	}
	ref, err := ParseSecretRef("afk:gateway.gw")
	if err != nil || ref.Kind != "afk" || ref.Arg != "gateway.gw" || ref.String() != "afk:gateway.gw" {
		t.Fatalf("%+v %v", ref, err)
	}
	if v, err := ResolveSecret(ctx, ref, SecretEnv{Store: m}); err != nil || v != "sk-1" {
		t.Errorf("%q %v", v, err)
	}
	_, err = ResolveSecret(ctx, SecretRef{Kind: "afk", Arg: "gateway.none"}, SecretEnv{Store: m})
	if err == nil || !strings.Contains(err.Error(), "afk secret set gateway.none") {
		t.Errorf("missing: %v", err)
	}
	for _, bad := range []string{"afk:", "afk:Gateway", "afk:a b"} {
		if _, err := ParseSecretRef(bad); err == nil || errors.Is(err, ErrNotReference) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if !HasRefPrefix("afk:x") || !HasRefPrefix("op://v/i") || HasRefPrefix("sk-afk:") {
		t.Error("HasRefPrefix")
	}
}
