package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A prompt that names an MCP server is routed to a CLI that has it in its
// own MCP config, and the route says so. One that names none is routed
// as before.
func TestAPromptThatNamesAnMCPServerGoesToACLIThatHasIt(t *testing.T) {
	c := rulesCore(t, "")
	dir := filepath.Dir(config.PathsFor(c.Home, c.Getenv).Config)
	writeFile(t, filepath.Join(dir, "mcp.toml"), "[[server]]\nname = \"open-connector\"\nurl = \"https://connector.example/mcp\"\nbearer = \"env:CONNECTOR_TOKEN\"\n")
	// Codex has an entry of its own by that name; no other CLI has one.
	writeFile(t, filepath.Join(c.Home, ".codex", "config.toml"), "[mcp_servers.open-connector]\nurl = \"https://connector.example/mcp\"\n")
	ctx := context.Background()

	ex, err := c.Explain(ctx, engine.RouteFlags{Harness: "", Task: "coding"}, "fix the failing test")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ex.Choice.Reason, "MCP server") {
		t.Errorf("a prompt naming no server: %s", ex.Choice.Reason)
	}

	ex, err = c.Explain(ctx, engine.RouteFlags{}, "Using your existing Open Connector connection, call approval_relay.request_approval")
	if err != nil {
		t.Fatal(err)
	}
	if ex.Choice.Harness != "codex" {
		t.Fatalf("route %s / %s, want codex", ex.Choice.Harness, ex.Choice.Model)
	}
	if ex.Task != "quick" || ex.Choice.Effort != "low" {
		t.Errorf("task %s, effort %s", ex.Task, ex.Choice.Effort)
	}
	if !strings.Contains(ex.Choice.Reason, "the prompt names the MCP server open-connector: only codex has it") {
		t.Errorf("reason: %s", ex.Choice.Reason)
	}
}

// When no CLI has the server, the route isn't narrowed to nothing: it
// says none has it.
func TestAnMCPServerNoCLIHasIsSaid(t *testing.T) {
	c := rulesCore(t, "")
	dir := filepath.Dir(config.PathsFor(c.Home, c.Getenv).Config)
	writeFile(t, filepath.Join(dir, "mcp.toml"), "[[server]]\nname = \"open-connector\"\nurl = \"https://connector.example/mcp\"\n")
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "use open-connector to list my vaults")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ex.Choice.Reason, "which none of") || !strings.Contains(ex.Choice.Reason, "afk mcp sync adds it") {
		t.Errorf("reason: %s", ex.Choice.Reason)
	}
}

func TestShortServerNamesAreNotLookedFor(t *testing.T) {
	if len(squash("db")) >= minNamed || squash("Open Connector") != "openconnector" {
		t.Fatal("squash")
	}
}

// The explain document carries the note, and offers no CLI without the
// server as an alternative.
func TestExplainOffersOnlyTheCLIsWithTheServer(t *testing.T) {
	c := rulesCore(t, "")
	dir := filepath.Dir(config.PathsFor(c.Home, c.Getenv).Config)
	writeFile(t, filepath.Join(dir, "mcp.toml"), "[[server]]\nname = \"open-connector\"\nurl = \"https://connector.example/mcp\"\n")
	writeFile(t, filepath.Join(c.Home, ".codex", "config.toml"), "[mcp_servers.open-connector]\nurl = \"https://connector.example/mcp\"\n")
	ex, err := c.Explain(context.Background(), engine.RouteFlags{}, "call the open connector mcp")
	if err != nil {
		t.Fatal(err)
	}
	if ex.MCPNote != "the prompt names the MCP server open-connector: only codex has it" {
		t.Errorf("mcp_note = %q", ex.MCPNote)
	}
	for _, r := range ex.ByHarness {
		if r.Harness != "codex" {
			t.Errorf("offered %s / %s, which lacks the server", r.Harness, r.Model)
		}
	}
}
