package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionDeclarationsAreChecked(t *testing.T) {
	for _, c := range []struct {
		x    Extension
		want string
	}{
		{Extension{Kind: "widget", Format: "files"}, "kind must be one of"},
		{Extension{Kind: "hook", Format: "yaml"}, "format must be one of"},
		{Extension{Kind: "command", Format: "files", Dir: "~/x"}, "needs dir or project_dir, and ext"},
		{Extension{Kind: "extension", Format: "folders", Dir: "~/x"}, "needs dir and marker"},
		{Extension{Kind: "hook", Format: "toml-key", File: "~/c.toml", Key: "a.b"}, "top-level"},
		{Extension{Kind: "hook", Format: "json-key", File: "~/c.json", Key: "a..b"}, "empty part"},
		{Extension{Kind: "plugin", Format: "claude-plugins"}, "needs list"},
		{Extension{Kind: "plugin", Format: "claude-plugins", List: []string{"x"}, Enable: []string{"x"}}, "come together"},
		{Extension{Kind: "command", Format: "files", ProjectDir: "../out", Ext: []string{".md"}}, "inside the repository"},
		{Extension{Kind: "hook", Format: "claude-hooks", ProjectFiles: []string{"~/.claude/settings.json"}}, "inside the repository"},
	} {
		if err := c.x.validate("m.toml"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.x, err)
		}
	}
	twice := []Extension{{Kind: "command", Format: "files", Dir: "~/a", Ext: []string{".md"}}, {Kind: "command", Format: "files", Dir: "~/b", Ext: []string{".md"}}}
	if err := validateExtensions(twice, "m.toml"); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("twice: %v", err)
	}
}

func TestExtensionsInReadsEveryFolderThatExists(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".config", "opencode", "command"), 0o755)
	os.MkdirAll(filepath.Join(home, ".config", "opencode", "commands"), 0o755)
	m, _ := ManifestFor("opencode")
	e := Env{Home: home, Getenv: func(string) string { return "" }}
	for _, x := range m.ExtensionsIn(e) {
		if x.Kind == "command" {
			if got := strings.Split(x.Dir, "|"); len(got) != 2 {
				t.Errorf("%q", x.Dir)
			}
		}
		if x.Kind == "plugin" && x.Format == "files" && x.Dir != filepath.Join(home, ".config", "opencode", "plugins") {
			t.Errorf("none there: %q", x.Dir)
		}
	}
	// A variable that is set wins alone.
	c, _ := ManifestFor("claude")
	e.Getenv = func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return "/cfg"
		}
		return ""
	}
	for _, x := range c.ExtensionsIn(e) {
		if x.Kind == "command" && x.Dir != filepath.Join("/cfg", "commands") {
			t.Errorf("%q", x.Dir)
		}
	}
}
