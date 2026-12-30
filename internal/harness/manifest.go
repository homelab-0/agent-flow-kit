package harness

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// Manifest is one harness described as data: what it is called, how it is
// found and signed in to, and the flags that give each AFK permission mode.
// The defaults are embedded (manifests/*.toml); a file of the same name in
// ~/.config/afk/harnesses/ overrides the fields it sets.
type Manifest struct {
	Name       string   `toml:"name"`
	Display    string   `toml:"display"`
	Vendor     string   `toml:"vendor"`
	Bins       []string `toml:"bins"`
	NPMPackage string   `toml:"npm_package"`
	Efforts    []string `toml:"efforts"`
	EffortFlag string   `toml:"effort_flag"`
	SelfUpdate string   `toml:"self_update"`
	// LoginNote is shown instead of a login command when signing in has
	// no single command ("pi (then /login)").
	LoginNote string `toml:"login_note"`
	// PolicyURL is the vendor's own page on what its plan may be used
	// for, which afk safety links; PolicyChecked says when the link was
	// last checked.
	PolicyURL     string    `toml:"policy_url"`
	PolicyChecked string    `toml:"policy_checked"`
	Models        []string  `toml:"models"` // hints, not a list AFK routes from
	Auth          Auth      `toml:"auth"`
	ModelList     ModelList `toml:"model_list"`
	Stream        Stream    `toml:"stream"`
	// Nested is what to take out of the environment when AFK itself was
	// started by this harness (an agent running afk in its shell).
	Nested Nested `toml:"nested"`
	// Context is what AFK can set so the CLI keeps a session whole.
	Context ContextCtl `toml:"context"`
	// Completion is how afk serve offers a caller's own tools to the CLI.
	Completion Completion `toml:"completion"`
	// Pictures is how a one-shot run is given pictures.
	Pictures Pictures `toml:"pictures"`
	Session  Session  `toml:"session"`
	Modes    Modes    `toml:"modes"`
	Skills   Skills   `toml:"skills"`
	MCP      MCP      `toml:"mcp"`
	// Instructions is which files in a repository the harness reads as
	// the project's instructions.
	Instructions Instructions `toml:"instructions"`
	// Subagents is how the harness lets a sub-agent's model be chosen,
	// for afk advise.
	Subagents Subagents `toml:"subagents"`
	// Files are the harness's own files outside any repository (global
	// instructions, sub-agent definitions, a persona and its settings
	// file), which AFK shows and edits where they are.
	Files Files `toml:"files"`
	// Extensions are its hooks, plugins, commands and the like, and
	// where it keeps them (package harnessfiles lists and switches them).
	Extensions []Extension `toml:"extensions"`
	// Install are the vendor's own ways to install the harness, in the
	// order the vendor's documentation gives them.
	Install []Install `toml:"install"`
}

// Nested describes the variables a harness sets for the programs it
// starts. A CLI that AFK runs from inside such a session would take them
// for its own: the parent's session id, its messaging socket, its account.
type Nested struct {
	// Marker is the variable that says AFK was started by the harness.
	Marker string `toml:"marker"`
	// Drop are the variables to take out then: names, or a prefix ending
	// in *. Keep are the names left in whatever Drop says: settings a
	// person sets themselves, such as where the CLI's config is.
	Drop []string `toml:"drop"`
	Keep []string `toml:"keep"`
}

