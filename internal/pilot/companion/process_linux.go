package companion

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	openTimeout = 10 * time.Second
	exitTimeout = 500 * time.Millisecond
)

// run is Run with a choice of panel. What the caller must do is described there.
//
// helper makes the command for the panel, given a private folder and the path
// of the socket in it. run starts that command, and only that very process can
// connect, not a child of it. Both the folder and the process are gone when
// run returns. A child that the panel leaves behind is not looked for.
func run(ctx context.Context, views <-chan View, action func(string), helper func(dir, socket string) (*exec.Cmd, error)) error {
	var view View
	var ok bool
	select {
	case <-ctx.Done():
	case view, ok = <-views:
	}
	if ctx.Err() != nil {
		return nil // select picks at random when both are ready
	}
	if !ok {
		return errors.New("the Pilot companion got no session state")
	}

	sprites, err := frames()
	if err != nil {
		return err
	}
	// The runtime folder is private to the user and short enough for a socket.
	dir, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), "afk-companion-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()

	cmd, err := helper(dir, socket)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	var log tail
	cmd.Stdout, cmd.Stderr = &log, &log
	cmd.WaitDelay = exitTimeout
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl+C is the controller's to handle
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("could not open the Pilot companion: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()

	ctx, cancel := context.WithCancelCause(ctx)
	var conn *net.UnixConn
	var workers sync.WaitGroup
	// wait keeps taking views, since an action may still be sending one.
	wait := func(done <-chan struct{}, limit <-chan time.Time) bool {
		for {
			select {
			case <-done:
				return true
			case <-limit:
				return false
			case _, ok := <-views:
				if !ok {
					views = nil
				}
			}
		}
	}
	defer func() {
		cancel(nil)
		listener.Close()
		if conn != nil {
			conn.Close() // the panel quits when its connection drops
		}
		if !wait(exited, time.After(exitTimeout)) {
			_ = cmd.Process.Kill()
			wait(exited, nil)
		}
		idle := make(chan struct{})
		go func() {
			workers.Wait()
			close(idle)
		}()
		wait(idle, nil)
	}()

	var acting sync.Mutex // one action at a time
	pass := func(word string) {
		acting.Lock()
		defer acting.Unlock()
		if ctx.Err() == nil {
			action(word)
		}
	}
	// lose ends the actions before anything else, and then tells the caller.
	// Ending ctx is not enough, because the caller's own goes on. Only the
	// first loss counts, and none does once the caller has ended ctx.
	lose := func(err error) {
		l := &loss{err}
		cancel(l)
		if context.Cause(ctx) != error(l) {
			return
		}
		workers.Go(func() {
			acting.Lock()
			defer acting.Unlock()
			action("quit")
		})
	}

	accepted := make(chan *net.UnixConn)
	workers.Go(func() { acceptFrom(ctx, listener, cmd.Process.Pid, accepted) })

	var (
		out    = make(chan message)
		send   chan message // out, while there is something new to draw
		shown  = make(chan struct{})
		opened = shown
		asked  question
		slow   = time.NewTimer(openTimeout)
	)
	defer slow.Stop()
	closed := func() error {
		if msg := log.problem(); msg != "" {
			return fmt.Errorf("the Pilot companion closed: %s", msg)
		}
		return fmt.Errorf("the Pilot companion closed (%s)", cmd.ProcessState)
	}
	asked.set(view)
	for {
		select {
		case <-ctx.Done():
			lost, ok := context.Cause(ctx).(*loss)
			if !ok {
				return nil
			}
			// Prefer the reason in its log when the process itself died.
			if wait(exited, time.After(exitTimeout)) {
				return closed()
			}
			return lost.error
		case <-exited:
			lose(errors.New("the Pilot companion closed")) // the next round finds out why
		case <-slow.C:
			// The next round returns this, unless ctx ended first.
			lose(errors.New("the Pilot companion did not appear. It needs a Wayland desktop with layer-shell, such as Hyprland or Sway"))
		case <-opened:
			slow.Stop()
			opened = nil
		case c, ok := <-accepted:
			accepted = nil
			if !ok {
				continue // the exit or timeout explains it
			}
			conn, send = c, out
			workers.Go(func() {
				if err := writeViews(ctx, c, sprites, out); err != nil {
					lose(err)
				}
			})
			workers.Go(func() { lose(readActions(ctx, c, shown, &asked, pass)) })
		case v, ok := <-views:
			if !ok {
				views = nil
				continue
			}
			view = v
			asked.set(view)
			if conn != nil {
				send = out
			}
		case send <- asked.message(view):
			send = nil
		}
	}
}

// loss is why the panel is gone, if the caller did not end ctx first.
type loss struct{ error }

// acceptFrom hands over the first connection made by the panel process itself.
// It closes that one too if ctx ends before it is taken.
func acceptFrom(ctx context.Context, l *net.UnixListener, pid int, accepted chan<- *net.UnixConn) {
	defer close(accepted)
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return
		}
		if peer(c) == pid {
			select {
			case accepted <- c:
			case <-ctx.Done():
				c.Close()
			}
			return
		}
		c.Close()
	}
}

func peer(c *net.UnixConn) int {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	_ = raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			pid = int(cred.Pid)
		}
	})
	return pid
}

// tail keeps the end of the panel's log for an error message.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if n := len(t.buf) - 4096; n > 0 {
		t.buf = append(t.buf[:0], t.buf[n:]...)
	}
	return len(p), nil
}

// problem is the last line that reports an error, if any.
func (t *tail) problem() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(string(t.buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "ERROR") || strings.Contains(lines[i], "FATAL") {
			return plain(lines[i], 300, false)
		}
	}
	return ""
}
