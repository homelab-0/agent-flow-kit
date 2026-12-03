package core

import (
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
)

// mcpNeed is what a prompt asks of the MCP servers in mcp.toml: the
// servers it names, and which of the CLIs in list have every one of them
// in their own MCP config (AFK's entry, or one of your own by that name).
type mcpNeed struct {
	Named []string
	Have  []string
}

// squash is a name with only its letters and digits, lower case, so
// "Open Connector" in a prompt finds the server open-connector.
func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// minNamed is the shortest server name looked for in a prompt: a shorter
// one ("db", "git") is found inside ordinary words.
const minNamed = 5

// mcpNeeds finds the mcp.toml servers a prompt names and the CLIs in list
// that have them. A prompt that names none, or a broken mcp.toml, needs
// nothing.
func (c *Core) mcpNeeds(prompt string, list []string) mcpNeed {
	p := squash(prompt)
	if p == "" {
		return mcpNeed{}
	}
	e, ok := c.mcpEnv()
	if !ok {
		return mcpNeed{}
	}
	var targets []mcp.Target
	for _, h := range list {
		m, ok := harness.ManifestFor(h)
		if !ok {
			continue
		}
		if f := m.MCPFile(c.Harness); f != "" {
			targets = append(targets, mcp.Target{Harness: h, File: f, Format: m.MCP.Format})
		}
	}
	st, err := e.Scan(targets)
	if err != nil {
		return mcpNeed{}
	}
	var need mcpNeed
	has := map[string]int{}
	for _, row := range st.Rows {
		k := squash(row.Name)
		if !row.Listed || len(k) < minNamed || !strings.Contains(p, k) {
			continue
		}
		need.Named = append(need.Named, row.Name)
		for h, cell := range row.Cells {
			switch cell {
			case mcp.Synced, mcp.Drifted, mcp.Conflict:
				has[h]++
			}
		}
	}
	if len(need.Named) == 0 {
		return mcpNeed{}
	}
	for _, h := range list {
		if has[h] == len(need.Named) {
			need.Have = append(need.Have, h)
		}
	}
	return need
}

// note says what the servers a prompt names did to the route, for its
// reason; "" when it names none.
func (n mcpNeed) note(list []string) string {
	if len(n.Named) == 0 {
		return ""
	}
	names := strings.Join(n.Named, ", ")
	if len(n.Have) == 0 {
		return "the prompt names the MCP server " + names + ", which none of " + strings.Join(list, ", ") + " has set up (afk mcp sync adds it)"
	}
	if len(n.Have) == len(list) {
		return "the prompt names the MCP server " + names + ", which every CLI here has"
	}
	verb := " has it"
	if len(n.Have) > 1 {
		verb = " have it"
	}
	return "the prompt names the MCP server " + names + ": only " + strings.Join(n.Have, ", ") + verb
}
