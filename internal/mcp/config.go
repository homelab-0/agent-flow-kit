// Package mcp keeps one list of MCP servers (~/.config/afk/mcp.toml) and
// writes it into each agent CLI's own MCP config, in that CLI's format.
//
// It works the way the skills sync does: every change is planned, made
// under a lock, backed up, written beside the old file and renamed into
// place, verified, and rolled back if any step fails. AFK only changes
// entries it wrote itself. A server you added to a CLI by hand is never
// touched, and an entry AFK wrote that you then edited is left alone until
// you say which copy wins.
//
// No secret is written to a CLI's config: a server's bearer token and
// environment are names of environment variables, written into each CLI's
// config as that CLI's own variable reference (${NAME}, {env:NAME}, ...).
// A bearer kept elsewhere (afk:, op://, ...) is read by AFK when it starts
// a CLI and set in that CLI's environment only (TokenVar).
package mcp

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/homelab-0/agent-flow-kit/internal/config"
)

// File is mcp.toml.
type File struct {
	Defaults struct {
		Via string `toml:"via"`
	} `toml:"defaults"`
	Servers []ServerConfig `toml:"server"`
}

// ServerConfig is one [[server]] as written.
type ServerConfig struct {
	Name string `toml:"name"`
	// Via is "stdio", "http", or the id of a [gateway.<id>] in
	// config.toml whose MCP endpoint serves it.
	Via string `toml:"via"`
	// URL is the server's address (via = "http"). Through a gateway it
	// may be left out: the gateway's MCP endpoint, or Path on its host.
	URL  string `toml:"url"`
	Path string `toml:"path"`
	// Command runs a stdio server: program and arguments.
	Command []string `toml:"command"`
	// Env names environment variables the server needs. Each CLI is told
	// to pass them through; their values are never read or written.
	Env []string `toml:"env"`
	// Bearer is where the token sent as "Authorization: Bearer ..." to an
	// HTTP server is: "env:NAME", the variable each CLI reads, or any other
	// secret reference (afk:mcp.<name>, op://...), which AFK reads and
	// hands only to the CLIs it starts, in the variable TokenVar(name).
	Bearer string `toml:"bearer"`
	// Harnesses is "all" (the default) or a list of CLI names.
	Harnesses any `toml:"harnesses"`
}

