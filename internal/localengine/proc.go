package localengine

import (
	"encoding/json"
	"os"
	"os/exec"
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// startDetached starts argv in the background, in a session of its own so
// it outlives AFK, with its output appended to log.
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
	pid := cmd.Process.Pid
	// Not waited on: it runs on after AFK exits.
	_ = cmd.Process.Release()
	return pid, nil
}
