//go:build unix

package localrun

import (
	"context"
	"os/exec"
	"runtime"
	"syscall"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

func TestNativeStatusAndStop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native runs are Linux only")
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	rt := Runtime{Name: Native, Path: "/v/bin/vllm"}
	ref := NativeRef(cmd.Process.Pid, localengine.ProcessIdent(cmd.Process.Pid))
	if st := Status(context.Background(), Runner{}, rt, ref); st != "running" {
		t.Fatalf("status %q", st)
	}
	if st := Status(context.Background(), Runner{}, rt, NativeRef(cmd.Process.Pid, "ticks:1")); st != "gone" {
		t.Errorf("another start time read as AFK's process: %q", st)
	}
	gone, err := StopRecord(context.Background(), Runner{}, Record{Runtime: rt, ID: ref})
	if err != nil || gone {
		t.Fatalf("stop: %v %v", gone, err)
	}
	if st := Status(context.Background(), Runner{}, rt, ref); st != "gone" {
		t.Errorf("after stop: %q", st)
	}
}
