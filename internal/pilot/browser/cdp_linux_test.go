package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// limit only bounds a failure. No test waits for it to pass.
const limit = 10 * time.Second

// peer is the other end of a conn's two pipes. No browser is involved.
type peer struct {
	in  *bufio.Reader // what the conn wrote
	out *os.File      // what the conn reads
}

// frame is a command as the peer sees it.
type frame struct {
	ID      int             `json:"id"`
	Method  string          `json:"method"`
	Session *string         `json:"sessionId"`
	Params  json.RawMessage `json:"params"`
}

type pipes struct{ r, w, in, out *os.File }

func openPipes(t *testing.T) pipes {
	t.Helper()
	r, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{in, out} {
		if err := f.SetDeadline(time.Now().Add(limit)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, f := range []*os.File{r, w, in, out} {
			f.Close()
		}
	})
	return pipes{r, w, in, out}
}

func connect(t *testing.T, event func(message)) (*conn, *peer) {
	t.Helper()
	p := openPipes(t)
	c := newConn(p.r, p.w, event)
	t.Cleanup(func() {
		// An empty frame ends the reader. Closing its pipe is the last thing it
		// does, and only that fails this write, which is larger than the pipe.
		_, err := p.out.Write(make([]byte, 1<<20))
		if !errors.Is(err, syscall.EPIPE) && !errors.Is(err, os.ErrClosed) {
			t.Errorf("the reader is still running: %v", err)
		}
	})
	return c, &peer{bufio.NewReader(p.in), p.out}
}

func noEvents(t *testing.T) func(message) {
	return func(m message) { t.Errorf("unexpected event %q", m.Method) }
}

func (p *peer) next(t *testing.T) frame {
	t.Helper()
	data, err := p.in.ReadBytes(0)
	if err != nil {
		t.Fatalf("no command: %v", err)
	}
	var f frame
	if err := json.Unmarshal(data[:len(data)-1], &f); err != nil {
		t.Fatalf("command %q: %v", data, err)
	}
	return f
}

func (p *peer) send(t *testing.T, format string, args ...any) {
	t.Helper()
	if _, err := fmt.Fprintf(p.out, format+"\x00", args...); err != nil {
		t.Fatal(err)
	}
}

