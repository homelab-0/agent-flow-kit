package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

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
func isKept(st *secrets.Store, key string) bool { return keptSet(st)[key] }

// keptSet is every key AFK's index lists a copy for, read once.
func keptSet(st *secrets.Store) map[string]bool {
	out := map[string]bool{}
	list, err := st.List()
	if err != nil {
		return out
	}
	for _, l := range list {
		if k, ok := strings.CutPrefix(l.Name, "serve."); ok {
			out[k] = true
		}
	}
	return out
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
// one when asked, and reports whether the store now holds the new
// secret. canWrite false (the vault couldn't be opened) skips straight to
// removing the old copy. A copy that can't be updated is removed, so it
// never shows a secret that no longer works; if even that fails, it says
// how to remove it.
func afterRotate(ctx context.Context, st *secrets.Store, key, token string, keep, canWrite bool, stderr io.Writer) bool {
	if !keep && !isKept(st, key) {
		return false
	}
	err := errors.New("AFK's vault is locked")
	if canWrite {
		if err = keepKey(ctx, st, key, token); err == nil {
			return true
		}
	}
	if _, derr := st.Delete(ctx, keptName(key)); derr != nil {
		fmt.Fprintf(stderr, "afk keys: the new secret wasn't kept (%v), and the old copy, which no longer works, is still there (%v); afk secret rm %s removes it. Copy the new one now\n", err, derr, keptName(key))
		return false
	}
	fmt.Fprintf(stderr, "afk keys: the new secret wasn't kept (%v), so the old copy was deleted; copy the new one now\n", err)
	return false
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
