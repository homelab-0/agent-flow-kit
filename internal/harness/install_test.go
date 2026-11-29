package harness

import (
	"strings"
	"testing"
)

// The vendor's ways to install each CLI, in the vendor's order, as its
// documentation gave them on the day in "checked". A change here should
// come from reading that documentation again.
func TestVendorInstallWays(t *testing.T) {
	want := map[string][]string{
		"claude":   {"script bash https://claude.ai/install.sh", "script powershell https://claude.ai/install.ps1", "brew cask claude-code", "winget Anthropic.ClaudeCode", "npm @anthropic-ai/claude-code"},
		"codex":    {"script sh https://chatgpt.com/codex/install.sh", "script powershell https://chatgpt.com/codex/install.ps1", "npm @openai/codex", "brew cask codex"},
		"grok":     {"script bash https://x.ai/cli/install.sh", "script powershell https://x.ai/cli/install.ps1"},
		"opencode": {"script bash https://opencode.ai/v2/install", "npm @opencode/cli", "brew anomalyco/tap/opencode-v2", "brew opencode"},
		"gemini":   {"npm @google/gemini-cli", "brew gemini-cli"},
		"copilot":  {"npm @github/copilot", "winget GitHub.Copilot", "brew cask copilot-cli", "script bash https://gh.io/copilot-install"},
		"cursor":   {"script bash https://cursor.com/install", "script powershell https://cursor.com/install?win32=true"},
		"agy":      {"script bash https://antigravity.google/cli/install.sh", "script powershell https://antigravity.google/cli/install.ps1"},
		"devin":    {"script bash https://cli.devin.ai/install.sh", "brew cask devin-cli", "script powershell https://static.devin.ai/cli/setup.ps1"},
		"kimi":     {"script bash https://code.kimi.com/kimi-code/install.sh", "script powershell https://code.kimi.com/kimi-code/install.ps1", "npm @moonshot-ai/kimi-code"},
		"qwen":     {"script bash https://qwen-code-assets.oss-cn-hangzhou.aliyuncs.com/installation/install-qwen-standalone.sh", "script powershell https://qwen-code-assets.oss-cn-hangzhou.aliyuncs.com/installation/install-qwen-standalone.ps1", "npm @qwen-code/qwen-code", "brew qwen-code"},
		"pi":       {"npm @mariozechner/pi-coding-agent"},
		"kiro":     nil,
	}
	for _, a := range All() {
		exp, ok := want[a.Name]
		if !ok {
			t.Errorf("%s: a new CLI with no install ways listed in this test", a.Name)
			continue
		}
		var got []string
		for _, w := range a.Manifest.Installs() {
			s := w.Method
			switch {
			case w.Method == "script":
				s += " " + w.Shell + " " + w.URL
			case w.Cask:
				s += " cask " + w.Package
			default:
				s += " " + w.Package
			}
			got = append(got, s)
			if w.Checked == "" {
				t.Errorf("%s: %s doesn't say what it was checked against", a.Name, s)
			}
			// A script is for the systems its shell runs on.
			if w.Method == "script" && (len(w.OS) == 0 || (w.Shell == "powershell") != (strings.Join(w.OS, ",") == "windows")) {
				t.Errorf("%s: %s is for %v", a.Name, s, w.OS)
			}
			if w.Tool() == "" {
				t.Errorf("%s: %s names no program", a.Name, s)
			}
		}
		if strings.Join(got, "\n") != strings.Join(exp, "\n") {
			t.Errorf("%s:\n got %q\nwant %q", a.Name, got, exp)
		}
	}
}

