//go:build !darwin && !windows

package secrets

import (
	"errors"
	"os"
	"path/filepath"
)

// errNoBus is a machine with no D-Bus session to find a keyring on: an
// SSH login to a server, a container. Without this check the D-Bus
// library tries to start a session bus itself and waits out the timeout.
var errNoBus = errors.New("there is no D-Bus session here, so no keyring to store keys in")

func busReady() error {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return nil
	}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if _, err := os.Stat(filepath.Join(d, "bus")); err == nil {
			return nil
		}
	}
	return errNoBus
}
