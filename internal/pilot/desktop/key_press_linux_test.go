package desktop

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const senderEnv = "AFK_TEST_KEY_SENDER"

// TestKeySender is the process that a key launches. It says that it runs, waits
// to be let go and then only connects to the socket in its private directory.
func TestKeySender(t *testing.T) {
	mode := os.Getenv(senderEnv)
	if mode == "" {
		t.Skip("runs only as a child of the tests below")
	}
	if mode != "now" {
		os.Stdout.WriteString("ready\n")
		os.Stdin.Read(make([]byte, 1))
	}
	switch mode {
	case "exec": // A launcher becomes the command it was asked to run.
		os.Setenv(senderEnv, "now")
		t.Fatal(syscall.Exec("/proc/self/exe", os.Args, os.Environ()))
	case "press", "now":
		if err := PressStop(); err != nil {
			t.Fatal(err)
		}
	default:
		addr, err := stopAddress()
		if err != nil {
			t.Fatal(err)
		}
		c, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			t.Fatal(err)
		}
		if mode == "silent" { // Hold the connection until the test ends.
			io.Copy(io.Discard, os.Stdin)
		}
		c.Close()
	}
	os.Exit(0)
}

type keySender struct {
	t    *testing.T
	cmd  *exec.Cmd
	hold io.WriteCloser
}

// launch returns once the sender runs. It has not connected yet.
func launch(t *testing.T, mode string) keySender {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKeySender$")
	cmd.Env = append(os.Environ(), senderEnv+"="+mode)
	hold, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatal("sender did not start", line, err)
	}
	return keySender{t, cmd, hold}
}

func (s keySender) press() {
	s.t.Helper()
	if _, err := s.hold.Write([]byte{'\n'}); err != nil {
		s.t.Fatal(err)
	}
}

func untilStopped(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

// peersKnown asks the kernel itself, on sockets of its own, whether it can pin
// the process at the other end. Linux before 6.5 cannot, and the guard must then
// refuse every launched test press. Only the error for an unknown option says so.
func peersKnown(t *testing.T) bool {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pair[0])
	defer unix.Close(pair[1])
	fd, err := unix.GetsockoptInt(pair[0], unix.SOL_SOCKET, unix.SO_PEERPIDFD)
	if err == unix.ENOPROTOOPT {
		t.Log("no SO_PEERPIDFD here, so launched test presses must be refused")
		return false
	}
	if err != nil {
		t.Fatal("cannot tell whether peers can be identified:", err)
	}
	unix.Close(fd)
	return true
}

// A press for one session can still be on its way when the next one asks for its
// test press. It must not start that session, whether or not it stays around.
func TestKeyGuardDelayedSender(t *testing.T) {
	refusal := errEarly
	if !peersKnown(t) {
		refusal = errUnproven
	}
	for _, mode := range []string{"press", "exec", "quick", "silent"} {
		t.Run(mode, func(t *testing.T) {
			privateRuntime(t)
			first := begin(t, KeyGuard, untilStopped)
			old := launch(t, mode)
			if err := errors.Join(PressStop(), PressStop()); err != nil {
				t.Fatal(err)
			}
			if err := finish(t, first); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			second := begin(t, KeyGuard, func(context.Context) error {
				t.Error("started by a press for the previous session")
				return nil
			})
			old.press()
			if err := finish(t, second); !errors.Is(err, refusal) && (mode != "quick" || !errors.Is(err, errUnproven)) {
				t.Fatal("delayed press not refused:", err)
			}
			if PressStop() == nil {
				t.Fatal("listener left behind")
			}
		})
	}
}

