package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/selfupdate"
	"github.com/homelab-0/agent-flow-kit/internal/selfupdate/selfupdatetest"
)

func TestUpdateIsACommandOnlyWithoutAPrompt(t *testing.T) {
	for _, argv := range [][]string{{"update"}, {"update", "--check"}, {"update", "-y", "--dry-run"}} {
		if !isUpdateCommand(argv) {
			t.Errorf("%v should be the command", argv)
		}
	}
	for _, argv := range [][]string{{"update", "the", "README"}, {"update the README"}, {"fix", "update"}, nil} {
		if isUpdateCommand(argv) {
			t.Errorf("%v is a prompt", argv)
		}
	}
}

func TestSelfInstallReadsTheMethodFromThePath(t *testing.T) {
	for _, c := range []struct{ exe, resolved, method, want string }{
		{"/usr/local/bin/afk", "/usr/local/lib/node_modules/@homelab0/afk/node_modules/@homelab0/afk-linux-x64/bin/afk", "npm", "npm install -g @homelab0/afk@0.5.0"},
		{"/home/me/.bun/bin/afk", "/home/me/.bun/install/global/node_modules/@homelab0/afk-linux-x64/bin/afk", "bun", "bun add -g @homelab0/afk@0.5.0"},
		{"/home/me/.local/share/pnpm/afk", "/home/me/.local/share/pnpm/global/5/node_modules/@homelab0/afk-linux-x64/bin/afk", "pnpm", "pnpm add -g @homelab0/afk@0.5.0"},
		{"/home/me/go/bin/afk", "/home/me/go/bin/afk", "go", "go install github.com/homelab-0/agent-flow-kit/cmd/afk@v0.5.0"},
		{"/home/me/.npm/_npx/abc/node_modules/@homelab0/afk-linux-x64/bin/afk", "", "npx", ""},
		{"/opt/afk/afk", "/opt/afk/afk", "self-managed", ""},
		{"/opt/homebrew/bin/afk", "/opt/homebrew/Cellar/afk/0.4.0/bin/afk", "Homebrew", "brew upgrade afk"},
		{"/home/linuxbrew/.linuxbrew/bin/afk", "/home/linuxbrew/.linuxbrew/Caskroom/afk/0.4.0/afk", "Homebrew", "brew upgrade afk"},
		// Scoop won't update an app that is running, so afk says what to run.
		{"C:/Users/me/scoop/shims/afk.exe", "C:/Users/me/scoop/apps/afk/current/afk.exe", "Scoop", ""},
		{"/usr/bin/afk", "/usr/bin/afk", "a system package", ""},
		{"/usr/local/bin/afk", "/usr/local/bin/afk", "self-managed", ""},
		// npm under Homebrew's node is still npm.
		{"/opt/homebrew/bin/afk", "/opt/homebrew/lib/node_modules/@homelab0/afk/node_modules/@homelab0/afk-darwin-arm64/bin/afk", "npm", "npm install -g @homelab0/afk@0.5.0"},
		{"/home/me/.local/share/mise/shims/afk", "/home/me/.local/share/mise/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk", "mise", "mise use -g npm:@homelab0/afk@0.5.0"},
		// npm with mise's Node is npm; go install with mise's Go is go; a
		// mise backend AFK doesn't know says what to run.
		{"/home/me/.local/share/mise/installs/node/22.11.0/bin/afk", "/home/me/.local/share/mise/installs/node/22.11.0/lib/node_modules/@homelab0/afk/node_modules/@homelab0/afk-linux-x64/bin/afk", "npm", "npm install -g --prefix /home/me/.local/share/mise/installs/node/22.11.0 @homelab0/afk@0.5.0"},
		{"/home/me/.local/share/mise/installs/go/1.26.0/bin/afk", "/home/me/.local/share/mise/installs/go/1.26.0/bin/afk", "go", ""},
		{"/home/me/.local/share/mise/installs/github-homelab-0-agent-flow-kit/0.5.0/afk", "/home/me/.local/share/mise/installs/github-homelab-0-agent-flow-kit/0.5.0/afk", "mise", ""},
		// mise's npm backend with its data folder somewhere else.
		{"/data/tools/installs/npm-homelab0-afk/0.4.0/bin/afk", "/data/tools/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk", "mise", "mise use -g npm:@homelab0/afk@0.5.0"},
	} {
		method, command, note := selfInstall(c.exe, c.resolved, "/home/me")
		got := ""
		if command != nil {
			got = strings.Join(command("0.5.0"), " ")
		}
		if method != c.method || got != c.want || (command == nil) != (note != "") {
			t.Errorf("%s: %s %q (note %q), want %s %q", c.exe, method, got, note, c.method, c.want)
		}
	}
}