// ended checks that the conn closed its end without writing anything more.
func (p *peer) ended(t *testing.T) {
	t.Helper()
	if rest, err := io.ReadAll(p.in); err != nil || len(rest) != 0 {
		t.Errorf("after closing: %d more bytes, %v", len(rest), err)
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(limit):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func start(ctx context.Context, c *conn, method string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.call(ctx, "", method, nil, nil) }()
	return done
}

func TestRepliesReachTheirCallers(t *testing.T) {
	events := make(chan message, 8)
	c, p := connect(t, func(m message) { events <- m })
	type answer struct {
		want, got int
		err       error
	}
	answers := make(chan answer, 8)
	for n := range 8 {
		go func() {
			var out struct{ N int }
			err := c.call(t.Context(), "", "Test.echo", map[string]int{"n": n}, &out)
			answers <- answer{n, out.N, err}
		}()
	}
	var frames []frame
	for range 8 {
		frames = append(frames, p.next(t))
	}
	for i := len(frames) - 1; i >= 0; i-- {
		p.send(t, `{"method":"Test.event","sessionId":"tab","params":{"i":%d}}`, i)
		p.send(t, `{"id":%d,"result":%s}`, frames[i].ID, frames[i].Params)
		for range 2 { // already answered
			p.send(t, `{"id":%d,"result":{"n":-1}}`, frames[i].ID)
		}
	}
	for range 8 {
		if a := receive(t, answers); a.err != nil || a.got != a.want {
			t.Errorf("caller %d got %d, %v", a.want, a.got, a.err)
		}
	}
	for i := 7; i >= 0; i-- {
		m := receive(t, events)
		if m.Method != "Test.event" || m.Session != "tab" || string(m.Params) != fmt.Sprintf(`{"i":%d}`, i) {
			t.Errorf("event %d: %s %s %s", i, m.Method, m.Session, m.Params)
		}
	}
}

func TestSessionAndParams(t *testing.T) {
	c, p := connect(t, noEvents(t))
	c.post("", "Test.root", nil)
	c.post("tab", "Test.tab", map[string]string{"text": "a\x00b"})
	if f := p.next(t); f.Method != "Test.root" || f.Session != nil || string(f.Params) != "{}" {
		t.Errorf("root command: %+v", f)
	}
	if f := p.next(t); f.Method != "Test.tab" || f.Session == nil || *f.Session != "tab" || string(f.Params) != `{"text":"a\u0000b"}` {
		t.Errorf("tab command: %+v", f)
	}
}

func TestEventCanPostWhileACallWaits(t *testing.T) {
	ready := make(chan *conn, 1)
	c, p := connect(t, func(m message) { (<-ready).post(m.Session, "Test.answer", nil) })
	ready <- c
	done := start(t.Context(), c, "Test.wait")
	id := p.next(t).ID
	p.send(t, `{"method":"Test.ask","sessionId":"tab"}`)
	if f := p.next(t); f.Method != "Test.answer" || f.Session == nil || *f.Session != "tab" || f.ID == id {
		t.Errorf("answer: %+v", f)
	}
	p.send(t, `{"id":%d}`, id)
	if err := receive(t, done); err != nil {
		t.Error(err)
	}
}

func TestLargeReply(t *testing.T) {
	c, p := connect(t, noEvents(t))
	var out string
	done := make(chan error, 1)
	go func() { done <- c.call(t.Context(), "", "Test.large", nil, &out) }()
	want := strings.Repeat("large ", 1<<18)
	p.send(t, `{"id":%d,"result":%q}`, p.next(t).ID, want)
	if err := receive(t, done); err != nil || out != want {
		t.Errorf("%d of %d bytes, %v", len(out), len(want), err)
	}
}

func TestRefusedCommand(t *testing.T) {
	c, p := connect(t, noEvents(t))
	done := start(t.Context(), c, "Test.refuse")
	p.send(t, `{"id":%d,"error":{"message":"page text"}}`, p.next(t).ID)
	err := receive(t, done)
	if !errors.Is(err, errProtocol) || !strings.Contains(err.Error(), "Test.refuse") || strings.Contains(err.Error(), "page text") {
		t.Errorf("got %v", err)
	}
}

type marshalFunc func() ([]byte, error)

func (f marshalFunc) MarshalJSON() ([]byte, error) { return f() }

func TestNothingIsSentAfterCancellation(t *testing.T) {
	c, p := connect(t, noEvents(t))
	ctx, cancel := context.WithCancel(t.Context())
	// Cancelled after the call started, just before its write.
	late := marshalFunc(func() ([]byte, error) { cancel(); return []byte("{}"), nil })
	for _, params := range []any{late, nil} {
		if err := c.call(ctx, "", "Test.cancelled", params, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	}
	broken := errors.New("broken")
	if err := c.call(t.Context(), "", "Test.broken", marshalFunc(func() ([]byte, error) { return nil, broken }), nil); !errors.Is(err, broken) {
		t.Errorf("got %v", err)
	}
	c.post("", "Test.next", nil)
	if f := p.next(t); f.Method != "Test.next" {
		t.Errorf("sent %s", f.Method)
	}
}

func TestLateReplyIsDropped(t *testing.T) {
	c, p := connect(t, noEvents(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := start(ctx, c, "Test.slow")
	old := p.next(t).ID
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	c.mu.Lock()
	if len(c.pending) != 0 {
		t.Errorf("%d calls still pending", len(c.pending))
	}
	c.mu.Unlock()
	done = start(t.Context(), c, "Test.next")
	id := p.next(t).ID
	p.send(t, `{"id":%d,"error":{"message":"late"}}`, old)
	p.send(t, `{"id":%d}`, id)
	if err := receive(t, done); err != nil {
		t.Errorf("the next call got %v", err)
	}
}

// cancelledByReply is cancelled once its command is sent, but never signals it,
// so the reply is always what ends the wait.
type cancelledByReply struct {
	context.Context
	sent bool
}

func (*cancelledByReply) Done() <-chan struct{} { return nil }

func (c *cancelledByReply) Err() error {
	if c.sent {
		return context.Canceled
	}
	c.sent = true
	return nil
}

func TestCancellationWinsOverAReply(t *testing.T) {
	c, p := connect(t, noEvents(t))
	done := start(&cancelledByReply{Context: t.Context()}, c, "Test.race")
	p.send(t, `{"id":%d}`, p.next(t).ID)
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

// shut wakes callers before it closes the pipe. A waiting post can get its
// turn in between, and a caller that woke up can already make another call.
func TestClosingBeforeThePipeCloses(t *testing.T) {
	p := openPipes(t)
	first := make(chan struct{})
	c := &conn{w: p.w, last: first, done: make(chan struct{}),
		posts: make(chan struct{}, 1), pending: map[int]chan message{}}
	c.post("", "Test.waiting", nil)
	eventually(t, func() bool { return running("browser.(*conn).send(", "[select") })
	close(c.done)
	close(first)
	allSlotsFree(t, c)
	checked := turn.WithCheck(t.Context(), func() error { t.Error("asked after closing"); return nil })
	if err := receive(t, start(checked, c, "Test.after")); !errors.Is(err, ErrClosed) {
		t.Errorf("later call: %v", err)
	}
	p.w.Close()
	if rest, err := io.ReadAll(p.in); err != nil || len(rest) != 0 {
		t.Errorf("sent %q after closing: %v", rest, err)
	}
}

func TestClosingEndsEveryCall(t *testing.T) {
	for name, closing := range map[string]func(*conn, *peer){
		"peer": func(_ *conn, p *peer) { p.out.Close() },
		"own":  func(c *conn, _ *peer) { c.shut(); c.shut() },
	} {
		t.Run(name, func(t *testing.T) {
			c, p := connect(t, noEvents(t))
			var calls []<-chan error
			for range 3 {
				calls = append(calls, start(t.Context(), c, "Test.wait"))
				p.next(t)
			}
			closing(c, p)
			for _, done := range calls {
				if err := receive(t, done); !errors.Is(err, ErrClosed) {
					t.Errorf("waiting call: %v", err)
				}
			}
			if err := c.call(t.Context(), "", "Test.after", nil, nil); !errors.Is(err, ErrClosed) {
				t.Errorf("later call: %v", err)
			}
			c.post("", "Test.after", nil)
			p.ended(t)
		})
	}
}

// The reader stops at the first input it cannot trust and releases both pipes.
func TestReaderStops(t *testing.T) {
	const first, second = `{"method":"first"}` + "\x00", `{"method":"second"}` + "\x00"
	for name, input := range map[string]string{
		"end of input": first,
		"cut short":    first + strings.TrimSuffix(second, "\x00"),
		"not JSON":     first + "{\x00" + second,
		"empty frame":  first + "\x00" + second,
		"wrong type":   first + `{"id":"1"}` + "\x00" + second,
	} {
		t.Run(name, func(t *testing.T) {
			p := openPipes(t)
			if _, err := p.out.WriteString(input); err != nil {
				t.Fatal(err)
			}
			p.out.Close()
			var events []string
			c := &conn{w: p.w, pending: map[int]chan message{}, done: make(chan struct{}),
				event: func(m message) { events = append(events, m.Method) }}
			c.read(p.r)
			if len(events) != 1 || events[0] != "first" {
				t.Errorf("events %q", events)
			}
			receive(t, c.done)
			if _, err := p.r.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
				t.Errorf("input is still open: %v", err)
			}
			(&peer{in: bufio.NewReader(p.in)}).ended(t)
		})
	}
}

func TestPeerClosingReleasesABlockedWrite(t *testing.T) {
	c, p := connect(t, noEvents(t))
	done := make(chan error, 1)
	go func() { done <- c.call(t.Context(), "", "Test.large", strings.Repeat("a", 1<<20), nil) }()
	if _, err := p.in.ReadByte(); err != nil {
		t.Fatal(err)
	}
	// The write has begun and cannot finish. Lift its own time limit.
	if err := c.w.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	p.out.Close()
	if err := receive(t, done); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
}

// A peer that stops reading leaves half a command in the pipe. Anything written
// after it would be read as part of that command.
func TestNothingFollowsAPartialCommand(t *testing.T) {
	c, p := connect(t, noEvents(t))
	stuck := time.AfterFunc(limit, c.shut)
	if err := c.call(t.Context(), "", "Test.large", strings.Repeat("a", 1<<20), nil); !errors.Is(err, ErrClosed) {
		t.Errorf("stalled call: %v", err)
	}
	if !stuck.Stop() {
		t.Error("the write had no time limit")
	}
	// Make room again at once, so that only a closed conn refuses the next one.
	part := make([]byte, 1<<20)
	n, err := p.in.Read(part)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	if err := c.call(ctx, "", "Test.next", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("next call: %v", err)
	}
	rest, err := io.ReadAll(p.in)
	if err != nil {
		t.Error(err)
	}
	if bytes.IndexByte(part[:n], 0) >= 0 || bytes.IndexByte(rest, 0) >= 0 || bytes.Contains(rest, []byte("Test.next")) {
		t.Error("a command followed the partial one")
	}
}

// stall starts a command larger than the pipe and leaves it partly written. It
// lifts the write's own time limit, so nothing else can end it unnoticed.
func stall(t *testing.T, ctx context.Context, c *conn, p *peer) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.call(ctx, "", "Test.stalled", strings.Repeat("a", 1<<20), nil) }()
	if _, err := p.in.Peek(1); err != nil {
		t.Fatal(err)
	}
	if err := c.w.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	return done
}

// hooked runs a function whenever a call consults its context.
type hooked struct {
	context.Context
	onDone, onErr func()
}

func (h hooked) Done() <-chan struct{} { h.onDone(); return h.Context.Done() }
func (h hooked) Err() error            { defer h.onErr(); return h.Context.Err() }

func TestStalledWriteDelaysNothingElse(t *testing.T) {
	ready := make(chan *conn, 1)
	c, p := connect(t, func(message) { (<-ready).post("", "Test.posted", nil) })
	ready <- c
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waiting := start(ctx, c, "Test.wait")
	p.next(t)
	answered := start(t.Context(), c, "Test.answered")
	id := p.next(t).ID
	stalled := stall(t, t.Context(), c, p)
	// The event's own command has to wait. The reply behind the event does not.
	p.send(t, `{"method":"Test.event"}`)
	p.send(t, `{"id":%d}`, id)
	if err := receive(t, answered); err != nil {
		t.Errorf("answered call: %v", err)
	}
	inLine := make(chan struct{}, 1)
	queued := start(hooked{ctx, func() { inLine <- struct{}{} }, func() {}}, c, "Test.queued")
	receive(t, inLine)
	cancel()
	for _, done := range []<-chan error{waiting, queued} {
		if err := receive(t, done); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled call: %v", err)
		}
	}
	start(t.Context(), c, "Test.next")
	for _, want := range []string{"Test.stalled", "Test.posted", "Test.next"} {
		f := p.next(t)
		if f.Method != want {
			t.Errorf("sent %s, want %s", f.Method, want)
		}
		p.send(t, `{"id":%d}`, f.ID)
	}
	if err := receive(t, stalled); err != nil {
		t.Errorf("stalled call: %v", err)
	}
}

// A command asks its context's check when it is next to be written, and only then
// if all of it fits. A refusal costs only that command, and speech does not hold
// up the line.
func TestQueuedCommandIsCheckedAtTheFront(t *testing.T) {
	refused := errors.New("refused")
	child := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, time.Hour)
	}
	for _, tc := range []struct {
		name    string
		derive  func(context.Context) (context.Context, context.CancelFunc)
		cancels bool // the check ends the parent
		answer  error
		want    error
	}{
		{"allowed", context.WithCancel, false, nil, nil},
		{"refused", context.WithCancel, false, refused, refused},
		{"refused, child with a deadline", child, false, refused, refused},
		{"ended by the check", child, true, refused, context.Canceled},
		{"ended by the check without an error", child, true, nil, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := connect(t, noEvents(t))
			parent, end := context.WithCancel(t.Context())
			defer end()
			parent, hold := turn.New(parent)
			checks := make(chan bool, 8)
			ctx, cancel := tc.derive(turn.WithCheck(parent, func() error {
				c.mu.Lock() // must be free
				defer c.mu.Unlock()
				checks <- true
				if tc.cancels {
					end()
				}
				return tc.answer
			}))
			defer cancel()
			stalled := stall(t, t.Context(), c, p)
			var queued, next <-chan error
			joined(t, c, func() { queued = start(ctx, c, "Test.queued") })
			joined(t, c, func() { next = start(t.Context(), c, "Test.next") })
			hold.Set(true) // the command has passed turn.Wait already
			if len(checks) != 0 {
				t.Error("checked while another command was being written")
			}
			want := []string{"Test.stalled", "Test.queued", "Test.next"}
			if tc.want != nil {
				want = []string{"Test.stalled", "Test.next"}
			}
			for _, method := range want {
				f := p.next(t)
				if f.Method != method {
					t.Fatalf("sent %s, want %s", f.Method, method)
				}
				p.send(t, `{"id":%d}`, f.ID)
			}
			if err := receive(t, queued); err != tc.want {
				t.Errorf("queued call: %v, want %v", err, tc.want)
			}
			for _, done := range []<-chan error{stalled, next} {
				if err := receive(t, done); err != nil {
					t.Errorf("another call: %v", err)
				}
			}
			if len(checks) != 1 {
				t.Errorf("%d checks", len(checks))
			}
			c.mu.Lock()
			if len(c.pending) != 0 {
				t.Errorf("%d calls still pending", len(c.pending))
			}
			c.mu.Unlock()
			idle(t, c)
		})
	}
}

