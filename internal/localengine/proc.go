package localengine

import (
	"context"
	"encoding/json"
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
// own session, output appended to log) and returns its pid and the
// identity that tells it from a later process with the same pid.
func StartDetached(argv, env []string, log string) (pid int, ident string, err error) {
	pid, err = startDetached(argv, env, log)
	if err != nil {
		return 0, "", err
	}
	return pid, processIdent(pid), nil
}

// ProcessIdent is what tells pid's process from a later one given the
// same pid ("" when it can't be read).
func ProcessIdent(pid int) string { return processIdent(pid) }