// Nothing answers a press while the prompt is still going up. A direct call from
// there must return all the same, and the press is refused.
func TestKeyGuardPressInPrompt(t *testing.T) {
	privateRuntime(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := KeyGuard(ctx, func(string) {
		if err := PressStop(); err != nil {
			t.Error(err)
		}
	}, func(context.Context) error {
		t.Error("started by an early press")
		return nil
	})
	if !errors.Is(err, errEarly) {
		t.Fatal(err)
	}
}

// A sender launched after the prompt starts the session. From then on any press
// ends it, including one that would have failed the test. A kernel that cannot
// tell a new sender from an old one starts nothing.
func TestKeyGuardNewSender(t *testing.T) {
	known := peersKnown(t)
	for _, tc := range []struct{ test, stop string }{
		{"press", "press"}, {"exec", "exec"}, {"silent", "quick"}, {"press", "silent"},
	} {
		t.Run(tc.test+"-"+tc.stop, func(t *testing.T) {
			privateRuntime(t)
			old := launch(t, tc.stop)
			started := make(chan struct{})
			done := begin(t, KeyGuard, func(ctx context.Context) error {
				close(started)
				return untilStopped(ctx)
			})
			launch(t, tc.test).press()
			if !known {
				if err := finish(t, done); !errors.Is(err, errUnproven) {
					t.Fatal("unidentified press not refused:", err)
				}
				select {
				case <-started:
					t.Fatal("started by an unidentified press")
				default:
				}
				if PressStop() == nil {
					t.Fatal("listener left behind")
				}
				return
			}
			running(t, started)
			old.press()
			if err := finish(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

// Ending a session takes no proof, so it works on any kernel. A direct call,
// which needs none either, starts it here.
func TestKeyGuardAnyStop(t *testing.T) {
	for _, mode := range []string{"press", "exec", "quick", "silent"} {
		t.Run(mode, func(t *testing.T) {
			privateRuntime(t)
			old := launch(t, mode)
			started := make(chan struct{})
			done := begin(t, KeyGuard, func(ctx context.Context) error {
				close(started)
				return untilStopped(ctx)
			})
			if err := PressStop(); err != nil {
				t.Fatal(err)
			}
			running(t, started)
			old.press()
			if err := finish(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

// keyListener accepts presses without a guard.
func keyListener(t *testing.T) *net.UnixListener {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: privateRuntime(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	l.SetDeadline(time.Now().Add(5 * time.Second))
	return l
}

func accept(t *testing.T, l *net.UnixListener) *net.UnixConn {
	t.Helper()
	c, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestKeyStartedSince(t *testing.T) {
	now := func() time.Duration {
		at, err := bootTime()
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	t.Run("child", func(t *testing.T) {
		l, known := keyListener(t), peersKnown(t)
		before := now()
		s := launch(t, "silent")
		after := now()
		s.press()
		c := accept(t, l)
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(s.cmd.Process.Pid) + "/stat")
		if err != nil {
			t.Fatal(err)
		}
		start, ok := startTime(string(stat))
		// This also fails if the clock or its unit is not the kernel's.
		if !ok || start <= before-clockTick || start > after {
			t.Fatal("start", start, "not between", before, "and", after)
		}
		for armed, want := range map[time.Duration]error{
			0: nil, start: nil, start + 1: errEarly, start + clockTick: errEarly, after + time.Hour: errEarly,
		} {
			if !known {
				want = errUnproven
			}
			if err := startedSince(c, armed); err != want {
				t.Errorf("armed %v after the start: %v", armed-start, err)
			}
		}
	})
	// Even with nothing to be early for, a peer that is gone proves nothing.
	t.Run("gone", func(t *testing.T) {
		l := keyListener(t)
		s := launch(t, "quick")
		s.press()
		if err := s.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if err := startedSince(accept(t, l), 0); err != errUnproven {
			t.Fatal(err)
		}
	})
	// As if a newer process had been given the pid of the one that connected.
	t.Run("reused", func(t *testing.T) {
		keyListener(t)
		var fds [2]int
		gone, live := launch(t, "quick"), launch(t, "quick")
		if start, ok := peerStart(live.cmd.Process.Pid, -1); ok {
			t.Fatal("took a pid alone as proof", start)
		}
		for i, s := range []keySender{gone, live} {
			fd, err := unix.PidfdOpen(s.cmd.Process.Pid, 0)
			if err == unix.ENOSYS {
				t.Log("no pidfd_open here, so there is only the pid, refused above")
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			fds[i] = fd
		}
		gone.press()
		if err := gone.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		if _, ok := peerStart(live.cmd.Process.Pid, fds[1]); !ok {
			t.Fatal("live process not found")
		}
		if start, ok := peerStart(live.cmd.Process.Pid, fds[0]); ok {
			t.Fatal("took the start of another process", start)
		}
	})
	t.Run("closed", func(t *testing.T) {
		l := keyListener(t)
		launch(t, "silent").press()
		c := accept(t, l)
		c.Close()
		if err := startedSince(c, 0); err != errUnproven {
			t.Fatal(err)
		}
	})
	// Not launched by a key, however long this process has been running.
	t.Run("direct", func(t *testing.T) {
		l := keyListener(t)
		c, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := startedSince(accept(t, l), now()+time.Hour); err != nil {
			t.Fatal(err)
		}
	})
}

func TestKeyStartTime(t *testing.T) {
	// Fields 3 to 21, then the start and some of what follows it.
	line := func(name, start string) string {
		return "7 (" + name + ") S" + strings.Repeat(" 5", 18) + " " + start + " 6 6\n"
	}
	for _, tc := range []struct {
		stat string
		want time.Duration
	}{
		{line("afk", "123"), 1230 * time.Millisecond},
		{line("a) R 1 2 (b\n) ", "123"), 1230 * time.Millisecond},
		{line("afk", "0"), -1}, {line("afk", "-4"), -1}, {line("afk", "x"), -1},
		{"7 (afk) S" + strings.Repeat(" 5", 18), -1}, {"7 (afk)", -1}, {"", -1},
	} {
		if got, ok := startTime(tc.stat); ok != (tc.want >= 0) || ok && got != tc.want {
			t.Errorf("%q: %v %v", tc.stat, got, ok)
		}
	}
}

// The sender must outlive the check of its start, but not a session that never
// answers. Neither side sends anything.
func TestPressStopWaits(t *testing.T) {
	l := keyListener(t)
	s := launch(t, "press")
	s.press()
	c := accept(t, l)
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if n, err := c.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("sender did not wait", n, err)
	}
	c.Close()
	if err := s.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	s = launch(t, "press")
	s.press()
	if err := s.cmd.Wait(); err != nil {
		t.Fatal("unanswered press:", err)
	}
	accept(t, l) // It is still queued.
}
