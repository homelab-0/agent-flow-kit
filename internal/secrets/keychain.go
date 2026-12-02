package secrets

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/zalando/go-keyring"
)

// keychain is the operating system's keychain, through go-keyring: the
// Secret Service over D-Bus on Linux and the BSDs, /usr/bin/security on
// macOS (the value goes on its stdin, never its arguments) and the
// Credential Manager on Windows.
type keychain struct{}

func (keychain) Kind() string { return "keychain" }

func (keychain) Name() string {
	switch runtime.GOOS {
	case "darwin":
		return "the macOS Keychain"
	case "windows":
		return "the Windows Credential Manager"
	}
	return "your keyring (Secret Service: GNOME Keyring, KWallet, KeePassXC)"
}

func (k keychain) Get(ctx context.Context, name string) (string, error) {
	if err := busReady(); err != nil {
		return "", k.wrap(err)
	}
	var v string
	err := call(ctx, func() error {
		var err error
		v, err = keyring.Get(Service, name)
		return err
	})
	if err != nil {
		return "", k.wrap(err)
	}
	return v, nil
}

func (k keychain) Set(ctx context.Context, name, value string) error {
	if err := busReady(); err != nil {
		return k.wrap(err)
	}
	// No timeout here: the store waits on writes, and keeps its lock until
	// one returns (Store.mutate).
	return k.wrap(keyring.Set(Service, name, value))
}

func (k keychain) Delete(ctx context.Context, name string) (bool, error) {
	if err := busReady(); err != nil {
		return false, k.wrap(err)
	}
	err := keyring.Delete(Service, name)
	if errors.Is(err, keyring.ErrNotFound) {
		return false, nil
	}
	return err == nil, k.wrap(err)
}

// wrap says what went wrong in words that point at the fix. The keychain
// libraries never put a value in an error, so theirs is kept as the
// cause.
func (k keychain) wrap(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keyring.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, keyring.ErrSetDataTooBig):
		return fmt.Errorf("the keychain refused a value that long")
	case errors.Is(err, keyring.ErrUnsupportedPlatform):
		return fmt.Errorf("AFK can't reach a keychain on %s; use op://, cmd: or keychain: references instead", runtime.GOOS)
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return fmt.Errorf("%w: AFK keeps keys in a Secret Service keyring (GNOME Keyring, KWallet or KeePassXC), so start one; or make AFK's encrypted vault (afk secret vault init) and set secrets.backend = \"vault\"; or give the key's place as an op://, keychain: or cmd: reference (%v)", ErrNoKeyring, err)
	}
	return fmt.Errorf("the keychain: %w", err)
}

// ErrNoKeyring is a keyring that couldn't be reached or didn't answer.
var ErrNoKeyring = errors.New("no keyring answered")

// Memory is a backend that keeps values in memory, for tests.
type Memory struct {
	mu sync.Mutex
	m  map[string]string
	// Err, when set, is what every call returns.
	Err error
}

func (*Memory) Kind() string { return "memory" }
func (*Memory) Name() string { return "memory (tests)" }

func (b *Memory) Get(_ context.Context, name string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Err != nil {
		return "", b.Err
	}
	v, ok := b.m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (b *Memory) Set(_ context.Context, name, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Err != nil {
		return b.Err
	}
	if b.m == nil {
		b.m = map[string]string{}
	}
	b.m[name] = value
	return nil
}

func (b *Memory) Delete(_ context.Context, name string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.Err != nil {
		return false, b.Err
	}
	_, had := b.m[name]
	delete(b.m, name)
	return had, nil
}
