package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

// What update and remove do after AFK installed a CLI with brew or with
// its vendor's script.

func cliStub(t *testing.T, path, name, ver string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\ncase \"$1\" in --version) echo \"" + name + " " + ver + "\";; esac\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// brewFake is a machine with brew where installing gemini leaves it as a
// Homebrew formula for a Node CLI does: the package inside the keg.
func brewFake(t *testing.T) *fakeOps {
	f := newFake(t, nil)
	f.found = map[string]bool{"brew": true, "npm": true}
	f.yes = true
	f.answer["npm view"] = npmView("0.72.0")
	f.answer["(tty) brew"] = func([]string) ([]byte, int) {
		real := filepath.Join(f.bin, "Cellar", "gemini-cli", "0.71.1", "libexec", "lib", "node_modules", "@google", "gemini-cli", "dist", "index.js")
		cliStub(t, real, "gemini", "0.71.1")
		if err := os.Symlink(real, filepath.Join(f.bin, "gemini")); err != nil {
			t.Fatal(err)
		}
		return nil, 0
	}
	return f
}

// After AFK installs gemini with brew, brew is what updates it, and
// remove names brew's command. An older npm record of the CLI is taken
// out, so neither acts on npm.
func TestUpdateAndRemoveAfterABrewInstall(t *testing.T) {
	f := brewFake(t)
	o := f.ops()
	l := &config.Lock{Version: config.LockVersion}
	l.Put(config.Install{Name: "gemini", Kind: "harness", Version: "0.70.0", Source: "npm:@google/gemini-cli@0.70.0",
		Integrity: "sha512-AAAA", Harnesses: []string{"gemini"}, InstalledAt: time.Now().UTC()})
	l.Put(config.Install{Name: "codex", Kind: "harness", Version: "0.1.0", Source: "npm:@openai/codex@0.1.0",
		Integrity: "sha512-BBBB", Harnesses: []string{"codex"}, InstalledAt: time.Now().UTC()})
	if err := config.WriteLock(o.lock, l); err != nil {
		t.Fatal(err)
	}
	code, out, errs := hrun(t, o, "add", "gemini", "--method", "brew")
	if code != 0 || !strings.Contains(out, "brew removes and updates it") || !strings.Contains(out, "Done.") {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	got, err := config.ReadLock(o.lock)
	if err != nil {
		t.Fatal(err)
	}
	if e := lockEntry(got, "gemini"); e != nil {
		t.Errorf("afk.lock still lists gemini as %s", e.Source)
	}
	if lockEntry(got, "codex") == nil {
		t.Error("the record of another CLI went with it")
	}
	if code, out, errs = hrun(t, o, "update", "gemini", "--dry-run"); code != 0 || !strings.Contains(out, "brew upgrade gemini-cli") || strings.Contains(out, "npm") {
		t.Errorf("update: %d %q %q", code, out, errs)
	}
	f.ran = nil
	code, out, errs = hrun(t, o, "remove", "gemini", "-y")
	if code != 1 || !strings.Contains(errs, "afk.lock has no record of gemini, so AFK won't remove it; it is installed with homebrew, so remove it with: brew uninstall gemini-cli") {
		t.Errorf("remove: %d %q %q", code, out, errs)
	}
	if len(ranInstall(f)) != 0 || strings.Contains(out, "Done.") {
		t.Errorf("remove ran %v and said %q", f.ran, out)
	}
	// A CLI that is neither here nor recorded.
	if code, _, errs = hrun(t, o, "remove", "qwen", "-y"); code != 1 || !strings.Contains(errs, "qwen isn't installed, and afk.lock has no record of it") {
		t.Errorf("remove of a CLI that isn't here: %d %q", code, errs)
	}
}

// A way named with --method that this machine can't use says that, and
// names the ways that work.
func TestAMethodThatCannotBeUsedHere(t *testing.T) {
	f := scriptFake(t)
	o := f.ops()
	o.env.OS = "linux"
	code, _, errs := hrun(t, o, "add", "claude", "--method", "winget")
	if code != 1 || !strings.Contains(errs, "claude can't be installed with winget here") || !strings.Contains(errs, "it is for windows") ||
		!strings.Contains(errs, "ways that work here: --method script, --method npm") || strings.Contains(errs, "none of the ways") {
		t.Errorf("winget on linux: %d %q", code, errs)
	}
	// brew is for this system and isn't on it; it isn't offered as
	// another way either.
	code, _, errs = hrun(t, o, "add", "claude", "--method", "brew")
	if code != 1 || !strings.Contains(errs, "claude can't be installed with brew here") || !strings.Contains(errs, "brew isn't on this machine") || strings.Contains(errs, "--method brew") {
		t.Errorf("brew without brew: %d %q", code, errs)
	}
	// With nothing usable there are no other ways to name.
	f.found = map[string]bool{}
	if _, _, errs = hrun(t, f.ops(), "add", "claude", "--method", "npm"); !strings.Contains(errs, "claude can't be installed with npm here") || strings.Contains(errs, "ways that work here") {
		t.Errorf("npm with nothing on the machine: %q", errs)
	}
	if _, _, errs = hrun(t, f.ops(), "add", "claude"); !strings.Contains(errs, "none of the ways to install claude works here") {
		t.Errorf("nothing on the machine: %q", errs)
	}
}

// The other ways a plan names are the usable ones that weren't picked.
func TestOtherWaysAreTheUsableOnesNotPicked(t *testing.T) {
	f := scriptFake(t)
	f.answer["npm view"] = npmView("2.1.332")
	var doc struct {
		Plan struct {
			Method string   `json:"method"`
			Others []string `json:"other_methods"`
		} `json:"plan"`
	}
	for args, want := range map[string]string{
		"add claude --dry-run --json":                 "script [npm]",
		"add claude --method npm --dry-run --json":    "npm [script]",
		"add claude --method script --dry-run --json": "script [npm]",
	} {
		_, out, errs := hrun(t, f.ops(), strings.Fields(args)[0], strings.Fields(args)[1:]...)
		doc.Plan.Method, doc.Plan.Others = "", nil
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%s: %v %s %s", args, err, out, errs)
		}
		if got := doc.Plan.Method + " [" + strings.Join(doc.Plan.Others, " ") + "]"; got != want {
			t.Errorf("%s: %s, want %s", args, got, want)
		}
	}
	// Two ways of the one method picked aren't another way.
	f.found = map[string]bool{"brew": true}
	_, out, errs := hrun(t, f.ops(), "add", "opencode", "--dry-run", "--json")
	doc.Plan.Method, doc.Plan.Others = "", nil
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Plan.Method != "brew" || len(doc.Plan.Others) != 0 {
		t.Errorf("opencode with brew alone: %v %s %s", err, out, errs)
	}
	// --version without npm on the machine has no --method npm to offer.
	f.found = map[string]bool{"bash": true}
	if _, _, errs := hrun(t, f.ops(), "add", "claude", "--version", "2.1.89"); !strings.Contains(errs, "--version pins an npm install") || strings.Contains(errs, "--method npm") {
		t.Errorf("--version with no npm: %q", errs)
	}
}

// OpenCode's npm way and npm_package are one package, so add and update
// agree. An install under an older package name stays on that package.
func TestOpenCodeFromNPM(t *testing.T) {
	f := newFake(t, nil)
	f.answer["npm view"] = npmView("2.0.5")
	if _, out, errs := hrun(t, f.ops(), "add", "opencode", "--method", "npm", "--dry-run"); !strings.Contains(out, "npm install -g @opencode/cli@2.0.5") {
		t.Fatalf("add: %q %q", out, errs)
	}
	for pkg, dir := range map[string][]string{"@opencode/cli": {"@opencode", "cli"}, "opencode-ai": {"opencode-ai"}} {
		f := newFake(t, nil)
		f.answer["npm view"] = npmView("2.0.5")
		real := filepath.Join(append(append([]string{f.bin, "lib", "node_modules"}, dir...), "bin", "opencode")...)
		cliStub(t, real, "opencode", "2.0.0")
		if err := os.Symlink(real, filepath.Join(f.bin, "opencode")); err != nil {
			t.Fatal(err)
		}
		if code, out, errs := hrun(t, f.ops(), "update", "opencode", "--dry-run"); code != 0 || !strings.Contains(out, "npm install -g "+pkg+"@2.0.5") {
			t.Errorf("update of an install of %s: %d %q %q", pkg, code, out, errs)
		}
	}
}

// What AFK installed from npm is updated as the package afk.lock names,
// and a way's own package is the one add installs.
func TestThePackageAnNPMInstallNames(t *testing.T) {
	f := newFake(t, map[string]string{"opencode": ""})
	f.answer["npm view"] = npmView("2.5.0")
	o := f.ops()
	l := &config.Lock{Version: config.LockVersion}
	l.Put(config.Install{Name: "opencode", Kind: "harness", Version: "1.0.0", Source: "npm:opencode-ai@1.0.0",
		Integrity: "sha512-AAAA", Harnesses: []string{"opencode"}, InstalledAt: time.Now().UTC()})
	if err := config.WriteLock(o.lock, l); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := hrun(t, o, "update", "opencode", "--dry-run"); code != 0 || !strings.Contains(out, "npm install -g opencode-ai@2.5.0") {
		t.Errorf("update of what afk.lock names: %d %q %q", code, out, errs)
	}
	a := harness.Adapter{Name: "x", Bins: []string{"x"}, NPMPackage: "x",
		Manifest: harness.Manifest{Name: "x", NPMPackage: "x", Install: []harness.Install{{Method: "npm", Package: "x-other"}}}}
	p, err := planAdd(t.Context(), o, a, harness.Info{}, hflags{dryRun: true})
	if err != nil || strings.Join(p.Command, " ") != "npm install -g x-other@2.5.0" {
		t.Errorf("add of a way with its own package: %v %+v", err, p)
	}
}

// When the script ran and AFK can't find the CLI, --json says so too.
func TestAScriptRanAndTheCLIIsNotFound(t *testing.T) {
	f := scriptFake(t)
	f.yes = true
	o := f.ops()
	// With --json the script's output is captured, and nothing is
	// "installed" by the fake there. It doesn't get the terminal.
	code, out, errs := hrun(t, o, "add", "claude", "--json", "-y", "--method", "script")
	var doc struct {
		Plan struct {
			Missing string `json:"missing"`
		} `json:"plan"`
		Done bool `json:"done"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 {
		t.Fatalf("%d %v %s %s", code, err, out, errs)
	}
	if !doc.Done || !strings.Contains(doc.Plan.Missing, "AFK doesn't see claude yet") {
		t.Errorf("--json: %s", out)
	}
	for _, r := range f.ran {
		if r[0] == "(tty)" {
			t.Errorf("with --json the script got the terminal: %v", r)
		}
	}
	// In words it is said in place of Done.
	f = scriptFake(t)
	f.yes = true
	f.answer["(tty) bash"] = func([]string) ([]byte, int) { return nil, 0 }
	if code, out, _ := hrun(t, f.ops(), "add", "claude"); code != 0 || !strings.Contains(out, "AFK doesn't see claude yet") || strings.Contains(out, "Done.") {
		t.Errorf("in words: %d %q", code, out)
	}
}

// A CLI installed by its vendor's script that updates itself: afk.lock's
// record follows the version the CLI is on afterwards.
func TestAScriptRecordFollowsTheCLIsOwnUpdate(t *testing.T) {
	f := scriptFake(t)
	f.yes = true
	o := f.ops()
	if code, out, errs := hrun(t, o, "add", "claude"); code != 0 {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	bin := filepath.Join(f.bin, "claude")
	f.answer[bin+" update"] = func([]string) ([]byte, int) {
		cliStub(t, bin, "claude", "2.2.0")
		return nil, 0
	}
	if code, out, errs := hrun(t, o, "update", "claude", "-y"); code != 0 || !strings.Contains(out, "Done.") {
		t.Fatalf("update: %d %s %s", code, out, errs)
	}
	l, _ := config.ReadLock(o.lock)
	e := lockEntry(l, "claude")
	if e == nil || !strings.Contains(e.Version, "2.2.0") || e.Source != "script:"+claudeURL {
		t.Errorf("afk.lock after the update: %+v", e)
	}
}

// codex has no update command of its own. After AFK installed it with
// the vendor's script, update runs that script again, under the rules of
// the first time: shown first, and never on -y alone.
func TestUpdateRunsTheVendorsScriptAgain(t *testing.T) {
	const url = "https://chatgpt.com/codex/install.sh"
	f := newFake(t, nil)
	f.found = map[string]bool{"sh": true}
	f.scripts = map[string][2]string{url: {"#!/bin/sh\necho hi\n", ""}}
	ver := "0.200.0"
	f.answer["(tty) sh"] = func([]string) ([]byte, int) {
		cliStub(t, filepath.Join(f.bin, "codex"), "codex", ver)
		return nil, 0
	}
	f.yes = true
	o := f.ops()
	if code, out, errs := hrun(t, o, "add", "codex"); code != 0 || !strings.Contains(out, "Done.") {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	l, _ := config.ReadLock(o.lock)
	if e := lockEntry(l, "codex"); e == nil || e.Source != "script:"+url || !strings.Contains(e.Version, "0.200.0") {
		t.Fatalf("lock: %+v", e)
	}
	// Shown, with why.
	f.fetched, f.ran = nil, nil
	code, out, errs := hrun(t, o, "update", "codex", "--dry-run")
	if code != 0 || !strings.Contains(out, "afk harness update codex will run:\n  sh "+filepath.Join(o.scripts, "codex-")) ||
		!strings.Contains(out, "codex has no update command of its own; its vendor's install script installs the current release over it") ||
		!strings.Contains(out, "read it before you go ahead") || len(f.fetched) != 1 || len(ranInstall(f)) != 0 {
		t.Fatalf("dry run: %d %q %q fetched %v ran %v", code, out, errs, f.fetched, f.ran)
	}
	// -y alone runs no script, and downloads none.
	f.fetched = nil
	if code, _, errs = hrun(t, o, "update", "codex", "-y"); code != 2 || !strings.Contains(errs, "-y doesn't run a downloaded script unless you name it: add --method script") || len(f.fetched) != 0 || len(ranInstall(f)) != 0 {
		t.Errorf("-y alone: %d %q fetched %v ran %v", code, errs, f.fetched, f.ran)
	}
	// update --all doesn't run one either, and says how to.
	if code, out, errs = hrun(t, o, "update", "--all", "-y"); code != 0 || !strings.Contains(out, "codex: it is updated by its vendor's install script, which update --all doesn't run; run afk harness update codex") || len(f.fetched) != 0 || len(ranInstall(f)) != 0 {
		t.Errorf("update --all: %d %q %q fetched %v ran %v", code, out, errs, f.fetched, f.ran)
	}
	// Another method is add's to take.
	if code, _, errs = hrun(t, o, "update", "codex", "--method", "npm"); code != 2 || !strings.Contains(errs, "update takes only --method script") {
		t.Errorf("--method npm: %d %q", code, errs)
	}
	// Asked and answered, or named with -y: it runs, and the record
	// follows.
	ver = "0.201.0"
	if code, out, errs = hrun(t, o, "update", "codex", "-y", "--method", "script"); code != 0 || !strings.Contains(out, "Done.") || len(ranInstall(f)) != 1 {
		t.Fatalf("update: %d %q %q ran %v", code, out, errs, f.ran)
	}
	l, _ = config.ReadLock(o.lock)
	if e := lockEntry(l, "codex"); e == nil || !strings.Contains(e.Version, "0.201.0") || e.Source != "script:"+url {
		t.Errorf("lock after the update: %+v", e)
	}
	// add no longer points at an update that points back.
	_, _, addErrs := hrun(t, o, "add", "codex", "--method", "script")
	_, upOut, upErrs := hrun(t, o, "update", "codex", "--dry-run")
	if !strings.Contains(addErrs, "use afk harness update codex") || strings.Contains(upErrs, "update it that way") || !strings.Contains(upOut, "will run") {
		t.Errorf("add says %q, update says %q %q", addErrs, upOut, upErrs)
	}
	// A machine that can't run the script now says so.
	f.found = map[string]bool{}
	if code, _, errs = hrun(t, o, "update", "codex", "--dry-run"); code != 1 || !strings.Contains(errs, "AFK installed codex with its vendor's script ("+url+"), which it can't run here now") {
		t.Errorf("no shell: %d %q", code, errs)
	}
}

// Install scripts are kept in AFK's own state folder, which only you can
// read, wherever that folder is.
func TestWhereInstallScriptsAreKept(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AFK_STATE_DIR", "")
	t.Setenv("XDG_STATE_HOME", "")
	if o := hostOps(); o.scripts != filepath.Join(home, ".local", "state", "afk", "install-scripts") {
		t.Errorf("scripts: %s", o.scripts)
	}
	// A state folder that can't be made doesn't send them elsewhere.
	blocker := filepath.Join(home, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFK_STATE_DIR", filepath.Join(blocker, "state"))
	if o := hostOps(); o.scripts != filepath.Join(blocker, "state", "install-scripts") {
		t.Errorf("scripts with a state folder that can't be made: %s", o.scripts)
	}
	f := scriptFake(t)
	o := f.ops()
	if code, out, errs := hrun(t, o, "add", "claude", "--dry-run"); code != 0 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	if st, err := os.Stat(o.scripts); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the scripts folder: %v %v", st.Mode().Perm(), err)
	}
	o.scripts = filepath.Join(blocker, "state", "install-scripts")
	if code, _, errs := hrun(t, o, "add", "claude", "--dry-run"); code != 1 || errs == "" {
		t.Errorf("a folder that can't be made: %d %q", code, errs)
	}
}

// A program is found on the PATH given, as a file that can be run.
func TestLookOn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("checks Unix run bits and the Unix install ways")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"tool": 0o755, "plain": 0o644, "win.exe": 0o644} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	look := lookOn(harness.Env{Path: dir, OS: "linux"})
	if p, err := look("tool"); err != nil || p != filepath.Join(dir, "tool") {
		t.Errorf("tool: %s %v", p, err)
	}
	for _, name := range []string{"adir", "plain", "win", "none"} {
		if p, err := look(name); err == nil {
			t.Errorf("%s was found: %s", name, p)
		}
	}
	// An empty entry is not the folder you are in.
	if p, err := lookOn(harness.Env{Path: string(os.PathListSeparator), OS: "linux"})("tool"); err == nil {
		t.Errorf("found through an empty PATH entry: %s", p)
	}
	if p, err := lookOn(harness.Env{Path: dir, OS: "windows"})("win"); err != nil || p != filepath.Join(dir, "win.exe") {
		t.Errorf("win on windows: %s %v", p, err)
	}
}