func TestAfkUpdate(t *testing.T) {
	const npmExe = "/usr/local/lib/node_modules/@homelab0/afk-linux-x64/bin/afk"
	// The home directory is a folder of the test's, so no receipt on the
	// machine the test runs on is read. "~" in exe stands for it.
	run := func(have, exe string, yes bool, argv ...string) (*fakeOps, int, string, string) {
		f := newFake(t, nil)
		f.yes = yes
		f.home = t.TempDir()
		exe = strings.Replace(exe, "~", filepath.ToSlash(f.home), 1)
		f.answer["npm view"] = npmView("0.5.0")
		f.answer["brew upgrade"] = func([]string) ([]byte, int) {
			return []byte("Warning: afk 0.4.0 already installed\n"), 0
		}
		f.releases = selfupdate.Source{Base: selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.5.0", Binary: []byte("new"), OS: runtime.GOOS, Arch: runtime.GOARCH}).URL}
		var out, errb bytes.Buffer
		code := selfUpdate(f.ops(), have, exe, exe, f.home, argv, &out, &errb)
		return f, code, out.String(), errb.String()
	}
	// Already the newest: nothing is run.
	if f, code, out, _ := run("0.5.0", npmExe, true); code != 0 || !strings.Contains(out, "is the newest") || len(installs(f)) != 0 {
		t.Errorf("newest: %d %q %v", code, out, f.ran)
	}
	// npm's notices around its answer don't hide the version.
	noisy := newFake(t, nil)
	noisy.answer["npm view"] = func(a []string) ([]byte, int) {
		b, c := npmView("0.5.0")(a)
		return append(append([]byte("npm warn config something\n"), b...), []byte("\nnpm notice New minor version of npm available\n")...), c
	}
	var no, ne bytes.Buffer
	if code := selfUpdate(noisy.ops(), "0.4.0", npmExe, npmExe, t.TempDir(), []string{"--check"}, &no, &ne); code != 0 || !strings.Contains(no.String(), "afk 0.5.0 is out") {
		t.Errorf("noisy npm: %d %q %q", code, no.String(), ne.String())
	}
	// --check and --dry-run change nothing.
	for _, flag := range []string{"--check", "--dry-run"} {
		if f, code, out, _ := run("0.4.0", npmExe, true, flag); code != 0 || !strings.Contains(out, "afk 0.5.0 is out") || len(installs(f)) != 0 {
			t.Errorf("%s: %d %q %v", flag, code, out, f.ran)
		}
	}
	// A no leaves it alone; a yes runs the pinned install.
	if f, code, out, _ := run("0.4.0", npmExe, false); code != 1 || !strings.Contains(out, "Nothing was changed") || len(installs(f)) != 0 {
		t.Errorf("no: %d %q %v", code, out, f.ran)
	}
	f, code, out, _ := run("0.4.0", npmExe, true)
	if got := installs(f); code != 0 || len(got) != 1 || got[0] != "npm install -g @homelab0/afk@0.5.0" || !strings.Contains(out, "Updated to afk 0.5.0") {
		t.Errorf("yes: %d %q %v", code, out, got)
	}
	// mise: mise upgrade would stay inside a pinned version, so afk
	// update moves mise's global config to the new one and installs it.
	f, code, out, _ = run("0.4.0", "~/.local/share/mise/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk", true)
	if got := installs(f); code != 0 || len(got) != 2 || got[0] != "mise use -g npm:@homelab0/afk@0.5.0" || got[1] != "mise current npm:@homelab0/afk" || !strings.Contains(out, "Updated to afk 0.5.0") || !strings.Contains(out, "mise.toml pins afk") {
		t.Errorf("mise: %d %q %v", code, out, got)
	}
	// A mise config that outranks the global one keeps afk where it was:
	// afk update says so, and passes on mise's warning, instead of
	// claiming the update.
	mf := newFake(t, nil)
	mf.yes = true
	mf.answer["npm view"] = npmView("0.5.0")
	mf.answer["mise use"] = func([]string) ([]byte, int) {
		return []byte("mise WARN  npm:@homelab0/afk is defined in ~/.config/mise/conf.d/pin.toml which overrides the global config\n"), 0
	}
	mf.answer["mise current"] = func([]string) ([]byte, int) { return []byte("mise WARN  a newer mise is out\n0.4.0\n"), 0 }
	var mo, me bytes.Buffer
	miseExe := filepath.Join(t.TempDir(), "mise", "installs", "npm-homelab0-afk", "0.4.0", "bin", "afk")
	if code := selfUpdate(mf.ops(), "0.4.0", miseExe, miseExe, t.TempDir(), nil, &mo, &me); code != 1 || strings.Contains(mo.String(), "Updated to") || !strings.Contains(mo.String(), "overrides the global config") || !strings.Contains(mo.String(), "still picks afk 0.4.0") {
		t.Errorf("mise overridden: %d %q %q", code, mo.String(), me.String())
	}
	// A registry or cache that is behind never takes afk down a version.
	f, code, out, _ = run("0.6.0", "~/.local/share/mise/installs/npm-homelab0-afk/0.6.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk", true)
	if code != 0 || !strings.Contains(out, "is the newest") || len(installs(f)) != 0 {
		t.Errorf("older on npm: %d %q %v", code, out, f.ran)
	}
	// A build AFK can't replace says how to get the new one.
	if f, code, _, errs := run("0.4.0", "/opt/afk/afk", true); code != 1 || !strings.Contains(errs, "releases") || len(installs(f)) != 0 {
		t.Errorf("self-managed: %d %q", code, errs)
	}
	// go install needs no npm: the newest version comes from GitHub.
	f, code, out, _ = run("0.4.0", "~/go/bin/afk", true)
	if got := installs(f); code != 0 || len(got) != 1 || got[0] != "go install github.com/homelab-0/agent-flow-kit/cmd/afk@v0.5.0" {
		t.Errorf("go install: %d %q %v", code, out, f.ran)
	}
	for _, r := range f.ran {
		if r[0] == "npm" {
			t.Errorf("go install asked npm: %v", r)
		}
	}
	// brew installs what its own index has, so afk update doesn't claim
	// a version it didn't choose.
	f, code, out, _ = run("0.4.0", "/opt/homebrew/Cellar/afk/0.4.0/bin/afk", true)
	if got := installs(f); code != 0 || len(got) != 1 || got[0] != "brew upgrade afk" || strings.Contains(out, "Updated to afk 0.5.0") || !strings.Contains(out, "brew upgrade afk finished") {
		t.Errorf("brew: %d %q %v", code, out, got)
	}
	// brew exits 0 when it did nothing, and says so: that is passed on.
	if !strings.Contains(out, "already installed") {
		t.Errorf("what brew said isn't shown: %q", out)
	}
	// brew updates itself first and says a good deal about it. What it
	// says about afk comes last, and is what gets shown.
	bf := newFake(t, nil)
	bf.yes = true
	bf.home = t.TempDir()
	bf.releases = selfupdate.Source{Base: selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.5.0", Binary: []byte("new"), OS: runtime.GOOS, Arch: runtime.GOARCH}).URL}
	brewSaid := "==> Auto-updating Homebrew...\nAdjust how often this is run with `$HOMEBREW_AUTO_UPDATE_SECS` or disable with\n`$HOMEBREW_NO_AUTO_UPDATE=1`. Hide these hints with `$HOMEBREW_NO_ENV_HINTS=1` (see `man brew`).\n==> Auto-updated Homebrew!\nUpdated 2 taps (homebrew/core and homebrew/cask).\n==> New Formulae\nfoo: a thing\nbar: another\n\nYou have 12 outdated formulae installed.\n\nWarning: afk 0.4.0 already installed\n"
	bf.answer["brew upgrade"] = func([]string) ([]byte, int) { return []byte(brewSaid), 0 }
	var bo, be bytes.Buffer
	const brewExe = "/opt/homebrew/Cellar/afk/0.4.0/bin/afk"
	if code := selfUpdate(bf.ops(), "0.4.0", brewExe, brewExe, bf.home, []string{"-y"}, &bo, &be); code != 0 || !strings.Contains(bo.String(), "Warning: afk 0.4.0 already installed\n") || strings.Contains(bo.String(), "Auto-updating") {
		t.Errorf("brew after its auto-update: %d %q %q", code, bo.String(), be.String())
	}
	// One enormous line is not printed whole.
	brewSaid = strings.Repeat("#", 200000) + " the end\n"
	bo.Reset()
	if code := selfUpdate(bf.ops(), "0.4.0", brewExe, brewExe, bf.home, []string{"-y"}, &bo, &be); code != 0 || bo.Len() > 2048 || !strings.Contains(bo.String(), "the end") {
		t.Errorf("a very long line from brew: %d, %d bytes printed", code, bo.Len())
	}
	// Scoop can't update an app that is running: afk says what to run.
	if f, code, _, errs := run("0.4.0", "C:/Users/me/scoop/apps/afk/current/afk.exe", true); code != 1 || !strings.Contains(errs, "scoop update afk") || len(installs(f)) != 0 {
		t.Errorf("scoop: %d %q %v", code, errs, f.ran)
	}
	// Nobody to ask and no -y: nothing is run.
	fk := newFake(t, nil)
	fk.tty = false
	fk.answer["npm view"] = npmView("0.5.0")
	var o, e bytes.Buffer
	if code := selfUpdate(fk.ops(), "0.4.0", npmExe, npmExe, t.TempDir(), nil, &o, &e); code != 2 || len(installs(fk)) != 0 {
		t.Errorf("no terminal: %d %v", code, fk.ran)
	}
}

// An afk the install script put in place is replaced by AFK itself, from
// a release archive it checked first.
func TestAfkUpdateAfterTheInstallScript(t *testing.T) {
	var asked func() []string
	setup := func(rel selfupdatetest.Release) (*fakeOps, string) {
		f := newFake(t, nil)
		f.yes = true
		f.home = t.TempDir()
		rel.Version, rel.OS, rel.Arch = "0.6.0", runtime.GOOS, runtime.GOARCH
		if rel.Binary == nil {
			rel.Binary = []byte("the new afk")
		}
		srv, log := selfupdatetest.Logged(t, rel)
		f.releases, asked = selfupdate.Source{Base: srv.URL}, log
		dir := filepath.Join(f.home, ".local", "bin")
		state := filepath.Join(f.home, ".local", "state", "afk")
		for _, d := range []string{dir, state} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		exe := filepath.Join(dir, "afk")
		if err := os.WriteFile(exe, []byte("the old afk"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := selfupdate.WriteReceipt(state, exe, []byte("the old afk")); err != nil {
			t.Fatal(err)
		}
		return f, exe
	}
	update := func(f *fakeOps, exe string, argv ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := selfUpdate(f.ops(), "0.5.0", exe, exe, f.home, argv, &out, &errb)
		return code, out.String(), errb.String()
	}
	now := func(exe string) string {
		b, _ := os.ReadFile(exe)
		return string(b)
	}

	// --check and --dry-run download nothing: the only thing asked for
	// is which release is the newest.
	f, exe := setup(selfupdatetest.Release{})
	for _, flag := range []string{"--check", "--dry-run"} {
		if code, out, _ := update(f, exe, flag); code != 0 || !strings.Contains(out, "afk 0.6.0 is out") || now(exe) != "the old afk" {
			t.Errorf("%s: %d %q", flag, code, out)
		}
	}
	for _, p := range asked() {
		if p != "/releases/latest" {
			t.Errorf("--check or --dry-run asked for %s", p)
		}
	}
	if _, out, _ := update(f, exe, "--dry-run"); !strings.Contains(out, "install script") || !strings.Contains(out, "/releases/download/v0.6.0/afk_0.6.0_") || !strings.Contains(out, exe) {
		t.Errorf("the dry run doesn't say what it would do: %q", out)
	}
	// A yes replaces the binary, and says the signature wasn't checked.
	code, out, errs := update(f, exe)
	if code != 0 || now(exe) != "the new afk" || !strings.Contains(out, "SHA-256") || !strings.Contains(out, "cosign isn't installed") || !strings.Contains(out, "Updated to afk 0.6.0") {
		t.Fatalf("update: %d %q %q", code, out, errs)
	}
	if len(f.ran) != 0 {
		t.Errorf("a script install ran a command: %v", f.ran)
	}
	if st, _ := os.Stat(exe); st.Mode().Perm()&0o100 == 0 {
		t.Errorf("the new afk isn't executable: %v", st.Mode())
	}
	// The receipt follows the binary, so the next update still knows it.
	state := filepath.Join(f.home, ".local", "state", "afk")
	if !selfupdate.ByScript(state, exe) {
		t.Error("after an update the receipt no longer names this afk")
	}
	// An afk built by hand and put at the same path is not the script's:
	// the receipt names the binary it installed, and this isn't it.
	if err := os.WriteFile(exe, []byte("built from source by hand"), 0o755); err != nil {
		t.Fatal(err)
	}
	// afk says the script put an afk here once, and how to hand this
	// path back to it.
	if code, _, errs := update(f, exe, "-y"); code != 1 || !strings.Contains(errs, "won't replace it") || !strings.Contains(errs, "run the install script again") || now(exe) != "built from source by hand" {
		t.Errorf("a hand build at the script's path: %d %q, now %q", code, errs, now(exe))
	}

	// A receipt that can't be rewritten: afk is updated and says the
	// next update won't know it, with its own exit status.
	f, exe = setup(selfupdatetest.Release{})
	state = filepath.Join(f.home, ".local", "state", "afk")
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		if err := os.Chmod(state, 0o555); err != nil {
			t.Fatal(err)
		}
		code, _, errs := update(f, exe)
		os.Chmod(state, 0o755)
		if code != 3 || now(exe) != "the new afk" || !strings.Contains(errs, "receipt couldn't be rewritten") {
			t.Errorf("a receipt that can't be written: %d %q", code, errs)
		}
	}

	// With no home directory the state folder is relative. A receipt in
	// the folder afk happens to run in (a repository's) decides nothing.
	f, exe = setup(selfupdatetest.Release{})
	repo := t.TempDir()
	if err := selfupdate.WriteReceipt(filepath.Join(repo, ".local", "state", "afk"), exe, []byte("the old afk")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	var ro, re bytes.Buffer
	if code := selfUpdate(f.ops(), "0.5.0", exe, exe, "", []string{"-y"}, &ro, &re); code != 1 || now(exe) != "the old afk" {
		t.Errorf("no home directory: %d %q %q", code, ro.String(), re.String())
	}

	// A release that is tagged and has no files yet.
	f, exe = setup(selfupdatetest.Release{Unpublished: true})
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "aren't up yet") || now(exe) != "the old afk" {
		t.Errorf("a release with no files yet: %d %q", code, errs)
	}

	// A no changes nothing, and so does a run with nobody to ask.
	f, exe = setup(selfupdatetest.Release{})
	f.yes = false
	if code, out, _ := update(f, exe); code != 1 || !strings.Contains(out, "Nothing was changed") || now(exe) != "the old afk" {
		t.Errorf("no: %d %q", code, out)
	}
	f.tty = false
	if code, _, _ := update(f, exe); code != 2 || now(exe) != "the old afk" {
		t.Errorf("no terminal: %d", code)
	}
	if code, _, _ := update(f, exe, "-y"); code != 0 || now(exe) != "the new afk" {
		t.Errorf("-y without a terminal: %d", code)
	}

	// A checksum that doesn't match leaves the old afk in place.
	f, exe = setup(selfupdatetest.Release{BadSum: true})
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "SHA-256") || !strings.Contains(errs, "Nothing was changed") || now(exe) != "the old afk" {
		t.Errorf("a wrong checksum: %d %q", code, errs)
	}

	// With cosign installed the signature is verified, and a release it
	// rejects, or one with no signature, is not installed.
	f, exe = setup(selfupdatetest.Release{Bundle: []byte("{}")})
	f.found = map[string]bool{"cosign": true}
	code, out, errs = update(f, exe)
	if code != 0 || now(exe) != "the new afk" || !strings.Contains(out, "Verified the signature") {
		t.Fatalf("cosign accepts: %d %q %q", code, out, errs)
	}
	if len(f.ran) != 1 || f.ran[0][0] != "cosign" || f.ran[0][1] != "verify-blob" || !strings.Contains(strings.Join(f.ran[0], " "), selfupdate.Identity) {
		t.Errorf("cosign was asked: %v", f.ran)
	}
	f, exe = setup(selfupdatetest.Release{Bundle: []byte("{}")})
	f.found = map[string]bool{"cosign": true}
	f.answer["cosign verify-blob"] = func([]string) ([]byte, int) { return []byte("no matching signatures"), 1 }
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "cosign couldn't verify") || !strings.Contains(errs, "no matching signatures") || now(exe) != "the old afk" {
		t.Errorf("cosign rejects: %d %q", code, errs)
	}
	// cosign that fails and says nothing isn't quoted as saying ".".
	f, exe = setup(selfupdatetest.Release{Bundle: []byte("{}")})
	f.found = map[string]bool{"cosign": true}
	f.answer["cosign verify-blob"] = func([]string) ([]byte, int) { return nil, 1 }
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "cosign couldn't verify") || strings.Contains(errs, "It said") || strings.Contains(errs, "..") || now(exe) != "the old afk" {
		t.Errorf("a silent cosign: %d %q", code, errs)
	}
	// A bundle the download failed for is not "this release is unsigned".
	f, exe = setup(selfupdatetest.Release{Bundle: []byte("{}"), BundleStatus: 503})
	f.found = map[string]bool{"cosign": true}
	if code, _, errs := update(f, exe); code != 1 || strings.Contains(errs, "no cosign signature") || !strings.Contains(errs, "503") || now(exe) != "the old afk" {
		t.Errorf("a bundle that couldn't be downloaded: %d %q", code, errs)
	}
	// Without cosign nothing would have read the bundle, so a server
	// that failed to send it doesn't hold the update back.
	f, exe = setup(selfupdatetest.Release{Bundle: []byte("{}"), BundleStatus: 503})
	if code, out, errs := update(f, exe); code != 0 || now(exe) != "the new afk" || !strings.Contains(out, "cosign isn't installed") {
		t.Errorf("a bundle that couldn't be downloaded, without cosign: %d %q %q", code, out, errs)
	}
	// The checksums file is up and the archive isn't yet.
	f, exe = setup(selfupdatetest.Release{NoArchive: true})
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "aren't up yet") || now(exe) != "the old afk" {
		t.Errorf("a release with only its checksums up: %d %q", code, errs)
	}
	f, exe = setup(selfupdatetest.Release{})
	f.found = map[string]bool{"cosign": true}
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "no cosign signature") || now(exe) != "the old afk" {
		t.Errorf("no bundle with cosign installed: %d %q", code, errs)
	}

	// Another afk on the same machine isn't the script's to replace.
	f, _ = setup(selfupdatetest.Release{})
	other := filepath.Join(t.TempDir(), "afk")
	if err := os.WriteFile(other, []byte("built by hand"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := update(f, other); code != 1 || !strings.Contains(errs, "can't replace it") || now(other) != "built by hand" {
		t.Errorf("another afk: %d %q", code, errs)
	}
}

func TestLastLines(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		max  int
		want string
	}{
		{"", 3, 100, ""},
		{"\n\n", 3, 100, ""},
		{"a\nb\nc\n", 2, 100, "b\nc"},
		{"a\r\n\r\n  b  \r\n", 5, 100, "a\nb"},
		{"one\ntwo", 5, 5, "...e\ntwo"},
		{"h\u00e9llo", 1, 4, "...llo"},
	} {
		if got := lastLines([]byte(c.in), c.n, c.max); got != c.want {
			t.Errorf("lastLines(%q, %d, %d) = %q, want %q", c.in, c.n, c.max, got, c.want)
		}
	}
}

