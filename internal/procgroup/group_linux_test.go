package procgroup_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

const (
	childMark  = "AFK_TEST_PROCGROUP_CHILD"
	patience   = 10 * time.Second       // only a failing test waits this long
	quiet      = 100 * time.Millisecond // a running child answers far sooner
	cldStopped = 5                      // CLD_STOPPED in <asm-generic/siginfo.h>
)

// TestMain is also the child. It answers each byte with its process, its group
// and a count kept only in memory, and ends when its input does. After "!" it
// ignores interrupts.
func TestMain(m *testing.M) {
	if os.Getenv(childMark) == "" {
		os.Exit(m.Run())
	}
	in := bufio.NewReader(os.Stdin)
	for n := 0; ; n++ {
		fmt.Println(os.Getpid(), unix.Getpgrp(), n)
		b, err := in.ReadByte()
		if err != nil {
			os.Exit(0)
		}
		if b == '!' {
			signal.Ignore(os.Interrupt)
		}
	}
}

type child struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *os.File
	lines  *bufio.Reader
	hold   *turn.Hold
	cancel context.CancelFunc
	pid    int

	done     chan struct{} // closed once the two results below are set
	finished bool
	err      error
}

// start runs this test program under RunPausable, with the hold that the
// session uses, and returns when the child has answered for the first time.
func start(t *testing.T, grace time.Duration) *child {
	t.Helper()
	c := &child{cmd: exec.Command(os.Args[0]), done: make(chan struct{})}
	c.cmd.Env = []string{childMark + "=1"}
	var err error
	if c.in, err = c.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.out = out.(*os.File)
	c.lines = bufio.NewReader(out)
	ctx, cancel := context.WithCancel(t.Context())
	ctx, c.hold = turn.New(ctx)
	c.cancel = cancel
	go func() {
		defer close(c.done)
		c.finished, c.err = procgroup.RunPausable(ctx, c.cmd, nil, grace, func() (bool, <-chan struct{}) { return turn.State(ctx) })
	}()
	t.Cleanup(func() { cancel(); c.wait(t) })

	line, err := c.answer(patience)
	var group, n int
	if _, scanErr := fmt.Sscan(line, &c.pid, &group, &n); err != nil || scanErr != nil {
		t.Fatalf("child did not start: %q, %v", line, err)
	}
	if group != c.pid || n != 0 {
		t.Fatalf("child %d is in group %d and starts at %d", c.pid, group, n)
	}
	return c
}

func (c *child) answer(within time.Duration) (string, error) {
	if err := c.out.SetReadDeadline(time.Now().Add(within)); err != nil {
		return "", err
	}
	return c.lines.ReadString('\n')
}

// pause sets the hold, waits until the kernel reports every thread of the child
// stopped, and checks that a question then stays unanswered. The report is
// only looked at, so RunPausable still sees and reaps its own child.
func (c *child) pause(t *testing.T) {
	t.Helper()
	c.hold.Set(true)
	stopped := make(chan bool, 1)
	go func() {
		var info unix.Siginfo
		for unix.Waitid(unix.P_PID, c.pid, &info, unix.WSTOPPED|unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
		}
		stopped <- info.Code == cldStopped
	}()
	select {
	case ok := <-stopped:
		if !ok {
			t.Fatal("child ended instead of stopping")
		}
	case <-time.After(patience):
		t.Error("child never stopped")
	}
	if _, err := c.in.Write([]byte("?")); err != nil {
		t.Fatal(err)
	}
	if line, err := c.answer(quiet); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("held child went on: %q, %v", line, err)
	}
}

func (c *child) wait(t *testing.T) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(patience):
		t.Fatal("RunPausable did not return")
	}
}

// reaped looks for the child without signalling it. ECHILD means that this
// process has no such child any more, not even a zombie.
func (c *child) reaped(t *testing.T) {
	t.Helper()
	if c.cmd.ProcessState == nil || c.cmd.Process.Pid != c.pid {
		t.Error("RunPausable did not wait for the child that answered")
	}
	if err := unix.Waitid(unix.P_PID, c.pid, nil, unix.WEXITED|unix.WSTOPPED|unix.WNOHANG|unix.WNOWAIT, nil); err != unix.ECHILD {
		t.Error("child is still there:", err)
	}
}

func TestHeldChildStopsAndResumes(t *testing.T) {
	c := start(t, 0)
	for n := 1; n <= 2; n++ {
		c.pause(t)
		c.hold.Set(false)
		// The question from the hold is answered by the same process, which
		// still has its count.
		want := fmt.Sprintln(c.pid, c.pid, n)
		if line, err := c.answer(patience); line != want {
			t.Fatalf("after release got %q, %v, want %q", line, err, want)
		}
	}
	c.in.Close()
	c.wait(t)
	if c.finished || c.err != nil {
		t.Error("normal end:", c.finished, c.err)
	}
	c.reaped(t)
}

