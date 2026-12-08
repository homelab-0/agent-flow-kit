package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

// fakeEngines sets the engine commands up on a machine of the test's
// making: infos are what detection finds, and what was run is recorded.
type fakeEngines struct {
	infos  []localengine.Info
	ran    [][]string
	tty    bool
	yes    bool
	script string
	e      localengine.Env
	o      hops
}

func setupEngines(t *testing.T, infos ...localengine.Info) *fakeEngines {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeEngines{infos: infos, tty: true, yes: true, script: "#!/bin/sh\necho installing\n"}
	f.e = localengine.Env{GOOS: "linux", Home: dir, Getenv: func(string) string { return "" }, State: filepath.Join(dir, "state"),
		Look: func(string) (string, error) { return "", os.ErrNotExist },
		Run: func(_ context.Context, argv ...string) ([]byte, int, error) {
			if len(argv) == 2 && argv[1] == "version" {
				return []byte("version: 1.1.1 (build 13004, commit x)\n"), 0, nil
			}
			return nil, 1, nil
		}, Now: time.Now}
	f.o = hops{env: harness.Env{OS: "linux"}, scripts: filepath.Join(dir, "scripts"),
		look: func(n string) (string, error) { return "/usr/bin/" + n, nil },
		fetch: func(_ context.Context, url string) ([]byte, string, error) {
			return []byte(f.script), url, nil
		},
		run: func(_ context.Context, argv []string) ([]byte, int, error) {
			f.ran = append(f.ran, argv)
			return nil, 0, nil
		},
		tty:     func(argv []string) (int, error) { f.ran = append(f.ran, argv); return 0, nil },
		confirm: func(string) bool { return f.yes },
	}
	oldOps, oldProbe, oldMachine, oldAllowed, oldDetect := engineOps, probeEngines, probeMachine, installsAllowed, detectOne
	// What an install left is read from the fake home, never from a
	// server that happens to run on this machine's engine port.
	detectOne = func(ctx context.Context, e localengine.Env, m localengine.Manifest, mach *hw.Machine) localengine.Info {
		in := localengine.DetectOne(ctx, e, m, mach)
		in.Running, in.Proc, in.Service = false, nil, nil
		return in
	}
	engineOps = func() (hops, localengine.Env) { f.o.isTTY = f.tty; return f.o, f.e }
	probeEngines = func(context.Context, localengine.Env, *hw.Machine) []localengine.Info { return f.infos }
	probeMachine = func(context.Context) hw.Machine { return hw.Machine{} }
	installsAllowed = func() (bool, string) { return true, "" }
	t.Cleanup(func() {
		engineOps, probeEngines, probeMachine, installsAllowed, detectOne = oldOps, oldProbe, oldMachine, oldAllowed, oldDetect
	})
	return f
}

func runLocal(args ...string) (string, string, int) {
	var out, errb bytes.Buffer
	code := localCmd(args, &out, &errb)
	return out.String(), errb.String(), code
}

func llamaMissing() localengine.Info {
	return localengine.Info{Name: "llama.cpp", Display: "llama.cpp", Engine: "llamacpp", Port: 9931, URL: "http://127.0.0.1:9931",
		Build: &localengine.Build{Backend: "cuda", Why: "the RTX 5090 is an NVIDIA GPU (compute 12.0; its driver supports CUDA 13.5)"}}
}

func ollamaPacman() localengine.Info {
	return localengine.Info{Name: "ollama", Display: "Ollama", Engine: "ollama", Installed: true, Path: "/usr/bin/ollama", Bin: "ollama",
		Version: "0.40.19", Method: "pacman", MethodText: "system package ollama (pacman)", Port: 11434, URL: "http://127.0.0.1:11434",
		Running: true, Models: []string{"qwen3:8b"}, Messages: ptr(true), Store: "/var/lib/ollama", StoreFrom: "OLLAMA_MODELS in ollama.service",
		Service: &localengine.Service{Scope: "system", Unit: "ollama.service", Active: true, Enabled: true}}
}

func ptr[T any](v T) *T { return &v }

