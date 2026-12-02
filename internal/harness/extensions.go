package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ExtensionKinds are the kinds of extension a module can declare: code
// or text a CLI loads besides MCP servers and skills.
var ExtensionKinds = []string{"hook", "plugin", "command", "output-style", "status-line", "extension"}

// ExtensionFormats are how a module says an extension kind is kept:
//
//	files          a folder of files (Dir, Ext), one extension each;
//	               subfolders too, their path is part of the name
//	folders        a folder of folders, each holding Marker (read only)
//	claude-hooks   the "hooks" object of a Claude Code settings file
//	json-key       one key of a JSON file (Key, dotted)
//	json-array     each string of an array at Key in a JSON file
//	toml-key       one top-level key of a TOML file
//	claude-plugins the JSON of List (claude plugin list --json)
//	toml-tables    each table under Key in a TOML file, on when its
//	               enabled key isn't false (Codex's [plugins."<id>"])
//	json-tables    each object under Key in a JSON file ("." for the
//	               top level), on when its enabled key isn't false
//	               (Antigravity's hooks.json, config.json's plugins)
var ExtensionFormats = []string{"files", "folders", "claude-hooks", "json-key", "json-array", "toml-key", "claude-plugins", "toml-tables", "json-tables"}

// Extension is one kind of extension a harness has, and where it keeps
// them. Paths follow the Files rules; ProjectDir and ProjectFiles are
// inside a repository.
type Extension struct {
	Kind   string `toml:"kind" json:"kind"`
	Format string `toml:"format" json:"format"`
	// Dir is the user folder of a files or folders kind ("a|b": every
	// alternative that exists is read, and when one names a variable
	// that is set, only those that do); ProjectDir the repository's.
	Dir        string   `toml:"dir" json:"dir,omitempty"`
	ProjectDir string   `toml:"project_dir" json:"project_dir,omitempty"`
	Ext        []string `toml:"ext" json:"ext,omitempty"`
	Marker     string   `toml:"marker" json:"marker,omitempty"`
	// File is the user file of a key kind, its alternatives read as
	// Dir's; ProjectFiles the repository's (each one read).
	File         string   `toml:"file" json:"file,omitempty"`
	ProjectFiles []string `toml:"project_files" json:"project_files,omitempty"`
	Key          string   `toml:"key" json:"key,omitempty"`
	// List, Enable and Disable are the CLI's own commands for the kind.
	// {id} and {scope} are filled in. Where the CLI has them AFK runs
	// them and doesn't write the CLI's files itself.
	List    []string `toml:"list" json:"list,omitempty"`
	Enable  []string `toml:"enable" json:"enable,omitempty"`
	Disable []string `toml:"disable" json:"disable,omitempty"`
	// ListOnly kinds are shown but not switched: the CLI has no way to
	// turn one off that AFK has checked.
	ListOnly bool `toml:"list_only" json:"list_only,omitempty"`
	// State is a TOML file and table that say which hooks the CLI runs
	// (Codex: config.toml, hooks.state, keyed "<file>:<event>:<group>:<hook>").
	StateFile  string `toml:"state_file" json:"state_file,omitempty"`
	StateTable string `toml:"state_table" json:"state_table,omitempty"`
	Note       string `toml:"note" json:"note,omitempty"`
	Checked    string `toml:"checked" json:"checked,omitempty"`
}

