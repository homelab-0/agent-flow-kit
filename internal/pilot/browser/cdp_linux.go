package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// conn speaks NUL-delimited DevTools JSON over inherited pipes. Nothing listens
// for connections, but that does not keep out other processes of the same user,
// which may be able to reopen a pipe through procfs.
type conn struct {
	r, w    *os.File
	mu      sync.Mutex // guards next, pending and last, and is never held during a write
	next    int
	pending map[int]chan message
	last    chan struct{} // closed once every command queued so far is finished
	posts   chan struct{} // holds one entry for each post not yet finished
	done    chan struct{}
	once    sync.Once
	event   func(message)
}

// command is one frame and its place in the order of writes.
type command struct {
	id     int
	data   []byte
	before <-chan struct{} // closed once the command ahead is finished
	after  chan struct{}   // closed once this one is
}

type message struct {
	ID      int             `json:"id"`
	Method  string          `json:"method"`
	Session string          `json:"sessionId"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var errProtocol = errors.New("the browser refused a command")

// maxFrame is the longest frame accepted from the browser, counting its NUL.
const maxFrame = 32 << 20

// newConn takes ownership of both pipe ends. They must come from os.Pipe, and Fd
// must never have been called on them: it makes an end blocking, and then neither
// a deadline nor shut can interrupt a read or write. A frame that is malformed or
// longer than maxFrame closes the conn.
//
// event runs on the reader goroutine and holds up every reply until it returns. It
// may use post and shut, but not call, whose reply it would keep from being read.
func newConn(r, w *os.File, event func(message)) *conn {
	c := &conn{r: r, w: w, pending: map[int]chan message{}, last: make(chan struct{}),
		posts: make(chan struct{}, 256), done: make(chan struct{}), event: event}
	close(c.last)
	go c.read(r)
	return c
}

func (c *conn) read(r *os.File) {
	defer r.Close()
	defer c.shut()
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 64<<10), maxFrame)
	in.Split(splitFrames())
	for in.Scan() {
		select {
		case <-c.done: // frames may remain in the buffer
			return
		default:
		}
		var m message
		if json.Unmarshal(in.Bytes(), &m) != nil {
			return
		}
		if m.ID == 0 {
			c.event(m)
			continue
		}
		c.mu.Lock()
		ch := c.pending[m.ID]
		delete(c.pending, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

// splitFrames returns a split function for one Scanner that cuts its input at each
// NUL. The Scanner passes an unfinished frame again after every read, so this
// remembers how much of it was searched. Starting over each time would make the
// work grow with the square of the frame's length.
func splitFrames() bufio.SplitFunc {
	searched := 0
	return func(data []byte, _ bool) (int, []byte, error) {
		i := bytes.IndexByte(data[searched:], 0)
		if i < 0 {
			searched = len(data)
			return 0, nil, nil
		}
		i += searched
		searched = 0
		return i + 1, data[:i], nil
	}
}

// shut closes both pipes, which ends the reader and any blocked write. It does not
// wait for an event in progress, and one more may start if the reader already had it.
func (c *conn) shut() { c.once.Do(func() { close(c.done); c.w.Close(); c.r.Close() }) }

// queue encodes a command and gives it the next place in line without waiting.
// The caller must pass it to send, or everything behind it waits forever.
func (c *conn) queue(session, method string, params any, reply chan message) (*command, error) {
	if params == nil {
		params = struct{}{}
	}
	c.mu.Lock()
	c.next++
	q := &command{id: c.next, after: make(chan struct{})}
	c.mu.Unlock()
	data, err := json.Marshal(struct {
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
		Session string `json:"sessionId,omitempty"`
	}{q.id, method, params, session})
	if err != nil {
		return nil, err
	}
	q.data = append(data, 0)
	c.mu.Lock()
	q.before, c.last = c.last, q.after
	if reply != nil {
		c.pending[q.id] = reply
	}
	c.mu.Unlock()
	return q, nil
}

// send waits for the command's turn and writes it. A command cancelled before its
// first byte is never sent and leaves the conn usable. Cancelling a blocked write
// partway closes the conn, because anything after a partial frame would be read as
// part of it. A write that finishes anyway has delivered its command.
func (c *conn) send(ctx context.Context, q *command) error {
	select {
	case <-q.before:
	case <-ctx.Done():
		go func() { <-q.before; close(q.after) }()
		return ctx.Err()
	}
	defer close(q.after)
	// shut wakes waiters first. The pipe can still accept a write then.
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	if c.w.SetWriteDeadline(time.Now().Add(2*time.Second)) != nil {
		// Already closed, or a file without deadlines. This does not notice a
		// pipe made blocking by Fd, where setting one succeeds but has no effect.
		c.shut()
		return ErrClosed
	}
	expired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.w.SetWriteDeadline(time.Unix(1, 0))
		close(expired)
	})
	defer func() {
		if !stop() {
			<-expired // or it could cut short the next command
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := c.w.Write(q.data)
	if err == nil {
		return nil
	}
	cancelled := ctx.Err()
	if n > 0 || cancelled == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		c.shut() // before the next command gets its turn
	}
	if cancelled != nil {
		return cancelled
	}
	return ErrClosed
}

// post sends a command and ignores its reply. It is for answering events, so it
// returns before the write, and waits only while 256 others are unfinished. It
// keeps its place ahead of later commands, but shut discards it if still unsent.
func (c *conn) post(session, method string, params any) {
	c.posts <- struct{}{}
	q, err := c.queue(session, method, params, nil)
	if err != nil {
		<-c.posts
		return
	}
	go func() {
		_ = c.send(context.Background(), q)
		<-c.posts
	}()
}

// call sends a command and waits for its reply. Only errProtocol says what became
// of the command. After any other error it may have run, so never repeat an action
// automatically. ctx is the only limit on the wait for a reply.
func (c *conn) call(ctx context.Context, session, method string, params, out any) error {
	reply := make(chan message, 1)
	q, err := c.queue(session, method, params, reply)
	if err != nil {
		return err
	}
	defer func() {
		c.mu.Lock()
		delete(c.pending, q.id)
		c.mu.Unlock()
	}()
	if err := c.send(ctx, q); err != nil {
		return err
	}
	var m message
	select {
	case m = <-reply:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select {
		case m = <-reply: // it arrived before the close
		default:
			return ErrClosed
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.Error != nil {
		return fmt.Errorf("%w (%s)", errProtocol, method)
	}
	if out != nil {
		return json.Unmarshal(m.Result, out)
	}
	return nil
}
