package localengine

import (
	"os"
	"os/exec"
	"testing"
)

// PIDRuns sees this process and stops seeing a child once it has exited
// and been waited for. It runs on Windows CI too.
func TestPIDRuns(t *testing.T) {
	if !PIDRuns(os.Getpid()) {
		t.Fatal("PIDRuns(self) = false")
	}
	if PIDRuns(0) || PIDRuns(-1) {
		t.Fatal("PIDRuns of a non-positive pid = true")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if PIDRuns(pid) {
		t.Fatalf("PIDRuns(%d) = true after the child exited", pid)
	}
}