// expiries are what a permission answers from the moment it is over. The first
// one never is.
var expiries = []struct {
	name    string
	cancels bool // the check also ends the request, as a session's does
	answer  error
	want    error
}{
	{"allowed", false, nil, nil},
	{"refused", false, errOver, errOver},
	{"refused and ended", true, errOver, context.Canceled},
}

var errOver = errors.New("over")

// expiring returns a context whose check gives answer once over is set. Nothing
// else tells the request.
func expiring(t *testing.T, cancels bool, answer error) (ctx context.Context, over *atomic.Bool) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	over = new(atomic.Bool)
	return turn.WithCheck(ctx, func() error {
		if !over.Load() {
			return nil
		}
		if cancels {
			cancel()
		}
		return answer
	}), over
}

// fillUp leaves no room in an empty pipe and returns how much that took.
func fillUp(t *testing.T, w *os.File) int64 {
	t.Helper()
	raw, err := w.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var failed error
	most := make([]byte, 4<<20) // a pipe holds 16 pages, which can be 1 MiB on arm64
	err = raw.Write(func(fd uintptr) bool {
		n, failed = syscall.Write(int(fd), most)
		return true
	})
	if err != nil || failed != nil || n == len(most) {
		t.Fatalf("wrote %d bytes: %v, %v", n, err, failed)
	}
	return int64(n)
}

