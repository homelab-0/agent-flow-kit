package serve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// toolFiles are what a call with tools needs on disk: the tools for the
// MCP server, the file it writes the model's calls to, and the MCP config
// that starts it, in the CLI's format.
type toolFiles struct {
	dir, spec, calls, config string
}

// The MCP server's name, which the CLI's completion flags allow by.
const toolServer = "afk-tools"

func writeToolFiles(tempDir, self string, tools []Tool) (*toolFiles, error) {
	d, err := os.MkdirTemp(tempDir, "afk-tools-")
	if err != nil {
		return nil, err
	}
	t := &toolFiles{dir: d, spec: filepath.Join(d, "tools.json"), calls: filepath.Join(d, "calls.jsonl"), config: filepath.Join(d, "mcp.json")}
	spec, err := json.Marshal(tools)
	if err == nil {
		err = os.WriteFile(t.spec, spec, 0o600)
	}
	if err == nil {
		err = os.WriteFile(t.calls, nil, 0o600)
	}
	if err == nil {
		var cfg []byte
		cfg, err = json.Marshal(map[string]any{"mcpServers": map[string]any{toolServer: map[string]any{
			"type": "stdio", "command": self, "args": []string{"mcp", "tools", "--spec", t.spec, "--calls", t.calls},
		}}})
		if err == nil {
			err = os.WriteFile(t.config, cfg, 0o600)
		}
	}
	if err != nil {
		os.RemoveAll(d)
		return nil, err
	}
	return t, nil
}

// called reports whether the model has made a call.
func (t *toolFiles) called() bool {
	fi, err := os.Stat(t.calls)
	return err == nil && fi.Size() > 0
}

// read is the calls the model has made so far, each with an id of its own.
func (t *toolFiles) read() []ToolCall {
	b, err := os.ReadFile(t.calls)
	if err != nil {
		return nil
	}
	var out []ToolCall
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var c ToolCall
		if json.Unmarshal(sc.Bytes(), &c) != nil || c.Name == "" {
			continue
		}
		if len(c.Arguments) == 0 || string(c.Arguments) == "null" {
			c.Arguments = json.RawMessage("{}")
		}
		c.ID = newID()
		out = append(out, c)
	}
	return out
}

// toolPoll is how often the calls file is looked at, and toolSettle how
// long a first call waits for others the model makes alongside it.
var toolPoll, toolSettle = 100 * time.Millisecond, 400 * time.Millisecond

// watch waits for the model's first call, gives it a moment for any it
// makes at the same time, then stops the run and returns them. It returns
// nil when the run ends without one.
func (t *toolFiles) watch(ctx context.Context, stop func()) []ToolCall {
	tick := time.NewTicker(toolPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		if !t.called() {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(toolSettle):
		}
		calls := t.read()
		stop()
		return calls
	}
}