func TestCancelEndsHeldChild(t *testing.T) {
	// Readback has no grace. With one, the interrupt cannot reach a stopped
	// child, so it must still be killed when the grace is over.
	for _, grace := range []time.Duration{0, 50 * time.Millisecond} {
		t.Run(grace.String(), func(t *testing.T) {
			c := start(t, grace)
			c.pause(t)
			c.cancel()
			c.wait(t)
			var exit *exec.ExitError
			if c.finished || !errors.As(c.err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != unix.SIGKILL {
				t.Error("cancelled while held:", c.finished, c.err)
			}
			c.reaped(t)
		})
	}
}

func TestCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{childMark + "=1"}
	if finished, err := procgroup.RunPausable(ctx, cmd, nil, 0, nil); finished || err != context.Canceled || cmd.Process != nil {
		t.Error(finished, err, cmd.Process)
	}
}

// join starts a second member of the group that c leads. It is a child of this
// process, not of the leader, so its state and the signal that ended it can be
// read here. Nor does the group become orphaned when only its leader dies. The
// kernel would then hang up a stopped member and hide that nobody killed it.
func (c *child) join(t *testing.T) *child {
	t.Helper()
	m := &child{cmd: exec.Command(os.Args[0]), hold: c.hold}
	m.cmd.Env = []string{childMark + "=1"}
	m.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: c.pid, Pdeathsig: syscall.SIGKILL}
	var err error
	if m.in, err = m.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := m.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	m.out = out.(*os.File)
	m.lines = bufio.NewReader(out)
	// Pdeathsig follows the thread. See RunPausable.
	runtime.LockOSThread()
	if err := m.cmd.Start(); err != nil {
		runtime.UnlockOSThread()
		t.Fatal(err)
	}
	// This also ends a member that is stopped or that RunPausable missed. After
	// endedBy both calls do nothing.
	t.Cleanup(func() {
		defer runtime.UnlockOSThread()
		_ = m.cmd.Process.Kill()
		_ = m.cmd.Wait()
		if m.cmd.ProcessState == nil {
			t.Error("member was not reaped")
		}
	})

	line, err := m.answer(patience)
	var group, n int
	if _, scanErr := fmt.Sscan(line, &m.pid, &group, &n); err != nil || scanErr != nil {
		t.Fatalf("member did not start: %q, %v", line, err)
	}
	if m.pid != m.cmd.Process.Pid || m.pid == c.pid || group != c.pid || group == unix.Getpgrp() || n != 0 {
		t.Fatalf("member %d is in group %d and starts at %d, leader is %d", m.pid, group, n, c.pid)
	}
	return m
}

// endedBy checks that the member is gone and that sig ended it. Only the member
// holds the other end of its output, and only the Wait below closes this end.
// The Wait in RunPausable closes the leader's. So io.EOF means that the member
// is gone, and os.ErrClosed is a failure.
func (c *child) endedBy(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if line, err := c.answer(patience); line != "" || err != io.EOF {
		t.Fatalf("member is still there: %q, %v", line, err)
	}
	var exit *exec.ExitError
	if err := c.cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != sig {
		t.Errorf("member ended with %v, want %v", err, sig)
	}
}

func TestHoldAndCancelReachWholeGroup(t *testing.T) {
	leader := start(t, 0)
	member := leader.join(t)
	member.pause(t)
	leader.pause(t)
	leader.hold.Set(false)
	for _, c := range []*child{member, leader} {
		want := fmt.Sprintln(c.pid, leader.pid, 1)
		if line, err := c.answer(patience); line != want {
			t.Fatalf("after release got %q, %v, want %q", line, err, want)
		}
	}
	member.pause(t)
	leader.pause(t)
	leader.cancel()
	leader.wait(t)
	member.endedBy(t, unix.SIGKILL)
	leader.reaped(t)
}

func TestCancelInterruptsWholeGroup(t *testing.T) {
	// The leader ignores the interrupt, so the group is not killed before the
	// member has had it. The grace is shorter than any wait for its end.
	leader := start(t, patience/2)
	member := leader.join(t)
	if _, err := leader.in.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintln(leader.pid, leader.pid, 1)
	if line, err := leader.answer(patience); line != want {
		t.Fatalf("got %q, %v, want %q", line, err, want)
	}
	leader.cancel()
	member.endedBy(t, unix.SIGINT)
	leader.in.Close()
	leader.wait(t)
	if leader.finished || leader.err != context.Canceled {
		t.Error("leader did not outlast the interrupt:", leader.finished, leader.err)
	}
	leader.reaped(t)
}
