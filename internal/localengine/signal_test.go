package localengine

import (
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// signalOwned stops the process it recorded and leaves a process with
// the same pid but another start time alone.
func TestSignalOwned(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if runtime.GOOS == "windows" {
		cmd = exec.Command("ping", "-n", "60", "127.0.0.1")
	}
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() { _ = cmd.Process.Kill() }()
	pid := cmd.Process.Pid
	ident := processIdent(pid)
	if ident == "" {
		t.Skip("no start time readable here")
	}
	if err := signalOwned(Proc{PID: pid, Ident: ident + "x"}, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("a process that isn't AFK's was signalled")
	case <-time.After(300 * time.Millisecond):
	}
	if err := signalOwned(Proc{PID: pid, Ident: ident}, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("AFK's process wasn't stopped")
	}
}