func TestMiseVersionSkipsWarnings(t *testing.T) {
	for in, want := range map[string]string{
		"0.6.0\n":                       "0.6.0",
		"mise WARN  something\n0.6.0\n": "0.6.0",
		"0.6.0 0.5.0\n":                 "0.6.0",
		"mise WARN  no version set\n":   "",
		"":                              "",
	} {
		if got := miseVersion([]byte(in)); got != want {
			t.Errorf("miseVersion(%q) = %q, want %q", in, got, want)
		}
	}
	for argv, want := range map[string]bool{"mise use -g x": true, "mise current x": true, "mise upgrade claude": false, "mise use x": false, "npm view": false} {
		if got := globalMise(strings.Fields(argv)); got != want {
			t.Errorf("globalMise(%q) = %v", argv, got)
		}
	}
}

// miseAgeRefusal is what mise 2026.11 prints when its npm installer
// turns afk away as a package name too new for minimumPackageAge.
const miseAgeRefusal = "mise by @jdx – installing 1 tool\n" +
	"mise \x1b[31m×\x1b[0m npm:@homelab0/afk@0.5.0 395ms · failed: aube install failed: refusing to add @homelab0/afk: the package name was first published at 2026-11-27T01:19:37.141Z, within the configured `minimumPackageAge` of 43200 minutes\n" +
	"mise 1/1 · installed 0 tools · 1 failed in 396ms\n" +
	"mise ERROR Failed to install npm:@homelab0/afk@0.5.0: aube install failed: refusing to add @homelab0/afk: the package name was first published at 2026-11-27T01:19:37.141Z, within the configured `minimumPackageAge` of 43200 minutes\n" +
	"  help: after verifying the package, set `allow_low_downloads = true` on `npm:@homelab0/afk` to approve it\n" +
	"mise ERROR Version: 2026.11.13 linux-x64 (2026-11-23)\n"

