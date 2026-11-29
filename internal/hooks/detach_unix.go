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
