package main

import (
	"bytes"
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
		{"C:/Users/me/scoop/shims/afk.exe", "C:/Users/me/scoop/apps/afk/current/afk.exe", "Scoop", "scoop update afk"},
		{"/usr/bin/afk", "/usr/bin/afk", "a system package", ""},
		{"/usr/local/bin/afk", "/usr/local/bin/afk", "self-managed", ""},
		// npm under Homebrew's node is still npm.
		{"/opt/homebrew/bin/afk", "/opt/homebrew/lib/node_modules/@homelab0/afk/node_modules/@homelab0/afk-darwin-arm64/bin/afk", "npm", "npm install -g @homelab0/afk@0.5.0"},
		{"/home/me/.local/share/mise/shims/afk", "/home/me/.local/share/mise/installs/npm-homelab0-afk/0.4.0/lib/node_modules/@homelab0/afk-linux-x64/bin/afk", "mise", ""},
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
	run := func(have, exe string, yes bool, argv ...string) (*fakeOps, int, string, string) {
		f := newFake(t, nil)
		f.yes = yes
		f.answer["npm view"] = npmView("0.5.0")
		f.releases = selfupdate.Source{Base: selfupdatetest.Server(t, selfupdatetest.Release{Version: "0.5.0", Binary: []byte("new"), OS: runtime.GOOS, Arch: runtime.GOARCH}).URL}
		var out, errb bytes.Buffer
		code := selfUpdate(f.ops(), have, exe, exe, "/home/me", argv, &out, &errb)
		return f, code, out.String(), errb.String()
	}
	installs := func(f *fakeOps) []string {
		var got []string
		for _, r := range f.ran {
			if len(r) > 1 && r[1] != "view" {
				got = append(got, strings.Join(r, " "))
			}
		}
		return got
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
	if code := selfUpdate(noisy.ops(), "0.4.0", npmExe, npmExe, "/home/me", []string{"--check"}, &no, &ne); code != 0 || !strings.Contains(no.String(), "afk 0.5.0 is out") {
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
	// A build AFK can't replace says how to get the new one.
	if f, code, _, errs := run("0.4.0", "/opt/afk/afk", true); code != 1 || !strings.Contains(errs, "releases") || len(installs(f)) != 0 {
		t.Errorf("self-managed: %d %q", code, errs)
	}
	// go install needs no npm: the newest version comes from GitHub.
	f, code, out, _ = run("0.4.0", "/home/me/go/bin/afk", true)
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
	// Nobody to ask and no -y: nothing is run.
	fk := newFake(t, nil)
	fk.tty = false
	fk.answer["npm view"] = npmView("0.5.0")
	var o, e bytes.Buffer
	if code := selfUpdate(fk.ops(), "0.4.0", npmExe, npmExe, "/home/me", nil, &o, &e); code != 2 || len(installs(fk)) != 0 {
		t.Errorf("no terminal: %d %v", code, fk.ran)
	}
}

// An afk the install script put in place is replaced by AFK itself, from
// a release archive it checked first.
func TestAfkUpdateAfterTheInstallScript(t *testing.T) {
	setup := func(rel selfupdatetest.Release) (*fakeOps, string) {
		f := newFake(t, nil)
		f.yes = true
		f.home = t.TempDir()
		rel.Version, rel.OS, rel.Arch = "0.6.0", runtime.GOOS, runtime.GOARCH
		if rel.Binary == nil {
			rel.Binary = []byte("the new afk")
		}
		f.releases = selfupdate.Source{Base: selfupdatetest.Server(t, rel).URL}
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
		if err := os.WriteFile(filepath.Join(state, selfupdate.ReceiptName), []byte("install.sh\n"+exe+"\n"), 0o644); err != nil {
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

	// --check and --dry-run download nothing.
	f, exe := setup(selfupdatetest.Release{})
	for _, flag := range []string{"--check", "--dry-run"} {
		if code, out, _ := update(f, exe, flag); code != 0 || !strings.Contains(out, "afk 0.6.0 is out") || now(exe) != "the old afk" {
			t.Errorf("%s: %d %q", flag, code, out)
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
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "cosign couldn't verify") || now(exe) != "the old afk" {
		t.Errorf("cosign rejects: %d %q", code, errs)
	}
	f, exe = setup(selfupdatetest.Release{})
	f.found = map[string]bool{"cosign": true}
	if code, _, errs := update(f, exe); code != 1 || !strings.Contains(errs, "no cosign signature") || now(exe) != "the old afk" {
		t.Errorf("no bundle with cosign installed: %d %q", code, errs)
	}

	// Another afk on the same machine isn't the script's to replace.
	f, exe = setup(selfupdatetest.Release{})
	other := filepath.Join(t.TempDir(), "afk")
	if err := os.WriteFile(other, []byte("built by hand"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := update(f, other); code != 1 || !strings.Contains(errs, "can't replace it") || now(other) != "built by hand" {
		t.Errorf("another afk: %d %q", code, errs)
	}
}
