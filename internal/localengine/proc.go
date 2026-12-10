package localengine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func contextTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// startDetached starts argv in the background, in a session of its own so
// it outlives AFK, with its output appended to log. A goroutine waits for
// it, so a long-lived AFK (afk host) leaves no zombie when it exits.
func startDetached(argv, env []string, log string) (int, error) {
	f, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = f, f
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid, nil
}

// StartDetached starts argv in the background as startDetached does (its
// own session, output appended to log, extra as fds 3 on) and returns its
// pid and the identity that tells it from a later process with the same
// pid. The identity is read before the process can be reaped, so its pid
// is still its own; when it can't be read the new group is killed then
// (its pid still pinned) and the start fails.
func StartDetached(argv, env []string, log string, extra ...*os.File) (pid int, ident string, err error) {
	f, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.ExtraFiles = extra
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	pid = cmd.Process.Pid
	ident = newProcessIdent(pid)
	if ident == "" {
		if kerr := killGroup(cmd); kerr != nil {
			go func() { _ = cmd.Wait() }() // reaped whenever it does end
			return 0, "", fmt.Errorf("couldn't read when pid %d started, and stopping it failed: %v; stop it yourself", pid, kerr)
		}
		_ = cmd.Wait()
		return 0, "", fmt.Errorf("couldn't read when pid %d started, so it was stopped (it may have exited at once; see %s)", pid, log)
	}
	go func() { _ = cmd.Wait() }()
	return pid, ident, nil
}

// ProcessIdent is what tells pid's process from a later one given the
// same pid ("" when it can't be read).
func ProcessIdent(pid int) string { return processIdent(pid) }

// ProcessAlive reports whether pid still runs and is the process ident
// named. Without an ident it can't tell, and says no.
func ProcessAlive(pid int, ident string) bool {
	return processAlive(Proc{PID: pid, Ident: ident})
}

// ProcessMayRun reports whether pid may still be the process ident
// names: its start time, read once, is ident's, or can't be read now
// (ps timed out) while some process has the pid. For holds that must not
// be dropped early.
func ProcessMayRun(pid int, ident string) bool {
	if pid <= 0 || ident == "" {
		return false
	}
	if id := processIdent(pid); id != "" {
		return id == ident
	}
	return pidRuns(pid)
}

// PIDRuns reports whether some process has pid now, whoever it is.
func PIDRuns(pid int) bool {
	return pid > 0 && pidRuns(pid)
}
