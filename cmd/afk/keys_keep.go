package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
)

// A key made with --keep has a copy of its secret in AFK's secret store,
// under serve.<name>, so afk keys show --reveal can print it again. The
// keys file itself only ever holds a hash.

func keptName(key string) string { return "serve." + key }

func keysSecretStore(paths config.Paths) *secrets.Store { return secrets.Open(paths.State) }

// openForKeep asks for a locked vault's passphrase before a copy is
// written there (never while the store's locks are held).
func openForKeep(ctx context.Context, st *secrets.Store, key string) error {
	if st.Index == "" || secrets.KindOf(st.B, keptName(key)) != "vault" {
		return nil
	}
	return secrets.VaultAt(filepath.Dir(st.Index)).OpenForWrite(ctx, secrets.AskPassphrase)
}

// keepKey stores a copy of key's secret.
func keepKey(ctx context.Context, st *secrets.Store, key, token string) error {
	if err := openForKeep(ctx, st, key); err != nil {
		return err
	}
	return st.Set(ctx, keptName(key), token)
}

// isKept reports whether AFK's index lists a copy of key's secret.
func isKept(st *secrets.Store, key string) bool {
	list, err := st.List()
	if err != nil {
		return false
	}
	for _, l := range list {
		if l.Name == keptName(key) {
			return true
		}
	}
	return false
}

// keptKey is the copy of key's secret.
func keptKey(ctx context.Context, st *secrets.Store, key string) (string, error) {
	v, err := st.Get(ctx, keptName(key))
	if errors.Is(err, secrets.ErrNotFound) || (err == nil && v == "") {
		return "", fmt.Errorf("AFK kept no copy of %s, so it can't be shown again; afk keys rotate %s --keep gives it a new secret and keeps that", key, key)
	}
	return v, err
}

// afterRotate brings a kept copy up to date with a new secret, or keeps
// one when asked. A copy that can't be updated is removed, so it never
// shows a secret that no longer works.
func afterRotate(ctx context.Context, st *secrets.Store, key, token string, keep bool, stderr io.Writer) {
	if !keep && !isKept(st, key) {
		return
	}
	if err := keepKey(ctx, st, key, token); err != nil {
		_, _ = st.Delete(ctx, keptName(key))
		fmt.Fprintf(stderr, "afk keys: the new secret couldn't be kept (%v); copy it now\n", err)
	}
}

// forgetKept removes the copy of a deleted key's secret.
func forgetKept(ctx context.Context, st *secrets.Store, key string, stderr io.Writer) {
	if !isKept(st, key) {
		return
	}
	if _, err := st.Delete(ctx, keptName(key)); err != nil {
		fmt.Fprintf(stderr, "afk keys: the kept copy of %s is still in AFK's secret store (%v); afk secret rm %s removes it\n", key, err, keptName(key))
	}
}
