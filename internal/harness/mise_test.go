package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeMise lays out a mise data folder: a mise executable, a shims folder
// with a link per name, and an installs folder. It returns the data
// folder and the shims folder.
func fakeMise(t *testing.T, shims ...string) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinked shims")
	}
	data := filepath.Join(t.TempDir(), "mise")
	bin := filepath.Join(t.TempDir(), "mise")
	writeExe(t, bin, "echo mise-was-run >&2\nexit 9")
	sd := filepath.Join(data, "shims")
	if err := os.MkdirAll(sd, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, s := range shims {
		if err := os.Symlink(bin, filepath.Join(sd, s)); err != nil {
			t.Fatal(err)
		}
	}
	return data, sd
}

// stubMiseList replaces `mise ls --current --json` with out (or err) and
// counts the calls.
func stubMiseList(t *testing.T, out string, err error) *int {
	t.Helper()
	resetMiseCache()
	calls := 0
	old := miseList
	miseList = func(context.Context, string, string) ([]byte, error) {
		calls++
		return []byte(out), err
	}
	t.Cleanup(func() { miseList = old; resetMiseCache() })
	return &calls
}

func miseJSON(installs string) string {
	return `{
  "amp": [{"version": "0.0.1", "requested_version": "latest",
    "install_path": "` + installs + `/amp/0.0.1",
    "source": {"type": "mise.toml", "path": "/etc/mise/conf.d/distro-tools.toml"},
    "installed": false, "active": false}],
  "qwen": [{"version": "0.29.1", "requested_version": "latest",
    "install_path": "` + installs + `/qwen/0.29.1",
    "source": {"type": "mise.toml", "path": "/etc/mise/conf.d/distro-tools.toml"},
    "installed": true, "active": true}],
  "http:kiro-cli": [{"version": "3.7.1", "requested_version": "latest",
    "install_path": "` + installs + `/http-kiro-cli/3.7.1",
    "source": {"type": "mise.toml", "path": "HOME/.config/mise/config.toml"},
    "installed": true, "active": true}]
}`
}

// A shim for a lazy tool mise hasn't downloaded is not an installed CLI,
// and finding that out runs neither the shim nor the tool.
func TestLazyMiseShimIsNotInstalled(t *testing.T) {
	data, sd := fakeMise(t, "cursor-agent", "qwen")
	calls := stubMiseList(t, miseJSON(filepath.Join(data, "installs")), nil)
	writeExe(t, filepath.Join(data, "installs/qwen/0.29.1/node_modules/.bin/qwen"), "echo qwen-was-run >&2\nexit 7")

	e := Env{Home: t.TempDir(), Path: sd, OS: runtime.GOOS}
	cur, _ := Lookup("cursor")
	if got := Locate(e, cur); got != "" {
		t.Fatalf("a lazy shim counted as installed: %q", got)
	}
	in := Inspect(context.Background(), e, cur, Options{VersionTimeout: time.Second})
	if in.Installed {
		t.Fatalf("cursor installed: %+v", in)
	}

	qw, _ := Lookup("qwen")
	in = Inspect(context.Background(), e, qw, Options{VersionTimeout: time.Second})
	if !in.Installed || !in.Healthy {
		t.Fatalf("qwen: %+v", in)
	}
	if in.Version != "0.29.1" {
		t.Errorf("version %q, want mise's 0.29.1 (the shim must not be run)", in.Version)
	}
	if in.Binary != filepath.Join(sd, "qwen") {
		t.Errorf("binary %q, want the shim (runs go through mise)", in.Binary)
	}
	if !strings.HasSuffix(in.ResolvedPath, "installs/qwen/0.29.1/node_modules/.bin/qwen") {
		t.Errorf("resolved %q", in.ResolvedPath)
	}
	if in.InstallMethod != "mise" || in.Package != "qwen" || strings.Join(in.UpdateCommand, " ") != "mise upgrade qwen" {
		t.Errorf("method %q package %q update %v", in.InstallMethod, in.Package, in.UpdateCommand)
	}
	if *calls != 1 {
		t.Errorf("mise ls ran %d times, want 1 (cached)", *calls)
	}
}