func TestMiseRefusalReadsWhy(t *testing.T) {
	why, ok := miseRefusal([]byte(miseAgeRefusal))
	if !ok || why != "the package name was first published at 2026-11-27T01:19:37.141Z, within the configured `minimumPackageAge` of 43200 minutes" {
		t.Errorf("%v %q", ok, why)
	}
	for name, out := range map[string]string{
		"another failure":                      "mise ERROR network unreachable\n",
		"mise's own warning naming the option": "mise WARN install_env is ignored by embedded aube; use allow_low_downloads\nmise ERROR network unreachable\n",
		"a refusal of another package":         "refusing to add left-pad: only 3 weekly downloads\nhelp: set `allow_low_downloads = true` on `npm:left-pad`\n",
		"a refusal the approval can't lift":    "refusing to add @homelab0/afk: it has a malicious-package advisory\n",
	} {
		if _, ok := miseRefusal([]byte(out)); ok {
			t.Errorf("%s read as a refusal", name)
		}
	}
	// An aube CLI names the flag rather than the option.
	if why, ok := miseRefusal([]byte("refusing to add @homelab0/afk: only 12 weekly downloads (threshold: 1000)\nhelp: pass --allow-low-downloads to approve it\n")); !ok || why != "only 12 weekly downloads (threshold: 1000)" {
		t.Errorf("aube CLI: %v %q", ok, why)
	}
}

