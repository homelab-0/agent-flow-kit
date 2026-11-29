//go:build unix

package hooks

import (
	"os/exec"
	"syscall"
)

// detach puts the hook in a process group of its own, so the Ctrl-C you
// press in AFK's terminal doesn't reach it. A hook stopped for taking
// too long is stopped with all it started.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// reap stops what the hook started and left running, after the hook
// itself ended. The group's id can't be taken by another process while
// any of its members is alive.
func reap(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
