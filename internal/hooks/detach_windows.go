//go:build windows

package hooks

import (
	"os/exec"
	"syscall"
)

// detach starts the hook in a process group of its own, so a Ctrl+C in
// AFK's console doesn't reach it. Windows stops only the hook itself on
// a timeout, not what it started.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func reap(*exec.Cmd) {}
