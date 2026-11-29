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
	// Closing the reading end too means a call still writing an answer
	// fails at once, rather than holding Run for its drain.
	t.Cleanup(func() { inW.Close(); outR.Close(); <-done })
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

// A cancelled call gets no answer, even one that finished well.
func TestACancelledCallNeverAnswers(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	returned := make(chan struct{})
	slow := Tool{Name: "slow", Schema: map[string]any{"type": "object"}, Call: func(ctx context.Context, _ CallInfo, _ json.RawMessage) (string, bool) {
		defer close(returned)
		close(started)
		<-finish
		return "fine", false
	}}
	fast := Tool{Name: "fast", Schema: map[string]any{"type": "object"}, Call: func(context.Context, CallInfo, json.RawMessage) (string, bool) {
		return "done", false
	}}
	w, sc := start(t, slow, fast)
	// The id is spelled two ways: the cancel must still find the call.
	send(t, w, `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"slow"}}`)
	<-started
	send(t, w, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"`+"\\u0061"+`"}}`)
	// A ping answered means the cancel was read before the call returns.
	send(t, w, `{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	if m := read(t, sc); m["id"] != float64(9) {
		t.Fatalf("ping: %v", m)
	}
	close(finish)
	<-returned
	send(t, w, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fast"}}`)
	if m := read(t, sc); m["id"] != float64(2) {
		t.Errorf("the cancelled call answered: %v", m)
	}
}

func TestItRefusesWhatIsNotARequest(t *testing.T) {
	w, sc := start(t)
	for _, c := range []struct {
		line string
		code float64
	}{
		{`not json`, codeParse},
		{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, codeInvalidRequest},
		{`"ping"`, codeInvalidRequest},
		{`null`, codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":null,"method":"ping"}`, codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`, codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":4}`, codeInvalidRequest},
	} {
		send(t, w, c.line)
		m := read(t, sc)
		e, _ := m["error"].(map[string]any)
		if e == nil || e["code"] != c.code {
			t.Errorf("%s: %v", c.line, m)
		}
	}
	// A field of the wrong type still gets its id back.
	send(t, w, `{"jsonrpc":"2.0","id":7,"method":5}`)
	if m := read(t, sc); m["id"] != float64(7) || m["error"] == nil {
		t.Errorf("wrong type: %v", m)
	}
	// A response is ignored, and the server still answers after it.
	send(t, w, `{"jsonrpc":"2.0","id":5,"result":{}}`)
	send(t, w, `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
	m := read(t, sc)
	if m["id"] != float64(6) || !strings.Contains(sc.Text(), `"tools":[]`) {
		t.Errorf("tools/list with no tools: %s", sc.Text())
	}
}

func TestIDKeys(t *testing.T) {
	k := func(s string) string { v, _ := idKey(json.RawMessage(s)); return v }
	if k(`"a"`) != k("\"\\u0061\"") {
		t.Error("one string id spelled two ways")
	}
	if k(`"1"`) == k(`1`) {
		t.Error("the string 1 and the number 1 are different ids")
	}
	for _, bad := range []string{`null`, `{"a":1}`, `true`, `[1]`} {
		if _, ok := idKey(json.RawMessage(bad)); ok {
			t.Errorf("%s is not an id", bad)
		}
	}
}