// blocked waits until a command has found the pipe full. Then it lifts the
// write's own time limit, so only the test decides how it goes on.
func blocked(t *testing.T, c *conn) {
	t.Helper()
	eventually(t, func() bool { return running("(*conn).send(", "[IO wait") })
	if err := c.w.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
}

// The computer can sleep while a command waits for room in the pipe. After that
// the browser may read again before anything else notices.
func TestPermissionEndsWhileACommandIsBlocked(t *testing.T) {
	for _, begun := range []bool{false, true} {
		for _, tc := range expiries {
			t.Run(fmt.Sprintf("%s, begun %v", tc.name, begun), func(t *testing.T) {
				c, p := connect(t, noEvents(t))
				ctx, over := expiring(t, tc.cancels, tc.answer)
				filled, text := fillUp(t, c.w), ""
				empty := func() {
					if _, err := io.CopyN(io.Discard, p.in, filled); err != nil {
						t.Fatal(err)
					}
				}
				if begun { // the command itself fills the pipe
					empty()
					text = strings.Repeat("a", 1<<20)
				}
				done := make(chan error, 1)
				go func() { done <- c.call(ctx, "", "Test.blocked", text, nil) }()
				blocked(t, c)
				var next <-chan error
				joined(t, c, func() { next = start(t.Context(), c, "Test.next") })
				over.Store(true)
				if !begun {
					empty()
				}
				var after error
				sent := []string{"Test.blocked", "Test.next"}
				if tc.want != nil {
					sent = sent[1:]
					if begun { // not a byte may follow the part that has left
						sent, after = nil, ErrClosed
						if part, err := p.in.ReadBytes(0); int64(len(part)) != filled || err != io.EOF {
							t.Errorf("read %d bytes, want %d: %v", len(part), filled, err)
						}
					}
				}
				for _, method := range sent {
					f := p.next(t)
					if f.Method != method {
						t.Fatalf("sent %s, want %s", f.Method, method)
					}
					p.send(t, `{"id":%d}`, f.ID)
				}
				if err := receive(t, done); err != tc.want {
					t.Errorf("blocked call: %v, want %v", err, tc.want)
				}
				if err := receive(t, next); err != after {
					t.Errorf("next call: %v, want %v", err, after)
				}
				idle(t, c)
			})
		}
	}
}

