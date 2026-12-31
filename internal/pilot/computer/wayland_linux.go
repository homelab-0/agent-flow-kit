package computer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type handler = func(opcode uint16, a *args)

// conn is one Wayland connection. Only the holder of Computer.lock uses it.
type conn struct {
	sock     *net.UnixConn
	in       []byte
	fds      []int // files received with events, oldest first
	handlers map[uint32]handler
	free     []uint32
	last     uint32
	dead     error // set once; every later wait returns it
}

func dial() (*conn, error) {
	name, dir := os.Getenv("WAYLAND_DISPLAY"), os.Getenv("XDG_RUNTIME_DIR")
	if name == "" {
		return nil, errors.New("computer: no Wayland desktop (WAYLAND_DISPLAY is not set)")
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(dir, name)
	}
	sock, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("computer: cannot reach the compositor: %w", err)
	}
	c := &conn{sock: sock, handlers: map[uint32]handler{}, last: 1}
	c.handlers[1] = func(opcode uint16, a *args) {
		switch opcode {
		case 0:
			object, code, text := a.u32(), a.u32(), a.str()
			c.dead = fmt.Errorf("computer: compositor refused a request (object %d, code %d): %s", object, code, text)
		case 1:
			id := a.u32()
			delete(c.handlers, id)
			c.free = append(c.free, id)
		}
	}
	return c, nil
}

func (c *conn) id(h handler) uint32 {
	var id uint32
	if n := len(c.free); n > 0 {
		id, c.free = c.free[n-1], c.free[:n-1]
	} else {
		c.last++
		id = c.last
	}
	c.handlers[id] = h
	return id
}

func (c *conn) send(object uint32, opcode uint16, values ...any) {
	c.write(request(object, opcode, values...), nil)
}

func (c *conn) sendFile(file *os.File, object uint32, opcode uint16, values ...any) {
	c.write(request(object, opcode, values...), syscall.UnixRights(int(file.Fd())))
}

// write sends whole requests, and any files with them, in one write.
func (c *conn) write(msg, oob []byte) {
	if c.dead != nil {
		return
	}
	_ = c.sock.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if n, _, err := c.sock.WriteMsgUnix(msg, oob, nil); err != nil || n != len(msg) {
		c.dead = fmt.Errorf("computer: lost the compositor while writing: %v", err)
	}
}

// wait handles events until done reports true, the context ends or the
// connection fails. A partial message stays buffered for the next call.
func (c *conn) wait(ctx context.Context, done func() bool) error {
	_ = c.sock.SetReadDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { _ = c.sock.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()
	buf, oob := make([]byte, 4096), make([]byte, 256)
	for c.dead == nil {
		if done() {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n, on, _, _, err := c.sock.ReadMsgUnix(buf, oob)
		if ctrl, e := syscall.ParseSocketControlMessage(oob[:max(on, 0)]); e == nil {
			for _, m := range ctrl {
				fds, _ := syscall.ParseUnixRights(&m)
				c.fds = append(c.fds, fds...)
			}
		}
		c.in = append(c.in, buf[:max(n, 0)]...)
		c.handle()
		// A deadline left by an earlier context is cleared; a current one is
		// seen at the top of the loop.
		if errors.Is(err, os.ErrDeadlineExceeded) {
			_ = c.sock.SetReadDeadline(time.Time{})
			continue
		}
		if c.dead == nil && (err != nil || n == 0) {
			c.dead = fmt.Errorf("computer: lost the compositor: %v", err)
		}
	}
	return c.dead
}

// handle runs the handlers of every whole message received so far.
func (c *conn) handle() {
	for c.dead == nil {
		object, opcode, body, rest, ok, bad := message(c.in)
		if bad != nil {
			c.dead = bad
		}
		if !ok {
			return
		}
		c.in = rest
		if h := c.handlers[object]; h != nil {
			a := &args{b: body}
			if h(opcode, a); a.bad {
				c.dead = errMalformed
			}
		}
	}
}

// sync returns once the compositor has handled everything sent so far.
func (c *conn) sync(ctx context.Context) error {
	done := false
	c.send(1, 0, c.id(func(uint16, *args) { done = true }))
	return c.wait(ctx, func() bool { return done })
}

func (c *conn) close() {
	for _, fd := range c.fds {
		_ = syscall.Close(fd)
	}
	c.fds = nil
	_ = c.sock.Close()
}

// memory is an unnamed file in the runtime folder, which is held in memory.
func memory(size int64) (*os.File, error) {
	f, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "afk-shm-*")
	if err != nil {
		return nil, fmt.Errorf("computer: shared memory: %w", err)
	}
	if err = errors.Join(os.Remove(f.Name()), f.Truncate(size)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("computer: shared memory: %w", err)
	}
	return f, nil
}
