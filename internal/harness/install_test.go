package harness

import (
	"os"
	"path/filepath"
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
		"an unknown method":            {`method = "curl"`, "method must be one of script, npm, brew, winget"},
		"an http script":               {`method = "script"` + "\n" + `url = "http://example.com/i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"a url with a login":           {`method = "script"` + "\n" + `url = "https://me:pw@example.com/i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"no url":                       {`method = "script"` + "\n" + `shell = "bash"`, "needs an https url"},
		"another shell":                {`method = "script"` + "\n" + `url = "https://example.com/i.sh"` + "\n" + `shell = "python3"`, "shell must be bash, sh or powershell"},
		"an option as a word":          {`method = "script"` + "\n" + ok + "\n" + `args = ["-c"]`, "args takes plain words"},
		"a path as a word":             {`method = "script"` + "\n" + ok + "\n" + `args = ["../x"]`, "args takes plain words"},
		"a script with a cask":         {`method = "script"` + "\n" + ok + "\n" + `cask = true`, "a script has no package"},
		"brew with no package":         {`method = "brew"`, "brew needs a package name"},
		"an option as a package":       {`method = "brew"` + "\n" + `package = "--HEAD"`, "brew needs a package name"},
		"a package with a space":       {`method = "winget"` + "\n" + `package = "A B"`, "winget needs a package name"},
		"an option as an npm package":  {`method = "npm"` + "\n" + `package = "--registry=http://x.example/"`, "npm needs a package name"},
		"an address in capitals":       {`method = "script"` + "\n" + `url = "HTTPS://example.com/i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"an address with no host":      {`method = "script"` + "\n" + `url = "https:///i.sh"` + "\n" + `shell = "bash"`, "needs an https url"},
		"a script with a package":      {`method = "script"` + "\n" + ok + "\n" + `package = "x"`, "a script has no package"},
		"a shell on a package":         {`method = "npm"` + "\n" + `package = "x"` + "\n" + `shell = "bash"`, "url, shell and args are for a script"},
		"words on a package":           {`method = "brew"` + "\n" + `package = "x"` + "\n" + `args = ["stable"]`, "url, shell and args are for a script"},
		"a note that moves the cursor": {`method = "npm"` + "\n" + `package = "x"` + "\n" + `note = "\u001b[3A\u001b[2K downloaded from https://example.com"`, "a control character"},
		"a note with a return":         {`method = "npm"` + "\n" + `package = "x"` + "\n" + `note = "a\rb"`, "a control character"},
		"a package with a url":         {`method = "npm"` + "\n" + `package = "x"` + "\n" + `url = "https://example.com"`, "url, shell and args are for a script"},
		"a cask on npm":                {`method = "npm"` + "\n" + `package = "x"` + "\n" + `cask = true`, "cask is for brew"},
		"an unknown system":            {`method = "npm"` + "\n" + `package = "x"` + "\n" + `os = ["plan9"]`, "os takes linux, darwin or windows"},
		"a note of two lines":          {`method = "npm"` + "\n" + `package = "x"` + "\n" + `note = "a\nb"`, "a value has a newline"},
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

// npm_package goes on npm's command line, so it is checked as a package
// name wherever it is set: an option can't stand in for it.
func TestNPMPackageIsAPackageName(t *testing.T) {
	const opt = "--registry=http://x.example/"
	if _, err := parseManifest("x.toml", []byte("name = \"x\"\nnpm_package = \""+opt+"\"\n"), true); err == nil || !strings.Contains(err.Error(), "npm_package must be a package name") {
		t.Errorf("a manifest: %v", err)
	}
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gemini.toml"), []byte("name = \"gemini\"\nnpm_package = \""+opt+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err == nil || !strings.Contains(err.Error(), "npm_package must be a package name") {
		t.Errorf("a file of your own: %v", err)
	}
}

// A file of your own may list the npm way without the package, as the
// reference says: it is the built-in manifest's npm_package. An npm way
// that ends up with no package is no way at all.
func TestAnOverrideNPMWayTakesTheBuiltInPackage(t *testing.T) {
	defer func() { manifests = loadEmbedded(); rebuild() }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("name = \"claude\"\n\n[[install]]\nmethod = \"npm\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverrides(dir); err != nil {
		t.Fatal(err)
	}
	m, _ := ManifestFor("claude")
	if w := m.Installs(); len(w) != 1 || w[0].Method != "npm" || w[0].Package != "@anthropic-ai/claude-code" {
		t.Errorf("ways: %+v", w)
	}
	m, err := parseManifest("x.toml", []byte("name = \"x\"\n\n[[install]]\nmethod = \"npm\"\n\n[[install]]\nmethod = \"brew\"\npackage = \"x\"\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	if w := m.Installs(); len(w) != 1 || w[0].Method != "brew" {
		t.Errorf("an npm way with no package anywhere: %+v", w)
	}
}

// Every built-in npm way installs the manifest's npm_package: add,
// update and remove must not name different packages.
func TestBuiltInNPMWaysUseNPMPackage(t *testing.T) {
	for _, a := range All() {
		for _, w := range a.Manifest.Installs() {
			if w.Method == "npm" && w.Package != a.NPMPackage {
				t.Errorf("%s: the npm way installs %s, npm_package is %s", a.Name, w.Package, a.NPMPackage)
			}
		}
	}
}

// A Homebrew formula for a Node CLI keeps the package inside its keg.
// That is brew's install, and brew upgrades it; npm under the Homebrew
// prefix is still npm's.
func TestAHomebrewKegOfANodeCLIIsHomebrews(t *testing.T) {
	a, _ := Lookup("gemini")
	keg := "/opt/homebrew/Cellar/gemini-cli/0.71.1/libexec/lib/node_modules/@google/gemini-cli/dist/index.js"
	m, pkg, up := classify(a, "/opt/homebrew/bin/gemini", keg)
	if m != "homebrew" || pkg != "gemini-cli" || strings.Join(up, " ") != "brew upgrade gemini-cli" {
		t.Errorf("a keg: %s %s %v", m, pkg, up)
	}
	m, pkg, up = classify(a, "/opt/homebrew/bin/gemini", "/opt/homebrew/lib/node_modules/@google/gemini-cli/dist/index.js")
	if m != "npm" || pkg != "@google/gemini-cli" || up[0] != "npm" {
		t.Errorf("npm under the prefix: %s %s %v", m, pkg, up)
	}
}

// A CLI WinGet installed is updated and removed with WinGet, by the id
// the manifest's winget way names.
func TestClassifyWinGet(t *testing.T) {
	for n, id := range map[string]string{"claude": "Anthropic.ClaudeCode", "copilot": "GitHub.Copilot"} {
		a, _ := Lookup(n)
		m, p, u := classify(a, `C:/Users/u/AppData/Local/Microsoft/WinGet/Links/`+n+`.exe`,
			`C:/Users/u/AppData/Local/Microsoft/WinGet/Packages/X_Microsoft.Winget.Source_8wekyb3d8bbwe/`+n+`.exe`)
		if m != "winget" || p != id || strings.Join(u, " ") != "winget upgrade --id "+id+" --exact" {
			t.Errorf("%s: %q %q %v", n, m, p, u)
		}
	}
	// No winget way in the manifest: WinGet, with no command to guess.
	a, _ := Lookup("grok")
	if m, p, u := classify(a, `C:/Users/u/AppData/Local/Microsoft/WinGet/Links/grok.exe`, ""); m != "winget" || p != "" || u != nil {
		t.Errorf("grok: %q %q %v", m, p, u)
	}
}
