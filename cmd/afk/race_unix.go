//go:build !windows

package main

import (
	"context"
	"os/exec"
	"syscall"
)

// shellCommand runs a race's check with sh -c, in a process group of its
// own, so stopping it stops everything it started.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	return cmd
}

// killTree kills the check's process group.
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil && cmd.Process.Pid > 0 {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
