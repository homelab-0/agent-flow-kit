//go:build linux

package mcp

import (
	"time"

	"golang.org/x/sys/unix"
)

// keyring keeps tokens in the kernel's per-user keyring: in memory only,
// shared by the user's processes, and dropped by the kernel once its
// timeout passes. Each use sets the timeout again, so it counts from the
// last use.
type keyring struct{}

// Possessor everything; the user (any of their processes) view, read,
// write, search and setattr. Not group or others.
const keyPerm = 0x3f000000 | 0x00010000 | 0x00020000 | 0x00040000 | 0x00080000 | 0x00200000

func systemCache() Cache {
	// A kernel without keyrings (some containers) keeps tokens per process.
	if _, err := unix.KeyctlGetKeyringID(unix.KEY_SPEC_USER_KEYRING, false); err != nil {
		return nil
	}
	k := keyring{}
	if k.works() {
		return k
	}
	// A process whose session keyring doesn't hold the user keyring (a
	// systemd service, cron) can add keys to it but not time, read or
	// remove them. Linking it in makes them this process's own.
	if _, err := unix.KeyctlInt(unix.KEYCTL_LINK, unix.KEY_SPEC_USER_KEYRING, unix.KEY_SPEC_SESSION_KEYRING, 0, 0); err == nil && k.works() {
		return k
	}
	return nil
}

// works tries a throwaway key: added, timed, read back and removed. A
// keyring that can't do all four would keep a token with no expiry.
func (k keyring) works() bool {
	const probe = "afk-mcp:probe"
	id, err := unix.AddKey("user", probe, []byte("x"), unix.KEY_SPEC_USER_KEYRING)
	if err != nil {
		return false
	}
	defer unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0) //nolint:errcheck
	if _, err := unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, id, 60, 0, 0); err != nil {
		return false
	}
	buf := make([]byte, 8)
	n, err := unix.KeyctlBuffer(unix.KEYCTL_READ, id, buf, 0)
	return err == nil && n == 1
}

func (keyring) find(key string) (int, bool) {
	id, err := unix.KeyctlSearch(unix.KEY_SPEC_USER_KEYRING, "user", key, 0)
	return id, err == nil
}

func (k keyring) Get(key string, idle time.Duration) (string, bool) {
	id, ok := k.find(key)
	if !ok {
		return "", false
	}
	buf := make([]byte, 8192)
	n, err := unix.KeyctlBuffer(unix.KEYCTL_READ, id, buf, 0)
	if err == nil && n > len(buf) {
		// A longer token: read it again with room for all of it.
		buf = make([]byte, n)
		n, err = unix.KeyctlBuffer(unix.KEYCTL_READ, id, buf, 0)
	}
	if err != nil || n <= 0 || n > len(buf) {
		return "", false
	}
	_, _ = unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, id, int(idle/time.Second), 0, 0)
	return string(buf[:n]), true
}

func (keyring) Put(key, val string, idle time.Duration) error {
	id, err := unix.AddKey("user", key, []byte(val), unix.KEY_SPEC_USER_KEYRING)
	if err != nil {
		return err
	}
	if _, err := unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, id, int(idle/time.Second), 0, 0); err != nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0)
		return err
	}
	if err := unix.KeyctlSetperm(id, keyPerm); err != nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0)
		return err
	}
	return nil
}

func (k keyring) Forget(key string) {
	if id, ok := k.find(key); ok {
		_, _ = unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0)
	}
}