func TestUpdateOffersToApproveAfkInMise(t *testing.T) {
	const miseExe = "/home/me/.local/share/mise/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk"
	setup := func(yes, tty bool) *fakeOps {
		f := newFake(t, nil)
		f.yes, f.tty = yes, tty
		f.answer["npm view"] = npmView("0.5.0")
		f.answer["mise use"] = func(a []string) ([]byte, int) {
			if strings.Contains(a[3], "[allow_low_downloads=true]") {
				return nil, 0
			}
			return []byte(miseAgeRefusal), 1
		}
		f.answer["mise current"] = func([]string) ([]byte, int) { return []byte("0.5.0\n"), 0 }
		return f
	}
	approve := "mise use -g npm:@homelab0/afk[allow_low_downloads=true]@0.5.0"
	shown := "mise use -g 'npm:@homelab0/afk[allow_low_downloads=true]@0.5.0'"

	// A yes in a terminal approves afk alone and installs it.
	f := setup(true, true)
	var o, e bytes.Buffer
	code := selfUpdate(f.ops(), "0.4.0", miseExe, miseExe, t.TempDir(), nil, &o, &e)
	got := installs(f)
	if code != 0 || len(got) != 3 || got[1] != approve || got[2] != "mise current npm:@homelab0/afk" || !strings.Contains(o.String(), "Updated to afk 0.5.0") {
		t.Errorf("approve: %d %q %q %v", code, o.String(), e.String(), got)
	}
	if !strings.Contains(e.String(), "mise refused to install @homelab0/afk 0.5.0") || !strings.Contains(e.String(), "minimumPackageAge") || strings.Contains(e.String(), "\x1b") || strings.Contains(e.String(), "mise ERROR") {
		t.Errorf("explanation: %q", e.String())
	}
	if !strings.Contains(o.String(), shown) || !strings.Contains(o.String(), "every other package") {
		t.Errorf("command to copy: %q", o.String())
	}
	// -y answers the update, not the approval: it shows the command.
	f = setup(true, true)
	o.Reset()
	e.Reset()
	if code := selfUpdate(f.ops(), "0.4.0", miseExe, miseExe, t.TempDir(), []string{"-y"}, &o, &e); code != 1 || len(installs(f)) != 1 || !strings.Contains(o.String(), shown) || !strings.Contains(o.String(), "without -y") {
		t.Errorf("-y: %d %q %v", code, o.String(), installs(f))
	}
	// Any other mise failure is passed on, a line at a time, without
	// offering the approval.
	f = setup(true, true)
	f.answer["mise use"] = func([]string) ([]byte, int) { return []byte("mise ERROR network unreachable\n"), 1 }
	o.Reset()
	e.Reset()
	if code := selfUpdate(f.ops(), "0.4.0", miseExe, miseExe, t.TempDir(), nil, &o, &e); code != 1 || len(installs(f)) != 1 || !strings.Contains(e.String(), "It said:\n  mise ERROR network unreachable\n") || strings.Contains(o.String(), "allow_low_downloads") {
		t.Errorf("other failure: %d %q %q", code, o.String(), e.String())
	}
}

