package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/homelab-0/agent-flow-kit/internal/mcpserve"
	"github.com/homelab-0/agent-flow-kit/internal/serve"
)

// mcpToolsCmd is afk mcp tools, which afk serve starts for a call that
// carries the caller's own tools: an MCP server offering them to the CLI.
// A call the model makes is written to the calls file and never answered;
// afk serve sees it there, stops the CLI and hands the call back to the
// caller, whose next request carries the result. It isn't for running by
// hand.
func mcpToolsCmd(argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	spec, calls := "", ""
	for i := 0; i+1 < len(argv); i += 2 {
		switch argv[i] {
		case "--spec":
			spec = argv[i+1]
		case "--calls":
			calls = argv[i+1]
		}
	}
	if spec == "" || calls == "" {
		fmt.Fprintln(stderr, "afk mcp tools: afk serve starts this for a call with tools (--spec <file> --calls <file>)")
		return 2
	}
	b, err := os.ReadFile(spec)
	if err != nil {
		fmt.Fprintln(stderr, "afk mcp tools:", err)
		return 1
	}
	var tools []serve.Tool
	if err := json.Unmarshal(b, &tools); err != nil {
		fmt.Fprintln(stderr, "afk mcp tools:", err)
		return 1
	}
	// Its calls never answer, so once the CLI is gone nothing waits on
	// them.
	srv := &mcpserve.Server{Name: "afk-tools", Version: afkVersion(), NoGrace: true,
		Log: func(format string, a ...any) { fmt.Fprintf(stderr, "afk mcp tools: "+format+"\n", a...) }}
	var mu sync.Mutex
	for _, t := range tools {
		// MCP wants an object schema; a tool sent with none, or null, gets
		// the empty one.
		schema := map[string]any{"type": "object"}
		// UseNumber keeps the caller's numbers as written: a float64
		// would round a large integer in a const or an enum.
		var given map[string]any
		dec := json.NewDecoder(bytes.NewReader(t.Schema))
		dec.UseNumber()
		if dec.Decode(&given) == nil && given != nil {
			schema = given
			if _, ok := schema["type"]; !ok {
				schema["type"] = "object"
			}
		}
		name := t.Name
		// Read-only to the CLI, which it is: the call runs nothing here.
		// It also lets Claude Code make several calls at once, where a
		// tool that changes things is called one at a time, and the
		// first call here never returns.
		srv.Tools = append(srv.Tools, mcpserve.Tool{Name: name, Description: t.Description, Schema: schema, ReadOnly: true,
			Call: func(ctx context.Context, _ mcpserve.CallInfo, args json.RawMessage) (string, bool) {
				line, _ := json.Marshal(serve.ToolCall{Name: name, Arguments: args})
				mu.Lock()
				f, err := os.OpenFile(calls, os.O_WRONLY|os.O_APPEND, 0)
				if err == nil {
					_, err = f.Write(append(line, '\n'))
					f.Close()
				}
				mu.Unlock()
				if err != nil {
					return "AFK couldn't hand this call to the caller: " + err.Error(), true
				}
				// The caller answers it, in its next request; the CLI is
				// stopped before then.
				<-ctx.Done()
				return "stopped", true
			}})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Run(ctx, stdin, stdout); err != nil && !strings.Contains(err.Error(), "closed") {
		fmt.Fprintln(stderr, "afk mcp tools:", err)
		return 1
	}
	return 0
}