// The browser can also read so fast that a long command never waits. Its
// permission and its time limit still count before every part, however long the
// check took.
func TestEachPartOfACommandIsChecked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refuses bool
		checks  int
		want    error
	}{
		{"refused", true, 3, errOver},
		{"out of time", false, 2, ErrClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := connect(t, noEvents(t))
			checks, got := 0, []byte(nil)
			ctx := turn.WithCheck(t.Context(), func() error {
				if checks++; checks > 1 { // make room for the next part
					room := make([]byte, 1<<20)
					n, err := p.in.Read(room)
					if err != nil {
						t.Error(err)
					}
					got = append(got, room[:n]...)
				}
				if checks == tc.checks {
					if tc.refuses {
						return errOver
					}
					return c.w.SetWriteDeadline(time.Unix(1, 0)) // it runs out now
				}
				return nil
			})
			q, err := c.queue("", "Test.large", strings.Repeat("a", 4<<20), nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.send(ctx, q); err != tc.want || checks != tc.checks {
				t.Errorf("%v after %d checks", err, checks)
			}
			receive(t, c.done)
			rest, err := io.ReadAll(p.in)
			if got = append(got, rest...); err != nil || len(got) == 0 || bytes.IndexByte(got, 0) >= 0 {
				t.Errorf("sent %d bytes, %v", len(got), err)
			}
		})
	}
}