// validate checks one declared extension kind.
func (x Extension) validate(path string) error {
	where := fmt.Sprintf("%s: extensions %s", path, x.Kind)
	if !slices.Contains(ExtensionKinds, x.Kind) {
		return fmt.Errorf("%s: extensions kind must be one of %s", path, strings.Join(ExtensionKinds, ", "))
	}
	if !slices.Contains(ExtensionFormats, x.Format) {
		return fmt.Errorf("%s: format must be one of %s", where, strings.Join(ExtensionFormats, ", "))
	}
	switch x.Format {
	case "files":
		if x.Dir == "" && x.ProjectDir == "" || len(x.Ext) == 0 {
			return fmt.Errorf("%s: files needs dir or project_dir, and ext", where)
		}
	case "folders":
		if x.Dir == "" || x.Marker == "" {
			return fmt.Errorf("%s: folders needs dir and marker", where)
		}
	case "claude-hooks":
		if x.File == "" && len(x.ProjectFiles) == 0 {
			return fmt.Errorf("%s: claude-hooks needs file or project_files", where)
		}
	case "json-key", "json-array", "toml-key":
		if x.File == "" && len(x.ProjectFiles) == 0 || x.Key == "" {
			return fmt.Errorf("%s: %s needs file or project_files, and key", where, x.Format)
		}
		for _, p := range strings.Split(x.Key, ".") {
			if p == "" {
				return fmt.Errorf("%s: key %q has an empty part", where, x.Key)
			}
		}
		if x.Format == "toml-key" && strings.Contains(x.Key, ".") {
			return fmt.Errorf("%s: AFK takes only top-level keys out of a TOML file", where)
		}
	case "toml-tables", "json-tables":
		if x.File == "" || x.Key == "" || !x.ListOnly {
			return fmt.Errorf("%s: %s needs file and key, and is list_only", where, x.Format)
		}
	case "claude-plugins":
		if len(x.List) == 0 {
			return fmt.Errorf("%s: claude-plugins needs list", where)
		}
	}
	if len(x.Enable) > 0 != (len(x.Disable) > 0) {
		return fmt.Errorf("%s: enable and disable come together", where)
	}
	for _, p := range append(strings.Split(x.ProjectDir, "|"), x.ProjectFiles...) {
		if p = strings.TrimSpace(p); p != "" && !inRepo(p) {
			return fmt.Errorf("%s: project paths are inside the repository", where)
		}
	}
	return nil
}

func inRepo(p string) bool {
	c := filepath.ToSlash(filepath.Clean(p))
	return !(filepath.IsAbs(p) || strings.HasPrefix(p, "~") || strings.HasPrefix(p, "$") || c == "." || c == ".." || strings.HasPrefix(c, "../"))
}

func validateExtensions(xs []Extension, path string) error {
	seen := map[string]bool{}
	for _, x := range xs {
		if err := x.validate(path); err != nil {
			return err
		}
		id := x.Kind + " " + x.Format
		if seen[id] {
			return fmt.Errorf("%s: extensions %s in %s is declared twice", path, x.Kind, x.Format)
		}
		seen[id] = true
	}
	return nil
}

// ExtensionsIn is the module's extension kinds with the user paths
// resolved for this machine: File and Dir to every alternative that
// exists, joined by "|" (or the first that applies when none does).
// Project paths stay relative.
func (m Manifest) ExtensionsIn(e Env) []Extension {
	out := make([]Extension, 0, len(m.Extensions))
	for _, x := range m.Extensions {
		x.File = e.existingAlts(x.File, false)
		x.Dir = e.existingAlts(x.Dir, true)
		x.StateFile, _, _ = strings.Cut(e.existingAlts(x.StateFile, false), "|")
		x.Ext = slices.Clone(x.Ext)
		x.ProjectFiles = slices.Clone(x.ProjectFiles)
		out = append(out, x)
	}
	return out
}

// existingAlts is every alternative of "a|b" that is there (a folder
// when dirs, else a file), joined by "|", else expandPath's pick. When
// a "$NAME/..." alternative's variable is set, only the alternatives
// whose variable is set count: the CLI reads its folder from the
// variable then, not from the home folder.
func (e Env) existingAlts(spec string, dirs bool) string {
	if spec == "" {
		return ""
	}
	var fromVar, plain []string
	for _, alt := range strings.Split(spec, "|") {
		alt = strings.TrimSpace(alt)
		p := e.expandPath(alt)
		switch {
		case p == "":
		case strings.HasPrefix(alt, "$"):
			fromVar = append(fromVar, p)
		default:
			plain = append(plain, p)
		}
	}
	alts := plain
	if len(fromVar) > 0 {
		alts = fromVar
	}
	var found []string
	for _, p := range alts {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() == dirs && !slices.Contains(found, p) {
			found = append(found, p)
		}
	}
	switch {
	case len(found) > 0:
		return strings.Join(found, "|")
	case len(alts) > 0:
		return alts[0]
	}
	return ""
}
