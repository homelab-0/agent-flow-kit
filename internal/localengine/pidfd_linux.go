//go:build linux

package localengine

import (
	"golang.org/x/sys/unix"
)

// pidfdSignal signals p through a pidfd: the fd pins the process it was
// opened for, so once the identity checks out after opening it, the
// signal can only reach that process. done is false only where the
// kernel has no pidfds (before 5.3), and the caller falls back; any
// other failure is returned rather than signalling by pid.
func ownedSignal(p Proc, kill bool) (done bool, err error) {
	if p.PID <= 0 || p.Ident == "" {
		return true, nil
	}
	fd, err := unix.PidfdOpen(p.PID, 0)
	if err != nil {
		switch err {
		case unix.ESRCH:
			return true, nil // already gone
		case unix.ENOSYS:
			return false, nil
		}
		return true, err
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