func TestCancellationAbortsAPartialCommand(t *testing.T) {
	c, p := connect(t, noEvents(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stalled := stall(t, ctx, c, p)
	next := start(t.Context(), c, "Test.next")
	cancel()
	if err := receive(t, stalled); !errors.Is(err, context.Canceled) {
		t.Errorf("stalled call: %v", err)
	}
	if err := receive(t, next); !errors.Is(err, ErrClosed) {
		t.Errorf("next call: %v", err)
	}
	if rest, err := io.ReadAll(p.in); err != nil || bytes.IndexByte(rest, 0) >= 0 || bytes.Contains(rest, []byte("Test.next")) {
		t.Errorf("a complete command was sent, or the pipe is open: %v", err)
	}
}

// With no room at all, not one byte is written, so the conn stays usable.
func TestCancellationBeforeTheFirstByteKeepsTheConn(t *testing.T) {
	c, p := connect(t, noEvents(t))
	filled := 0
	for filled == 0 { // a write that starts in time stops only when the pipe is full
		if err := c.w.SetWriteDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		filled, _ = c.w.Write(make([]byte, 1<<20))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writing := make(chan struct{}, 8)
	done := start(hooked{ctx, func() {}, func() { writing <- struct{}{} }}, c, "Test.cancelled")
	receive(t, writing)
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled call: %v", err)
	}
	if _, err := io.CopyN(io.Discard, p.in, int64(filled)); err != nil {
		t.Fatal(err)
	}
	next := start(t.Context(), c, "Test.next")
	f := p.next(t)
	p.send(t, `{"id":%d}`, f.ID)
	if err := receive(t, next); err != nil || f.Method != "Test.next" {
		t.Errorf("%s after cancelling: %v", f.Method, err)
	}
}

func TestLateCancellationSparesTheNextCommand(t *testing.T) {
	c, p := connect(t, noEvents(t))
	go func() {
		var f frame
		for data, err := p.in.ReadBytes(0); err == nil; data, err = p.in.ReadBytes(0) {
			_ = json.Unmarshal(data[:len(data)-1], &f)
			fmt.Fprintf(p.out, "{\"id\":%d}\x00", f.ID)
		}
	}()
	for range 20 {
		ctx, cancel := context.WithCancel(t.Context())
		// Cancelled right after the check before the write, so the write may win.
		if err := c.call(hooked{ctx, func() {}, cancel}, "", "Test.cancelled", nil, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled call: %v", err)
		}
		if err := c.call(t.Context(), "", "Test.large", strings.Repeat("a", 1<<18), nil); err != nil {
			t.Fatalf("next call: %v", err)
		}
	}
}

func TestReplyBeforeClosingIsKept(t *testing.T) {
	for range 20 { // either could win a single race
		c, p := connect(t, noEvents(t))
		checked := false
		// Start waiting only once both the reply and the close have happened.
		done := start(hooked{context.WithoutCancel(t.Context()), func() {
			if checked {
				<-c.done
			}
		}, func() { checked = true }}, c, "Test.last")
		p.send(t, `{"id":%d}`, p.next(t).ID)
		p.out.Close()
		if err := receive(t, done); err != nil {
			t.Fatalf("answered call: %v", err)
		}
	}
}

func TestOwnCloseEndsTheReader(t *testing.T) {
	for _, sent := range []int{0, 5} { // idle, and with events left in its buffer
		ready, events := make(chan *conn, 1), make(chan message, 8)
		c, p := connect(t, func(m message) { events <- m; (<-ready).shut() })
		ready <- c
		if sent == 0 {
			c.shut()
		} else {
			p.send(t, strings.Repeat(`{"method":"Test.event"}`+"\x00", sent))
		}
		receive(t, c.done)
		stacks := make([]byte, 1<<20)
		for end := time.Now().Add(limit); bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("browser.newConn")); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the reader is still running")
			}
		}
		if len(events) != min(sent, 1) {
			t.Errorf("%d of %d events after closing", len(events), sent)
		}
	}
}