func TestUpdateMiseApprovalDeclinedOrRefusedAgain(t *testing.T) {
	const miseExe = "/home/me/.local/share/mise/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk"
	f := newFake(t, nil)
	f.answer["npm view"] = npmView("0.5.0")
	f.answer["mise use"] = func([]string) ([]byte, int) { return []byte(miseAgeRefusal), 1 }
	// Yes to the update, no to the approval: only the first mise use ran.
	asked := 0
	o := f.ops()
	o.confirm = func(string) bool { asked++; return asked == 1 }
	var out, errb bytes.Buffer
	if code := selfUpdate(o, "0.4.0", miseExe, miseExe, t.TempDir(), nil, &out, &errb); code != 1 || asked != 2 || len(installs(f)) != 1 || !strings.Contains(out.String(), "Nothing was changed") {
		t.Errorf("declined: %d %d %q %v", code, asked, out.String(), installs(f))
	}
	// Refused again with the approval: that failure is passed on.
	f = newFake(t, nil)
	f.yes = true
	f.answer["npm view"] = npmView("0.5.0")
	f.answer["mise use"] = func([]string) ([]byte, int) { return []byte(miseAgeRefusal), 1 }
	out.Reset()
	errb.Reset()
	if code := selfUpdate(f.ops(), "0.4.0", miseExe, miseExe, t.TempDir(), nil, &out, &errb); code != 1 || len(installs(f)) != 2 || !strings.Contains(errb.String(), "[allow_low_downloads=true]@0.5.0' failed (exit 1). It said:") || strings.Contains(out.String(), "Updated to") {
		t.Errorf("refused again: %d %q %q %v", code, out.String(), errb.String(), installs(f))
	}
	// The approval runs from AFK's own folder, like every global mise use.
	if !globalMise(miseApproveCommand("0.5.0")) {
		t.Error("the approval would run in the current folder")
	}
}