// Server is a server ready to write.
type Server struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"` // http or stdio
	Via       string   `json:"via"`  // http, stdio or a gateway id
	URL       string   `json:"url,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Env       []string `json:"env,omitempty"`
	BearerEnv string   `json:"bearer_env,omitempty"`
	// BearerRef is the reference AFK reads the token from and sets
	// BearerEnv to when it starts a CLI; empty for an env: bearer, which
	// the CLI reads from its own environment.
	BearerRef string `json:"bearer_ref,omitempty"`
	// All is true for harnesses = "all"; else Harnesses lists them.
	All       bool     `json:"all"`
	Harnesses []string `json:"harnesses,omitempty"`
}

// For reports whether mcp.toml gives the server to a CLI.
func (s Server) For(harness string) bool {
	if s.All {
		return true
	}
	for _, h := range s.Harnesses {
		if h == harness {
			return true
		}
	}
	return false
}

var (
	reName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reVar  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidName reports whether s can name a server in every CLI's config.
func ValidName(s string) bool { return reName.MatchString(s) }

// Load reads mcp.toml. A missing file is an empty list. gateways maps a
// gateway id to its MCP endpoint, for servers reached through one.
func Load(path string, gateways map[string]string) ([]Server, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := toml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var out []Server
	seen := map[string]bool{}
	tokenVar := map[string]string{} // TokenVar -> the server it's for
	for i, c := range f.Servers {
		s, err := resolve(c, f.Defaults.Via, gateways)
		if err != nil {
			name := c.Name
			if name == "" {
				name = fmt.Sprintf("#%d", i+1)
			}
			return nil, fmt.Errorf("%s: server %s: %w", path, name, err)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("%s: server %s is listed twice", path, s.Name)
		}
		seen[s.Name] = true
		if s.BearerRef != "" {
			// a-b and a_b would share AFK_MCP_A_B_TOKEN and get each
			// other's token.
			if other, ok := tokenVar[s.BearerEnv]; ok {
				return nil, fmt.Errorf("%s: servers %s and %s would both get their token in %s; rename one", path, other, s.Name, s.BearerEnv)
			}
			tokenVar[s.BearerEnv] = s.Name
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func resolve(c ServerConfig, defVia string, gateways map[string]string) (Server, error) {
	s := Server{Name: c.Name, Via: c.Via, Env: c.Env}
	if !ValidName(c.Name) {
		return s, fmt.Errorf("name %q must be lowercase letters, digits, - and _", c.Name)
	}
	for _, e := range c.Env {
		if !reVar.MatchString(e) {
			return s, fmt.Errorf("env %q is not a variable name (give names, never values)", e)
		}
	}
	if s.Via == "" {
		switch {
		case len(c.Command) > 0:
			s.Via = "stdio"
		case c.URL != "":
			s.Via = "http"
		default:
			s.Via = defVia
		}
	}
	switch s.Via {
	case "":
		return s, errors.New("needs a command, a url, or via = a gateway")
	case "stdio":
		if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" {
			return s, errors.New("a stdio server needs command = [program, args...]")
		}
		s.Kind, s.Command, s.Args = "stdio", c.Command[0], c.Command[1:]
	default:
		s.Kind = "http"
		u := c.URL
		if s.Via != "http" {
			base, ok := gateways[s.Via]
			if !ok {
				return s, fmt.Errorf("via %q is not stdio, http or a gateway in config.toml", s.Via)
			}
			if u == "" {
				u = base
				if c.Path != "" {
					// The path replaces the endpoint's, on the same host.
					if bu, err := url.Parse(base); err == nil {
						bu.Path, bu.RawQuery = "/"+strings.TrimLeft(c.Path, "/"), ""
						u = bu.String()
					}
				}
			}
		}
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
			return s, fmt.Errorf("url %q must be http(s)://host/...", u)
		}
		if pu.User != nil {
			return s, errors.New("the url must not hold a user or password; use bearer = \"env:NAME\"")
		}
		s.URL = u
	}
	if s.Kind == "http" && len(c.Env) > 0 {
		return s, errors.New("env is for stdio servers; an http server takes bearer")
	}
	if c.Bearer != "" {
		if s.Kind != "http" {
			return s, errors.New("bearer is for http servers")
		}
		if name, ok := strings.CutPrefix(c.Bearer, "env:"); ok {
			if !reVar.MatchString(name) {
				return s, errors.New(`bearer = "env:NAME" names a variable: letters, digits and _`)
			}
			if strings.HasPrefix(name, "AFK_MCP_") && strings.HasSuffix(name, "_TOKEN") {
				return s, fmt.Errorf("bearer = \"env:%s\": AFK sets AFK_MCP_*_TOKEN variables itself; keep the token in AFK (afk:mcp.%s) or name another variable", name, c.Name)
			}
			s.BearerEnv = name
		} else if _, err := config.ParseSecretRef(c.Bearer); err == nil {
			s.BearerEnv, s.BearerRef = TokenVar(s.Name), c.Bearer
		} else {
			return s, errors.New(`bearer is where the token is (afk:mcp.<name>, op://vault/item/field, env:NAME and the other references), never the token`)
		}
	}
	switch h := c.Harnesses.(type) {
	case nil:
		s.All = true
	case string:
		if h != "all" && h != "all-supported" {
			return s, fmt.Errorf("harnesses = %q: use \"all\" or a list", h)
		}
		s.All = true
	case []any:
		for _, x := range h {
			n, ok := x.(string)
			if !ok || n == "" {
				return s, errors.New("harnesses must be a list of CLI names")
			}
			s.Harnesses = append(s.Harnesses, n)
		}
	default:
		return s, errors.New(`harnesses must be "all" or a list of CLI names`)
	}
	return s, nil
}

// TokenVar is the variable AFK sets to a server's token in the CLIs it
// starts, when the token is kept somewhere other than a variable:
// AFK_MCP_<NAME>_TOKEN, the name upper-cased with anything else as _.
func TokenVar(server string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(server) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "AFK_MCP_" + b.String() + "_TOKEN"
}

// Gateways is each config.toml gateway's MCP endpoint: its mcp setting,
// else /mcp on its host.
func Gateways(s config.Settings) map[string]string {
	out := map[string]string{}
	for name, g := range s.Gateways {
		switch {
		case g.MCP != "":
			out[name] = g.MCP
		case g.URL != "":
			if u, err := url.Parse(g.URL); err == nil {
				out[name] = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/mcp"}).String()
			}
		}
	}
	return out
}

// synced are the servers in mcp.toml that AFK has written into harness's
// config and that aren't turned off there.
func (e Env) synced(harness string) ([]Server, error) {
	servers, err := Load(e.Config, e.Gateways)
	if err != nil {
		return nil, err
	}
	st, err := e.load()
	if err != nil {
		return nil, err
	}
	var out []Server
	for _, s := range servers {
		if !s.For(harness) || contains(st.Off[s.Name], harness) {
			continue
		}
		if _, ok := st.Managed[key(harness, s.Name)]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// TokenRefs are the variables to set, and the references to read them
// from, for the servers whose token AFK reads itself and that AFK has
// written into harness's config: a server turned off for that CLI, not
// synced yet, or one the CLI can't take gets no token.
func (e Env) TokenRefs(harness string) (map[string]string, error) {
	servers, err := e.synced(harness)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range servers {
		if s.BearerRef != "" {
			out[s.BearerEnv] = s.BearerRef
		}
	}
	return out, nil
}

// EnvVars are the variables harness reads from its own environment for
// the servers AFK has synced into its config: each server's env and an
// env: bearer.
func (e Env) EnvVars(harness string) (map[string]bool, error) {
	servers, err := e.synced(harness)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, s := range servers {
		for _, v := range s.Env {
			out[v] = true
		}
		if s.BearerEnv != "" && s.BearerRef == "" {
			out[s.BearerEnv] = true
		}
	}
	return out, nil
}
