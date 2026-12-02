//go:build !darwin && !windows

package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// errNoBus is a machine with no D-Bus session to find a keyring on: an
// SSH login to a server, a container. Without this check the D-Bus
// library tries to start a session bus itself and waits out the timeout.
var errNoBus = errors.New("there is no D-Bus session here, so no keyring to store keys in; AFK's encrypted vault works without one (afk secret vault init)")

// wait is how long one keychain call may take. With no screen, a locked
// keyring's password prompt can't be shown (an SSH login to a desktop
// machine), so AFK gives up sooner instead of waiting a minute.
func wait() time.Duration {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return 10 * time.Second
	}
	return Timeout
}

func busReady() error {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return nil
	}
	// Where the D-Bus library looks for a running session bus.
	for _, d := range []string{os.Getenv("XDG_RUNTIME_DIR"), fmt.Sprintf("/run/user/%d", os.Getuid())} {
		if d == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, "bus")); err == nil {
			return nil
		}
	}
	return errNoBus
}
