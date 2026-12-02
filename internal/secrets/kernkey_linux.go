package secrets

import (
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The kernel keyring keeps an unlocked vault's key for this user, in
// memory, for a set time: every afk this user runs can read it until it
// expires, and nothing writes it to disk. A container whose seccomp
// profile blocks keyctl (Docker's default) has none; there, afk serve
// asks for the passphrase when it starts.

// Possessor: everything. Same user: view, read, search.
const keyPerm = 0x3f000000 | 0x000b0000

func kernelKey(id string) []byte {
	k, err := unix.KeyctlSearch(unix.KEY_SPEC_USER_KEYRING, "user", id, 0)
	if err != nil {
		return nil
	}
	buf := make([]byte, 64)
	n, err := unix.KeyctlBuffer(unix.KEYCTL_READ, k, buf, 0)
	if err != nil || n > len(buf) {
		return nil
	}
	return buf[:n]
}

func storeKernelKey(id string, key []byte, ttl time.Duration) error {
	k, err := unix.AddKey("user", id, key, unix.KEY_SPEC_USER_KEYRING)
	if err != nil {
		return err
	}
	// The timeout first: a key that can't expire is taken back.
	if _, err := unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, k, int(ttl.Seconds()), 0, 0); err != nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_UNLINK, k, unix.KEY_SPEC_USER_KEYRING, 0, 0)
		return err
	}
	if _, err := unix.KeyctlInt(unix.KEYCTL_SETPERM, k, keyPerm, 0, 0); err != nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_UNLINK, k, unix.KEY_SPEC_USER_KEYRING, 0, 0)
		return err
	}
	return nil
}

func dropKernelKey(id string) {
	if k, err := unix.KeyctlSearch(unix.KEY_SPEC_USER_KEYRING, "user", id, 0); err == nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_UNLINK, k, unix.KEY_SPEC_USER_KEYRING, 0, 0)
	}
}

// kernelKeyTTL reads the key's expiry from /proc/keys, which lists the
// keys this user may view; 0 when unknown.
func kernelKeyTTL(id string) time.Duration {
	k, err := unix.KeyctlSearch(unix.KEY_SPEC_USER_KEYRING, "user", id, 0)
	if err != nil {
		return 0
	}
	b, err := os.ReadFile("/proc/keys")
	if err != nil {
		return 0
	}
	want := strconv.FormatInt(int64(k), 16)
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || strings.TrimLeft(f[0], "0") != strings.TrimLeft(want, "0") {
			continue
		}
		return parseKeyTimeout(f[3])
	}
	return 0
}

// parseKeyTimeout reads /proc/keys' timeout column: perm, or 59s, 12m,
// 3h, 2d, 1w.
func parseKeyTimeout(s string) time.Duration {
	if len(s) < 2 {
		return 0
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil {
		return 0
	}
	unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[s[len(s)-1]]
	return time.Duration(n) * unit
}
