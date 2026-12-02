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
var Preference func() string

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

func preference() string {
	if p := os.Getenv("AFK_SECRETS_BACKEND"); p != "" {
		return p
	}
	if Preference != nil {
		return Preference()
	}
	return "auto"
}

func pick(dir string) Backend {
	v := VaultAt(dir)
	switch preference() {
	case "keychain":
		return keychain{}
	case "vault":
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

// kindFor is the backend kind that holds name in b.
func kindFor(b Backend, name string) string {
	if r, ok := b.(routed); ok {
		return r.For(name).Kind()
	}
	return b.Kind()
}

// Where says, for people, where AFK keeps new secrets in dir and why.
func Where(dir string) string {
	b := Pick(dir)
	why := "secrets.backend = " + preference()
	if preference() == "auto" || preference() == "" {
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