func TestUpdateFailureKeepsNpmsReason(t *testing.T) {
	eacces := "npm error code EACCES\nnpm error syscall mkdir\nnpm error path /usr/lib/node_modules/@homelab0\nnpm error errno -13\nnpm error Error: EACCES: permission denied, mkdir '/usr/lib/node_modules/@homelab0'\nnpm error\nnpm error The operation was rejected by your operating system.\nnpm error It is likely you do not have the permissions to access this file as the current user\nnpm error\nnpm error If you believe this might be a permissions issue, please double-check the\nnpm error permissions of the file and its containing directories, or try running\nnpm error the command again as root/Administrator.\nnpm error A complete log of this run can be found in: /home/me/.npm/_logs/x.log\n"
	f := newFake(t, nil)
	f.yes = true
	f.answer["npm view"] = npmView("0.5.0")
	f.answer["npm install"] = func([]string) ([]byte, int) { return []byte(eacces), 243 }
	var out, errb bytes.Buffer
	const npmExe = "/usr/lib/node_modules/@homelab0/afk/node_modules/@homelab0/afk-linux-x64/bin/afk"
	if code := selfUpdate(f.ops(), "0.4.0", npmExe, npmExe, t.TempDir(), nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "  npm error code EACCES\n") || !strings.Contains(errb.String(), "  ...\n") || !strings.Contains(errb.String(), "A complete log") {
		t.Errorf("npm EACCES: %d %q", code, errb.String())
	}
}

