//go:build windows

package main

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
)

// shellCommand runs a race's check with cmd /C. The command line is passed
// as written, since cmd.exe doesn't read Go's quoting of an argument.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd /C " + command}
	cmd.Cancel = func() error {
		killTree(cmd)
		return cmd.Process.Kill()
	}
	return cmd
}

// killTree ends the check and everything it started.
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil && cmd.Process.Pid > 0 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
	}
}
