package core

import (
	"regexp"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
)

// mcpNeed is what a prompt asks of the MCP servers in mcp.toml: the
// servers it names, and which of the CLIs looked at have every one of
// them in their own MCP config (AFK's entry, or one of your own by that
// name).
type mcpNeed struct {
	Named []string
	Have  []string
	// Looked are the CLIs whose configs were read.
	Looked []string
}

// reMCPContext is a prompt that talks about a tool server, which a server
// name must come with to count: "fix the memory leak" names no server
// called memory, "use the memory MCP" does.
var reMCPContext = regexp.MustCompile(`(^|[^a-z])(mcp|connectors?|connections?|tools?|servers?)([^a-z]|$)`)

var reNameSep = regexp.MustCompile(`[^a-z0-9]+`)

// minNamed is the shortest server name looked for in a prompt: a shorter
// one ("db", "git") is found inside ordinary words.
const minNamed = 5

// namedIn says whether a prompt (lower case) names a server: its name as
// whole words, its parts joined by a space, dash, underscore or dot or by
// nothing ("Open Connector", "open-connector", "openconnector"). The
// prompt must also talk about a tool server, or call the server as
// name.tool.
func namedIn(p, name string) bool {
	parts := reNameSep.Split(strings.ToLower(name), -1)
	var keep []string
	n := 0
	for _, s := range parts {
		if s != "" {
			keep = append(keep, regexp.QuoteMeta(s))
			n += len(s)
		}
	}
	if n < minNamed {
		return false
	}
	re := regexp.MustCompile(`(^|[^a-z0-9])(` + strings.Join(keep, `[-_. ]?`) + `)([^a-z0-9]|$)`)
	loc := re.FindStringSubmatchIndex(p)
	if loc == nil {
		return false
	}
	if reMCPContext.MatchString(p) {
		return true
	}
	// name.tool: called as a tool of that server.
	end := loc[5]
	return end+1 < len(p) && p[end] == '.' && p[end+1] >= 'a' && p[end+1] <= 'z'
}

// mcpNeeds finds the mcp.toml servers a prompt names and the CLIs in list
// that have them. A prompt that names none, or a broken mcp.toml, needs
// nothing. The CLIs' own files are read only when a server is named.
func (c *Core) mcpNeeds(prompt string, list []string) mcpNeed {
	p := strings.ToLower(prompt)
	if strings.TrimSpace(p) == "" {
		return mcpNeed{}
	}
	e, ok := c.mcpEnv()
	if !ok {
		return mcpNeed{}
	}
	servers, err := mcp.Load(e.Config, e.Gateways)
	if err != nil {
		return mcpNeed{}
	}
	named := map[string]bool{}
	for _, s := range servers {
		if namedIn(p, s.Name) {
			named[s.Name] = true
		}
	}
	if len(named) == 0 {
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
	need := mcpNeed{Looked: list}
	has := map[string]int{}
	for _, row := range st.Rows {
		if !row.Listed || !named[row.Name] {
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

// note says what the servers a prompt names mean for a route on the CLIs
// in list (one, when a CLI was named); "" when it names none.
func (n mcpNeed) note(list []string) string {
	if len(n.Named) == 0 {
		return ""
	}
	names := strings.Join(n.Named, ", ")
	head := "the prompt names the MCP server " + names
	in := func(h string) bool {
		for _, x := range n.Have {
			if x == h {
				return true
			}
		}
		return false
	}
	switch {
	case len(n.Have) == 0:
		return head + ", which none of " + strings.Join(n.Looked, ", ") + " has set up (afk mcp sync adds it)"
	case len(list) == 1 && !in(list[0]):
		return head + ", which " + list[0] + " doesn't have; " + strings.Join(n.Have, ", ") + " " + plural(len(n.Have), "has", "have") + " it"
	case len(list) == 1:
		return head + ", which " + list[0] + " has"
	case len(n.Have) == len(n.Looked):
		return head + ", which every CLI here has"
	}
	return head + ": only " + strings.Join(n.Have, ", ") + " " + plural(len(n.Have), "has", "have") + " it"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