func TestShellLineQuotesBrackets(t *testing.T) {
	if got := shellLine([]string{"mise", "use", "-g", "npm:@x/y[a=true]@1", "it's"}); got != `mise use -g 'npm:@x/y[a=true]@1' 'it'\''s'` {
		t.Error(got)
	}
}

// installs is what an update ran, apart from npm view.
func installs(f *fakeOps) []string {
	var got []string
	for _, r := range f.ran {
		if len(r) > 1 && r[1] != "view" {
			got = append(got, strings.Join(r, " "))
		}
	}
	return got
}

// npm can list a version before it serves the platform package's files.
// afk update then waits instead of installing a wrapper with no binary.
func TestUpdateWaitsForThePlatformPackage(t *testing.T) {
	const npmExe = "/usr/local/lib/node_modules/@homelab0/afk-linux-x64/bin/afk"
	plat, ok := npmPlatformPackage(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("no npm package for this platform")
	}
	try := func(view func([]string) ([]byte, int), status int, argv ...string) (*fakeOps, int, string) {
		f := newFake(t, nil)
		f.yes = true
		f.answer["npm view"] = func(a []string) ([]byte, int) {
			if strings.HasPrefix(a[2], plat+"@") {
				return view(a)
			}
			return npmView("0.5.0")(a)
		}
		o := f.ops()
		var asked []string
		o.head = func(_ context.Context, url string) (int, error) {
			asked = append(asked, url)
			return status, nil
		}
		var out, errb bytes.Buffer
		code := selfUpdate(o, "0.4.0", npmExe, npmExe, t.TempDir(), argv, &out, &errb)
		if status != 0 && len(asked) != 1 {
			t.Errorf("asked for %v, want the tarball once", asked)
		}
		return f, code, out.String()
	}
	tarball := func([]string) ([]byte, int) {
		return []byte(`"https://registry.example/` + plat + `-0.5.0.tgz"` + "\n"), 0
	}
	notYet := "isn't serving " + plat + "@0.5.0 yet"
	if f, code, out := try(tarball, 404); code != 1 || !strings.Contains(out, notYet) || len(installs(f)) != 0 {
		t.Errorf("tarball 404: %d %q %v", code, out, f.ran)
	}
	if f, code, out := try(tarball, 404, "--check"); code != 0 || !strings.Contains(out, notYet) || len(installs(f)) != 0 {
		t.Errorf("--check: %d %q %v", code, out, f.ran)
	}
	// --dry-run still shows the plan, and runs nothing.
	if f, code, out := try(tarball, 404, "--dry-run"); code != 0 || !strings.Contains(out, notYet) || !strings.Contains(out, "dry run") || len(installs(f)) != 0 {
		t.Errorf("--dry-run: %d %q %v", code, out, f.ran)
	}
	e404 := func([]string) ([]byte, int) {
		return []byte("npm error code E404\nnpm error 404 No match found for version 0.5.0\n"), 1
	}
	if f, code, out := try(e404, 0); code != 1 || !strings.Contains(out, notYet) || len(installs(f)) != 0 {
		t.Errorf("npm E404: %d %q %v", code, out, f.ran)
	}
	// Served, or anything AFK can't tell (a registry wanting a sign-in),
	// goes ahead.
	for _, status := range []int{200, 401} {
		if f, code, out := try(tarball, status); code != 0 || !strings.Contains(out, "Updated to afk 0.5.0") || len(installs(f)) != 1 {
			t.Errorf("status %d: %d %q %v", status, code, out, f.ran)
		}
	}
}

func TestNpmPlatformPackage(t *testing.T) {
	for _, c := range []struct{ goos, goarch, want string }{
		{"linux", "amd64", "@homelab0/afk-linux-x64"},
		{"darwin", "arm64", "@homelab0/afk-darwin-arm64"},
		{"windows", "amd64", "@homelab0/afk-win32-x64"},
		{"freebsd", "amd64", ""},
	} {
		if got, _ := npmPlatformPackage(c.goos, c.goarch); got != c.want {
			t.Errorf("%s/%s: %q", c.goos, c.goarch, got)
		}
	}
}
