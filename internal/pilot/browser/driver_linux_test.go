package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeDesk has one window, visible unless hidden, and records which rules were
// turned off.
type fakeDesk struct {
	restored chan string
	hidden   bool
}

func (fakeDesk) quiet(context.Context, string) error     { return nil }
func (d fakeDesk) restore(_ context.Context, app string) { d.restored <- app }
func (d fakeDesk) find(context.Context, string) (window, bool, error) {
	return window{visible: !d.hidden}, true, nil
}

// driver returns a browser over these pipe ends that is attached to the page
// "main" in session "S". A shell and its child stand in for Chromium's processes.
func driver(t *testing.T, r, w *os.File) *Browser {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "browser")
	if err := os.MkdirAll(filepath.Join(dir, "profile"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Both processes hold the ends of these pipes. The child also exits by itself
	// if the test does.
	life := openPipes(t)
	cmd := exec.Command("/bin/sh", "-c", "cat <&3 & wait")
	cmd.Stdout, cmd.ExtraFiles = life.out, []*os.File{life.in}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	life.out.Close()
	life.in.Close()
	exited := make(chan struct{})
	b := &Browser{scope: scope{at(t, "http://127.0.0.1:1/")}, desk: fakeDesk{restored: make(chan string, 8)}, app: "app", dir: dir, cmd: cmd,
		exited: exited, ready: make(chan struct{}), turn: make(chan struct{}, 1), target: "main", session: "S"}
	go func() { _ = cmd.Wait(); close(exited) }()
	b.conn = newConn(r, w, b.event)
	t.Cleanup(func() {
		b.Close()
		idle(t, b.conn)
		if err := life.r.SetReadDeadline(time.Now().Add(limit)); err != nil {
			t.Error(err)
		}
		if _, err := life.r.Read(make([]byte, 1)); err != io.EOF {
			t.Errorf("a process is still running: %v", err)
		}
		eventually(t, func() bool { return !running("browser.(*conn).read(") && !running("browser.(*Browser).release(") })
	})
	return b
}

// piped is a driver whose browser reads and says only what the test tells it to.
func piped(t *testing.T) (*Browser, *peer) {
	t.Helper()
	p := openPipes(t)
	return driver(t, p.r, p.w), &peer{bufio.NewReader(p.in), p.out}
}

// chromium is a peer that answers by itself, as a browser with one page would. A
// document that is released replaces the page. mu guards the fields below it.
type chromium struct {
	*peer
	mu    sync.Mutex
	doc   document
	state state
	token string // of the page.js in doc
	got   []string
}

// Answers that a test can give in place of the usual one.
const (
	silent   = "none"
	refusal  = `"error":{"message":"private"}`
	accepted = `"result":{}`
	mismatch = `"result":{"result":{},"exceptionDetails":{"exception":{"type":"number","value":0,"description":"0"}}}`
)

// fake returns a browser that shows the document "L". answer comes first, with p.mu
// held, and leaves a command to the usual answer by returning nothing.
func fake(t *testing.T, answer func(p *chromium, command string) string) (*Browser, *chromium) {
	t.Helper()
	b, end := piped(t)
	p := &chromium{peer: end, doc: document{ID: "main", Loader: "L", URL: site},
		state: state{Ready: "complete", URL: site, Type: "text/html", Status: 200}}
	go func() {
		for {
			data, err := p.in.ReadBytes(0)
			if err != nil {
				return
			}
			var f frame
			_ = json.Unmarshal(data[:len(data)-1], &f)
			p.mu.Lock()
			command := decision(f)
			p.got = append(p.got, command)
			body := ""
			if answer != nil {
				body = answer(p, command)
			}
			if body == "" {
				body = p.answer(f, command)
			}
			p.mu.Unlock()
			if body != silent {
				_, _ = fmt.Fprintf(p.out, "{\"id\":%d,%s}\x00", f.ID, body)
			}
		}
	}()
	return b, p
}

// patient cancels an action that is still not done after 15 commands. One look at a
// page takes at most 7.
func patient(cancel func(), answer func(*chromium, string) string) func(*chromium, string) string {
	n := 0
	return func(p *chromium, command string) string {
		if n++; n == 15 {
			cancel()
		}
		if answer == nil {
			return ""
		}
		return answer(p, command)
	}
}

func (p *chromium) answer(f frame, command string) string {
	encode := func(v any) string { data, _ := json.Marshal(v); return string(data) }
	if id, ok := strings.CutPrefix(command, "continueRequest "); ok {
		p.doc.Loader, p.token = "loader "+id, ""
	}
	switch f.Method {
	case "Page.getFrameTree":
		return fmt.Sprintf(`"result":{"frameTree":{"frame":{"id":%q,"loaderId":%q,"url":%q,"unreachableUrl":%q}}}`,
			p.doc.ID, p.doc.Loader, p.doc.URL, p.doc.Unreachable)
	case "Page.createIsolatedWorld":
		return `"result":{"executionContextId":7}`
	case "Runtime.evaluate":
		var q struct{ Expression string }
		_ = json.Unmarshal(f.Params, &q)
		if rest, ok := strings.CutPrefix(q.Expression, "("+pageScript+")("); ok {
			p.token = strings.Trim(rest, `")`)
			return `"result":{"result":{"value":true}}`
		}
		// The token must be checked before anything of page.js runs.
		if p.token == "" || !strings.HasPrefix(q.Expression, fmt.Sprintf("(() => { if (globalThis.afk?.token !== %q) throw 0; return afk.", p.token)) {
			return mismatch
		}
		return `"result":{"result":{"value":` + encode(p.state) + `}}`
	}
	return accepted
}

// commands returns what the browser was sent so far.
func (p *chromium) commands() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.got)
}