// ScrubNested is env without the variables a parent session of this
// harness set, when there is one. It returns env itself otherwise.
func (m Manifest) ScrubNested(env []string) []string {
	n := m.Nested
	if n.Marker == "" || len(n.Drop) == 0 {
		return env
	}
	inside := false
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == n.Marker && v != "" {
			inside = true
		}
	}
	if !inside {
		return env
	}
	match := func(names []string, k string) bool {
		for _, n := range names {
			if p, ok := strings.CutSuffix(n, "*"); ok && strings.HasPrefix(k, p) || n == k {
				return true
			}
		}
		return false
	}
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if match(n.Drop, k) && !match(n.Keep, k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// Install is one way a vendor says to install its CLI.
type Install struct {
	// Method is script (a script the vendor serves, which AFK downloads
	// and shows before it is run), npm, brew or winget.
	Method string `toml:"method"`
	// OS are the systems the way works on, as Go names them (linux,
	// darwin, windows). Left out: any.
	OS []string `toml:"os"`
	// URL is where a script is served, Shell the program it is run with
	// (bash, sh or powershell) and Args what is passed to it.
	URL   string   `toml:"url"`
	Shell string   `toml:"shell"`
	Args  []string `toml:"args"`
	// Package is the package, formula, cask or id. For npm it defaults
	// to npm_package. Cask says a Homebrew package is a cask.
	Package string `toml:"package"`
	Cask    bool   `toml:"cask"`
	// Note is said beside the plan; Checked is what the entry was
	// checked against ("docs <date>").
	Note    string `toml:"note"`
	Checked string `toml:"checked"`
}

// InstallMethods are the ways AFK can install a harness.
var InstallMethods = []string{"script", "npm", "brew", "winget"}

// Tool is the program on PATH the way needs: the script's shell, or the
// package manager.
func (i Install) Tool() string {
	if i.Method == "script" {
		return i.Shell
	}
	return i.Method
}

// On reports whether the way works on the system.
func (i Install) On(goos string) bool {
	return len(i.OS) == 0 || slices.Contains(i.OS, goos)
}

// Installs are the ways to install the harness, in the vendor's order. A
// manifest that lists none but names an npm package has that one way.
func (m Manifest) Installs() []Install {
	out := make([]Install, 0, len(m.Install)+1)
	for _, i := range m.Install {
		if i.Method == "npm" && i.Package == "" {
			// A file of your own may list the npm way without the
			// package: it is the manifest's npm_package. With none
			// there is nothing to install.
			if i.Package = m.NPMPackage; i.Package == "" {
				continue
			}
		}
		out = append(out, i)
	}
	if len(out) == 0 && m.NPMPackage != "" {
		out = append(out, Install{Method: "npm", Package: m.NPMPackage})
	}
	return out
}

var (
	installPkgRE = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@/._+-]*$`)
	installArgRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

func (m Manifest) validateInstall(path string) error {
	// npm_package ends up on npm's command line, so it is a package
	// name and never an option.
	if m.NPMPackage != "" && !installPkgRE.MatchString(m.NPMPackage) {
		return fmt.Errorf("%s: npm_package must be a package name", path)
	}
	for n, i := range m.Install {
		at := fmt.Sprintf("%s: install %d", path, n+1)
		if !slices.Contains(InstallMethods, i.Method) {
			return fmt.Errorf("%s: method must be one of %s", at, strings.Join(InstallMethods, ", "))
		}
		for _, o := range i.OS {
			if !slices.Contains([]string{"linux", "darwin", "windows"}, o) {
				return fmt.Errorf("%s: os takes linux, darwin or windows", at)
			}
		}
		switch i.Method {
		case "script":
			u, err := url.Parse(i.URL)
			// The prefix is checked as the download checks it, so an
			// address taken here is one the download takes.
			if err != nil || !strings.HasPrefix(i.URL, "https://") || u.Host == "" || u.User != nil {
				return fmt.Errorf("%s: a script needs an https url", at)
			}
			if !slices.Contains([]string{"bash", "sh", "powershell"}, i.Shell) {
				return fmt.Errorf("%s: shell must be bash, sh or powershell", at)
			}
			// What follows the script are words such as a channel or
			// a version, never an option of the shell's or a path.
			for _, a := range i.Args {
				if !installArgRE.MatchString(a) {
					return fmt.Errorf("%s: args takes plain words such as stable or 2.1.89", at)
				}
			}
			if i.Package != "" || i.Cask {
				return fmt.Errorf("%s: a script has no package", at)
			}
		default:
			// The npm way may leave the package out: it is npm_package,
			// which a file of your own gets from the built-in manifest.
			if !(i.Method == "npm" && i.Package == "") && !installPkgRE.MatchString(i.Package) {
				return fmt.Errorf("%s: %s needs a package name", at, i.Method)
			}
			if i.URL != "" || i.Shell != "" || len(i.Args) > 0 {
				return fmt.Errorf("%s: url, shell and args are for a script", at)
			}
			if i.Cask && i.Method != "brew" {
				return fmt.Errorf("%s: cask is for brew", at)
			}
		}
		for _, w := range append([]string{i.Note, i.Checked}, i.Args...) {
			// These are printed beside the plan, so nothing in them
			// may move the cursor or start a new line.
			if strings.ContainsFunc(w, unicode.IsControl) {
				return fmt.Errorf("%s: a value has a newline or a control character", at)
			}
		}
	}
	return nil
}

// Instructions is which files at a repository's root a harness reads as
// the project's instructions (AGENTS.md, CLAUDE.md and the like), as its
// own documentation says. With no reads, AFK doesn't know and says so.
type Instructions struct {
	// Reads are the file names, relative to the repository root, in
	// groups. With pick "first" only the first group that has a file is
	// read (Claude Code reads AGENTS.md only when there is no CLAUDE.md);
	// with "all" (the default) every file is.
	Reads [][]string `toml:"reads"`
	Pick  string     `toml:"pick"`
	// Since is the CLI version a name started being read at, for names
	// an older install doesn't read.
	Since map[string]string `toml:"since"`
	// Include is how one of its files pulls in another, with {path} (and
	// {name}) where the other file goes: "@{path}". Empty when it can't.
	Include string `toml:"include"`
	// Writes is the file AFK writes for this CLI when it reads none that
	// carries the project's instructions. Empty: AFK writes none.
	Writes string `toml:"writes"`
	// Checked says what the table was checked against: a CLI version, or
	// "docs <date>" for its documentation as read on that day.
	Checked string `toml:"checked"`
}

// Known reports whether the manifest says what the harness reads.
func (i Instructions) Known() bool { return len(i.Reads) > 0 }

// SubagentWays are the ways a harness can be told a sub-agent's model:
// a model on the call that starts the sub-agent (tool), a model line in
// an agent definition file (agent-file), or a setting in its config
// (config).
var SubagentWays = []string{"tool", "agent-file", "config"}

// Subagents is how a harness starts a sub-agent on a model of its own
// choosing, as its documentation says. With no ways, AFK doesn't know
// how and says so; afk advise still answers with the model.
type Subagents struct {
	// Ways are the ways the model is given (SubagentWays).
	Ways []string `toml:"ways"`
	// Accepts are the only model names a sub-agent takes, when the
	// harness takes a fixed set (Claude Code's Agent tool takes sonnet,
	// opus or haiku). Empty: any model the CLI lists.
	Accepts []string `toml:"accepts"`
	// Names maps a model AFK routes to the name a sub-agent takes, by
	// glob pattern on the model ("claude-opus-*" = "opus"). A model no
	// pattern matches keeps its own name.
	Names map[string]string `toml:"names"`
	// Note is said with the advice: where the name goes.
	Note string `toml:"note"`
	// Checked says what this was checked against: a CLI version, or
	// "docs <date>".
	Checked string `toml:"checked"`
}

// Known reports whether the manifest says how sub-agents pick a model.
func (s Subagents) Known() bool { return len(s.Ways) > 0 }

// NameFor is the name a sub-agent of this harness takes for a model AFK
// routes to: the most specific pattern in Names that matches (the
// longest; equal lengths in sorted order), else the model's own name.
func (s Subagents) NameFor(model string) string {
	keys := make([]string, 0, len(s.Names))
	for k := range s.Names {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		if ok, err := pathpkg.Match(k, model); err == nil && ok {
			return s.Names[k]
		}
	}
	return model
}

// Name is the name a sub-agent takes for a route's model: the model's
// own, or else its canonical name's, whichever maps to a name the
// harness accepts. ok is false when the harness takes a fixed set and
// neither does. With no fixed set every model is taken, as NameFor
// gives it.
func (s Subagents) Name(model, canonical string) (string, bool) {
	n := s.NameFor(model)
	if len(s.Accepts) == 0 {
		return n, true
	}
	if slices.Contains(s.Accepts, n) {
		return n, true
	}
	if canonical != "" {
		if c := s.NameFor(canonical); slices.Contains(s.Accepts, c) {
			return c, true
		}
	}
	return n, false
}

// SettingsFormats are the settings file formats AFK can edit in place.
var SettingsFormats = []string{"json", "toml"}

// SettingKinds are the kinds of value a declared setting takes.
var SettingKinds = []string{"string", "bool", "int", "enum"}

// Files are where a harness keeps its own files outside a repository.
// Paths use the same "~/", "$NAME/..." and "|" rules as Skills.Dir,
// except that among plain alternatives the first that exists is taken
// (opencode.jsonc|opencode.json); an empty path means the harness has no
// such file, or AFK doesn't know it.
type Files struct {
	// Instructions is the global instruction file, read in every
	// project (~/.claude/CLAUDE.md, ~/.codex/AGENTS.md).
	Instructions string `toml:"instructions"`
	// Agents is the folder of user-level sub-agent definitions, one
	// Markdown file each; ProjectAgents is a repository's own folder.
	Agents        string `toml:"agents"`
	ProjectAgents string `toml:"project_agents"`
	// AgentsAlso are the other agent folders of an "a|b" Agents that
	// exist here too (OpenCode reads agents/ and agent/ both). Set by
	// FilesIn, never by a manifest.
	AgentsAlso []string `toml:"-" json:"-"`
	// Persona is a file that sets the agent's character (Hermes' SOUL.md).
	Persona string `toml:"persona"`
	// Settings is the harness's global settings file, in SettingsFormat.
	Settings       string `toml:"settings"`
	SettingsFormat string `toml:"settings_format"`
	// Setting is the short list of settings AFK understands and can
	// change. Anything else in the file is shown read-only.
	Setting []Setting `toml:"setting"`
	// Checked says what the paths and settings were checked against: a
	// CLI version, or "docs <date>".
	Checked string `toml:"checked"`
}

// Known reports whether the manifest names any file of the harness.
func (f Files) Known() bool {
	return f.Instructions != "" || f.Agents != "" || f.Persona != "" || f.Settings != ""
}

// Setting is one global setting a harness module declares.
type Setting struct {
	// Name is AFK's word for it (model, effort, permissions, ...).
	Name string `toml:"name" json:"name"`
	// Key is where it sits in the file: a dotted path in JSON
	// ("permissions.defaultMode"), a top-level key in TOML.
	Key string `toml:"key" json:"key"`
	// Kind is string, bool, int or enum.
	Kind string `toml:"kind" json:"kind"`
	// Values are an enum's choices.
	Values []string `toml:"values" json:"values,omitempty"`
	// Loosens are the values that let the CLI do more without asking;
	// setting one gets the same warning as afk trust.
	Loosens []string `toml:"loosens" json:"loosens,omitempty"`
	// Note says what it does, shown beside it.
	Note string `toml:"note" json:"note,omitempty"`
	// Flat says the key is one key with dots in its name, not a path:
	// Kiro CLI's cli.json holds "chat.defaultModel" as it is.
	Flat bool `toml:"flat" json:"flat,omitempty"`
}

// Path is the setting's key as a path of object keys.
func (s Setting) Path() []string {
	if s.Flat {
		return []string{s.Key}
	}
	return strings.Split(s.Key, ".")
}

// MCP is where a harness reads its user-level MCP servers. AFK writes the
// servers in mcp.toml there; an empty file means AFK doesn't manage them.
type MCP struct {
	// File is the config file, with the same "~/", "$NAME/..." and "|"
	// rules as Skills.Dir.
	File string `toml:"file"`
	// Format is how the file holds servers: claude-json, codex-toml,
	// opencode-json, gemini-json or copilot-json.
	Format string `toml:"format"`
	// Verified is the CLI version the file and format were checked
	// against ("" for one taken from the CLI's documentation).
	Verified string `toml:"verified"`
	// ProjectFile is where it reads a repository's own servers, relative
	// to the repository, in the same format. ".mcp.json" means it reads
	// the repository's .mcp.json itself.
	ProjectFile string `toml:"project_file"`
}

// MCPFormats are the MCP config formats AFK can write.
var MCPFormats = []string{"claude-json", "codex-toml", "opencode-json", "gemini-json", "copilot-json", "agy-json", "plain-json", "kimi-json", "grok-toml"}

// Skills is where a harness reads its user-level skills. AFK syncs its
// central skills there; an empty dir means AFK doesn't manage them.
type Skills struct {
	// Dir is the skills directory: "~/" is the home directory, and
	// "$NAME/..." uses that variable when it is set (else the rest
	// after the first "|": "$CODEX_HOME/skills|~/.codex/skills").
	Dir string `toml:"dir"`
	// ProjectDir is where it reads a repository's own skills, relative
	// to the repository root. ".agents/skills" means it reads AFK's
	// project source itself, so nothing is copied.
	ProjectDir string `toml:"project_dir"`
	// Format is how a skill is laid out: "skill-md" (a folder with a
	// SKILL.md), the only one so far.
	Format string `toml:"format"`
	// Verified is the CLI version the directory was checked against
	// ("" for one taken from the CLI's documentation).
	Verified string `toml:"verified"`
}

// Session is how a harness reopens one of its own sessions.
type Session struct {
	// Resume opens a past session in the CLI's own screen; the word
	// "{id}" stands for the session id.
	Resume []string `toml:"resume"`
	// Verified is the CLI version the command was checked against.
	Verified string `toml:"verified"`
	// Continue is what a one-shot run adds to carry on a session instead
	// of starting one: the words go into the run's command, with "{id}"
	// where the session id goes (Claude Code's "--resume {id}", Codex's
	// "resume {id}"). A CLI with none can't take a follow-up: each prompt
	// starts a new conversation there.
	Continue []string `toml:"continue"`
	// ContinueVerified is the CLI version Continue was checked against
	// ("" for one taken from the CLI's documentation).
	ContinueVerified string `toml:"continue_verified"`
}

// ModelList is how a harness says which models this account can use. AFK
// runs the command and reads the model names from its output; a harness
// with none is routed from the catalog alone.
type ModelList struct {
	// Command prints the models (the first word is the program).
	Command []string `toml:"command"`
	// Format is how to read the output: codex-json, grok-text, tsv or
	// lines.
	Format string `toml:"format"`
	// Verified is the CLI version the command was checked against.
	Verified string `toml:"verified"`
}

// Stream is how a one-shot run reports its answer while it is still being
// written, for afk serve's streamed answers. A harness with no format is
// answered in one piece when the run ends.
// Completion is how a one-shot run takes a caller's tools, for afk
// serve's tool calls: the CLI's own tools are switched off and the
// caller's are offered through an MCP server AFK starts for the call. A
// CLI without it answers text only, and a call with tools is refused.
type Completion struct {
	// Flags replace the permission mode's flags for such a run.
	// {mcp_config} is the path of the MCP config file AFK writes, in the
	// CLI's own format (Format).
	Flags []string `toml:"flags"`
	// Format is the MCP config file's format: claude-json is
	// {"mcpServers": {name: {command, args}}}.
	Format string `toml:"format"`
	// Checked is the version the flags were read from or run on.
	Checked string `toml:"checked"`
}

// CompletionFlags are the flags for a run offered the tools in the MCP
// config file at path, or nil when the CLI can't take them.
func (m Manifest) CompletionFlags(path string) []string {
	// claude-json is the one format AFK writes.
	if len(m.Completion.Flags) == 0 || m.Completion.Format != "claude-json" {
		return nil
	}
	out := make([]string, len(m.Completion.Flags))
	for i, f := range m.Completion.Flags {
		out[i] = strings.ReplaceAll(f, "{mcp_config}", path)
	}
	return out
}

// Pictures is how a one-shot run is given pictures, and which of the CLI's
// own models look at them. A CLI without it, or a model it doesn't name,
// isn't known to take pictures, which counts as no.
type Pictures struct {
	// Input is how they go in: claude-messages (messages on stdin, so a
	// run can also stay open for more) or files (a path for each).
	Input string `toml:"input"`
	// Flags are added to the run; for files, once for each picture, with
	// its path in place of {file}.
	Flags []string `toml:"flags"`
	// Models are the CLI's own models that take pictures, by glob pattern.
	Models []string `toml:"models"`
	// Checked is the CLI version this was checked against.
	Checked string `toml:"checked"`
}

// PictureInputs are the ways AFK can give a CLI pictures.
var PictureInputs = []string{"claude-messages", "files"}

// TakesPictures reports whether one of the CLI's own models, by any of its
// names, is known to take pictures.
func (p Pictures) TakesPictures(names ...string) bool {
	return p.Input != "" && slices.ContainsFunc(p.Models, func(pat string) bool {
		return slices.ContainsFunc(names, func(n string) bool { ok, _ := pathpkg.Match(pat, n); return ok })
	})
}

// ContextCtl is how the CLI is kept from compacting (summarising) a
// session on its own, for one launch, without changing its config.
type ContextCtl struct {
	// NoCompactEnv is set on every launch while session.no_compact is
	// on: the CLI's own variables that turn its auto-compaction off.
	NoCompactEnv map[string]string `toml:"no_compact_env"`
	// Verified is the CLI version this was checked against.
	Verified string `toml:"verified"`
}

type Stream struct {
	// Flags are added to a one-shot run that someone is listening to.
	Flags []string `toml:"flags"`
	// Format is how its output lines carry the text: claude-events (text
	// deltas in stream_event lines) or codex-items (one line per finished
	// message).
	Format string `toml:"format"`
	// Env is set for a run someone is listening to: the CLI's own
	// settings that suit a caller waiting on the other end, such as fewer
	// retries so a failure is reported while the caller can still act.
	Env map[string]string `toml:"env"`
	// Verified is the CLI version this was checked against.
	Verified string `toml:"verified"`
}

var envNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// StreamFormats are the streamed outputs AFK can read.
var StreamFormats = []string{"claude-events", "codex-items"}

// ResumeArgv is the command that reopens session id, without the program
// name; nil when the harness has none.
// An id that isn't one a CLI gives (session.ValidID) gets nil: it is
// passed as an argument, and must never read as an option.
func (m Manifest) ResumeArgv(id string) []string {
	if len(m.Session.Resume) < 2 || !session.ValidID(id) {
		return nil
	}
	out := make([]string, 0, len(m.Session.Resume)-1)
	for _, a := range m.Session.Resume[1:] {
		out = append(out, strings.ReplaceAll(a, "{id}", id))
	}
	return out
}

// ContinueArgv is what a one-shot run adds to carry on session id; nil
// when the harness can't, or id is not one a CLI gave.
func (m Manifest) ContinueArgv(id string) []string {
	if len(m.Session.Continue) == 0 || !session.ValidID(id) {
		return nil
	}
	out := make([]string, 0, len(m.Session.Continue))
	for _, a := range m.Session.Continue {
		out = append(out, strings.ReplaceAll(a, "{id}", id))
	}
	return out
}

// ModelListFormats are the model list outputs AFK can read.
var ModelListFormats = []string{"codex-json", "grok-text", "tsv", "lines"}

// ReadsAnswer reports whether the status command's answer is read from
// what it prints (a JSON field or words) rather than its exit code alone.
func (a Auth) ReadsAnswer() bool {
	return a.StatusJSON != "" || len(a.SignedIn) > 0 || len(a.SignedOut) > 0
}

// Auth is how a harness signs in. AFK only runs these commands and reads
// their exit code; it never reads the credentials they write.
type Auth struct {
	Login       []string `toml:"login"`
	DeviceLogin []string `toml:"device_login"`
	// Status is the CLI's own sign-in check. With nothing else set it
	// exits 0 when signed in and non-zero when not: only the exit code
	// counts. Some CLIs exit 0 either way; then their answer is read:
	// StatusJSON names a true/false field of the JSON it prints, or
	// SignedIn and SignedOut are words that mean each answer (SignedOut is
	// tried first, since "Not logged in" holds "logged in"). Output that
	// matches neither is no answer. The output is dropped once read.
	Status     []string `toml:"status"`
	StatusJSON string   `toml:"status_json"`
	SignedIn   []string `toml:"signed_in"`
	SignedOut  []string `toml:"signed_out"`
	// StatusVia, when set, says Status is another program's check of a
	// login the CLI falls back to (Copilot uses the GitHub CLI's login
	// when it has none of its own): "gh". It is asked only when the CLI
	// has no login of its own that AFK can see, a yes reads "signed in
	// via gh", and a no is no answer, since the CLI may have a login AFK
	// can't see.
	StatusVia string `toml:"status_via"`
	// Expiry is a command of the harness that reports when its login
	// expires, when it has one.
	Expiry []string `toml:"expiry"`
	// Errors are words in a failed run's output that mean the login is
	// gone.
	Errors []string `toml:"errors"`
	// APIKeyEnv are the variables that put a run of the harness on an
	// API key, billed per token, in place of the plan it is signed in
	// to. APIKeyWhen says when: "" or "always" whenever one is set,
	// "signed-out" only when the harness has no saved sign-in (the saved
	// one wins). APIKeyRuns names the command that reads the key when
	// not every run of the harness does ("codex exec").
	// APIKeyChecked says what that was checked against.
	APIKeyEnv     []string `toml:"api_key_env"`
	APIKeyWhen    string   `toml:"api_key_when"`
	APIKeyRuns    string   `toml:"api_key_runs"`
	APIKeyChecked string   `toml:"api_key_checked"`
	// Remote is how the CLI signs in on a machine with no browser, for
	// AFK's sign-in relay ([auth.remote]).
	Remote Remote `toml:"remote"`
}

// Remote is a sign-in the CLI can finish without a browser on its own
// machine: it prints a link to open elsewhere and either a code to type
// on the vendor's page (device) or a prompt for the code the vendor's
// page shows (paste). AFK's relay runs Login on the server, passes on
// only a link whose host is in LinkHosts, and, for paste, types the
// code it is given into the CLI. The CLI writes its own login; AFK never
// reads it.
type Remote struct {
	Login []string `toml:"login"`
	// Kind is "device" or "paste".
	Kind string `toml:"kind"`
	// LinkHosts are the only hosts a link may point at; LinkPaths, when
	// set, the only paths.
	LinkHosts []string `toml:"link_hosts"`
	LinkPaths []string `toml:"link_paths"`
	// LinkAfter, when set, is the text the link comes after: a link
	// before it (an update notice, say) is never offered.
	LinkAfter string `toml:"link_after"`
	// CodeAfter is the text the device code follows, CodePattern what
	// the code looks like (default: groups of 4 or more capitals and
	// digits joined by dashes).
	CodeAfter   string `toml:"code_after"`
	CodePattern string `toml:"code_pattern"`
	// PastePattern, for a paste sign-in, is what the whole code someone
	// pastes must look like, and PasteHint what to tell them when it
	// doesn't: a CLI that finds a code cut short may wait for another
	// one rather than end.
	PastePattern string `toml:"paste_pattern"`
	PasteHint    string `toml:"paste_hint"`
	// Timeout is how long the whole sign-in may take (default 10m).
	Timeout string `toml:"timeout"`
	// Checked says what the output was checked against.
	Checked string `toml:"checked"`
}

// Offered reports whether the CLI has a sign-in the relay can run.
func (r Remote) Offered() bool { return len(r.Login) > 0 && len(r.LinkHosts) > 0 }

// DefaultCodePattern is what a device code looks like when the manifest
// doesn't say.
const DefaultCodePattern = `[A-Z0-9]{4,}(?:-[A-Z0-9]{4,})+`

// RemoteTimeout is how long a sign-in may take.
func (r Remote) RemoteTimeout() time.Duration {
	if d, err := time.ParseDuration(r.Timeout); err == nil && d > 0 {
		return d
	}
	return 10 * time.Minute
}

// Modes are the flags for each permission mode. A mode a harness can't do
// is left out; AFK then runs the next stricter mode it can do. Print, when
// set, replaces the table for one-shot (-p) runs.
type Modes struct {
	Verified string `toml:"verified"` // the CLI version the flags were checked against
	// Answer is stricter than read-only: the CLI only answers, with no
	// tools, no MCP servers, no skills and no hooks, so it can read none
	// of your files. afk serve runs a key that has no folder this way. A
	// CLI without it can't take such a call.
	Answer *[]string `toml:"answer"`
	// AnswerOnly, when set, is the versions of the CLI its answer flags
	// hold for, separated by spaces: they switch named tools off, so a
	// later version could bring a new tool they don't name. Another
	// version is refused answer mode until AFK (or an override) names it.
	AnswerOnly string `toml:"answer_only"`
	// OlderBefore, when set, is the first version the tables above hold
	// for. An installed CLI older than it runs with Older (and OlderPrint
	// for one-shot runs) in their place: flags that version doesn't know
	// would stop it from starting at all.
	OlderBefore string     `toml:"older_before"`
	Older       *ModeFlags `toml:"older"`
	OlderPrint  *ModeFlags `toml:"older_print"`
	ReadOnly    *[]string  `toml:"read-only"`
	Ask         *[]string  `toml:"ask"`
	Edits       *[]string  `toml:"edits"`
	Auto        *[]string  `toml:"auto"`
	Yolo        *[]string  `toml:"yolo"`
	Print       *ModeFlags `toml:"print"`
	// BypassFlags are other spellings of the yolo flag (aliases): given
	// through --pass, they make the run yolo too.
	BypassFlags []string `toml:"bypass_flags"`
	// DirFlags are the CLI's flags that choose another working directory;
	// yolo refuses them in --pass, because trust is checked where afk runs.
	DirFlags []string `toml:"dir_flags"`
	// UserConfig are the flags that keep the CLI to your own settings, so
	// it loads none from the directory it runs in (hooks, permission
	// rules, environment, MCP servers). AFK adds them to a one-shot run
	// in a directory you haven't trusted, where the CLI's own "trust this
	// folder?" question is never asked.
	UserConfig []string `toml:"user_config"`
	// ProjectConfig says when the CLI loads settings from the directory
	// it runs in: "trusted" when it does so only for a directory you
	// trusted in the CLI itself, "never" when it has none. "unknown" (or
	// nothing) means it may, and AFK says so when it can't stop it; an
	// override spells it "unknown" to undo a built-in "trusted".
	ProjectConfig string `toml:"project_config"`
	// ModeFlags are the CLI's other flags that change what it may do
	// without asking (its permission mode, sandbox, settings source or tool
	// allowlist). AFK sets the mode itself, so --pass refuses them unless
	// the run is yolo.
	ModeFlags []string `toml:"mode_flags"`
	// ConfigFlags take a key=value setting (Codex -c); ConfigKeys are the
	// settings among them that change the mode. --pass refuses those keys
	// (and any key below them) unless the run is yolo.
	ConfigFlags []string `toml:"config_flags"`
	ConfigKeys  []string `toml:"config_keys"`
}

// ModeFlags is a mode table without the version.
type ModeFlags struct {
	Answer   *[]string `toml:"answer"`
	ReadOnly *[]string `toml:"read-only"`
	Ask      *[]string `toml:"ask"`
	Edits    *[]string `toml:"edits"`
	Auto     *[]string `toml:"auto"`
	Yolo     *[]string `toml:"yolo"`
	// Notes says, per mode, what that mode does differently on this CLI
	// in a way the user should hear: shown where a fallback would be.
	Notes map[string]string `toml:"notes"`
}

// PermissionModes are AFK's modes, strictest first. answer is AFK's own,
// for afk serve; --mode doesn't offer it.
var PermissionModes = []string{"answer", "read-only", "ask", "edits", "auto", "yolo"}

// ModeRank is a mode's place in PermissionModes, -1 for an unknown mode.
func ModeRank(m string) int {
	for i, x := range PermissionModes {
		if x == m {
			return i
		}
	}
	return -1
}

func (f ModeFlags) get(mode string) (*[]string, bool) {
	var p *[]string
	switch mode {
	case "answer":
		p = f.Answer
	case "read-only":
		p = f.ReadOnly
	case "ask":
		p = f.Ask
	case "edits":
		p = f.Edits
	case "auto":
		p = f.Auto
	case "yolo":
		p = f.Yolo
	}
	return p, p != nil
}

func (m Modes) table(print bool) ModeFlags {
	if print && m.Print != nil {
		return *m.Print
	}
	return ModeFlags{Answer: m.Answer, ReadOnly: m.ReadOnly, Ask: m.Ask, Edits: m.Edits, Auto: m.Auto, Yolo: m.Yolo}
}

// HasModes reports whether the manifest says how to run the CLI in any
// mode (CLIs AFK doesn't launch have no table).
func (m Manifest) HasModes() bool {
	t := m.Modes.table(false)
	for _, mode := range PermissionModes {
		if _, ok := t.get(mode); ok {
			return true
		}
	}
	return false
}

// yoloRuns are the argument runs that turn on the CLI's yolo: its yolo
// flags from either table, and each bypass alias.
func (m Manifest) yoloRuns() [][]string {
	var runs [][]string
	for _, print := range []bool{false, true} {
		if f, ok := m.Modes.table(print).get("yolo"); ok && len(*f) > 0 {
			runs = append(runs, *f)
		}
	}
	for _, b := range m.Modes.BypassFlags {
		runs = append(runs, []string{b})
	}
	return runs
}

// matchAt reports how many arguments of pass, from i, are the run (as
// given, or as --flag=value for a one-flag run), or 0.
func matchAt(pass []string, i int, run []string) int {
	if i+len(run) > len(pass) {
		return 0
	}
	for j, x := range run {
		if pass[i+j] != x && !(len(run) == 1 && strings.HasPrefix(pass[i+j], x+"=")) {
			return 0
		}
	}
	return len(run)
}

// YoloIn reports whether pass holds the CLI's own yolo flags.
func (m Manifest) YoloIn(pass []string) bool {
	for i := range pass {
		for _, run := range m.yoloRuns() {
			if matchAt(pass, i, run) > 0 {
				return true
			}
		}
	}
	return false
}

// StripYolo is pass without the CLI's own yolo flags.
func (m Manifest) StripYolo(pass []string) []string {
	var out []string
	for i := 0; i < len(pass); {
		n := 0
		for _, run := range m.yoloRuns() {
			if n = matchAt(pass, i, run); n > 0 {
				break
			}
		}
		if n > 0 {
			i += n
			continue
		}
		out = append(out, pass[i])
		i++
	}
	return out
}

// DirIn is the first flag in pass that chooses another working directory,
// or "".
func (m Manifest) DirIn(pass []string) string {
	for _, x := range pass {
		for _, d := range m.Modes.DirFlags {
			if x == d || strings.HasPrefix(x, d+"=") || (len(d) == 2 && d[0] == '-' && d[1] != '-' && strings.HasPrefix(x, d) && len(x) > 2) {
				return d
			}
		}
	}
	return ""
}

// flagValue reports whether x is flag f, and the value attached to it
// (--flag=value, or -fvalue for a one-letter flag).
func flagValue(x, f string) (value string, attached, ok bool) {
	switch {
	case x == f:
		return "", false, true
	case strings.HasPrefix(x, f+"="):
		return x[len(f)+1:], true, true
	case len(f) == 2 && f[0] == '-' && f[1] != '-' && strings.HasPrefix(x, f) && len(x) > 2:
		return x[2:], true, true
	}
	return "", false, false
}

// ModeIn is the first argument in pass that would change the CLI's
// permission mode behind AFK's back: one of mode_flags, or a config_flags
// setting whose key is one of config_keys. "" when there is none. The
// CLI's yolo flags are YoloIn's.
func (m Manifest) ModeIn(pass []string) string {
	for i, x := range pass {
		for _, f := range m.Modes.ModeFlags {
			if _, _, ok := flagValue(x, f); ok {
				return f
			}
		}
		for _, f := range m.Modes.ConfigFlags {
			v, attached, ok := flagValue(x, f)
			if !ok {
				continue
			}
			if !attached {
				if i+1 >= len(pass) {
					continue
				}
				v = pass[i+1]
			}
			key, _, _ := strings.Cut(v, "=")
			key = strings.TrimSpace(key)
			for _, k := range m.Modes.ConfigKeys {
				if key == k || strings.HasPrefix(key, k+".") {
					return f + " " + key
				}
			}
		}
	}
	return ""
}

// CanAnswer is whether the CLI can run in answer mode: no tools, no MCP
// servers, no skills and no hooks.
func (m Manifest) CanAnswer(print bool) bool {
	_, has := m.Modes.table(print).get("answer")
	return has
}

// ForVersion is the manifest as it applies to an installed version: below
// modes.older_before, the older tables take the place of the current ones.
// A version AFK couldn't read gets the current tables.
func (m Manifest) ForVersion(version string) Manifest {
	v := semverRE.FindString(version)
	if m.Modes.OlderBefore == "" || v == "" || !VersionLess(v, m.Modes.OlderBefore) {
		return m
	}
	if o := m.Modes.Older; o != nil {
		m.Modes.Answer, m.Modes.ReadOnly, m.Modes.Ask, m.Modes.Edits, m.Modes.Auto, m.Modes.Yolo = o.Answer, o.ReadOnly, o.Ask, o.Edits, o.Auto, o.Yolo
	}
	if m.Modes.OlderPrint != nil {
		m.Modes.Print = m.Modes.OlderPrint
	}
	return m
}

// VersionLess compares dotted versions number by number. Only the digits
// a part starts with count, and a version with a suffix (2.1.277-rc.1)
// comes before the same version without one.
func VersionLess(a, b string) bool {
	core := func(v string) (nums []int, pre bool) {
		v = strings.TrimLeft(v, "vV")
		if i := strings.IndexAny(v, "-+"); i >= 0 {
			pre = v[i] == '-'
			v = v[:i]
		}
		for _, part := range strings.Split(v, ".") {
			n := 0
			for n < len(part) && part[n] >= '0' && part[n] <= '9' {
				n++
			}
			x, _ := strconv.Atoi(part[:n])
			nums = append(nums, x)
		}
		return nums, pre
	}
	as, apre := core(a)
	bs, bpre := core(b)
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x != y {
			return x < y
		}
	}
	return apre && !bpre
}

// EditsStepUp is the mode a run asked for edits takes when it runs in a
// throwaway worktree of its own and the CLI has no edits mode: auto, when
// the CLI has it. Elsewhere edits falls back to a stricter mode, which for
// a CLI such as Codex is a read-only sandbox that can change nothing; in
// the run's own worktree what auto writes stays on the run's branch until
// you merge it. yolo is never a step up.
func (m Manifest) EditsStepUp(print bool) (string, bool) {
	t := m.Modes.table(print)
	if _, has := t.get("edits"); has {
		return "", false
	}
	if _, has := t.get("auto"); has {
		return "auto", true
	}
	return "", false
}

// ModeFlags works out the flags for a requested mode. When the CLI can't
// do it, the next stricter mode it can do is used (never a looser one):
// mode is what runs and note says why it differs. ok is false when the CLI
// can do nothing as strict as asked.
func (m Manifest) ModeFlags(requested string, print bool) (flags []string, mode, note string, ok bool) {
	r := ModeRank(requested)
	if r < 0 {
		return nil, "", "", false
	}
	t := m.Modes.table(print)
	for i := r; i >= 0; i-- {
		if f, has := t.get(PermissionModes[i]); has {
			mode = PermissionModes[i]
			if mode != requested {
				note = fmt.Sprintf("%s: can't run in %s, running in %s", m.Name, requested, mode)
				// What that mode does differently matters as much here.
				if n := t.Notes[mode]; n != "" {
					note += " (" + n + ")"
				}
			} else if n := t.Notes[mode]; n != "" {
				note = m.Name + ": " + n
			}
			return append([]string{}, (*f)...), mode, note, true
		}
	}
	return nil, "", fmt.Sprintf("%s: can't run in %s or anything stricter", m.Name, requested), false
}

//go:embed manifests/*.toml
var embedded embed.FS

// order is the order harnesses are listed in.
var order = []string{"claude", "codex", "opencode", "grok", "agy", "gemini", "copilot", "cursor", "kiro", "qwen", "kimi", "pi", "devin"}

func loadEmbedded() map[string]Manifest {
	out := map[string]Manifest{}
	for _, n := range order {
		b, err := embedded.ReadFile("manifests/" + n + ".toml")
		if err != nil {
			panic("harness manifest missing: " + n)
		}
		m, err := parseManifest("manifests/"+n+".toml", b, true)
		if err == nil {
			err = m.Auth.validateStatus("manifests/" + n + ".toml")
		}
		if err == nil {
			err = m.Files.validate("manifests/" + n + ".toml")
		}
		if err == nil {
			err = validateExtensions(m.Extensions, "manifests/"+n+".toml")
		}
		if err != nil {
			panic(err)
		}
		out[n] = m
	}
	return out
}

func parseManifest(path string, b []byte, strict bool) (Manifest, error) {
	var m Manifest
	dec := toml.NewDecoder(bytes.NewReader(b))
	if strict {
		dec = dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&m); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, _ := de.Position()
			return m, fmt.Errorf("%s:%d: %s", path, row, de.Error())
		}
		var sm *toml.StrictMissingError
		if errors.As(err, &sm) && len(sm.Errors) > 0 {
			row, _ := sm.Errors[0].Position()
			return m, fmt.Errorf("%s:%d: %s is not a manifest field", path, row, strings.Join(sm.Errors[0].Key(), "."))
		}
		return m, fmt.Errorf("%s: %w", path, err)
	}
	// The files section isn't checked here: an override's is checked once
	// it is laid over the default (it may add only a setting to the
	// default's file), a built-in module's as it loads.
	return m, m.validate(path)
}

// validateStatus checks how a status command's answer is read. It runs on
// a built-in manifest and on an override once it is laid over its
// default, since an override may change only part of it.
func (a Auth) validateStatus(path string) error {
	if (a.StatusJSON != "" || len(a.SignedIn)+len(a.SignedOut) > 0 || a.StatusVia != "") && len(a.Status) < 2 {
		return fmt.Errorf("%s: auth.status_json, signed_in, signed_out and status_via need auth.status", path)
	}
	if a.StatusJSON != "" && len(a.SignedIn)+len(a.SignedOut) > 0 {
		return fmt.Errorf("%s: auth.status_json and signed_in/signed_out are two ways to read one answer; use one", path)
	}
	for _, w := range append(append([]string{}, a.SignedIn...), a.SignedOut...) {
		if strings.TrimSpace(w) == "" {
			return fmt.Errorf("%s: auth.signed_in and signed_out take words, not empty strings", path)
		}
	}
	return nil
}

func (m Manifest) validate(path string) error {
	if m.Name == "" {
		return fmt.Errorf("%s: name is required", path)
	}
	if err := m.validateInstall(path); err != nil {
		return err
	}
	if m.PolicyURL != "" {
		// It is printed for people to open, so it is a plain https
		// address of a sensible length, in printable ASCII: nothing a
		// terminal would act on, and no letter that only looks like
		// another.
		u, err := url.Parse(m.PolicyURL)
		plain := !strings.ContainsFunc(m.PolicyURL, func(r rune) bool { return r <= ' ' || r >= 0x7f })
		if err != nil || !plain || len(m.PolicyURL) > 300 || !strings.HasPrefix(m.PolicyURL, "https://") || u.Host == "" || u.User != nil {
			return fmt.Errorf("%s: policy_url must be an https address (printable ASCII, at most 300 characters)", path)
		}
	}
	if m.PolicyChecked != "" {
		if _, err := time.Parse("2006-01-02", m.PolicyChecked); err != nil {
			return fmt.Errorf("%s: policy_checked is a day (2026-12-04)", path)
		}
	}
	if err := m.Auth.Remote.validate(); err != nil {
		return fmt.Errorf("%s: auth.remote: %v", path, err)
	}
	for _, f := range [][]string{m.Auth.Login, m.Auth.DeviceLogin, m.Auth.Status, m.Auth.Expiry, m.Auth.Remote.Login} {
		if len(f) > 0 && strings.TrimSpace(f[0]) == "" {
			return fmt.Errorf("%s: an auth command needs a program", path)
		}
	}
	if w := m.Auth.APIKeyWhen; w != "" && w != "always" && w != "signed-out" {
		return fmt.Errorf("%s: auth.api_key_when is always or signed-out", path)
	}
	for _, v := range m.Auth.APIKeyEnv {
		if !envNameRE.MatchString(v) {
			return fmt.Errorf("%s: auth.api_key_env takes names of variables, such as ANTHROPIC_API_KEY", path)
		}
	}
	if strings.ContainsAny(m.Auth.APIKeyRuns, "\n\r") {
		return fmt.Errorf("%s: auth.api_key_runs is one line", path)
	}
	if r := m.Session.Resume; len(r) > 0 {
		if strings.TrimSpace(r[0]) == "" || !strings.Contains(strings.Join(r[1:], " "), "{id}") {
			return fmt.Errorf("%s: session.resume needs a program and {id}", path)
		}
	}
	if c := m.Session.Continue; len(c) > 0 && !strings.Contains(strings.Join(c, " "), "{id}") {
		return fmt.Errorf("%s: session.continue needs {id}", path)
	}
	if len(m.ModelList.Command) > 0 {
		if strings.TrimSpace(m.ModelList.Command[0]) == "" {
			return fmt.Errorf("%s: model_list.command needs a program", path)
		}
		// The command is run on the CLI AFK located, with the words after
		// the first as its arguments. Another program is never run for it.
		if len(m.ModelList.Command) < 2 {
			return fmt.Errorf("%s: model_list.command needs the CLI and at least one argument", path)
		}
		own := false
		for _, b := range m.Bins {
			own = own || b == m.ModelList.Command[0]
		}
		if !own {
			return fmt.Errorf("%s: model_list.command must start with one of this CLI's own names (%s)", path, strings.Join(m.Bins, ", "))
		}
		ok := false
		for _, f := range ModelListFormats {
			ok = ok || f == m.ModelList.Format
		}
		if !ok {
			return fmt.Errorf("%s: model_list.format must be one of %s", path, strings.Join(ModelListFormats, ", "))
		}
	}
	if f := m.Stream.Format; f != "" {
		ok := false
		for _, x := range StreamFormats {
			ok = ok || x == f
		}
		if !ok {
			return fmt.Errorf("%s: stream.format must be one of %s", path, strings.Join(StreamFormats, ", "))
		}
	}
	for _, a := range m.Stream.Flags {
		if !strings.HasPrefix(a, "-") || strings.ContainsAny(a, "\n\x00") {
			return fmt.Errorf("%s: stream.flags takes the CLI's own flags", path)
		}
	}
	for k, v := range m.Stream.Env {
		if !envNameRE.MatchString(k) || strings.ContainsAny(v, "\n\x00") {
			return fmt.Errorf("%s: stream.env takes variable names such as MAX_RETRIES", path)
		}
	}
	for k, v := range m.Context.NoCompactEnv {
		if !envNameRE.MatchString(k) || strings.ContainsAny(v, "\n\x00") {
			return fmt.Errorf("%s: context.no_compact_env takes variable names such as DISABLE_AUTO_COMPACT", path)
		}
	}
	if pic := m.Pictures; pic.Input != "" && !slices.Contains(PictureInputs, pic.Input) || pic.Input == "files" && !strings.Contains(strings.Join(pic.Flags, " "), "{file}") {
		return fmt.Errorf("%s: pictures.input must be one of %s, and files needs {file} in pictures.flags", path, strings.Join(PictureInputs, ", "))
	}
	switch m.Skills.Format {
	case "", "skill-md":
	default:
		return fmt.Errorf("%s: skills.format must be skill-md", path)
	}
	if d := m.Skills.ProjectDir; d != "" {
		c := filepath.ToSlash(filepath.Clean(d))
		if filepath.IsAbs(d) || strings.HasPrefix(d, "~") || c == "." || c == ".." || strings.HasPrefix(c, "../") {
			return fmt.Errorf("%s: skills.project_dir must be a folder inside the repository", path)
		}
	}
	if f := m.MCP.ProjectFile; f != "" {
		c := filepath.ToSlash(filepath.Clean(f))
		if filepath.IsAbs(f) || strings.HasPrefix(f, "~") || c == "." || c == ".." || strings.HasPrefix(c, "../") {
			return fmt.Errorf("%s: mcp.project_file must be a file inside the repository", path)
		}
	}
	if f := m.MCP.Format; f != "" {
		ok := false
		for _, x := range MCPFormats {
			ok = ok || f == x
		}
		if !ok {
			return fmt.Errorf("%s: mcp.format must be one of %s", path, strings.Join(MCPFormats, ", "))
		}
		if m.MCP.File == "" {
			return fmt.Errorf("%s: mcp.format needs mcp.file", path)
		}
	}
	for _, w := range m.Subagents.Ways {
		ok := false
		for _, x := range SubagentWays {
			ok = ok || w == x
		}
		if !ok {
			return fmt.Errorf("%s: subagents.ways takes %s", path, strings.Join(SubagentWays, ", "))
		}
	}
	for k, v := range m.Subagents.Names {
		if _, err := pathpkg.Match(k, ""); err != nil || strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s: subagents.names maps a model pattern to a name", path)
		}
	}
	switch m.Instructions.Pick {
	case "", "all", "first":
	default:
		return fmt.Errorf("%s: instructions.pick must be first or all", path)
	}
	inRepo := func(f string) bool {
		c := filepath.ToSlash(filepath.Clean(f))
		return f != "" && !filepath.IsAbs(f) && !strings.HasPrefix(f, "~") && c != "." && c != ".." && !strings.HasPrefix(c, "../") && !strings.ContainsAny(f, "\n\x00*?")
	}
	for _, g := range m.Instructions.Reads {
		for _, f := range g {
			if !inRepo(f) {
				return fmt.Errorf("%s: instructions.reads takes files inside the repository", path)
			}
		}
	}
	if w := m.Instructions.Writes; w != "" {
		if !inRepo(w) || !strings.HasSuffix(strings.ToLower(w), ".md") {
			return fmt.Errorf("%s: instructions.writes must be a Markdown file inside the repository", path)
		}
	}
	if inc := m.Instructions.Include; inc != "" && (!strings.Contains(inc, "{path}") || strings.ContainsAny(inc, "\n\x00")) {
		return fmt.Errorf("%s: instructions.include needs {path}, as in @{path}", path)
	}
	switch m.Modes.ProjectConfig {
	case "", "unknown", "trusted", "never":
	default:
		return fmt.Errorf("%s: modes.project_config must be trusted, never or unknown", path)
	}
	for _, t := range []ModeFlags{m.Modes.table(false), m.Modes.table(true)} {
		for _, mode := range PermissionModes {
			if f, ok := t.get(mode); ok {
				for _, a := range *f {
					if strings.ContainsAny(a, "\n\x00") {
						return fmt.Errorf("%s: modes.%s has a flag with a newline", path, mode)
					}
				}
			}
		}
	}
	return nil
}

// merge lays the fields an override sets over the default.
func merge(base, over Manifest) Manifest {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	list := func(dst *[]string, v []string) {
		if v != nil {
			*dst = v
		}
	}
	set(&base.Display, over.Display)
	set(&base.Vendor, over.Vendor)
	list(&base.Bins, over.Bins)
	set(&base.NPMPackage, over.NPMPackage)
	if len(over.Install) > 0 {
		base.Install = over.Install
	}
	list(&base.Efforts, over.Efforts)
	set(&base.EffortFlag, over.EffortFlag)
	set(&base.SelfUpdate, over.SelfUpdate)
	set(&base.LoginNote, over.LoginNote)
	if over.PolicyURL != "" {
		// The day a link was checked is that link's: another link
		// brings its own, or none.
		base.PolicyURL, base.PolicyChecked = over.PolicyURL, over.PolicyChecked
	} else {
		set(&base.PolicyChecked, over.PolicyChecked)
	}
	list(&base.Models, over.Models)
	list(&base.Auth.Login, over.Auth.Login)
	list(&base.Auth.DeviceLogin, over.Auth.DeviceLogin)
	if over.Auth.Status != nil {
		// A new status command comes with its own way of being read:
		// the default's JSON field, words or fallback program don't
		// carry over to it.
		base.Auth.Status = over.Auth.Status
		base.Auth.StatusJSON, base.Auth.SignedIn, base.Auth.SignedOut, base.Auth.StatusVia = over.Auth.StatusJSON, over.Auth.SignedIn, over.Auth.SignedOut, over.Auth.StatusVia
	} else {
		set(&base.Auth.StatusJSON, over.Auth.StatusJSON)
		list(&base.Auth.SignedIn, over.Auth.SignedIn)
		list(&base.Auth.SignedOut, over.Auth.SignedOut)
		set(&base.Auth.StatusVia, over.Auth.StatusVia)
	}
	if over.Auth.Remote.Login != nil {
		// A sign-in command comes with its own way of being read.
		base.Auth.Remote = over.Auth.Remote
	}
	list(&base.Auth.Expiry, over.Auth.Expiry)
	list(&base.Auth.Errors, over.Auth.Errors)
	// An empty list is a list: api_key_env = [] says no variable puts
	// this CLI on a key.
	list(&base.Auth.APIKeyEnv, over.Auth.APIKeyEnv)
	set(&base.Auth.APIKeyWhen, over.Auth.APIKeyWhen)
	set(&base.Auth.APIKeyRuns, over.Auth.APIKeyRuns)
	set(&base.Auth.APIKeyChecked, over.Auth.APIKeyChecked)
	list(&base.Session.Resume, over.Session.Resume)
	set(&base.Session.Verified, over.Session.Verified)
	list(&base.Session.Continue, over.Session.Continue)
	set(&base.Session.ContinueVerified, over.Session.ContinueVerified)
	list(&base.ModelList.Command, over.ModelList.Command)
	set(&base.ModelList.Format, over.ModelList.Format)
	set(&base.ModelList.Verified, over.ModelList.Verified)
	list(&base.Stream.Flags, over.Stream.Flags)
	set(&base.Stream.Format, over.Stream.Format)
	for k, v := range over.Stream.Env {
		if base.Stream.Env == nil {
			base.Stream.Env = map[string]string{}
		}
		base.Stream.Env[k] = v
	}
	set(&base.Stream.Verified, over.Stream.Verified)
	set(&base.Nested.Marker, over.Nested.Marker)
	list(&base.Nested.Drop, over.Nested.Drop)
	list(&base.Nested.Keep, over.Nested.Keep)
	for k, v := range over.Context.NoCompactEnv {
		if base.Context.NoCompactEnv == nil {
			base.Context.NoCompactEnv = map[string]string{}
		}
		base.Context.NoCompactEnv[k] = v
	}
	set(&base.Context.Verified, over.Context.Verified)
	set(&base.Skills.Dir, over.Skills.Dir)
	set(&base.Skills.ProjectDir, over.Skills.ProjectDir)
	set(&base.Skills.Format, over.Skills.Format)
	set(&base.Skills.Verified, over.Skills.Verified)
	set(&base.MCP.File, over.MCP.File)
	set(&base.MCP.Format, over.MCP.Format)
	set(&base.MCP.Verified, over.MCP.Verified)
	set(&base.MCP.ProjectFile, over.MCP.ProjectFile)
	if in := over.Instructions; in.Reads != nil {
		// An override's reads replace the built-in ones; an empty list
		// says "unknown".
		base.Instructions.Reads = in.Reads
	}
	list(&base.Subagents.Ways, over.Subagents.Ways)
	list(&base.Subagents.Accepts, over.Subagents.Accepts)
	if over.Subagents.Names != nil {
		base.Subagents.Names = over.Subagents.Names
	}
	set(&base.Subagents.Note, over.Subagents.Note)
	set(&base.Subagents.Checked, over.Subagents.Checked)
	set(&base.Files.Instructions, over.Files.Instructions)
	set(&base.Files.Agents, over.Files.Agents)
	set(&base.Files.ProjectAgents, over.Files.ProjectAgents)
	set(&base.Files.Persona, over.Files.Persona)
	set(&base.Files.Settings, over.Files.Settings)
	set(&base.Files.SettingsFormat, over.Files.SettingsFormat)
	if over.Files.Setting != nil {
		base.Files.Setting = over.Files.Setting
	}
	set(&base.Files.Checked, over.Files.Checked)
	if over.Extensions != nil {
		// An override's extension kinds replace the built-in ones.
		base.Extensions = over.Extensions
	}
	set(&base.Instructions.Pick, over.Instructions.Pick)
	set(&base.Instructions.Include, over.Instructions.Include)
	set(&base.Instructions.Writes, over.Instructions.Writes)
	set(&base.Instructions.Checked, over.Instructions.Checked)
	if over.Instructions.Since != nil {
		base.Instructions.Since = over.Instructions.Since
	}
	o := over.Modes
	set(&base.Modes.Verified, o.Verified)
	set(&base.Modes.AnswerOnly, o.AnswerOnly)
	set(&base.Modes.OlderBefore, o.OlderBefore)
	if o.Older != nil {
		base.Modes.Older = o.Older
	}
	if o.OlderPrint != nil {
		base.Modes.OlderPrint = o.OlderPrint
	}
	list(&base.Modes.BypassFlags, o.BypassFlags)
	list(&base.Modes.DirFlags, o.DirFlags)
	list(&base.Modes.UserConfig, o.UserConfig)
	set(&base.Modes.ProjectConfig, o.ProjectConfig)
	list(&base.Modes.ModeFlags, o.ModeFlags)
	list(&base.Modes.ConfigFlags, o.ConfigFlags)
	list(&base.Modes.ConfigKeys, o.ConfigKeys)
	for _, p := range []struct{ dst, src **[]string }{
		{&base.Modes.Answer, &o.Answer}, {&base.Modes.ReadOnly, &o.ReadOnly}, {&base.Modes.Ask, &o.Ask}, {&base.Modes.Edits, &o.Edits},
		{&base.Modes.Auto, &o.Auto}, {&base.Modes.Yolo, &o.Yolo},
	} {
		if *p.src != nil {
			*p.dst = *p.src
		}
	}
	if o.Print != nil {
		// Field by field over the print table in effect, on a copy so the
		// built-in table is left as it is.
		t := base.Modes.table(true)
		for _, p := range []struct{ dst, src **[]string }{
			{&t.Answer, &o.Print.Answer}, {&t.ReadOnly, &o.Print.ReadOnly}, {&t.Ask, &o.Print.Ask}, {&t.Edits, &o.Print.Edits},
			{&t.Auto, &o.Print.Auto}, {&t.Yolo, &o.Print.Yolo},
		} {
			if *p.src != nil {
				*p.dst = *p.src
			}
		}
		// A built-in note describes the built-in flags: a mode the
		// override redefines loses it, and the override's own notes win.
		notes := map[string]string{}
		for k, v := range t.Notes {
			if _, redefined := o.Print.get(k); !redefined {
				notes[k] = v
			}
		}
		for k, v := range o.Print.Notes {
			notes[k] = v
		}
		t.Notes = notes
		base.Modes.Print = &t
	}
	// The older tables stand in for the built-in ones only: once an
	// override sets mode flags of its own, they apply whatever the
	// version, unless it names older tables too.
	if o.OlderBefore == "" && o.Older == nil && o.OlderPrint == nil &&
		(o.Print != nil || o.Answer != nil || o.ReadOnly != nil || o.Ask != nil || o.Edits != nil || o.Auto != nil || o.Yolo != nil) {
		base.Modes.OlderBefore, base.Modes.Older, base.Modes.OlderPrint = "", nil, nil
	}
	return base
}

// LoadOverrides reads ~/.config/afk/harnesses/*.toml (dir) over the
// embedded manifests. A file that doesn't parse or validate is an error
// naming it; a file for a harness AFK doesn't know adds nothing (it is
// reported). Overrides apply for the rest of the process.
func LoadOverrides(dir string) (warnings []string, err error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	next := map[string]Manifest{}
	for k, v := range manifests {
		next[k] = v
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		over, err := parseManifest(path, b, true)
		if err != nil {
			return nil, err
		}
		if want := strings.TrimSuffix(e.Name(), ".toml"); over.Name != want {
			return nil, fmt.Errorf("%s: name = %q must match the file name %q", path, over.Name, want)
		}
		base, ok := next[over.Name]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: AFK doesn't know a harness called %s; ignored", path, over.Name))
			continue
		}
		merged := merge(base, over)
		if err := merged.Auth.validateStatus(path); err != nil {
			return nil, err
		}
		if err := merged.Files.validate(path); err != nil {
			return nil, err
		}
		if err := validateExtensions(merged.Extensions, path); err != nil {
			return nil, err
		}
		next[over.Name] = merged
	}
	manifests = next
	rebuild()
	return warnings, nil
}

// LeaveParentSessions drops from this process's own environment what a
// parent session of any harness set (see Nested), so nothing AFK starts
// inherits it: not a run, and not a model list or sign-in check of
// another vendor's CLI. A long-lived server calls it once at startup.
func LeaveParentSessions() {
	env := os.Environ()
	for _, n := range order {
		left := map[string]bool{}
		for _, kv := range manifests[n].ScrubNested(env) {
			k, _, _ := strings.Cut(kv, "=")
			left[k] = true
		}
		for _, kv := range env {
			if k, _, _ := strings.Cut(kv, "="); !left[k] {
				os.Unsetenv(k)
			}
		}
	}
}

// manifests is the loaded set, by name.
var manifests = loadEmbedded()

// ManifestFor returns a harness's manifest.
func ManifestFor(name string) (Manifest, bool) {
	m, ok := manifests[name]
	return m, ok
}

// SkillsDir is where a harness reads its skills on this machine ("" when
// AFK doesn't manage them).
func (m Manifest) SkillsDir(e Env) string { return e.expandPath(m.Skills.Dir) }

// MCPFile is the file a harness reads its MCP servers from on this
// machine ("" when AFK doesn't manage them).
func (m Manifest) MCPFile(e Env) string {
	if m.MCP.Format == "" {
		return ""
	}
	return e.expandPath(m.MCP.File)
}

// expandPath picks the first alternative of "a|b" that applies here.
func (e Env) expandPath(spec string) string {
	for _, alt := range strings.Split(spec, "|") {
		alt = strings.TrimSpace(alt)
		switch {
		case alt == "":
		case strings.HasPrefix(alt, "~/"):
			return e.home(strings.TrimPrefix(alt, "~/"))
		case strings.HasPrefix(alt, "$"):
			name, rest, _ := strings.Cut(alt[1:], "/")
			if v := e.getenv(name); v != "" && filepath.IsAbs(v) {
				return filepath.Join(v, rest)
			}
		case filepath.IsAbs(alt):
			return alt
		}
	}
	return ""
}

// validate checks a Files section: known formats and kinds, settings
// that name a key, and a TOML key that is top-level (AFK edits only
// those in place).
func (f Files) validate(path string) error {
	if f.SettingsFormat != "" && !slices.Contains(SettingsFormats, f.SettingsFormat) {
		return fmt.Errorf("%s: files.settings_format must be one of %s", path, strings.Join(SettingsFormats, ", "))
	}
	if len(f.Setting) > 0 && (f.Settings == "" || f.SettingsFormat == "") {
		return fmt.Errorf("%s: files.setting needs files.settings and files.settings_format", path)
	}
	for _, pa := range strings.Split(f.ProjectAgents, "|") {
		if pa = strings.TrimSpace(pa); pa == "" {
			continue
		}
		c := filepath.ToSlash(filepath.Clean(pa))
		if filepath.IsAbs(pa) || strings.HasPrefix(pa, "~") || strings.HasPrefix(pa, "$") || c == "." || c == ".." || strings.HasPrefix(c, "../") {
			return fmt.Errorf("%s: files.project_agents takes a folder inside the repository", path)
		}
	}
	seen := map[string]bool{}
	for _, s := range f.Setting {
		if s.Name == "" || s.Key == "" {
			return fmt.Errorf("%s: each files.setting needs a name and a key", path)
		}
		if seen[s.Name] {
			return fmt.Errorf("%s: files.setting %s is declared twice", path, s.Name)
		}
		seen[s.Name] = true
		if !slices.Contains(SettingKinds, s.Kind) {
			return fmt.Errorf("%s: files.setting %s: kind must be one of %s", path, s.Name, strings.Join(SettingKinds, ", "))
		}
		if s.Kind == "enum" && len(s.Values) == 0 {
			return fmt.Errorf("%s: files.setting %s is an enum with no values", path, s.Name)
		}
		if s.Flat && f.SettingsFormat != "json" {
			return fmt.Errorf("%s: files.setting %s: flat keys are for JSON files", path, s.Name)
		}
		for _, p := range s.Path() {
			if p == "" {
				return fmt.Errorf("%s: files.setting %s: key %q has an empty part", path, s.Name, s.Key)
			}
		}
		if f.SettingsFormat == "toml" && strings.Count(s.Key, ".") > 1 {
			return fmt.Errorf("%s: files.setting %s: AFK edits only a top-level key, or a key of a top-level table, in a TOML file", path, s.Name)
		}
	}
	return nil
}

// FilesIn is the harness's files on this machine, with each path
// resolved ("" where the harness has none or it doesn't apply here).
func (m Manifest) FilesIn(e Env) Files {
	f := m.Files
	f.Instructions = e.existingPath(f.Instructions)
	spec := f.Agents
	f.Agents = e.existingPath(spec)
	f.AgentsAlso = nil
	if strings.Contains(spec, "|") {
		for _, alt := range strings.Split(spec, "|") {
			alt = strings.TrimSpace(alt)
			if strings.HasPrefix(alt, "$") {
				continue
			}
			if p := e.expandPath(alt); p != "" && p != f.Agents {
				if fi, err := os.Stat(p); err == nil && fi.IsDir() {
					f.AgentsAlso = append(f.AgentsAlso, p)
				}
			}
		}
	}
	f.Persona = e.existingPath(f.Persona)
	f.Settings = e.existingPath(f.Settings)
	return f
}

// existingPath resolves a file's "a|b" like expandPath, except that
// among plain paths it takes the first that exists, so a CLI that reads
// either name (opencode.jsonc or opencode.json) is edited where its file
// is. A "$NAME/..." alternative whose variable is set still wins: the
// CLI was told where its files are. With none there, it is expandPath's
// pick.
func (e Env) existingPath(spec string) string {
	for _, alt := range strings.Split(spec, "|") {
		alt = strings.TrimSpace(alt)
		p := e.expandPath(alt)
		switch {
		case p == "":
		case strings.HasPrefix(alt, "$"):
			return p
		default:
			if _, err := os.Lstat(p); err == nil {
				return p
			}
		}
	}
	return e.expandPath(spec)
}

func (r Remote) validate() error {
	if len(r.Login) == 0 {
		if len(r.LinkHosts)+len(r.LinkPaths) > 0 || r.Kind != "" {
			return errors.New("needs login")
		}
		return nil
	}
	if r.Kind != "device" && r.Kind != "paste" {
		return errors.New("kind is device or paste")
	}
	if len(r.LinkHosts) == 0 {
		return errors.New("needs link_hosts: the hosts a sign-in link may point at")
	}
	for _, h := range r.LinkHosts {
		if h == "" || strings.ContainsAny(h, "/:@ *") || h != strings.ToLower(h) {
			return fmt.Errorf("link_hosts holds host names, such as auth.openai.com (not %q)", h)
		}
	}
	for _, p := range r.LinkPaths {
		if !strings.HasPrefix(p, "/") {
			return fmt.Errorf("link_paths start with / (not %q)", p)
		}
	}
	if r.Kind == "device" {
		if _, err := regexp.Compile(r.codePattern()); err != nil {
			return fmt.Errorf("code_pattern: %v", err)
		}
	}
	if r.PastePattern != "" {
		if r.Kind != "paste" {
			return errors.New("paste_pattern is for a paste sign-in")
		}
		if _, err := regexp.Compile(r.PastePattern); err != nil {
			return fmt.Errorf("paste_pattern: %v", err)
		}
	}
	if r.Timeout != "" {
		if d, err := time.ParseDuration(r.Timeout); err != nil || d <= 0 || d > time.Hour {
			return errors.New("timeout is a duration up to 1h, such as 15m")
		}
	}
	return nil
}

func (r Remote) codePattern() string {
	if r.CodePattern != "" {
		return r.CodePattern
	}
	return DefaultCodePattern
}

// PasteOK reports whether a pasted code looks whole.
func (r Remote) PasteOK(code string) bool {
	if r.PastePattern == "" {
		return true
	}
	re, err := regexp.Compile(`^(?:` + r.PastePattern + `)$`)
	return err == nil && re.MatchString(code)
}

// CodeRE is the device code's pattern.
func (r Remote) CodeRE() *regexp.Regexp { return regexp.MustCompile(r.codePattern()) }
