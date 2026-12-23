// Package procgroup controls the lifetime of local Linux subprocesses.
package procgroup

import (
	"context"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Run runs an exec.Command in a private Linux process group. Closing
// finish interrupts it to flush output. Cancellation interrupts for at most
// grace (zero kills immediately). Detached processes are outside the group.
func Run(ctx context.Context, cmd *exec.Cmd, finish <-chan struct{}, grace time.Duration) (finished bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// The kernel ties Pdeathsig to the thread that started the child, so
	// keep that thread until the child is gone. This closes the microphone
	// even when AFK itself is killed.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	pid := cmd.Process.Pid
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		// Leave the leader unreaped so its group ID can't be reused
		// before the group is killed below.
		for unix.Waitid(unix.P_PID, pid, nil, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
		}
	}()
	cancel := ctx.Done()
	var force <-chan time.Time
wait:
	for {
		select {
		case <-exited:
			break wait
		case <-cancel:
			if grace <= 0 || finished {
				break wait
			}
			cancel = nil
			_ = unix.Kill(-pid, unix.SIGINT)
			force = time.After(grace)
		case <-force:
			break wait
		case <-finish:
			finish, finished = nil, true
			_ = unix.Kill(-pid, unix.SIGINT)
			force = time.After(cmd.WaitDelay)
		}
	}
	_ = unix.Kill(-pid, unix.SIGKILL)
	<-exited
	err = cmd.Wait()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return finished, err
}