// change replaces what the page shows.
func (p *chromium) change(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

// decided waits for the decision about a request.
func (p *chromium) decided(t *testing.T, want string) {
	t.Helper()
	eventually(t, func() bool { return slices.Contains(p.commands(), want) })
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened")
		}
	}
}

// within fails if f waits for something it must not wait for.
func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	receive(t, done)
}

// running tells whether one goroutine is inside all of these functions.
func running(functions ...string) bool {
	stacks := make([]byte, 1<<20)
	for _, g := range bytes.Split(stacks[:runtime.Stack(stacks, true)], []byte("\n\n")) {
		if !slices.ContainsFunc(functions, func(f string) bool { return !bytes.Contains(g, []byte(f)) }) {
			return true
		}
	}
	return false
}

// place is the end of the line of commands. It changes when one joins.
func place(c *conn) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// joined runs f and waits until it has put a command in line.
func joined(t *testing.T, c *conn, f func()) {
	t.Helper()
	before := place(c)
	f()
	eventually(t, func() bool { return place(c) != before })
}

// idle checks that every command in line was sent or dropped. One that was
// forgotten would block all later ones, and closing would not end it.
func idle(t *testing.T, c *conn) {
	t.Helper()
	receive(t, place(c))
	eventually(t, func() bool { return len(c.posts) == 0 })
}

// resume reads the stalled command and answers it.
func (p *peer) resume(t *testing.T, stalled <-chan error) {
	t.Helper()
	f := p.next(t)
	p.send(t, `{"id":%d}`, f.ID)
	if err := receive(t, stalled); err != nil || f.Method != "Test.stalled" {
		t.Fatal(f.Method, err)
	}
}

const site = "http://127.0.0.1:1/a"

// resource reports a request that waits for a decision.
func (p *peer) resource(t *testing.T, id, session, frame, kind, method, url string) {
	t.Helper()
	p.send(t, `{"method":"Fetch.requestPaused","sessionId":%q,"params":{"requestId":%q,"networkId":%q,"frameId":%q,"resourceType":%q,"request":{"url":%q,"method":%q}}}`,
		session, id, "loader "+id, frame, kind, url, method)
}

// request is a request for the document of a frame.
func (p *peer) request(t *testing.T, id, session, frame, method, url string) {
	t.Helper()
	p.resource(t, id, session, frame, "Document", method, url)
}

// document is an ordinary one that replaces the page.
func (p *peer) document(t *testing.T, id string) {
	t.Helper()
	p.request(t, id, "S", "main", "GET", site)
}

// decision is the method of a command and the request it is about, if any.
func decision(f frame) string {
	_, id, _ := strings.Cut(string(f.Params), `"requestId":"`)
	id, _, _ = strings.Cut(id, `"`)
	return strings.TrimSpace(strings.TrimPrefix(f.Method, "Fetch.") + " " + id)
}

// marked reads the decisions ahead of a command that is sent now.
func (p *peer) marked(t *testing.T, c *conn) (got []string) {
	t.Helper()
	c.post("", "Test.marker", nil)
	for {
		f := p.next(t)
		if f.Method == "Test.marker" {
			return got
		}
		got = append(got, decision(f))
	}
}
