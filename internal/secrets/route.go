package secrets

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// Preference, when set, reads secrets.backend from config.toml. Package
// config sets it, so every afk follows the setting; AFK_SECRETS_BACKEND
// overrides it.
var Preference func() (string, error)

// routed is the backend AFK uses: a name already stored is read from and
// written to the backend the index says holds it, so AFK never moves a
// secret behind your back; a new name goes to the backend secrets.backend
// picks (auto: the keychain when one can be reached, else the vault).
type routed struct{ stateDir string }

// StateDir is AFK's state folder, where the index and the vault live.
func StateDir() string {
	home, _ := os.UserHomeDir()
	return statedir.Dir(home, os.Getenv)
}

// Pick is the backend a new secret goes to in the state folder dir. It
// is worked out each time, so a change to secrets.backend on the Config
// tab counts at once.
func Pick(dir string) Backend { return pick(dir) }

func preference() (string, error) {
	p := os.Getenv("AFK_SECRETS_BACKEND")
	from := "AFK_SECRETS_BACKEND"
	if p == "" && Preference != nil {
		var err error
		if p, err = Preference(); err != nil {
			return "", fmt.Errorf("secrets.backend can't be read, so AFK won't guess where keys go: %w", err)
		}
		from = "secrets.backend"
	}
	switch p {
	case "", "auto":
		return "auto", nil
	case "keychain", "vault":
		return p, nil
	}
	return "", fmt.Errorf("%s = %q: use auto, keychain or vault", from, p)
}

func pick(dir string) Backend {
	v := VaultAt(dir)
	p, err := preference()
	switch {
	case err != nil:
		return broken{err}
	case p == "keychain":
		return keychain{}
	case p == "vault":
		return v
	}
	// auto: the keychain where there is one; else the vault, made or
	// not (its errors say how to make it).
	if KeychainReachable() {
		return keychain{}
	}
	return v
}

// KeychainReachable reports whether this machine has a keychain AFK can
// talk to: always on macOS and Windows; on Linux and the BSDs, a D-Bus
// session to find a Secret Service on.
func KeychainReachable() bool {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return true
	}
	return busReady() == nil
}

func (r routed) pick() Backend { return Pick(r.stateDir) }

// For is the backend that holds name, or would take it.
func (r routed) For(name string) Backend {
	b, err := os.ReadFile(filepath.Join(r.stateDir, IndexFile))
	if err == nil {
		var d indexDoc
		if json.Unmarshal(b, &d) == nil {
			switch d.Secrets[name].Backend {
			case "keychain":
				return keychain{}
			case "vault":
				return VaultAt(r.stateDir)
			}
		}
	}
	return r.pick()
}

func (r routed) Kind() string { return r.pick().Kind() }
func (r routed) Name() string { return r.pick().Name() }

func (r routed) Get(ctx context.Context, name string) (string, error) {
	return r.For(name).Get(ctx, name)
}

func (r routed) Set(ctx context.Context, name, value string) error {
	return r.For(name).Set(ctx, name, value)
}

func (r routed) Delete(ctx context.Context, name string) (bool, error) {
	return r.For(name).Delete(ctx, name)
}

// backendFor is the backend that holds name in b, chosen once for a
// change, so the index records the one that was written.
func backendFor(b Backend, name string) Backend {
	if r, ok := b.(routed); ok {
		return r.For(name)
	}
	return b
}

// broken is a backend that can't be chosen: every call says why.
type broken struct{ err error }

func (b broken) Kind() string                                 { return "none" }
func (b broken) Name() string                                 { return "nowhere (" + b.err.Error() + ")" }
func (b broken) Get(context.Context, string) (string, error)  { return "", b.err }
func (b broken) Set(context.Context, string, string) error    { return b.err }
func (b broken) Delete(context.Context, string) (bool, error) { return false, b.err }

// Where says, for people, where AFK keeps new secrets in dir and why.
func Where(dir string) string {
	b := Pick(dir)
	p, err := preference()
	if err != nil {
		return b.Name()
	}
	why := "secrets.backend = " + p
	if p == "auto" {
		if _, ok := b.(keychain); ok {
			why = "auto: a keychain is reachable"
		} else {
			why = "auto: no keychain here"
		}
	}
	return fmt.Sprintf("%s (%s)", b.Name(), why)
}

// NameOf says, for people, where b keeps name.
func NameOf(b Backend, name string) string {
	if r, ok := b.(routed); ok {
		return r.For(name).Name()
	}
	return b.Name()
}

// KindOf is the kind of backend that holds name in b, or would take it.
func KindOf(b Backend, name string) string { return backendFor(b, name).Kind() }