// A manifest with only npm_package, as one written for an older AFK,
// still has that one way.
func TestInstallsFromAnNPMPackageAlone(t *testing.T) {
	m, err := parseManifest("x.toml", []byte("name = \"x\"\nnpm_package = \"@x/cli\"\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if w := m.Installs(); len(w) != 1 || w[0].Method != "npm" || w[0].Package != "@x/cli" {
		t.Errorf("ways: %+v", w)
	}
	if m, _ = parseManifest("x.toml", []byte("name = \"x\"\n"), true); len(m.Installs()) != 0 {
		t.Errorf("ways with no package: %+v", m.Installs())
	}
	if (Install{OS: []string{"darwin"}}).On("linux") || !(Install{OS: []string{"darwin"}}).On("darwin") || !(Install{}).On("windows") {
		t.Error("On")
	}
}

// What a manifest may ask AFK to run for an install is narrow: an https
// script run by a known shell with plain words after it, or a package
// by name.
func TestInstallEntriesAreChecked(t *testing.T) {
	const ok = `url = "https://example.com/install.sh"` + "\n" + `shell = "bash"`
	for name, tc := range map[string]struct{ body, want string }{
		"an unknown method":      {`method = "curl"`, "method must be one of script, npm, brew, winget"},
		"an http script":         {`method = "script"` + "\n" + `url = "http://example.com/i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"a url with a login":     {`method = "script"` + "\n" + `url = "https://me:pw@example.com/i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"no url":                 {`method = "script"` + "\n" + `shell = "bash"`, "needs an https url"},
		"another shell":          {`method = "script"` + "\n" + `url = "https://example.com/i.sh"` + "\n" + `shell = "python3"`, "shell must be bash, sh or powershell"},
		"an option as a word":    {`method = "script"` + "\n" + ok + "\n" + `args = ["-c"]`, "args takes plain words"},
		"a path as a word":       {`method = "script"` + "\n" + ok + "\n" + `args = ["../x"]`, "args takes plain words"},
		"a script with a cask":   {`method = "script"` + "\n" + ok + "\n" + `cask = true`, "a script has no package"},
		"brew with no package":   {`method = "brew"`, "brew needs a package name"},
		"an option as a package": {`method = "brew"` + "\n" + `package = "--HEAD"`, "brew needs a package name"},
		"a package with a space": {`method = "winget"` + "\n" + `package = "A B"`, "winget needs a package name"},
		"npm with no package":    {`method = "npm"`, "npm needs a package name"},
		"a package with a url":   {`method = "npm"` + "\n" + `package = "x"` + "\n" + `url = "https://example.com"`, "url, shell and args are for a script"},
		"a cask on npm":          {`method = "npm"` + "\n" + `package = "x"` + "\n" + `cask = true`, "cask is for brew"},
		"an unknown system":      {`method = "npm"` + "\n" + `package = "x"` + "\n" + `os = ["plan9"]`, "os takes linux, darwin or windows"},
		"a note of two lines":    {`method = "npm"` + "\n" + `package = "x"` + "\n" + `note = "a\nb"`, "a value has a newline"},
	} {
		_, err := parseManifest("x.toml", []byte("name = \"x\"\n\n[[install]]\n"+tc.body+"\n"), true)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	good := "name = \"x\"\nnpm_package = \"@x/cli\"\n\n[[install]]\nmethod = \"script\"\n" + ok + "\nargs = [\"stable\", \"2.1.89\"]\nos = [\"linux\"]\n\n[[install]]\nmethod = \"npm\"\n\n[[install]]\nmethod = \"brew\"\npackage = \"x/tap/cli\"\ncask = true\n"
	m, err := parseManifest("x.toml", []byte(good), true)
	if err != nil {
		t.Fatal(err)
	}
	w := m.Installs()
	if len(w) != 3 || w[1].Package != "@x/cli" || w[0].Tool() != "bash" || w[2].Tool() != "brew" {
		t.Errorf("ways: %+v", w)
	}
}

// Your own manifest that lists ways replaces the built-in list whole: a
// way you took out stays out.
func TestAnOverrideReplacesTheInstallList(t *testing.T) {
	base := Manifest{Name: "x", NPMPackage: "x", Install: []Install{{Method: "script", URL: "https://example.com/i.sh", Shell: "bash"}, {Method: "npm"}}}
	if got := merge(base, Manifest{Name: "x", Install: []Install{{Method: "npm"}}}).Install; len(got) != 1 || got[0].Method != "npm" {
		t.Errorf("an override with ways: %+v", got)
	}
	if got := merge(base, Manifest{Name: "x"}).Install; len(got) != 2 {
		t.Errorf("an override with none: %+v", got)
	}
}
