//go:build linux

package localrun

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

func TestLocksHold(t *testing.T) {
	text := "1: FLOCK  ADVISORY  READ  1234 fd:01:5678 0 EOF\n" +
		"1: -> FLOCK  ADVISORY  READ 99 fd:01:777 0 EOF\n" +
		"2: POSIX  ADVISORY  READ 55 fd:01:4242 0 EOF\n" +
		"3: FLOCK  ADVISORY  WRITE 56 fd:01:9000 0 EOF\n"
	for _, c := range []struct {
		maj, min, ino uint64
		want          bool
	}{
		{0xfd, 1, 5678, true},
		{0xfd, 2, 5678, false}, // same inode, another filesystem
		{0xfd, 1, 777, false},  // a blocked waiter
		{0xfd, 1, 4242, false}, // not a FLOCK
		{0xfd, 1, 9000, false}, // rm's exclusive lock, not a server
	} {
		if locksHold(text, c.maj, c.min, c.ino) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

// VenvInUse sees a server's shared hold, and asking takes no lock.
func TestVenvInUse(t *testing.T) {
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "vllm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if VenvInUse(data, "1.0") {
		t.Error("in use with no file")
	}
	f, err := HoldVenv(data, "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !VenvInUse(data, "1.0") {
		t.Error("a held venv isn't in use")
	}
	g, err := HoldVenv(data, "1.0") // a second server still gets its hold
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	f.Close()
	if VenvInUse(data, "1.0") {
		t.Error("in use after release")
	}
}