// A CLI found in a mise installs folder gets mise's tool name (not the
// folder's), so the update command works.
func TestMiseInstallPathUsesToolName(t *testing.T) {
	data, _ := fakeMise(t)
	installs := filepath.Join(data, "installs")
	home := t.TempDir()
	out := strings.ReplaceAll(miseJSON(installs), "HOME", home)
	stubMiseList(t, out, nil)
	binDir := filepath.Join(installs, "http-kiro-cli/3.7.1/bin")
	writeExe(t, filepath.Join(binDir, "kiro-cli"), "echo kiro-cli 3.7.1")
	// mise must be findable for ls to be asked.
	writeExe(t, filepath.Join(home, ".local/bin/mise"), "exit 9")

	e := Env{Home: home, Path: binDir, OS: runtime.GOOS}
	k, _ := Lookup("kiro")
	in := Inspect(context.Background(), e, k, Options{VersionTimeout: 5 * time.Second})
	if !in.Installed || in.Version != "3.7.1" {
		t.Fatalf("%+v", in)
	}
	if in.Package != "http:kiro-cli" || strings.Join(in.UpdateCommand, " ") != "mise upgrade http:kiro-cli" {
		t.Errorf("package %q update %v", in.Package, in.UpdateCommand)
	}
}

// When mise can't answer, the installs folder next to the shims decides.
func TestMiseShimFallsBackToInstallsFolder(t *testing.T) {
	data, sd := fakeMise(t, "pi", "cursor-agent")
	stubMiseList(t, "", errors.New("mise broke"))
	writeExe(t, filepath.Join(data, "installs/pi/1.7.0/pi/pi"), "exit 7")

	e := Env{Home: t.TempDir(), Path: sd, OS: runtime.GOOS}
	pi, _ := Lookup("pi")
	if got := Locate(e, pi); got != filepath.Join(sd, "pi") {
		t.Errorf("pi: %q", got)
	}
	in := Inspect(context.Background(), e, pi, Options{VersionTimeout: time.Second})
	if !in.Installed || in.Version != "" || len(in.UpdateCommand) != 0 {
		t.Errorf("fallback guessed: version %q update %v", in.Version, in.UpdateCommand)
	}
	cur, _ := Lookup("cursor")
	if got := Locate(e, cur); got != "" {
		t.Errorf("cursor: %q", got)
	}
}

// A real binary that is not mise's is left alone: mise is never asked.
func TestNonMiseBinaryNeverAsksMise(t *testing.T) {
	calls := stubMiseList(t, "{}", nil)
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "qwen"), "echo 0.1.0")
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	qw, _ := Lookup("qwen")
	in := Inspect(context.Background(), Env{Home: t.TempDir(), Path: dir, OS: runtime.GOOS}, qw, Options{VersionTimeout: 5 * time.Second})
	if !in.Installed || in.Version != "0.1.0" {
		t.Errorf("%+v", in)
	}
	if *calls != 0 {
		t.Errorf("mise ls ran %d times", *calls)
	}
}

// A mise command wrapper (a link to mise under the CLI's name, in any
// folder) is mise standing in for the CLI, like a shim: it counts only
// when mise downloaded the tool, and it isn't run for its version.
func TestMiseCommandWrapper(t *testing.T) {
	data, _ := fakeMise(t)
	installs := filepath.Join(data, "installs")
	stubMiseList(t, miseJSON(installs), nil)
	wrappers := filepath.Join(data, "command-wrappers", "bin")
	shimTarget := filepath.Join(t.TempDir(), "mise")
	writeExe(t, shimTarget, "echo mise-was-run >&2\nexit 9")
	if err := os.MkdirAll(wrappers, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"cursor-agent", "qwen"} {
		if err := os.Symlink(shimTarget, filepath.Join(wrappers, n)); err != nil {
			t.Fatal(err)
		}
	}
	writeExe(t, filepath.Join(installs, "qwen/0.29.1/node_modules/.bin/qwen"), "exit 7")

	e := Env{Home: t.TempDir(), Path: wrappers, OS: runtime.GOOS}
	cur, _ := Lookup("cursor")
	if got := Locate(e, cur); got != "" {
		t.Errorf("a wrapper for a lazy tool counted: %q", got)
	}
	qw, _ := Lookup("qwen")
	in := Inspect(context.Background(), e, qw, Options{VersionTimeout: time.Second})
	if !in.Installed || !in.Healthy || in.Version != "0.29.1" || in.Package != "qwen" {
		t.Errorf("%+v", in)
	}
}

