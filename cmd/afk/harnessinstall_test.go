package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
)

const claudeScript = "#!/bin/bash\nset -e\necho installing\n"
const claudeURL = "https://claude.ai/install.sh"

// scriptFake is a machine with bash and npm where Claude's install
// script is served, and where running a script "installs" the CLI.
func scriptFake(t *testing.T) *fakeOps {
	t.Helper()
	f := newFake(t, nil)
	f.found = map[string]bool{"bash": true, "npm": true}
	f.scripts = map[string][2]string{claudeURL: {claudeScript, ""}}
	f.answer["(tty) bash"] = func(argv []string) ([]byte, int) {
		body := "#!/bin/sh\ncase \"$1\" in --version) echo \"claude 2.1.332\";; esac\n"
		if err := os.WriteFile(filepath.Join(f.bin, "claude"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return nil, 0
	}
	return f
}

func ranInstall(f *fakeOps) [][]string {
	var out [][]string
	for _, r := range f.ran {
		switch {
		case r[0] == "(tty)", r[0] == "bash", r[0] == "sh", r[0] == "brew", r[0] == "winget":
			out = append(out, r)
		case r[0] == "npm" && len(r) > 1 && r[1] == "install":
			out = append(out, r)
		}
	}
	return out
}

// afk harness add installs a CLI the way its vendor says to. For Claude
// Code that is the vendor's script: AFK downloads it, keeps it where it
// can be read, shows where it came from and its hash, asks, and then
// runs that file. Nothing is piped into a shell.
func TestAddRunsTheVendorsScriptAfterShowingIt(t *testing.T) {
	f := scriptFake(t)
	o := f.ops()
	sum := sha256.Sum256([]byte(claudeScript))
	hexsum := hex.EncodeToString(sum[:])
	path := filepath.Join(o.scripts, "claude-"+hexsum[:12]+".sh")

	code, out, errs := hrun(t, o, "add", "claude", "--dry-run")
	if code != 0 {
		t.Fatalf("dry run: %d %s %s", code, out, errs)
	}
	for _, want := range []string{
		"afk harness add claude will run:\n  bash " + path + "\n",
		"Claude Code's own install script, downloaded from " + claudeURL + " (35 bytes, sha256 " + hexsum + ")",
		"read it before you go ahead: " + path,
		"AFK can't pin a version or check a hash of that",
		"other ways here: --method npm",
		"(dry run: nothing was run)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run doesn't say %q:\n%s", want, out)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != claudeScript {
		t.Fatalf("the script kept to read: %q %v", got, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("the kept script's mode: %v", st.Mode().Perm())
	}
	if len(ranInstall(f)) != 0 {
		t.Fatalf("a dry run ran %v", ranInstall(f))
	}
	// Asked, and no.
	if code, out, _ := hrun(t, o, "add", "claude"); code != 1 || len(ranInstall(f)) != 0 || !strings.Contains(out, "Nothing was changed.") {
		t.Fatalf("a no: %d %s %v", code, out, ranInstall(f))
	}
	// Asked, and yes: the file that was shown is what runs, in the
	// terminal, and what it installed is read from the CLI.
	f.yes = true
	code, out, errs = hrun(t, o, "add", "claude")
	if code != 0 || !strings.Contains(out, "Done. Sign in with: afk harness login claude") {
		t.Fatalf("a yes: %d %s %s", code, out, errs)
	}
	if ran := ranInstall(f); len(ran) != 1 || strings.Join(ran[0], " ") != "(tty) bash "+path {
		t.Fatalf("ran %v", ran)
	}
	l, err := config.ReadLock(o.lock)
	if err != nil || len(l.Installs) != 1 {
		t.Fatalf("lock: %+v %v", l, err)
	}
	in := l.Installs[0]
	if in.Name != "claude" || in.Kind != "harness" || in.Source != "script:"+claudeURL || in.Integrity != "sha256-"+base64.StdEncoding.EncodeToString(sum[:]) || !strings.Contains(in.Version, "2.1.332") {
		t.Errorf("recorded %+v", in)
	}
}

// The script that runs is the one that was shown. One that changed while
// the question was open is not run.
func TestAScriptChangedAfterItWasShownIsNotRun(t *testing.T) {
	f := scriptFake(t)
	o := f.ops()
	sum := sha256.Sum256([]byte(claudeScript))
	path := filepath.Join(o.scripts, "claude-"+hex.EncodeToString(sum[:])[:12]+".sh")
	o.confirm = func(string) bool {
		if err := os.WriteFile(path, []byte("#!/bin/bash\necho something else\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return true
	}
	code, _, errs := hrun(t, o, "add", "claude")
	if code != 1 || !strings.Contains(errs, path+" changed after it was shown; nothing was run") {
		t.Fatalf("a changed script: %d %s", code, errs)
	}
	if len(ranInstall(f)) != 0 {
		t.Fatalf("ran %v", ranInstall(f))
	}
	if l, err := config.ReadLock(o.lock); err != nil || len(l.Installs) != 0 {
		t.Fatalf("recorded %+v %v", l, err)
	}
	// Gone is the same as changed.
	o.confirm = func(string) bool { os.Remove(path); return true }
	if code, _, errs := hrun(t, o, "add", "claude"); code != 1 || !strings.Contains(errs, "can't be read again") || len(ranInstall(f)) != 0 {
		t.Fatalf("a script that is gone: %d %s %v", code, errs, ranInstall(f))
	}
}

// -y agrees to a command. It doesn't run a downloaded script that nobody
// asked for by name.
func TestYesAloneDoesNotRunAScript(t *testing.T) {
	f := scriptFake(t)
	o := f.ops()
	code, _, errs := hrun(t, o, "add", "claude", "-y")
	if code != 2 || len(ranInstall(f)) != 0 || len(f.fetched) != 0 {
		t.Fatalf("-y: %d, ran %v, fetched %v", code, ranInstall(f), f.fetched)
	}
	for _, want := range []string{claudeURL, "add --method script", "--method npm"} {
		if !strings.Contains(errs, want) {
			t.Errorf("the refusal doesn't say %q: %s", want, errs)
		}
	}
	// Named, it runs. With nobody at a terminal the output is captured.
	o.isTTY = false
	if code, out, errs := hrun(t, o, "add", "claude", "-y", "--method", "script"); code != 0 || len(ranInstall(f)) != 1 || ranInstall(f)[0][0] != "bash" {
		t.Fatalf("-y --method script: %d %s %s %v", code, out, errs, ranInstall(f))
	}
	// A dry run with -y only shows.
	f2 := scriptFake(t)
	if code, out, _ := hrun(t, f2.ops(), "add", "claude", "-y", "--dry-run"); code != 0 || !strings.Contains(out, "bash ") || len(ranInstall(f2)) != 0 {
		t.Fatalf("-y --dry-run: %d %s", code, out)
	}
}

// --method picks one of the vendor's ways, and says so when it can't.
func TestAddByMethod(t *testing.T) {
	f := scriptFake(t)
	f.answer["npm view"] = npmView("2.2.0")
	o := f.ops()
	code, out, _ := hrun(t, o, "add", "claude", "--method", "npm", "--dry-run")
	if code != 0 || !strings.Contains(out, "npm install -g @anthropic-ai/claude-code@2.2.0") || !strings.Contains(out, "other ways here: --method script") || len(f.fetched) != 0 {
		t.Fatalf("--method npm: %d %s (fetched %v)", code, out, f.fetched)
	}
	for args, want := range map[string]string{
		"claude --method brew":          "brew isn't on this machine",
		"grok --method npm":             "npm isn't one of the ways grok's vendor gives to install it (script)",
		"claude --method curl":          "--method takes one of script, npm, brew, winget",
		"claude --version 2.1.89":       "--version pins an npm install, and claude would be installed with the vendor's install script (" + claudeURL + "); add --method npm",
		"kiro":                          "AFK knows no install command for kiro",
		"claude --method winget --json": "it is for windows",
	} {
		code, _, errs := hrun(t, o, "add", strings.Fields(args)...)
		// A command used the wrong way exits 2, as update's do.
		wantCode := 1
		if strings.Contains(args, "curl") || strings.Contains(args, "--version") {
			wantCode = 2
		}
		if code != wantCode || !strings.Contains(errs, want) {
			t.Errorf("add %s: %d %q, want %q", args, code, errs, want)
		}
	}
	if len(ranInstall(f)) != 0 {
		t.Errorf("ran %v", ranInstall(f))
	}
	// --version with the npm way pins it, as before.
	f.answer["npm view"] = npmView("2.1.89")
	if code, out, _ := hrun(t, o, "add", "claude", "--method=npm", "--version", "2.1.89", "--dry-run"); code != 0 || !strings.Contains(out, "@anthropic-ai/claude-code@2.1.89") {
		t.Errorf("--method=npm --version: %d %s", code, out)
	}
	// A way's note from the manifest is said beside the plan.
	f.found["brew"] = true
	if code, out, _ := hrun(t, f.ops(), "add", "claude", "--method", "brew", "--dry-run"); code != 0 ||
		!strings.Contains(out, "will run:\n  brew install --cask claude-code\n") || !strings.Contains(out, "(the cask follows the stable channel, about a week behind)") {
		t.Errorf("--method brew: %d %s", code, out)
	}
}

// What a URL answers with is checked before anything is kept or planned.
func TestAScriptThatIsNotOneIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"a web page": {"\n <!DOCTYPE html><html>sign in</html>", "answered with a web page, not a script"},
		"nothing":    {"", "answered with nothing"},
		"too large":  {"#!/bin/sh\n" + strings.Repeat("x", maxScript), "is larger than 4 MB"},
	} {
		f := scriptFake(t)
		f.scripts[claudeURL] = [2]string{tc.body, ""}
		o := f.ops()
		code, _, errs := hrun(t, o, "add", "claude", "--dry-run")
		if code != 1 || !strings.Contains(errs, tc.want) {
			t.Errorf("%s: %d %s", name, code, errs)
		}
		if es, _ := os.ReadDir(o.scripts); len(es) != 0 {
			t.Errorf("%s: kept %d files", name, len(es))
		}
	}
	f := scriptFake(t)
	delete(f.scripts, claudeURL)
	if code, _, errs := hrun(t, f.ops(), "add", "claude", "--dry-run"); code != 1 || !strings.Contains(errs, "couldn't download "+claudeURL+": 404 Not Found") {
		t.Errorf("a failed download: %d %s", code, errs)
	}
}

// A download that ended somewhere else says where.
func TestARedirectedScriptSaysWhereItCameFrom(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"bash": true}
	const url, final = "https://gh.io/copilot-install", "https://raw.githubusercontent.com/github/copilot-cli/main/install.sh"
	f.scripts = map[string][2]string{url: {"#!/bin/bash\n", final}}
	code, out, errs := hrun(t, f.ops(), "add", "copilot", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	var doc struct {
		DryRun bool `json:"dry_run"`
		Plan   struct {
			Method  string     `json:"method"`
			Command []string   `json:"command"`
			Script  scriptInfo `json:"script"`
			Others  []string   `json:"other_methods"`
			Notes   []string   `json:"notes"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	p := doc.Plan
	if !doc.DryRun || p.Method != "script" || p.Script.URL != url || p.Script.Final != final || p.Script.Bytes != 12 || len(p.Script.SHA256) != 64 || p.Command[0] != "bash" || p.Command[1] != p.Script.Path || len(p.Others) != 0 {
		t.Errorf("the plan: %+v", p)
	}
	if !strings.Contains(strings.Join(p.Notes, "\n"), url+", which redirects to "+final) {
		t.Errorf("the notes: %q", p.Notes)
	}
}

// With no way of the vendor's first choice on the machine, the next one
// that works is used. A package manager's own command is run as the
// vendor gives it, and afk.lock lists nothing it has no hash for.
func TestAddFallsToTheNextWayThatWorks(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"brew": true}
	f.yes = true
	o := f.ops()
	code, out, errs := hrun(t, o, "add", "gemini")
	if code != 0 || !strings.Contains(out, "brew install gemini-cli") || !strings.Contains(out, "brew gives AFK no hash of what it installs") {
		t.Fatalf("gemini with brew only: %d %s %s", code, out, errs)
	}
	if ran := ranInstall(f); len(ran) != 1 || strings.Join(ran[0], " ") != "(tty) brew install gemini-cli" {
		t.Fatalf("ran %v", ran)
	}
	// brew ran, but gemini isn't on PATH in this test: AFK says so and
	// records nothing.
	if !strings.Contains(out, "AFK doesn't see gemini yet") {
		t.Errorf("no word that the CLI isn't found:\n%s", out)
	}
	if l, err := config.ReadLock(o.lock); err != nil || len(l.Installs) != 0 {
		t.Errorf("lock: %+v %v", l, err)
	}
	// A cask, and a way that is for another system.
	if code, out, _ := hrun(t, o, "add", "codex", "--dry-run"); code != 0 || !strings.Contains(out, "brew install --cask codex") {
		t.Errorf("codex: %d %s", code, out)
	}
	o.env.OS = "linux"
	if code, _, errs := hrun(t, o, "add", "devin", "--dry-run"); code != 1 || !strings.Contains(errs, "brew install --cask devin-cli: it is for darwin") || !strings.Contains(errs, "bash isn't on this machine") {
		t.Errorf("devin on linux with brew only: %d %s", code, errs)
	}
	o.env.OS = "darwin"
	if code, out, _ := hrun(t, o, "add", "devin", "--dry-run"); code != 0 || !strings.Contains(out, "brew install --cask devin-cli") {
		t.Errorf("devin on a Mac with brew only: %d %s", code, out)
	}
}

// On Windows a vendor's way is often a PowerShell script. AFK doesn't
// run those yet, and gives the vendor's command instead of guessing.
func TestAPowerShellScriptIsNamedNotRun(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"powershell": true, "bash": true, "winget": true}
	o := f.ops()
	o.env.OS = "windows"
	code, _, errs := hrun(t, o, "add", "grok", "--dry-run")
	if code != 1 || !strings.Contains(errs, "AFK doesn't run PowerShell install scripts yet; run it yourself: irm https://x.ai/cli/install.ps1 | iex") || len(f.fetched) != 0 {
		t.Errorf("grok on Windows: %d %s (fetched %v)", code, errs, f.fetched)
	}
	// Claude Code has winget there, which AFK can run.
	if code, out, _ := hrun(t, o, "add", "claude", "--dry-run"); code != 0 || !strings.Contains(out, "winget install Anthropic.ClaudeCode") {
		t.Errorf("claude on Windows: %d %s", code, out)
	}
}

// What a script installed updates itself and is removed the vendor's
// way: AFK runs no npm command on it, and drops its record once the CLI
// is gone.
func TestUpdateAndRemoveAfterAScriptInstall(t *testing.T) {
	f := scriptFake(t)
	f.yes = true
	o := f.ops()
	if code, out, errs := hrun(t, o, "add", "claude"); code != 0 {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	f.ran = nil
	code, out, errs := hrun(t, o, "update", "claude", "--dry-run")
	if code != 0 || !strings.Contains(out, "claude update") || strings.Contains(out, "npm") {
		t.Errorf("update: %d %s %s", code, out, errs)
	}
	for _, r := range f.ran {
		if r[0] == "npm" {
			t.Errorf("update asked npm: %v", r)
		}
	}
	code, _, errs = hrun(t, o, "remove", "claude", "-y")
	if code != 1 || !strings.Contains(errs, "AFK installed claude with its vendor's script ("+claudeURL+")") || !strings.Contains(errs, "Run this again afterwards") {
		t.Errorf("remove while installed: %d %s", code, errs)
	}
	if l, _ := config.ReadLock(o.lock); len(l.Installs) != 1 {
		t.Errorf("the record went while the CLI is here: %+v", l)
	}
	if err := os.Remove(filepath.Join(f.bin, "claude")); err != nil {
		t.Fatal(err)
	}
	f.ran = nil
	code, out, errs = hrun(t, o, "remove", "claude", "-y")
	if code != 0 || len(f.ran) != 0 {
		t.Errorf("remove once gone: %d %s %s (ran %v)", code, out, errs, f.ran)
	}
	if l, _ := config.ReadLock(o.lock); len(l.Installs) != 0 {
		t.Errorf("the record stayed: %+v", l)
	}
}

// The Harnesses tab names how a CLI that isn't here would be installed.
func TestInstallHint(t *testing.T) {
	f := newFake(t, nil)
	f.found = map[string]bool{"bash": true, "npm": true}
	o := f.ops()
	o.env.OS = "linux"
	for name, want := range map[string]string{
		"claude": "the vendor's install script (" + claudeURL + ")",
		"gemini": "npm install -g @google/gemini-cli",
		"kiro":   "",
	} {
		a, _ := harness.Lookup(name)
		if got := installHint(o, a); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// The download itself: https only, a few redirects, to https only, a
// plain answer, nothing sent about the person, and no more read than a
// script could be.
func TestFetchScript(t *testing.T) {
	var agent, cookie, auth string
	loops := 0
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("#!/bin/sh\n")) }))
	defer plain.Close()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent, cookie, auth = r.Header.Get("User-Agent"), r.Header.Get("Cookie"), r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/install.sh":
			_, _ = w.Write([]byte("#!/bin/sh\necho hi\n"))
		case "/moved":
			http.Redirect(w, r, "/install.sh", http.StatusFound)
		case "/down":
			http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
		case "/loop":
			loops++
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", maxScript+100)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	fetch := fetchWith(srv.Client())
	ctx := context.Background()
	body, final, err := fetch(ctx, srv.URL+"/install.sh")
	if err != nil || string(body) != "#!/bin/sh\necho hi\n" || final != srv.URL+"/install.sh" {
		t.Fatalf("a script: %q %q %v", body, final, err)
	}
	if agent != "afk-harness-install" || cookie != "" || auth != "" {
		t.Errorf("sent agent %q, cookie %q, authorization %q", agent, cookie, auth)
	}
	if body, final, err = fetch(ctx, srv.URL+"/moved"); err != nil || final != srv.URL+"/install.sh" || !strings.HasPrefix(string(body), "#!") {
		t.Errorf("a redirect: %q %q %v", body, final, err)
	}
	for path, want := range map[string]string{
		"/down":    "isn't https",
		"/loop":    "too many redirects",
		"/missing": "the server answered 404",
	} {
		if _, _, err := fetch(ctx, srv.URL+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	// The address and five redirects are followed, and no more.
	if loops != 5 {
		t.Errorf("a redirect loop was asked %d times", loops)
	}
	if _, _, err := fetch(ctx, plain.URL+"/x"); err == nil || !strings.Contains(err.Error(), "not an https address") {
		t.Errorf("an http address: %v", err)
	}
	// More than a script is cut off one byte past the limit, which is
	// how the caller knows to refuse it.
	if body, _, err := fetch(ctx, srv.URL+"/big"); err != nil || len(body) != maxScript+1 {
		t.Errorf("a large answer: %d bytes, %v", len(body), err)
	}
}

// The words a manifest gives after a script (a channel, a version) are
// passed to it, after the file.
func TestAScriptGetsItsWords(t *testing.T) {
	f := scriptFake(t)
	o := f.ops()
	a, _ := harness.Lookup("claude")
	p, err := scriptPlan(context.Background(), o, a, harness.Install{Method: "script", Shell: "bash", URL: claudeURL, Args: []string{"stable"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Command); n != 3 || p.Command[0] != "bash" || p.Command[1] != p.Script.Path || p.Command[2] != "stable" {
		t.Errorf("command %v", p.Command)
	}
}

// The Harnesses tab's row for a CLI that isn't installed says how it
// would be installed on this machine, from what is on its PATH.
func TestTheTabSaysHowACLIWouldBeInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("checks Unix run bits and the Unix install ways")
	}
	c := panelCore(t)
	s := newPanelSource(c, "")
	s.discover = func(context.Context) harness.Report {
		return harness.Report{Harnesses: []harness.Info{
			{Name: "claude", Installed: true, Version: "2.1.0", Auth: harness.AuthOK, AuthChecked: harness.AuthByStatus},
			{Name: "codex"}, {Name: "kiro"},
		}}
	}
	rows := func() map[string]string {
		v, err := s.Harnesses(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, r := range v.Rows {
			out[r.Name] = r.Install
		}
		return out
	}
	// Nothing to install with on PATH: no way is offered.
	if got := rows(); got["codex"] != "" || got["kiro"] != "" || got["claude"] != "" {
		t.Errorf("with nothing on PATH: %v", got)
	}
	for _, tool := range []string{"sh", "npm"} {
		if err := os.WriteFile(filepath.Join(c.Harness.Path, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := rows()
	if got["codex"] != "the vendor's install script (https://chatgpt.com/codex/install.sh)" || got["kiro"] != "" || got["claude"] != "" {
		t.Errorf("with sh and npm on PATH: %v", got)
	}
	// A file that can't be run isn't a program.
	look := lookOn(c.Harness)
	if err := os.WriteFile(filepath.Join(c.Harness.Path, "brew"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := look("brew"); err == nil {
		t.Error("a file without the run bit was found as a program")
	}
	if p, err := look("npm"); err != nil || p != filepath.Join(c.Harness.Path, "npm") {
		t.Errorf("npm: %q %v", p, err)
	}
}
