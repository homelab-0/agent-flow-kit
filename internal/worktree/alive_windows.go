//go:build windows

package worktree

import "os"

// alive says a process with this id is running: on Windows, opening it
// fails once it has exited.
func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	p.Release()
	return true
}
