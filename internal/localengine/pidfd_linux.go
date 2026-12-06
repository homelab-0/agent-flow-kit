//go:build linux

package localengine

import (
	"golang.org/x/sys/unix"
)

// pidfdSignal signals p through a pidfd: the fd pins the process it was
// opened for, so once the identity checks out after opening it, the
// signal can only reach that process. done is false where pidfds aren't
// available (kernels before 5.3), and the caller falls back.
func pidfdSignal(p Proc, kill bool) (done bool, err error) {
	if p.PID <= 0 || p.Ident == "" {
		return true, nil
	}
	fd, err := unix.PidfdOpen(p.PID, 0)
	if err != nil {
		if err == unix.ESRCH {
			return true, nil // already gone
		}
		return false, nil
	}
	defer unix.Close(fd)
	if processIdent(p.PID) != p.Ident {
		return true, nil // the pid is someone else's now
	}
	sig := unix.SIGTERM
	if kill {
		sig = unix.SIGKILL
	}
	if err := unix.PidfdSendSignal(fd, sig, nil, 0); err != nil && err != unix.ESRCH {
		return true, err
	}
	return true, nil
}
