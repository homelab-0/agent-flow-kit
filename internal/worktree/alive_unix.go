//go:build !windows

package worktree

import (
	"errors"
	"os"
	"syscall"
)

// alive says a process with this id is running.
func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
