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

// run opens the panel once the first view arrives and shows the newest view
// until ctx ends, which returns nil. Any other return is an error and means
// the panel, with its Stop button, is gone: the caller must end the session.
//
// helper makes the command for the panel, given a private folder and the path
// of the socket in it. run starts that command, and only that very process can
// connect, not a child of it. Both the folder and the process are gone when
// run returns. A child that the panel leaves behind is not looked for.
//
// Views are always drained and only the newest is drawn, so sending never
// waits for the panel. Closing views keeps the last one on screen.
//
// action gets "shown", "mute", "unmute", "stop", "end" or "quit", one call at a
// time from another goroutine, and never after run returns. While a view asks
// for Approval it can also get "allow ID" or "decline ID", once, and while one
// offers a ConsentID "start ID", once. There is no "start" without an ID. It
// must return promptly, because a later Stop and the end of run wait for it,
// and it must not wait for run. It may cancel ctx and it may send views. A
// press can be stale: check it against the current session.
//
// If the panel is lost after it was started, no other action follows and
// action gets one last "quit", at once or right after the call in progress.
// Cancel ctx then: run still has to wait for the panel's process and log
// before it can return the reason. The panel may have sent a "quit" of its own
// before. There is no last "quit" if ctx ended first, nor if the panel could
// not be started, when run returns the error directly.
//
// Give every question a higher ApprovalID than the one before, even if it is
// the same again. "allow ID" comes only for text that passes FitsApproval and
// was the only text under that ID. Any other question can still be declined,
// also one that reuses an ID, so a "decline ID" may be about the later text.
// No answer counts before the question is on its way to the panel.
//
// "start ID" says that Start, or Retry, was pressed for the State, Scope and
// Microphone that have been the only ones under that ID. It is a request and
// grants nothing: run knows the name of the source, not the source, and the
// terms can change after the press was accepted. So the caller must:
//   - put everything that is agreed to in Scope, also where speech and text go.
//     Route, Detail and Transcript are no part of it
//   - keep with each ID the original terms and what identifies the actual
//     source, and guard them, the state of the session and the open question
//     with one lock
//   - when it acts on "start ID", and not when it puts it in a queue, check
//     under that lock that ctx is live, that ID is the one offered now, that its
//     terms and source are still current, that no session runs or starts and
//     that no question is open. In the same step, before it lets go of the lock,
//     mark the ID as used and the session as starting. If a check fails, drop
//     the press
//   - take the same lock for every change to any of that. A change that comes
//     after a start was accepted must end that start
//   - open only that very source. If another one is there by then, end the
//     start and offer the new one
//   - only look for a microphone if ID was offered without one. Finding one is
//     no consent, whatever its name: offer it, and wait for that ID
//   - offer every start under a new ID, higher than all before, also those of an
//     earlier run, whose presses may still be in a queue. That is needed after
//     any change of State, Scope, Microphone or the actual source, even if its
//     name is the same or the old one comes back, after a question or a session,
//     and after each "start ID", whether it worked, failed or was dropped.
//     Until then the button stays off. Never raise it just to redraw, as with
//     each level: the panel then waits again until the terms can be read
//   - leave Active and Working false and ask nothing in a view that offers one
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