// chunks is input that arrives at most size bytes at a time.
type chunks struct {
	data string
	size int
}

func (c *chunks) Read(b []byte) (int, error) {
	if c.data == "" {
		return 0, io.EOF
	}
	n := copy(b[:min(c.size, len(b))], c.data)
	c.data = c.data[n:]
	return n, nil
}

func TestFramesSplitAcrossReads(t *testing.T) {
	const most = 8 // with its NUL
	want := []string{"a", "bb", "", "largest", "largest", "c"}
	input := strings.Join(want, "\x00") + "\x00" + "too long\x00" + "after\x00"
	for size := 1; size <= len(input); size++ {
		in := bufio.NewScanner(&chunks{input, size})
		in.Buffer(make([]byte, 2), most)
		in.Split(splitFrames())
		var got []string
		for in.Scan() {
			got = append(got, in.Text())
		}
		if !slices.Equal(got, want) || !errors.Is(in.Err(), bufio.ErrTooLong) {
			t.Errorf("%d bytes at a time: %q, %v", size, got, in.Err())
		}
	}
}

// A long frame takes hundreds of reads. Searching all of it after each one would
// be quadratic, so a NUL put where the search has already been must go unseen.
func TestFrameIsSearchedOnce(t *testing.T) {
	split := splitFrames()
	data := []byte("first\x00next\x00")
	for n := 1; n <= len("first"); n++ {
		if advance, frame, err := split(data[:n], false); advance != 0 || frame != nil || err != nil {
			t.Fatalf("%d bytes: %d, %q, %v", n, advance, frame, err)
		}
		data[n-1] = 0
	}
	advance, frame, err := split(data, false)
	if advance != len("first")+1 || len(frame) != len("first") || err != nil {
		t.Fatalf("searched again: %d, %q, %v", advance, frame, err)
	}
	// The next frame is searched from its own start.
	if advance, frame, err := split(data[advance:], false); advance != len("next")+1 || string(frame) != "next" || err != nil {
		t.Errorf("next frame: %d, %q, %v", advance, frame, err)
	}
}

