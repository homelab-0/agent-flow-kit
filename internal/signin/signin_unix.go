//go:build !windows

package signin

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// command runs the CLI in its own process group, so cancelling a
// sign-in also stops any helper the CLI started.
func command(ctx context.Context, bin string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func supported() error { return nil }