func TestLocalEnginesList(t *testing.T) {
	setupEngines(t, ollamaPacman(), llamaMissing())
	out, errs, code := runLocal("engines")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, w := range []string{"Ollama", "0.40.19 · system package ollama (pacman)", "system ollama.service (active, starts at boot, the system's; AFK leaves it alone)",
		"running at http://127.0.0.1:11434 (system service ollama.service)", "Messages API", "qwen3:8b", "/var/lib/ollama (OLLAMA_MODELS in ollama.service)",
		"llama.cpp", "not installed", "CUDA build: the RTX 5090", "afk local engine add llama.cpp installs it"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
	out, _, _ = runLocal("engines", "--json")
	var v struct {
		Schema  string             `json:"schema"`
		Engines []localengine.Info `json:"engines"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.Schema != "afk-local-engines/1" || len(v.Engines) != 2 || v.Engines[0].Service.Unit != "ollama.service" {
		t.Errorf("json %v: %s", err, out)
	}
}

func TestLocalEngineAddScript(t *testing.T) {
	f := setupEngines(t, ollamaPacman(), llamaMissing())
	// -y alone never runs a downloaded script.
	_, errs, code := runLocal("engine", "add", "llama.cpp", "-y")
	if code != 2 || !strings.Contains(errs, "add --method script") || len(f.ran) != 0 {
		t.Fatalf("-y: exit %d %q ran %v", code, errs, f.ran)
	}
	out, errs, code := runLocal("engine", "add", "llama.cpp", "--dry-run")
	if code != 0 {
		t.Fatalf("dry run: %d %s", code, errs)
	}
	for _, w := range []string{"afk local engine add llama.cpp will run:", "sh " + f.o.scripts, "this is llama.cpp's own install script, downloaded from https://llama.app/install.sh",
		"read it before you go ahead", "CUDA build: the RTX 5090", "(dry run: nothing was run)"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s", w, out)
		}
	}
	// After a yes the kept script runs in this terminal, and AFK records
	// the install once it sees it.
	f.yes = false
	if _, _, code := runLocal("engine", "add", "llama.cpp"); code != 1 || len(f.ran) != 0 {
		t.Errorf("a no ran something: %v", f.ran)
	}
	f.yes = true
	bin := filepath.Join(f.e.Home, ".local", "bin", "llama")
	f.o.tty = func(argv []string) (int, error) {
		f.ran = append(f.ran, argv)
		if err := os.MkdirAll(filepath.Join(f.e.Home, ".llama-app"), 0o755); err != nil {
			return 1, err
		}
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			return 1, err
		}
		return 0, os.WriteFile(bin, []byte("#!/bin/sh\necho 'version: 1.1.1 (build 13004, commit x)'\n"), 0o755)
	}
	out, errs, code = runLocal("engine", "add", "llama.cpp")
	if code != 0 {
		t.Fatalf("add: %d %s %s", code, out, errs)
	}
	if len(f.ran) != 1 || f.ran[0][0] != "sh" || !strings.HasPrefix(f.ran[0][1], f.o.scripts) {
		t.Errorf("ran %v", f.ran)
	}
	if !strings.Contains(out, "Done: llama.cpp b13004 at "+bin) || !strings.Contains(out, "afk local engine start llama.cpp") {
		t.Errorf("out:\n%s", out)
	}
	recs := readEngineRecords(f.e)
	if r := recs["llama.cpp"]; r.Method != "script" || r.Source != "script:https://llama.app/install.sh" || !strings.HasPrefix(r.Integrity, "sha256-") || r.Path != bin {
		t.Errorf("record %+v", recs)
	}
}

func TestLocalEngineAddSkipsBuilds(t *testing.T) {
	f := setupEngines(t, localengine.Info{Name: "llama.cpp", Display: "llama.cpp", Build: &localengine.Build{Backend: "vulkan", Why: "the Arc runs it through Vulkan", Skip: []string{"SKIP_CUDA", "SKIP_ROCM"}}})
	out, _, _ := runLocal("engine", "add", "llama.cpp", "--dry-run")
	if !strings.Contains(out, "env SKIP_CUDA=1 SKIP_ROCM=1 sh "+f.o.scripts) {
		t.Errorf("out:\n%s", out)
	}
}

func TestLocalEngineSystemPackage(t *testing.T) {
	f := setupEngines(t, ollamaPacman(), llamaMissing())
	out, _, code := runLocal("engine", "update", "ollama")
	if code != 0 || !strings.Contains(out, "runs nothing") || !strings.Contains(out, "sudo pacman -Syu") || len(f.ran) != 0 {
		t.Errorf("update: %d %q %v", code, out, f.ran)
	}
	_, errs, code := runLocal("engine", "remove", "ollama", "-y")
	if code != 1 || !strings.Contains(errs, "AFK didn't install Ollama") || !strings.Contains(errs, "sudo pacman -R ollama") || len(f.ran) != 0 {
		t.Errorf("remove: %d %q", code, errs)
	}
	_, errs, code = runLocal("engine", "add", "ollama")
	if code != 1 || !strings.Contains(errs, "already installed") {
		t.Errorf("add: %d %q", code, errs)
	}
	_, errs, code = runLocal("engine", "stop", "ollama")
	if code != 1 || !strings.Contains(errs, "sudo systemctl stop ollama.service") {
		t.Errorf("stop: %d %q", code, errs)
	}
}

func TestLocalEngineRootScriptNeedsTerminal(t *testing.T) {
	f := setupEngines(t, localengine.Info{Name: "ollama", Display: "Ollama"}, llamaMissing())
	f.tty = false
	_, errs, code := runLocal("engine", "add", "ollama", "-y", "--method", "script")
	if code != 2 || !strings.Contains(errs, "needs root") || len(f.ran) != 0 {
		t.Errorf("no terminal: %d %q %v", code, errs, f.ran)
	}
	f.tty = true
	out, _, code := runLocal("engine", "add", "ollama", "--dry-run")
	if code != 0 || !strings.Contains(out, "https://ollama.com/install.sh") || !strings.Contains(out, "sudo asks for your password itself") {
		t.Errorf("dry run: %d\n%s", code, out)
	}
}

func TestLocalEngineInstallsOff(t *testing.T) {
	f := setupEngines(t, llamaMissing())
	installsAllowed = func() (bool, string) { return false, "engine installs are off on this machine (local.installs = off)" }
	_, errs, code := runLocal("engine", "add", "llama.cpp", "-y", "--method", "script")
	if code != 1 || !strings.Contains(errs, "installs are off") || len(f.ran) != 0 {
		t.Errorf("%d %q", code, errs)
	}
}

func TestLocalEngineRemoveAFKInstall(t *testing.T) {
	f := setupEngines(t)
	bin := filepath.Join(f.e.Home, ".local", "bin", "llama")
	app := filepath.Join(f.e.Home, ".llama-app")
	for _, p := range []string{bin, filepath.Join(app, "llama")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeEngineRecord(f.e, "llama.cpp", &engineRecord{Method: "script"}); err != nil {
		t.Fatal(err)
	}
	f.infos = []localengine.Info{{Name: "llama.cpp", Display: "llama.cpp", Installed: true, ByAFK: true, Method: "script", Path: bin, Bin: "llama"}}
	out, errs, code := runLocal("engine", "remove", "llama.cpp", "-y")
	if code != 0 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	for _, p := range []string{bin, app} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there", p)
		}
	}
	if _, ok := readEngineRecords(f.e)["llama.cpp"]; ok {
		t.Error("the record outlived the remove")
	}
}

func TestLocalEngineUsage(t *testing.T) {
	setupEngines(t)
	if _, errs, code := runLocal("engine", "add"); code != 2 || !strings.Contains(errs, "engines: ollama, llama.cpp") {
		t.Errorf("%d %q", code, errs)
	}
	if _, errs, code := runLocal("engine", "add", "vllm"); code != 2 || !strings.Contains(errs, "doesn't know an engine") {
		t.Errorf("%d %q", code, errs)
	}
	if _, errs, code := runLocal("engine", "service", "llama.cpp", "maybe"); code != 2 || !strings.Contains(errs, "on|off") {
		t.Errorf("%d %q", code, errs)
	}
	if out, _, code := runLocal("engine", "add", "--help"); code != 0 || !strings.Contains(out, "afk local engine") {
		t.Errorf("--help: %d %q", code, out)
	}
	if !isLocalCommand([]string{"local", "engines"}) || !isLocalCommand([]string{"local", "engine", "add", "x"}) {
		t.Error("afk local engines isn't a command")
	}
}

func TestLocalEngineJSONFailureExits1(t *testing.T) {
	setupEngines(t, ollamaPacman(), llamaMissing())
	out, _, code := runLocal("engine", "stop", "ollama", "--json")
	if code != 1 || !strings.Contains(out, `"done":false`) {
		t.Errorf("%d %s", code, out)
	}
	out, _, code = runLocal("engine", "add", "ollama", "--json")
	if code != 1 || !strings.Contains(out, "already installed") {
		t.Errorf("%d %s", code, out)
	}
}

// winget's Ollama lands in Ollama's own folder, which reads as the app:
// the install AFK recorded there is still AFK's.
func TestEngineRecordTrustsItsPath(t *testing.T) {
	f := setupEngines(t)
	if err := writeEngineRecord(f.e, "ollama", &engineRecord{Method: "winget", Path: `C:\Users\me\AppData\Local\Programs\Ollama\ollama.exe`}); err != nil {
		t.Fatal(err)
	}
	got := applyRecords(f.e, []localengine.Info{{Name: "ollama", Installed: true, Method: "app", Path: `C:\Users\me\AppData\Local\Programs\Ollama\ollama.exe`}})
	if !got[0].ByAFK || got[0].Method != "winget" {
		t.Errorf("%+v", got[0])
	}
}

func TestLocalEngineReviewRules(t *testing.T) {
	f := setupEngines(t, llamaMissing())
	if _, errs, code := runLocal("engine", "start", "llama.cpp", "--dry-run"); code != 2 || !strings.Contains(errs, "takes only --json") {
		t.Errorf("start --dry-run: %d %q", code, errs)
	}
	// A brew install AFK didn't make: update says the command, runs nothing.
	f.infos = []localengine.Info{{Name: "llama.cpp", Display: "llama.cpp", Installed: true, Method: "brew", MethodText: "Homebrew", Path: "/opt/homebrew/bin/llama-server"}}
	out, _, code := runLocal("engine", "update", "llama.cpp", "-y")
	if code != 0 || !strings.Contains(out, "runs nothing") || !strings.Contains(out, "brew upgrade llama.cpp") || len(f.ran) != 0 {
		t.Errorf("update of another's brew install: %d %q %v", code, out, f.ran)
	}
	// A program replaced since AFK installed it isn't AFK's.
	bin := filepath.Join(f.e.Home, "llama")
	if err := os.WriteFile(bin, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(bin)
	if err := writeEngineRecord(f.e, "llama.cpp", &engineRecord{Method: "script", Path: bin, Size: st.Size(), Mod: st.ModTime()}); err != nil {
		t.Fatal(err)
	}
	in := []localengine.Info{{Name: "llama.cpp", Installed: true, Method: "script", Path: bin}}
	if !applyRecords(f.e, in)[0].ByAFK {
		t.Error("AFK's own install not taken for AFK's")
	}
	if err := os.WriteFile(bin, []byte("another build"), 0o755); err != nil {
		t.Fatal(err)
	}
	in[0].ByAFK = false
	if applyRecords(f.e, in)[0].ByAFK {
		t.Error("a program reinstalled by hand taken for AFK's")
	}
	// LM Studio's daemon rewrites lms when it first starts: still AFK's.
	lms := filepath.Join(f.e.Home, "lms")
	if err := os.WriteFile(lms, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, _ = os.Stat(lms)
	if err := writeEngineRecord(f.e, "lmstudio", &engineRecord{Method: "script", Path: lms, Size: st.Size(), Mod: st.ModTime()}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lms, []byte("rewritten by the daemon"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !applyRecords(f.e, []localengine.Info{{Name: "lmstudio", Installed: true, Method: "script", Path: lms}})[0].ByAFK {
		t.Error("lms rewritten by LM Studio's daemon no longer AFK's")
	}
	// The same way installed in another folder isn't AFK's install.
	if applyRecords(f.e, []localengine.Info{{Name: "lmstudio", Installed: true, Method: "script", Path: filepath.Join(f.e.Home, "other", "lms")}})[0].ByAFK {
		t.Error("an LM Studio elsewhere taken for AFK's")
	}
}

// An engine AFK didn't install shows the vendor's or the system's own
// way to update and remove it, not an afk command that would refuse.
func TestDescribeEngineHints(t *testing.T) {
	d := describeEngine(ollamaPacman())
	if !strings.Contains(d.UpdateHint, "sudo pacman -Syu") || !strings.Contains(d.RemoveHint, "sudo pacman -R ollama") {
		t.Errorf("pacman hints: %+v", d)
	}
	in := ollamaPacman()
	in.Method, in.MethodText, in.Path = "script", "Ollama's install script", "/usr/local/bin/ollama"
	d = describeEngineOn(in, "linux")
	if !strings.Contains(d.UpdateHint, "https://ollama.com/install.sh") || !strings.Contains(d.UpdateHint, "AFK didn't install") || d.RemoveHint == "" {
		t.Errorf("script hints: %+v", d)
	}
	// Ollama's script makes a system install AFK can update but not remove.
	in.ByAFK = true
	if d = describeEngineOn(in, "linux"); d.UpdateHint != "" || !strings.Contains(d.RemoveHint, "system install") {
		t.Errorf("AFK's Ollama script install: %+v", d)
	}
	llama := localengine.Info{Name: "llama.cpp", Display: "llama.cpp", Installed: true, ByAFK: true, Method: "script", Path: "/h/.local/bin/llama"}
	if d = describeEngineOn(llama, "linux"); d.UpdateHint != "" || d.RemoveHint != "" {
		t.Errorf("AFK's llama.cpp install has hints: %+v", d)
	}
	llama.ByAFK, llama.Method, llama.MethodText, llama.Path = false, "brew", "Homebrew", "/opt/homebrew/bin/llama-server"
	if d = describeEngineOn(llama, "darwin"); !strings.Contains(d.RemoveHint, "brew uninstall llama.cpp") || !strings.Contains(d.UpdateHint, "brew upgrade llama.cpp") {
		t.Errorf("Homebrew llama.cpp hints: %+v", d)
	}
}

func TestLocalEngineServiceNeedsUserManager(t *testing.T) {
	in := llamaMissing()
	in.Installed, in.Path, in.Bin = true, "/home/me/.local/bin/llama", "llama"
	f := setupEngines(t, in)
	_, errs, code := runLocal("engine", "service", "llama.cpp", "on", "-y")
	if code != 1 || !strings.Contains(errs, "systemd doesn't answer") {
		t.Fatalf("%d %q", code, errs)
	}
	if m, _ := filepath.Glob(filepath.Join(f.e.Home, ".config", "systemd", "user", "*")); len(m) != 0 {
		t.Errorf("left %v", m)
	}
}

func missing(name string) localengine.Info {
	man, _ := localengine.Lookup(name)
	return localengine.Info{Name: man.Name, Display: man.Display, Port: man.Port, URL: "http://127.0.0.1:" + strconv.Itoa(man.Port)}
}

// KoboldCpp has no installer: AFK downloads its one program over https
// under another name, then puts it in ~/.local/bin and makes it runnable.
func TestLocalEngineAddDownload(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		// The test's machine is Linux by name, but the processor is the
		// real one, and KoboldCpp ships no Linux arm64 program.
		t.Skip("KoboldCpp's Linux download is x86-64 only")
	}
	f := setupEngines(t, missing("koboldcpp"))
	out, errs, code := runLocal("engine", "add", "koboldcpp", "--dry-run")
	dest := filepath.Join(f.e.Home, ".local", "bin", "koboldcpp")
	part := fmt.Sprintf("%s.%d.part", dest, os.Getpid())
	for _, w := range []string{"curl -q --fail --location --proto =https --proto-redir =https --output " + part + " https://github.com/LostRuins/koboldcpp/releases/latest/download/koboldcpp-linux-x64",
		"then put it at " + dest + " and make it runnable", "publishes no checksum", "(dry run: nothing was run)"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in\n%s%s", w, out, errs)
		}
	}
	if code != 0 || len(f.ran) != 0 {
		t.Fatalf("dry run: %d ran %v", code, f.ran)
	}
	// The real thing: the "download" lands as .part and is moved.
	f.o.tty = func(argv []string) (int, error) {
		f.ran = append(f.ran, argv)
		return 0, os.WriteFile(part, []byte("#!/bin/sh\necho 1.2.3\n"), 0o600)
	}
	if _, errs, code := runLocal("engine", "add", "koboldcpp", "-y"); code != 0 {
		t.Fatalf("add: %d %s", code, errs)
	}
	st, err := os.Stat(dest)
	if err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the program isn't in place and runnable: %v %v", st, err)
	}
	if _, err := os.Stat(part); err == nil {
		t.Error("the .part file was left behind")
	}
	if r, ok := readEngineRecords(f.e)["koboldcpp"]; !ok || r.Method != "download" || r.Path != dest {
		t.Errorf("record %+v", r)
	}
}

// Lemonade's packages set up a system service: AFK shows the vendor's
// steps and runs nothing. MLX is Apple silicon only.
func TestLocalEngineAddManualAndUV(t *testing.T) {
	f := setupEngines(t, missing("lemonade"), missing("mlx"), missing("strata"))
	out, errs, code := runLocal("engine", "add", "lemonade")
	if code != 0 || len(f.ran) != 0 || !strings.Contains(out, "runs nothing") || !strings.Contains(out, "sudo snap install lemonade-server") || !strings.Contains(out, "AFK finds it by itself") {
		t.Errorf("lemonade: %d ran %v\n%s%s", code, f.ran, out, errs)
	}
	if _, errs, code := runLocal("engine", "add", "mlx", "--dry-run"); code == 0 || !strings.Contains(errs, "knows no way to install MLX on this system") {
		t.Errorf("mlx on linux: %d %s", code, errs)
	}
	f.o.env.OS, f.e.GOOS = "darwin", "darwin"
	if runtime.GOARCH == "arm64" {
		out, errs, code = runLocal("engine", "add", "mlx", "--dry-run")
		if code != 0 || !strings.Contains(out, "uv tool install mlx-lm") || !strings.Contains(out, "no Messages API") {
			t.Errorf("mlx: %d\n%s%s", code, out, errs)
		}
	}
	// Strata's script is shown like any vendor script.
	out, errs, code = runLocal("engine", "add", "strata", "--dry-run")
	if code != 0 || !strings.Contains(out, "Niko1221/Strata/releases/latest/download/install.sh") || !strings.Contains(out, "strata launch then downloads the engine") {
		t.Errorf("strata: %d\n%s%s", code, out, errs)
	}
}

// An engine of your own is an address on this machine AFK looks at.
func TestLocalEngineURL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if out, _, code := runLocal("engine", "url"); code != 0 || !strings.Contains(out, "No engine of your own") {
		t.Errorf("empty list: %d %s", code, out)
	}
	if out, errs, code := runLocal("engine", "url", "add", "http://127.0.0.1:8081/"); code != 0 || !strings.Contains(out, "looks for an engine at http://127.0.0.1:8081 ") {
		t.Fatalf("add: %d %s%s", code, out, errs)
	}
	if _, errs, code := runLocal("engine", "url", "add", "http://example.org:8081"); code != 1 || !strings.Contains(errs, "on this machine") {
		t.Errorf("another machine's address: %d %s", code, errs)
	}
	if out, _, _ := runLocal("engine", "url"); !strings.Contains(out, "http://127.0.0.1:8081\n") || strings.Contains(out, "example.org") {
		t.Errorf("list: %s", out)
	}
	if out, errs, code := runLocal("engine", "url", "rm", "http://127.0.0.1:8081"); code != 0 || !strings.Contains(out, "no longer looks") {
		t.Errorf("rm: %d %s%s", code, out, errs)
	}
	if _, _, code := runLocal("engine", "url", "rm", "http://127.0.0.1:8081"); code != 1 {
		t.Errorf("rm of one not listed: %d", code)
	}
}

// Strata's command is a link into its own folder, which strata update
// repoints. AFK knows its install by the link, removes only the link,
// and never runs the script again without a terminal to show it in.
func TestLocalEngineStrataLinkInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	f := setupEngines(t)
	prog := func(v string) string {
		p := filepath.Join(f.e.Home, ".local", "share", "strata", "versions", v, "strata")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n# "+v+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := filepath.Join(f.e.Home, ".local", "bin", "strata")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	old := prog("0.2.29")
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}
	if err := writeEngineRecord(f.e, "strata", &engineRecord{Method: "script", Path: old, Launch: link, InstalledAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// strata update moved the link to a new version folder.
	next := prog("0.2.30")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(next, link); err != nil {
		t.Fatal(err)
	}
	info := localengine.Info{Name: "strata", Display: "Strata", Engine: "strata", Installed: true, Bin: "strata", Path: next, Launch: link,
		Version: "0.2.30", Method: "unknown", MethodText: "unknown", Port: 8080, URL: "http://127.0.0.1:8080"}
	f.infos = applyRecords(f.e, []localengine.Info{info})
	if in := f.infos[0]; !in.ByAFK || in.Method != "script" || engineInstalled(in) != "0.2.30 · script (by AFK)" {
		t.Fatalf("the record through the link: %+v %q", in, engineInstalled(in))
	}
	d := describeEngine(f.infos[0])
	if d.RemoveHint != "" || d.StartHint != "strata launch" || d.Next != "start it with: strata launch" {
		t.Errorf("described: %+v", d)
	}
	// An update without a terminal: one hint, which doesn't send you in
	// a circle.
	f.tty = false
	_, errs, code := runLocal("engine", "update", "strata")
	if code != 2 || !strings.Contains(errs, "run it in a terminal") || strings.Contains(errs, "-y") {
		t.Errorf("update with nobody to ask: %d %s", code, errs)
	}
	f.tty = true
	out, errs, code := runLocal("engine", "remove", "strata", "--dry-run")
	if code != 0 || !strings.Contains(out, "delete "+link) || strings.Contains(out, "delete "+next) || !strings.Contains(out, "only the strata command is removed") {
		t.Fatalf("remove plan: %d\n%s%s", code, out, errs)
	}
	if _, errs, code := runLocal("engine", "remove", "strata", "-y"); code != 0 {
		t.Fatalf("remove: %d %s", code, errs)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("the link is still there: %v", err)
	}
	if _, err := os.Stat(next); err != nil {
		t.Errorf("Strata's own program was deleted: %v", err)
	}
	// Someone else's program at the same name isn't AFK's.
	other := info
	other.Path, other.Launch = "/opt/strata/strata", "/opt/strata/strata"
	if in := applyRecords(f.e, []localengine.Info{other})[0]; in.ByAFK {
		t.Errorf("another strata read as AFK's: %+v", in)
	}
	// Only a link is ever deleted: with a plain program at the command's
	// place the removal is refused, and the program stays.
	man, _ := localengine.Lookup("strata")
	plain := info
	plain.ByAFK, plain.Method, plain.Launch = true, "script", next
	if pl, err := planEngineRemove(f.e, man, plain); err == nil || !strings.Contains(err.Error(), "removes only the strata link") {
		t.Errorf("a plain file planned for deletion: %+v %v", pl, err)
	}
	plain.Launch = ""
	if pl, err := planEngineRemove(f.e, man, plain); err == nil {
		t.Errorf("no link, still a plan: %+v", pl)
	}
}

// An address is one server on this machine, with nothing after the port;
// localhost and 127.0.0.1 are the same one, for rm as for add.
func TestLocalEngineURLShapes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, bad := range []string{"http://127.0.0.1:8000/v1", "http://127.0.0.1:1,http://127.0.0.1:2", "--help", "127.0.0.1:8000?x=1", "http://u:p@127.0.0.1:8000"} {
		if out, errs, code := runLocal("engine", "url", "add", bad); code != 2 || !strings.Contains(errs, "isn't an address like") {
			t.Errorf("%s: %d %s%s", bad, code, out, errs)
		}
	}
	if out, _, _ := runLocal("engine", "url"); !strings.Contains(out, "No engine of your own") {
		t.Errorf("a refused address was kept: %s", out)
	}
	if _, errs, code := runLocal("engine", "url", "add", "http://localhost:8081"); code != 0 {
		t.Fatalf("add: %d %s", code, errs)
	}
	if out, _, code := runLocal("engine", "url", "add", "http://127.0.0.1:8081/"); code != 0 || !strings.Contains(out, "http://localhost:8081 is listed already") {
		t.Errorf("the same server again: %d %s", code, out)
	}
	if out, errs, code := runLocal("engine", "url", "rm", "http://127.0.0.1:8081"); code != 0 || !strings.Contains(out, "no longer looks at http://localhost:8081") {
		t.Errorf("rm by its other name: %d %s%s", code, out, errs)
	}
	// An address with a path, written into the config by hand, can
	// still be taken out.
	cfg := config.PathsFor(home, os.Getenv).Config
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[local]\nurls = [\"http://127.0.0.1:8000/v1\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := runLocal("engine", "url", "rm", "http://127.0.0.1:8000/v1"); code != 0 || !strings.Contains(out, "no longer looks at http://127.0.0.1:8000/v1") {
		t.Errorf("rm of an address with a path: %d %s%s", code, out, errs)
	}
	if out, _, _ := runLocal("engine", "url"); !strings.Contains(out, "No engine of your own") {
		t.Errorf("still listed: %s", out)
	}
}

// A program someone else put where Strata's link was isn't AFK's.
func TestLocalEngineStaleLinkRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	f := setupEngines(t)
	old := filepath.Join(f.e.Home, ".local", "share", "strata", "versions", "1", "strata")
	link := filepath.Join(f.e.Home, ".local", "bin", "strata")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeEngineRecord(f.e, "strata", &engineRecord{Method: "script", Path: old, Launch: link, InstalledAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	in := localengine.Info{Name: "strata", Display: "Strata", Installed: true, Bin: "strata", Method: "unknown", MethodText: "unknown"}
	// A plain file at the link's place.
	if err := os.WriteFile(link, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	in.Path, in.Launch = link, link
	if got := applyRecords(f.e, []localengine.Info{in})[0]; got.ByAFK {
		t.Errorf("a file at the link's place read as AFK's: %+v", got)
	}
	// A link to a program somewhere else.
	other := filepath.Join(f.e.Home, "src", "strata")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	in.Path = other
	if got := applyRecords(f.e, []localengine.Info{in})[0]; got.ByAFK {
		t.Errorf("a link to another program read as AFK's: %+v", got)
	}
}

// An engine AFK only finds is never swapped for another one.
func TestModelCommandsRefuseOtherEngines(t *testing.T) {
	for _, eng := range []string{"koboldcpp", "strata", "lemonade", "mlx"} {
		if _, err := resolvePullTarget("qwen3:0.6b", eng, nil); err == nil || !strings.Contains(err.Error(), "doesn't pull, load or time models in") {
			t.Errorf("%s: %v", eng, err)
		}
	}
	if tg, err := resolvePullTarget("qwen3:0.6b", "ollama", nil); err != nil || tg.Engine != "ollama" {
		t.Errorf("ollama: %+v %v", tg, err)
	}
	// What the web UI reads to label an engine that isn't installed.
	if d := describeEngineOn(missing("lemonade"), "linux"); runtime.GOOS == "linux" && d.Add != "shows" {
		t.Errorf("lemonade add kind %q (%s)", d.Add, d.Next)
	}
	if d := describeEngineOn(missing("ollama"), "linux"); runtime.GOOS == "linux" && d.Add != "installs" {
		t.Errorf("ollama add kind %q (%s)", d.Add, d.Next)
	}
}

// An engine that answers lists its models even when AFK can't find its
// program (a service's own, off PATH).
func TestPulledEnginesRunningNotInstalled(t *testing.T) {
	f := setupEngines(t)
	got := pulledEngines(context.Background(), f.e, []localengine.Info{
		{Name: "lemonade", Display: "Lemonade", Running: true, URL: "http://127.0.0.1:13305", Models: []string{"Qwen3-0.6B-GGUF"}},
		{Name: "mlx", Display: "MLX"},
	}, nil)
	if len(got) != 2 || got[0].Note != "" || len(got[0].Models) != 1 || got[0].Models[0].Name != "Qwen3-0.6B-GGUF" {
		t.Errorf("a running engine without its program: %+v", got)
	}
	if got[1].Note != "not installed" {
		t.Errorf("a missing engine: %+v", got[1])
	}
}
