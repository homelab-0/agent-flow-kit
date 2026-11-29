package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/serve"
)

func TestMCPToolsRecordsTheCallAndHoldsIt(t *testing.T) {
	dir := t.TempDir()
	spec, calls := filepath.Join(dir, "tools.json"), filepath.Join(dir, "calls.jsonl")
	b, _ := json.Marshal([]serve.Tool{{Name: "lookup", Description: "Look a word up", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}, {Name: "bare", Schema: json.RawMessage(`null`)}})
	if err := os.WriteFile(spec, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(calls, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- mcpToolsCmd([]string{"--spec", spec, "--calls", calls}, inR, outW, io.Discard)
		outW.Close()
	}()
	lines := bufio.NewScanner(outR)
	send := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"claude-code","version":"1"},"capabilities":{}}}`)
	lines.Scan()
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	lines.Scan()
	if l := lines.Text(); !strings.Contains(l, `"name":"lookup"`) || !strings.Contains(l, `"properties"`) || strings.Contains(l, `"inputSchema":null`) {
		t.Fatalf("tools/list: %s", l)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"lookup","arguments":{"q":"afk"}}}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(calls)
		if len(b) > 0 {
			var c serve.ToolCall
			if err := json.Unmarshal(b, &c); err != nil || c.Name != "lookup" || string(c.Arguments) != `{"q":"afk"}` {
				t.Fatalf("calls file %q", b)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call was never written")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The CLI going away ends the server, call and all.
	inW.Close()
	go io.Copy(io.Discard, outR)
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("afk mcp tools kept running after its input closed")
	}
}