func TestFrameSizeLimit(t *testing.T) {
	const most = 32 << 20 // with its NUL
	events := make(chan message, 8)
	c, p := connect(t, func(m message) { events <- m })
	waiting := start(t.Context(), c, "Test.wait")
	p.next(t)
	spaces := bytes.Repeat([]byte(" "), 1<<20)
	// begin writes a frame of n bytes, all but its NUL. No NUL comes before the
	// limit, so the reader has to take every byte of it.
	begin := func(method string, n int) {
		body := fmt.Sprintf(`{"method":%q}`, method)
		for n -= len(body) + 1; n > 0; n -= len(spaces) {
			// The time limit is for each part, however slow the whole is.
			if err := p.out.SetDeadline(time.Now().Add(limit)); err != nil {
				t.Fatal(err)
			}
			if _, err := p.out.Write(spaces[:min(n, len(spaces))]); err != nil {
				t.Fatalf("%s: %v", method, err)
			}
		}
		if _, err := p.out.WriteString(body); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	begin("largest", most)
	p.send(t, "\x00"+`{"method":"next"}`)
	for _, want := range []string{"largest", "next"} {
		if m := receive(t, events); m.Method != want {
			t.Errorf("event %q, want %q", m.Method, want)
		}
	}
	begin("too long", most+1)
	// The reader may already have given up on it.
	if _, err := p.out.WriteString("\x00" + `{"method":"after"}` + "\x00"); err != nil && !errors.Is(err, syscall.EPIPE) {
		t.Fatal(err)
	}
	if err := receive(t, waiting); !errors.Is(err, ErrClosed) {
		t.Errorf("waiting call: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("%q came after the limit", (<-events).Method)
	}
}

// allSlotsFree checks that no finished post kept its slot. It takes them all, so
// nothing can be posted afterwards.
func allSlotsFree(t *testing.T, c *conn) {
	t.Helper()
	timeout := time.After(limit)
	for n := range cap(c.posts) {
		select {
		case c.posts <- struct{}{}:
		case <-timeout:
			t.Fatalf("only %d of %d slots were free", n, cap(c.posts))
		}
	}
}

// fill stalls a write and queues as many posts behind it as may be unfinished.
func fill(t *testing.T, c *conn, p *peer) (stalled <-chan error) {
	t.Helper()
	stalled = stall(t, t.Context(), c, p)
	posted := make(chan struct{})
	go func() {
		defer close(posted)
		for i := range 256 {
			c.post("", "Test.posted", i)
		}
	}()
	receive(t, posted)
	return stalled
}

// postWaits waits until a post is held up for want of a slot. encoded reports
// that the post went ahead instead.
func postWaits(t *testing.T, encoded <-chan struct{}) {
	t.Helper()
	stacks := make([]byte, 1<<20)
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(time.Millisecond) {
		select {
		case <-encoded:
			t.Fatal("a post did not wait for a slot")
		default:
		}
		for _, g := range strings.Split(string(stacks[:runtime.Stack(stacks, true)]), "\n\n") {
			header, frames, _ := strings.Cut(g, "\n")
			if strings.Contains(header, "[chan send") && strings.Contains(frames, "browser.(*conn).post(") {
				return
			}
		}
	}
	t.Fatal("no post is waiting")
}

func TestPostWaitsOnlyWhenTheQueueIsFull(t *testing.T) {
	c, p := connect(t, noEvents(t))
	stalled := fill(t, c, p)
	encoded := make(chan struct{})
	go c.post("", "Test.posted", marshalFunc(func() ([]byte, error) { close(encoded); return []byte("256"), nil }))
	postWaits(t, encoded)
	// Every command arrives once and in order, the late one included.
	f := p.next(t)
	if f.Method != "Test.stalled" {
		t.Errorf("sent %s first", f.Method)
	}
	p.send(t, `{"id":%d}`, f.ID)
	if err := receive(t, stalled); err != nil {
		t.Errorf("stalled call: %v", err)
	}
	for i := range 257 {
		if f := p.next(t); f.Method != "Test.posted" || string(f.Params) != fmt.Sprint(i) {
			t.Fatalf("post %d: %s %s", i, f.Method, f.Params)
		}
	}
	allSlotsFree(t, c)
	c.shut()
	p.ended(t)
}

func TestUnencodablePostFreesItsSlot(t *testing.T) {
	c, p := connect(t, noEvents(t))
	c.post("", "Test.broken", marshalFunc(func() ([]byte, error) { return nil, errors.New("broken") }))
	allSlotsFree(t, c)
	c.shut()
	p.ended(t)
}

// Even the reader, held up by an event that cannot post its answer, is released.
func TestClosingReleasesAFullQueue(t *testing.T) {
	ready, encoded := make(chan *conn, 1), make(chan struct{})
	c, p := connect(t, func(message) {
		(<-ready).post("", "Test.answer", marshalFunc(func() ([]byte, error) { close(encoded); return []byte("{}"), nil }))
	})
	ready <- c
	stalled := fill(t, c, p)
	p.send(t, `{"method":"Test.event"}`)
	postWaits(t, encoded)
	// The stalled write has no time limit left, so only closing can end it.
	c.shut()
	if err := receive(t, stalled); !errors.Is(err, ErrClosed) {
		t.Errorf("stalled call: %v", err)
	}
	receive(t, encoded)
	allSlotsFree(t, c)
	rest, err := io.ReadAll(p.in)
	if err != nil || bytes.IndexByte(rest, 0) >= 0 || bytes.Contains(rest, []byte("Test.posted")) {
		t.Errorf("a command followed the partial one, or the pipe is open: %v", err)
	}
}
