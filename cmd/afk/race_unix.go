//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

func pagerClosed(err error) bool { return errors.Is(err, syscall.EPIPE) }

// shellCommand runs a race's check with sh -c in a session of its own:
// stopping it stops everything it started, and with no terminal a
// prompt in it fails at once instead of waiting for the timeout.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		killGroup(cmd)
		return nil
	}
	return cmd
}

// afterCheck stops what the check left running. The group's id can't be
// handed out again while anything in it is alive.
func afterCheck(cmd *exec.Cmd) { killGroup(cmd) }

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil && cmd.Process.Pid > 0 {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
