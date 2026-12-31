package procgroup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const role = "AFK_TEST_PROCGROUP_ROLE"

// TestMain is also the programs that the tests start. Each says its number. A leader
// first starts a sleeper, which has nothing of the leader's open. "ends" then ends.
// An owner runs a leader as AFK does.
func TestMain(m *testing.M) {
	is := os.Getenv(role)
	if is == "" {
		os.Exit(m.Run())
	}
	next := exec.Command(os.Args[0])
	switch is {
	case "owner":
		next.Env, next.Stdout = append(os.Environ(), role+"=leader"), os.Stdout
		_ = Run(context.Background(), next)
	case "leader", "ends":
		next.Env = append(os.Environ(), role+"=sleeper")
		if err := next.Start(); err != nil {
			fmt.Println(0, err)
			os.Exit(1)
		}
		fmt.Println(os.Getpid(), next.Process.Pid)
		if is == "ends" {
			os.Exit(7)
		}
	}
	time.Sleep(time.Minute)
}

// start runs a role and gives a handle of the leader and of the sleeper.
func start(t *testing.T, is string, run func(*exec.Cmd) error) (all []windows.Handle, ended chan error) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env, cmd.Dir = append(os.Environ(), role+"="+is), t.TempDir() // whose removal fails while one of them lives
	r, w := io.Pipe()
	cmd.Stdout, ended = w, make(chan error, 1)
	go func() { ended <- run(cmd); w.Close() }()
	line, err := bufio.NewReader(r).ReadString('\n')
	var pids [2]uint32
	if _, scan := fmt.Sscan(line, &pids[0], &pids[1]); err != nil || scan != nil {
		t.Fatalf("did not start: %q, %v", line, err)
	}
	for _, pid := range pids {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			if is != "ends" { // there it can be over already
				t.Fatal(err)
			}
			continue
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		all = append(all, h)
	}
	return all, ended
}

func gone(t *testing.T, within time.Duration, all []windows.Handle) {
	t.Helper()
	for i, h := range all {
		if got, err := windows.WaitForSingleObject(h, uint32(within.Milliseconds())); got != windows.WAIT_OBJECT_0 {
			t.Errorf("program %d is still there: %v", i, err)
		}
	}
}

func TestCancelEndsAll(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	all, ended := start(t, "leader", func(cmd *exec.Cmd) error { return Run(ctx, cmd) })
	if got, _ := windows.WaitForSingleObject(all[0], 200); got != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("it ended by itself")
	}
	begun := time.Now()
	cancel()
	if err := <-ended; err == nil || time.Since(begun) > time.Second {
		t.Error("cancelled:", err, time.Since(begun))
	}
	gone(t, 0, all)
}

func TestEndTakesTheRestAlong(t *testing.T) {
	all, ended := start(t, "ends", func(cmd *exec.Cmd) error { return Run(t.Context(), cmd) })
	var exit *exec.ExitError
	if err := <-ended; !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Error("its own end got lost:", err)
	}
	gone(t, 0, all)
}

// The owner is AFK in the next two. Here it is in a job already.
func TestJobInsideAJob(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	all, ended := start(t, "owner", func(cmd *exec.Cmd) error { return Run(ctx, cmd) })
	cancel()
	<-ended
	gone(t, 0, all)
}

func TestNothingOutlivesAFK(t *testing.T) {
	var owner *exec.Cmd
	all, ended := start(t, "owner", func(cmd *exec.Cmd) error {
		owner = cmd
		return cmd.Run()
	})
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	gone(t, 5*time.Second, all)
	<-ended
}

func TestCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd := exec.Command(os.Args[0])
	if err := Run(ctx, cmd); err != context.Canceled || cmd.Process != nil {
		t.Error(err, cmd.Process)
	}
}
