//go:build !linux

package secrets

import (
	"errors"
	"time"
)

// Only Linux has a kernel keyring; elsewhere a passphrase vault is opened
// in the afk that asks for it (afk serve, when it starts).

func kernelKey(string) []byte { return nil }

func storeKernelKey(string, []byte, time.Duration) error {
	return errors.New("no kernel keyring on this system")
}

func dropKernelKey(string) {}

func kernelKeyTTL(string) time.Duration { return 0 }
