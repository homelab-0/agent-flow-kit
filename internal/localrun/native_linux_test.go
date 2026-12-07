//go:build linux

package localrun

import (
	"context"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"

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

func TestNativeWorkersOutliveLeader(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("read from /proc")
	}
	// The leader waits for its stdin to close, so its identity is read
	// while it still runs.
	cmd := exec.Command("sh", "-c", "sleep 60 & read x; exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ref := NativeRef(cmd.Process.Pid, localengine.ProcessIdent(cmd.Process.Pid))
	time.Sleep(100 * time.Millisecond) // the worker is started
	_ = in.Close()
	_ = cmd.Wait()
	rt := Runtime{Name: Native}
	if st := Status(context.Background(), Runner{}, rt, ref); st != "exited" {
		t.Fatalf("leader gone, worker left: %q", st)
	}
	if _, err := StopRecord(context.Background(), Runner{}, Record{Runtime: rt, ID: ref}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20 && len(nativeLeft(ref)) > 0; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if st := Status(context.Background(), Runner{}, rt, ref); st != "gone" {
		t.Errorf("after stop: %q", st)
	}
}

// A leader killed but not yet reaped is a zombie that still holds its pid;
// the workers it left count as left all the same.
func TestNativeWorkersOutliveZombieLeader(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 60 & read x; exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ref := NativeRef(cmd.Process.Pid, localengine.ProcessIdent(cmd.Process.Pid))
	time.Sleep(100 * time.Millisecond)
	_ = in.Close()
	for i := 0; i < 40 && procState(cmd.Process.Pid) != "Z"; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	defer func() { _ = cmd.Wait() }()
	rt := Runtime{Name: Native}
	if st := Status(context.Background(), Runner{}, rt, ref); st != "exited" {
		t.Fatalf("zombie leader, worker left: %q", st)
	}
	if _, err := StopRecord(context.Background(), Runner{}, Record{Runtime: rt, ID: ref}); err != nil {
		t.Fatal(err)
	}
	if left := nativeLeft(ref); len(left) > 0 {
		t.Errorf("left after stop: %v", left)
	}
}
