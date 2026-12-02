package core

import (
	"path/filepath"
	"sort"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/mcp"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
)

// ownSecretVars are the variables that hold AFK's own secrets and are set
// right now: the gateway key ($AFK_GATEWAY_KEY, or the variable
// AFK_GATEWAY_KEY_ENV names), every config.toml gateway's key =
// "env:NAME" and every benchmark source's, unless mcp.toml hands the same
// variable to the CLI for a server. A CLI has no use for them: a gateway launch gets its key as
// ANTHROPIC_AUTH_TOKEN, copied before anything is removed. Left in place,
// any command the agent runs could read a key that works on every model
// behind the gateway, so a launch removes them. AFK_KEEP_SECRETS=1 leaves
// the environment alone, for a CLI that calls afk itself.
//
// A vendor's own variable is never in the list, whatever config names: the
// CLI may need it, and what a CLI does with its own credentials is yours
// to decide.
func (c *Core) ownSecretVars() []string {
	if truthyEnv(c.getenv("AFK_KEEP_SECRETS")) {
		return nil
	}
	names := map[string]bool{"AFK_GATEWAY_KEY": true}
	if v := c.getenv("AFK_GATEWAY_KEY_ENV"); v != "" {
		names[v] = true
	}
	if s, err := c.LoadSettings(""); err == nil {
		for _, g := range s.Gateways {
			if ref, err := config.ParseSecretRef(g.Key); err == nil && ref.Kind == "env" {
				names[ref.Arg] = true
			}
		}
		// A benchmark source's key is AFK's too: the CLI never sends it.
		for _, b := range s.BenchCustom {
			if ref, err := config.ParseSecretRef(b.Key); err == nil && ref.Kind == "env" {
				names[ref.Arg] = true
			}
		}
	}
	// A variable mcp.toml hands to a CLI (a server's env, or its bearer =
	// "env:NAME") stays: the CLI reads it for that server.
	for n := range c.mcpEnvVars() {
		if n != "AFK_GATEWAY_KEY" {
			delete(names, n)
		}
	}
	var out []string
	for n := range names {
		if gatewayKeyVarOK(n) && c.getenv(n) != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func truthyEnv(v string) bool { return v == "true" || v == "1" }

// mcpEnvVars are the variables mcp.toml's servers read from a CLI's
// environment.
func (c *Core) mcpEnvVars() map[string]bool {
	out := map[string]bool{}
	s, err := c.LoadSettings("")
	if err != nil {
		return out
	}
	servers, err := mcp.Load(filepath.Join(config.PathsFor(c.Home, c.getenv).Dir, "mcp.toml"), mcp.Gateways(s))
	if err != nil {
		return out
	}
	for _, sv := range servers {
		for _, e := range sv.Env {
			out[e] = true
		}
		if sv.BearerEnv != "" && sv.BearerRef == "" {
			out[sv.BearerEnv] = true
		}
	}
	return out
}

// mcpTokenRefs are the MCP server tokens AFK reads for a CLI it starts:
// each server in mcp.toml that AFK has synced into the CLI's config with a
// bearer kept in a secret store (afk:, op://, ...), as variable ->
// reference. The value is read right before the CLI starts and is set in
// its environment alone, never in a CLI's config file. A broken mcp.toml
// adds nothing here; afk mcp and afk secret doctor say what is wrong.
func (c *Core) mcpTokenRefs(harness string) map[string]string {
	s, err := c.LoadSettings("")
	if err != nil {
		return nil
	}
	e := mcp.Env{
		Config:   filepath.Join(config.PathsFor(c.Home, c.getenv).Dir, "mcp.toml"),
		State:    filepath.Join(statedir.Dir(c.Home, c.getenv), "mcp.json"),
		Gateways: mcp.Gateways(s),
	}
	refs, err := e.TokenRefs(harness)
	if err != nil {
		return nil
	}
	return refs
}
