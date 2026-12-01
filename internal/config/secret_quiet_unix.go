//go:build unix

package config

import (
	"os/exec"
	"syscall"
)

// detach starts a background secret lookup in a session of its own, so it
// has no controlling terminal to open (/dev/tty, a curses pinentry).
func detach(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
