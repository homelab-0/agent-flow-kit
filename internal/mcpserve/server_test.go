package mcpserve

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func start(t *testing.T, tools ...Tool) (*io.PipeWriter, *bufio.Scanner) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &Server{Name: "t", Version: "1", Tools: tools}
	done := make(chan struct{})
	go func() { s.Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	t.Cleanup(func() { inW.Close(); <-done })
	sc := bufio.NewScanner(outR)
	return inW, sc
}

func send(t *testing.T, w io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(w, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, sc *bufio.Scanner) map[string]any {
	t.Helper()
	if !sc.Scan() {
		t.Fatal("closed")
	}
	var m map[string]any
	if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
		t.Fatalf("%s: %v", sc.Text(), err)
	}
	return m
}

func TestInitializeNegotiatesTheVersion(t *testing.T) {
	w, sc := start(t)
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"x"}}}`)
	if v := read(t, sc)["result"].(map[string]any)["protocolVersion"]; v != "2024-11-05" {
		t.Errorf("version %v", v)
	}
	send(t, w, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := read(t, sc)["result"].(map[string]any)["protocolVersion"]; v != Versions[0] {
		t.Errorf("version %v", v)
	}
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if m := read(t, sc); m["result"] == nil {
		t.Errorf("ping: %v", m)
	}
	send(t, w, `not json`)
	if m := read(t, sc); m["error"] == nil {
		t.Errorf("bad json: %v", m)
	}
}

func TestACancelledCallStops(t *testing.T) {
	stopped := make(chan struct{})
	slow := Tool{Name: "slow", Schema: map[string]any{"type": "object"}, Call: func(ctx context.Context, c CallInfo, _ json.RawMessage) (string, bool) {
		c.Progress("working")
		<-ctx.Done()
		close(stopped)
		return "stopped", true
	}}
	fast := Tool{Name: "fast", Schema: map[string]any{"type": "object"}, Call: func(context.Context, CallInfo, json.RawMessage) (string, bool) {
		return "done", false
	}}
	w, sc := start(t, slow, fast)
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	read(t, sc)
	send(t, w, `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"slow","_meta":{"progressToken":7}}}`)
	if m := read(t, sc); m["method"] != "notifications/progress" {
		t.Fatalf("no progress: %v", m)
	}
	// Another call answers while the first runs.
	send(t, w, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fast","arguments":{}}}`)
	m := read(t, sc)
	if !strings.Contains(sc.Text(), `"done"`) || m["id"] != float64(2) {
		t.Fatalf("fast: %v", m)
	}
	send(t, w, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"a"}}`)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the cancelled call kept running")
	}
	send(t, w, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`)
	if m := read(t, sc); m["id"] != float64(3) || m["error"] == nil {
		t.Errorf("after cancel, an unknown tool: %v (the cancelled call must not answer)", m)
	}
}

// A cancel sent right behind its call still stops it.
func TestACancelRightBehindItsCallStopsIt(t *testing.T) {
	for i := 0; i < 10; i++ {
		stopped := make(chan struct{})
		var called atomic.Bool
		slow := Tool{Name: "slow", Schema: map[string]any{"type": "object"}, Call: func(ctx context.Context, _ CallInfo, _ json.RawMessage) (string, bool) {
			called.Store(true)
			select {
			case <-ctx.Done():
				close(stopped)
			case <-time.After(5 * time.Second):
			}
			return "x", true
		}}
		w, _ := start(t, slow)
		go io.WriteString(w, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow"}}`+"\n"+`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`+"\n")
		// Either the call never started, or it was stopped.
		select {
		case <-stopped:
		case <-time.After(200 * time.Millisecond):
			if called.Load() {
				select {
				case <-stopped:
				case <-time.After(2 * time.Second):
					t.Fatalf("round %d: the cancel was lost", i)
				}
			}
		}
	}
}

// A second request with the id of one still running is refused, and the
// first keeps running.
func TestADuplicateIDIsRefused(t *testing.T) {
	release := make(chan struct{})
	slow := Tool{Name: "slow", Schema: map[string]any{"type": "object"}, Call: func(ctx context.Context, _ CallInfo, _ json.RawMessage) (string, bool) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "first", false
	}}
	w, sc := start(t, slow)
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow"}}`)
	send(t, w, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow"}}`)
	if m := read(t, sc); m["error"] == nil {
		t.Fatalf("the duplicate: %v", m)
	}
	close(release)
	if read(t, sc); !strings.Contains(sc.Text(), `"first"`) {
		t.Errorf("the first call: %s", sc.Text())
	}
}
