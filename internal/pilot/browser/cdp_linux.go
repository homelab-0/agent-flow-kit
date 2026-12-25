package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// conn speaks NUL-delimited DevTools JSON over inherited pipes. No other
// local process can connect to it.
type conn struct {
	w       *os.File
	mu      sync.Mutex
	next    int
	pending map[int]chan message
	done    chan struct{}
	once    sync.Once
	event   func(message)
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

func newConn(r, w *os.File, event func(message)) *conn {
	c := &conn{w: w, pending: map[int]chan message{}, done: make(chan struct{}), event: event}
	go c.read(r)
	return c
}

func (c *conn) read(r *os.File) {
	defer r.Close()
	defer c.shut()
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 64<<10), 32<<20)
	in.Split(func(data []byte, eof bool) (int, []byte, error) {
		for i, b := range data {
			if b == 0 {
				return i + 1, data[:i], nil
			}
		}
		return 0, nil, nil
	})
	for in.Scan() {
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

func (c *conn) shut() { c.once.Do(func() { close(c.done); c.w.Close() }) }

// send checks ctx immediately before the write. After cancellation nothing
// further is written on behalf of that context.
func (c *conn) send(ctx context.Context, session, method string, params any, reply chan message) (int, error) {
	if params == nil {
		params = struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return 0, ErrClosed
	default:
	}
	c.next++
	data, err := json.Marshal(map[string]any{"id": c.next, "method": method, "params": params, "sessionId": session})
	if session == "" {
		data, err = json.Marshal(map[string]any{"id": c.next, "method": method, "params": params})
	}
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if reply != nil {
		c.pending[c.next] = reply
	}
	_ = c.w.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.w.Write(append(data, 0)); err != nil {
		// A partial frame cannot be recovered. Close before another send can run.
		delete(c.pending, c.next)
		c.shut()
		return 0, ErrClosed
	}
	return c.next, nil
}

// post is for replies to events, from the reader goroutine.
func (c *conn) post(session, method string, params any) {
	_, _ = c.send(context.Background(), session, method, params, nil)
}

func (c *conn) call(ctx context.Context, session, method string, params, out any) error {
	reply := make(chan message, 1)
	id, err := c.send(ctx, session, method, params, reply)
	if err != nil {
		return err
	}
	select {
	case m := <-reply:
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
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
}