// An install mise started and never finished (an empty version folder,
// or one without the CLI in it) is not the CLI, even if mise calls it
// installed.
func TestMiseEmptyInstallIsNotInstalled(t *testing.T) {
	data, sd := fakeMise(t, "qwen")
	installs := filepath.Join(data, "installs")
	stubMiseList(t, miseJSON(installs), nil)
	if err := os.MkdirAll(filepath.Join(installs, "qwen/0.29.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	qw, _ := Lookup("qwen")
	if got := Locate(Env{Home: t.TempDir(), Path: sd, OS: runtime.GOOS}, qw); got != "" {
		t.Errorf("an empty install counted: %q", got)
	}
}

// Lookups through shims, wrappers and install folders share one answer
// from mise.
func TestMiseAskedOnceForMixedLookups(t *testing.T) {
	data, sd := fakeMise(t, "qwen", "cursor-agent")
	installs := filepath.Join(data, "installs")
	calls := stubMiseList(t, miseJSON(installs), nil)
	kiroDir := filepath.Join(installs, "http-kiro-cli/3.7.1/bin")
	writeExe(t, filepath.Join(kiroDir, "kiro-cli"), "echo kiro-cli 3.7.1")
	writeExe(t, filepath.Join(installs, "qwen/0.29.1/node_modules/.bin/qwen"), "exit 7")
	e := Env{Home: t.TempDir(), Path: kiroDir + string(os.PathListSeparator) + sd, OS: runtime.GOOS}
	Discover(context.Background(), e, Options{VersionTimeout: 5 * time.Second})
	Discover(context.Background(), e, Options{VersionTimeout: 5 * time.Second})
	if *calls != 1 {
		t.Errorf("mise ls ran %d times, want 1", *calls)
	}
}

// findExe looks three folders down, the third one's files included.
func TestFindExeThreeFoldersDown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub")
	}
	root := t.TempDir()
	writeExe(t, filepath.Join(root, "a/b/c/pi"), "exit 0")
	if got := findExe(runtime.GOOS, root, "pi", true); got == "" {
		t.Error("not found three folders down")
	}
	writeExe(t, filepath.Join(root, "x/y/z/w/kimi"), "exit 0")
	if got := findExe(runtime.GOOS, root, "kimi", true); got != "" {
		t.Errorf("found four folders down: %q", got)
	}
}

// A plain executable that only has "mise" in its path is not taken for
// another tool mise installed under the same name.
func TestPlainBinaryNotAttributedByName(t *testing.T) {
	data, _ := fakeMise(t)
	installs := filepath.Join(data, "installs")
	stubMiseList(t, miseJSON(installs), nil)
	writeExe(t, filepath.Join(installs, "qwen/0.29.1/node_modules/.bin/qwen"), "exit 7")
	own := filepath.Join(t.TempDir(), "src", "mise", "bin")
	writeExe(t, filepath.Join(own, "qwen"), "echo 9.9.9")
	if _, ok := MiseProvider(Env{Home: t.TempDir(), Path: own, OS: runtime.GOOS}, filepath.Join(own, "qwen")); ok {
		t.Error("a standalone file was attributed to mise's qwen")
	}
}

// A CLI npm installed under mise's node is the CLI, not node: through its
// shim it gets no version from node, and found directly it updates with
// npm, never "mise upgrade node".
func TestMiseNodeHostedCLI(t *testing.T) {
	data, sd := fakeMise(t, "claude")
	installs := filepath.Join(data, "installs")
	stubMiseList(t, `{"node": [{"version": "22.11.0", "install_path": "`+installs+`/node/22.11.0", "installed": true}]}`, nil)
	pkg := filepath.Join(installs, "node/22.11.0/lib/node_modules/@anthropic-ai/claude-code/cli.js")
	writeExe(t, pkg, "echo 2.0.1")
	bin := filepath.Join(installs, "node/22.11.0/bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pkg, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}
	cl, _ := Lookup("claude")

	in := Inspect(context.Background(), Env{Home: t.TempDir(), Path: sd, OS: runtime.GOOS}, cl, Options{SkipVersion: true})
	if !in.Installed || in.Version == "22.11.0" || strings.Contains(strings.Join(in.UpdateCommand, " "), "node") {
		t.Errorf("through the shim: %+v", in)
	}

	in = Inspect(context.Background(), Env{Home: t.TempDir(), Path: bin, OS: runtime.GOOS}, cl, Options{VersionTimeout: 5 * time.Second})
	if !in.Installed || in.Version != "2.0.1" || in.InstallMethod != "npm" || in.Package != "@anthropic-ai/claude-code" {
		t.Errorf("directly: version %q method %q package %q update %v", in.Version, in.InstallMethod, in.Package, in.UpdateCommand)
	}
}
