//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// shellCommand runs a race's check with cmd /S /C, the command line passed
// as written, since cmd.exe doesn't read Go's quoting of an argument.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	cmd := exec.CommandContext(ctx, shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + command + `"`}
	cmd.Cancel = func() error {
		// While cmd.exe is alive its id is its own: end it and its tree.
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
		return cmd.Process.Kill()
	}
	return cmd
}

// afterCheck does nothing on Windows: once cmd.exe has ended its id may
// belong to another process, so what the check left running is not
// stopped.
func afterCheck(*exec.Cmd) {}
