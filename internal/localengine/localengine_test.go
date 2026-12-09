package localengine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
)

func TestManifests(t *testing.T) {
	all := All()
	if strings.Join(Names(), " ") != "ollama llama.cpp lmstudio strata koboldcpp lemonade mlx" || len(all) != 7 {
		t.Fatalf("engines %v", Names())
	}
	// Strata's launch asks for a model, so AFK only says how to start
	// it; KoboldCpp is one program to download; Lemonade's packages are
	// the vendor's to install; MLX comes through uv.
	st, _ := Lookup("strata")
	if st.Install[0].Method != "script" || st.Install[0].Root || st.Bins[0].StartHint != "strata launch" || strings.Join(st.Bins[0].ServerOff, " ") != "launch --stop" {
		t.Errorf("strata manifest %+v", st)
	}
	kc, _ := Lookup("koboldcpp")
	if kc.Install[0].Method != "download" || kc.Install[0].Tool() != "curl" || kc.Install[0].File != "koboldcpp" || !strings.HasPrefix(kc.Install[0].URL, "https://github.com/LostRuins/koboldcpp/releases/latest/download/") {
		t.Errorf("koboldcpp manifest %+v", kc)
	}
	le, _ := Lookup("lemonade")
	for _, w := range le.Install {
		if w.Method != "manual" || w.Tool() != "" || len(w.Steps) == 0 {
			t.Errorf("lemonade way %+v", w)
		}
	}
	mx, _ := Lookup("MLX")
	if mx.Install[0].Method != "uv" || mx.Install[0].Package != "mlx-lm" || mx.Bins[0].Name != "mlx_lm.server" || mx.Install[0].On("linux") {
		t.Errorf("mlx manifest %+v", mx)
	}
	for _, n := range []string{"llama.cpp", "llamacpp", "llama-cpp", "LLAMA.CPP", "ollama", "Ollama"} {
		if _, ok := Lookup(n); !ok {
			t.Errorf("Lookup(%q) found nothing", n)
		}
	}
	l, _ := Lookup("llama.cpp")
	if l.Port != 9931 || !l.UserService || l.Bins[0].Name != "llama" || strings.Join(l.Bins[0].ServeArgs(1234), " ") != "serve --host 127.0.0.1 --port 1234" {
		t.Errorf("llama.cpp manifest %+v", l)
	}
	lm, ok := Lookup("LM Studio")
	if !ok || lm.Port != 1234 || strings.Join(lm.Bins[0].ServerOnArgs(1234), " ") != "server start --port 1234 --bind 127.0.0.1" || lm.Install[0].Root {
		t.Errorf("lmstudio manifest %+v", lm)
	}
	o, _ := Lookup("ollama")
	if o.Service != "ollama.service" || o.UserService || strings.Join(o.Bins[0].ServeEnvFor(5), " ") != "OLLAMA_HOST=127.0.0.1:5" || !o.Install[0].Root {
		t.Errorf("ollama manifest %+v", o)
	}
}

func TestManifestValidate(t *testing.T) {
	bad := map[string]string{
		"http script":   "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"script\"\nurl=\"http://x\"\nshell=\"sh\"\n",
		"odd shell":     "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"script\"\nurl=\"https://x\"\nshell=\"python\"\n",
		"npm":           "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"npm\"\npackage=\"x\"\n",
		"option pkg":    "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"brew\"\npackage=\"--force\"\n",
		"env":           "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\nserve_env=[\"LD_PRELOAD=/x;rm\"]\n",
		"no bin":        "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n",
		"http download": "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"download\"\nurl=\"http://x\"\nfile=\"x\"\n",
		"download path": "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"download\"\nurl=\"https://x\"\nfile=\"../x\"\n",
		"no steps":      "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"manual\"\n",
		"escape step":   "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\n[[bin]]\nname=\"x\"\n[[install]]\nmethod=\"manual\"\nsteps=[\"a\\u001bb\"]\n",
		"unknown key":   "name=\"x\"\ndisplay=\"X\"\nengine=\"x\"\nport=1\nsudo=true\n[[bin]]\nname=\"x\"\n",
	}
	for name, doc := range bad {
		if _, err := parse("t.toml", []byte(doc)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func nvidia() hw.Machine {
	return hw.Machine{GPUs: []hw.GPU{
		{Vendor: "amd", Name: "AMD Radeon 610M", Counts: false},
		{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 5090", Counts: true, Compute: "12.0", CUDA: "13.5"},
	}}
}

func TestChooseBuild(t *testing.T) {
	b := ChooseBuild(nvidia(), "linux")
	if b.Backend != "cuda" || len(b.Skip) != 0 || !strings.Contains(b.Why, "RTX 5090") || !strings.Contains(b.Why, "compute 12.0; its driver supports CUDA 13.5") {
		t.Errorf("nvidia: %+v", b)
	}
	amd := hw.Machine{GPUs: []hw.GPU{{Vendor: "amd", Name: "AMD Radeon RX 7900 XTX", Counts: true}}}
	if b := ChooseBuild(amd, "linux"); b.Backend != "rocm" || strings.Join(b.Skip, ",") != "SKIP_CUDA" {
		t.Errorf("amd: %+v", b)
	}
	intel := hw.Machine{GPUs: []hw.GPU{{Vendor: "intel", Name: "Intel Arc A770", Counts: true}}}
	if b := ChooseBuild(intel, "linux"); b.Backend != "vulkan" || strings.Join(b.Skip, ",") != "SKIP_CUDA,SKIP_ROCM" {
		t.Errorf("intel: %+v", b)
	}
	// A small iGPU alone: CPU, but the installer still probes AMD.
	igpu := hw.Machine{GPUs: []hw.GPU{{Vendor: "amd", Name: "AMD Radeon 610M", VRAMKnown: true, VRAMTotal: 512 << 20}}}
	if b := ChooseBuild(igpu, "linux"); b.Backend != "cpu" || strings.Join(b.Skip, ",") != "SKIP_CUDA" {
		t.Errorf("igpu: %+v", b)
	}
	// An integrated GPU that borrows the machine's memory decides the
	// build when it is alone, and nothing beside a card that counts.
	shared := hw.GPU{Vendor: "amd", Name: "AMD Radeon 890M", VRAMKnown: true, VRAMTotal: 512 << 20, Unified: true, Integrated: true, SharedLimit: 30 << 30, Counts: true}
	if b := ChooseBuild(hw.Machine{GPUs: []hw.GPU{shared}}, "linux"); b.Backend != "vulkan" || strings.Join(b.Skip, ",") != "SKIP_CUDA" || !strings.Contains(b.Why, "built into the CPU") {
		t.Errorf("shared igpu alone: %+v", b)
	}
	shared.Counts = false
	if b := ChooseBuild(hw.Machine{GPUs: []hw.GPU{{Vendor: "intel", Name: "Intel Arc A770", Counts: true}, shared}}, "linux"); b.Backend != "vulkan" || !strings.Contains(b.Why, "Arc A770") {
		t.Errorf("shared igpu beside an Arc: %+v", b)
	}
	// An NVIDIA card whose memory couldn't be read is still NVIDIA.
	unread := hw.Machine{GPUs: []hw.GPU{{Vendor: "nvidia", Name: "NVIDIA GeForce RTX 4090"}}}
	if b := ChooseBuild(unread, "linux"); b.Backend != "cuda" || strings.Join(b.Skip, ",") != "SKIP_ROCM" {
		t.Errorf("unread: %+v", b)
	}
	if b := ChooseBuild(hw.Machine{}, "linux"); b.Backend != "cpu" || len(b.Skip) != 3 {
		t.Errorf("none: %+v", b)
	}
	mac := hw.Machine{GPUs: []hw.GPU{{Vendor: "apple", Name: "Apple M3 Max", Counts: true, Unified: true}}}
	if b := ChooseBuild(mac, "darwin"); b.Backend != "metal" {
		t.Errorf("mac: %+v", b)
	}
}

// fakeEnv is a machine with nothing on it but what a test puts there.
func fakeEnv(t *testing.T) Env {
	t.Helper()
	// Resolved: macOS's temp folder is behind a link (/var is
	// /private/var), and AFK reports where programs really are.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := Env{
		PortHeld: func(context.Context, Env, Manifest, string) error { return nil },
		GOOS:     "linux", Home: home, Getenv: func(string) string { return "" },
		Look: func(n string) (string, error) {
			p := filepath.Join(home, "bin", n)
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Run:   func(context.Context, ...string) ([]byte, int, error) { return nil, 1, nil },
		HTTP:  &http.Client{Timeout: 2 * time.Second},
		State: filepath.Join(home, "state"),
		Now:   func() time.Time { return time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC) },
	}
	return e
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// llamaServer answers like llama serve in router mode.
func llamaServer(t *testing.T) (*httptest.Server, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen3-8b","owned_by":"llamacpp"}],"object":"list"}`))
		case "/v1/messages":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return srv, port
}

func TestDetectLlamaScriptInstall(t *testing.T) {
	e := fakeEnv(t)
	bin := filepath.Join(e.Home, ".local", "bin", "llama")
	touch(t, bin)
	touch(t, filepath.Join(e.Home, ".llama-app", "cuda-probe"))
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		if argv[0] == bin && argv[1] == "version" {
			return []byte("version: 1.1.1-dev (build 13004, commit a105b1924) built with Clang 19.1.7 for Linux x86_64\n"), 0, nil
		}
		return nil, 1, nil
	}
	_, port := llamaServer(t)
	man, _ := Lookup("llama.cpp")
	man.Port = port
	m := nvidia()
	in := DetectOne(context.Background(), e, man, &m)
	// ~/.local/bin isn't on PATH here: found anyway.
	if !in.Installed || in.Path != bin || in.Version != "b13004" || in.Method != "script" || in.MethodText != "llama.app install script" {
		t.Errorf("install %+v", in)
	}
	if in.Build == nil || in.Build.Backend != "cuda" || in.Build.Installed != "cuda" {
		t.Errorf("build %+v", in.Build)
	}
	if !in.Running || in.Messages == nil || !*in.Messages || strings.Join(in.Models, ",") != "qwen3-8b" || in.Proc != nil {
		t.Errorf("server %+v", in)
	}
}

func TestDetectOllamaSystemService(t *testing.T) {
	e := fakeEnv(t)
	touch(t, filepath.Join(e.Home, "bin", "ollama"))
	touch(t, filepath.Join(e.Home, "bin", "systemctl"))
	touch(t, filepath.Join(e.Home, "bin", "pacman"))
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		k := strings.Join(argv, " ")
		switch {
		case strings.HasSuffix(argv[0], "/ollama"):
			return []byte("ollama version is 0.40.19\n"), 0, nil
		case strings.HasPrefix(k, "pacman -Qqo"):
			return []byte("ollama\n"), 0, nil
		case strings.HasPrefix(k, "systemctl show ollama.service"):
			return []byte("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nFragmentPath=/usr/lib/systemd/system/ollama.service\nEnvironment=HOME=/var/lib/ollama OLLAMA_MODELS=/var/lib/ollama\n"), 0, nil
		}
		return nil, 1, nil
	}
	man, _ := Lookup("ollama")
	man.Port = 1 // nothing answers
	in := DetectOne(context.Background(), e, man, nil)
	if in.Version != "0.40.19" || in.Method != "pacman" || in.MethodText != "system package ollama (pacman)" {
		t.Errorf("install %+v", in)
	}
	if s := in.Service; s == nil || s.Scope != "system" || !s.Active || !s.Enabled || s.ByAFK {
		t.Errorf("service %+v", in.Service)
	}
	if in.Store != "/var/lib/ollama" || in.StoreFrom != "OLLAMA_MODELS in ollama.service" || in.Running {
		t.Errorf("store %q from %q running %v", in.Store, in.StoreFrom, in.Running)
	}
	// A system service is the system's.
	_, err := Start(context.Background(), e, man, in)
	var sys ErrSystemService
	if !errors.As(err, &sys) || sys.Command != "sudo systemctl start ollama.service" {
		t.Errorf("start: %v", err)
	}
	in.Running = true
	if _, err := Stop(context.Background(), e, man, in); !errors.As(err, &sys) {
		t.Errorf("stop: %v", err)
	}
	if _, err := PlanService(e, man, in, true); err == nil || !strings.Contains(err.Error(), "leaves it to the system") {
		t.Errorf("service on: %v", err)
	}
}

func TestOllamaPortFromService(t *testing.T) {
	man, _ := Lookup("ollama")
	in := Info{Service: &Service{env: map[string]string{"OLLAMA_HOST": "127.0.0.1:11500"}}}
	if p := port(Env{Getenv: func(string) string { return "" }}, man, in); p != 11500 {
		t.Errorf("port %d", p)
	}
	in = Info{}
	if p := port(Env{Getenv: func(k string) string { return map[string]string{"OLLAMA_HOST": "0.0.0.0:7000"}[k] }}, man, in); p != 7000 {
		t.Errorf("port from env %d", p)
	}
}

func TestStartStop(t *testing.T) {
	e := fakeEnv(t)
	_, port := llamaServer(t)
	man, _ := Lookup("llama.cpp")
	man.Port = port
	alive := map[int]bool{}
	var started []string
	e.Start = func(argv, env []string, log string) (int, error) {
		started = argv
		alive[4242] = true
		return 4242, nil
	}
	e.Alive = func(p Proc) bool { return alive[p.PID] }
	e.Signal = func(pid int, kill bool) error { alive[pid] = false; return nil }
	in := Info{Installed: true, Bin: "llama", Path: "/x/llama"}
	msg, err := Start(context.Background(), e, man, in)
	if err != nil || !strings.Contains(msg, "pid 4242") {
		t.Fatalf("start: %q %v", msg, err)
	}
	if strings.Join(started, " ") != "/x/llama serve --host 127.0.0.1 --port "+strconv.Itoa(port) {
		t.Errorf("started %v", started)
	}
	p, ok := readProc(e, man)
	if !ok || p.PID != 4242 || p.Port != port {
		t.Fatalf("proc %+v %v", p, ok)
	}
	in.Proc, in.Running = &p, true
	if _, err := Start(context.Background(), e, man, in); err == nil {
		t.Error("a running engine started again")
	}
	if msg, err := Stop(context.Background(), e, man, in); err != nil || !strings.Contains(msg, "Stopped") {
		t.Errorf("stop: %q %v", msg, err)
	}
	if _, ok := readProc(e, man); ok {
		t.Error("the pid file outlived the stop")
	}
	// A server AFK didn't start is left running.
	if _, err := Stop(context.Background(), e, man, Info{Installed: true, Running: true, URL: "http://127.0.0.1:1"}); err == nil || !strings.Contains(err.Error(), "wasn't started by AFK") {
		t.Errorf("stop of another's server: %v", err)
	}
	// A pid file whose process is gone is cleared.
	alive[4242] = true
	_, _ = Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"})
	alive[4242] = false
	if _, ok := readProc(e, man); ok {
		t.Error("a dead process counted as running")
	}
}

func TestPlanServiceLinux(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	in := Info{Installed: true, Bin: "llama", Path: "/home/me/my models/llama"}
	p, err := PlanService(e, man, in, true)
	if err != nil {
		t.Fatal(err)
	}
	if p.File != filepath.Join(e.Home, ".config", "systemd", "user", "afk-llama-cpp.service") {
		t.Errorf("file %s", p.File)
	}
	if !strings.Contains(p.Content, `ExecStart="/home/me/my models/llama" serve --host 127.0.0.1 --port 9931`) || !strings.Contains(p.Content, "WantedBy=default.target") {
		t.Errorf("unit:\n%s", p.Content)
	}
	if len(p.Commands) != 3 || strings.Join(p.Commands[1], " ") != "systemctl --user enable afk-llama-cpp.service" || strings.Join(p.Commands[2], " ") != "systemctl --user restart afk-llama-cpp.service" {
		t.Errorf("commands %v", p.Commands)
	}
	var ran []string
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		ran = append(ran, strings.Join(argv, " "))
		return nil, 0, nil
	}
	if err := ApplyService(context.Background(), e, p); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p.File); err != nil || string(b) != p.Content {
		t.Errorf("unit file %q %v", b, err)
	}
	in.Service = &Service{Scope: "user", Unit: "afk-llama-cpp.service", ByAFK: true}
	off, err := PlanService(e, man, in, false)
	if err != nil || !off.Remove {
		t.Fatalf("off %+v %v", off, err)
	}
	if err := ApplyService(context.Background(), e, off); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.File); !os.IsNotExist(err) {
		t.Error("the unit file is still there")
	}
	if !strings.Contains(strings.Join(ran, "|"), "systemctl --user disable --now afk-llama-cpp.service") {
		t.Errorf("ran %v", ran)
	}
	// A user service AFK didn't write is not AFK's to change.
	in.Service.ByAFK = false
	if _, err := PlanService(e, man, in, false); err == nil {
		t.Error("turned off a service AFK didn't write")
	}
}

func TestVersionParse(t *testing.T) {
	e := fakeEnv(t)
	for out, want := range map[string]string{
		"ollama version is 0.40.19\n": "0.40.19",
		"Warning: could not connect to a running Ollama instance\nWarning: client version is 0.40.21\n": "0.40.21",
		"version: 13004 (a105b1924)\nbuilt with cc for x86_64-linux-gnu\n":                              "b13004",
		"version: 1.1.1-dev (build 13004, commit a105b1924)":                                            "b13004",
	} {
		e.Run = func(context.Context, ...string) ([]byte, int, error) { return []byte(out), 0, nil }
		if got := version(context.Background(), e, "/x", Bin{Version: []string{"--version"}}); got != want {
			t.Errorf("%q: got %q want %q", out, got, want)
		}
	}
}

func TestStartRefusesWhatIsntIts(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	// AFK's server that doesn't answer yet isn't started twice.
	in := Info{Installed: true, Bin: "llama", Path: "/x/llama", Proc: &Proc{PID: 7, Log: "/l"}}
	if _, err := Start(context.Background(), e, man, in); err == nil || !strings.Contains(err.Error(), "still starting") {
		t.Errorf("second start: %v", err)
	}
	// Another engine on the port: the start fails, and says so.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/version" {
			_, _ = w.Write([]byte(`{"version":"0.40.19"}`))
			return
		}
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	man.Port, _ = strconv.Atoi(u.Port())
	var alive atomic.Bool
	alive.Store(true)
	// The real check of the port refuses before anything starts.
	e.PortHeld = nil
	if _, err := Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"}); err == nil || !strings.Contains(err.Error(), "held by ollama, so AFK didn't start") {
		t.Errorf("start onto Ollama's port: %v", err)
	}
	// One that took the port while AFK's server came up.
	e.PortHeld = func(context.Context, Env, Manifest, string) error { return nil }
	e.Start = func([]string, []string, string) (int, error) { return 99, nil }
	e.Alive = func(Proc) bool { return alive.Load() }
	e.Ident = func(int) string { return "x" }
	go func() { time.Sleep(600 * time.Millisecond); alive.Store(false) }()
	_, err := Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"})
	if err == nil || !strings.Contains(err.Error(), "held by ollama") {
		t.Errorf("start onto Ollama's port: %v", err)
	}
	if _, ok := readProc(e, man); ok {
		t.Error("a server that exited kept its pid file")
	}
}

func TestSplitQuoted(t *testing.T) {
	got := splitQuoted(`HOME=/var/lib/ollama "OLLAMA_MODELS=/mnt/my models" "X=a\"b"`)
	if strings.Join(got, "|") != `HOME=/var/lib/ollama|OLLAMA_MODELS=/mnt/my models|X=a"b` {
		t.Errorf("%q", got)
	}
}

func TestServiceRejectsControlCharacters(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	if _, err := PlanService(e, man, Info{Installed: true, Bin: "llama", Path: "/x\n[Service]\nExecStartPre=/bin/evil/llama"}, true); err == nil {
		t.Error("a path with a newline went into a unit")
	}
}

// Under a systemd unit the server gets a scope of its own, but only when
// the user manager answers; otherwise it starts plainly.
func TestStartScopeNeedsUserManager(t *testing.T) {
	for _, up := range []bool{true, false} {
		e := fakeEnv(t)
		_, port := llamaServer(t)
		man, _ := Lookup("llama.cpp")
		man.Port = port
		e.GOOS = "linux"
		e.Getenv = func(k string) string {
			if k == "INVOCATION_ID" {
				return "abc"
			}
			return ""
		}
		e.Look = func(n string) (string, error) { return "/usr/bin/" + n, nil }
		e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
			if strings.Join(argv, " ") == "systemctl --user show-environment" && !up {
				return []byte("Failed to connect to bus"), 1, nil
			}
			return nil, 0, nil
		}
		var started []string
		e.Start = func(argv, env []string, log string) (int, error) { started = argv; return 4243, nil }
		e.Alive = func(Proc) bool { return true }
		if _, err := Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"}); err != nil {
			t.Fatal(err)
		}
		if scoped := len(started) > 0 && started[0] == "/usr/bin/systemd-run"; scoped != up {
			t.Errorf("user manager up %v: started %v", up, started)
		}
	}
}

// A stop that can't end the server says so and keeps its record.
func TestStopFailureKeepsRecord(t *testing.T) {
	for _, killErr := range []bool{true, false} {
		e := fakeEnv(t)
		_, port := llamaServer(t)
		man, _ := Lookup("llama.cpp")
		man.Port = port
		e.Start = func([]string, []string, string) (int, error) { return 4244, nil }
		e.Alive = func(Proc) bool { return true }
		e.Signal = func(_ int, kill bool) error {
			if kill && killErr {
				return errors.New("operation not permitted")
			}
			return nil
		}
		if _, err := Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"}); err != nil {
			t.Fatal(err)
		}
		p, _ := readProc(e, man)
		_, err := Stop(context.Background(), e, man, Info{Installed: true, Running: true, Proc: &p})
		if err == nil {
			t.Fatalf("kill error %v: stop said it stopped", killErr)
		}
		if _, ok := readProc(e, man); !ok {
			t.Errorf("kill error %v: the record went with a failed stop: %v", killErr, err)
		}
	}
}

func TestPresets(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	llama := man.Bins[0]
	if a := presetArgs(e, man, llama); a != nil {
		t.Errorf("no presets yet, but %v", a)
	}
	if ch, err := SetPreset(e, "ggml-org/Qwen3-0.6B-GGUF:Q8_0", 40960); err != nil || !ch {
		t.Fatal(ch, err)
	}
	if ch, _ := SetPreset(e, "ggml-org/Qwen3-0.6B-GGUF:Q8_0", 40960); ch {
		t.Error("the same preset changed the file")
	}
	_, _ = SetPreset(e, "unsloth/Other-GGUF:Q4_K_M", 65536)
	ps, err := Presets(e)
	if err != nil || len(ps) != 2 || ps[0].ID != "ggml-org/Qwen3-0.6B-GGUF:Q8_0" || ps[0].Ctx != 40960 || ps[1].Ctx != 65536 {
		t.Fatalf("%+v %v", ps, err)
	}
	if a := presetArgs(e, man, llama); len(a) != 2 || a[0] != "--models-preset" {
		t.Errorf("args %v", a)
	}
	if _, err := SetPreset(e, "x]\n[evil", 1); err == nil {
		t.Error("an id that breaks the file was accepted")
	}
	_, _ = SetPreset(e, "ggml-org/Qwen3-0.6B-GGUF:Q8_0", 0)
	_, _ = SetPreset(e, "unsloth/Other-GGUF:Q4_K_M", 0)
	// The file stays, empty of models, so a service started with the
	// flag still starts.
	if ps, _ := Presets(e); len(ps) != 0 || presetArgs(e, man, llama) == nil {
		t.Errorf("after removing both: %+v", ps)
	}
	if a := presetArgs(e, man, man.Bins[1]); len(a) != 2 {
		t.Errorf("llama-server gets no presets: %v", a)
	}
}

func TestLaunchdFailedBootstrapReloadsTheOldAgent(t *testing.T) {
	e := fakeEnv(t)
	file := filepath.Join(e.Home, "Library", "LaunchAgents", "afk.llama.plist")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte("old"), 0o644)
	p := ServicePlan{File: file, Content: "new",
		Before:   [][]string{{"launchctl", "bootout", "gui/501/afk.llama"}},
		Commands: [][]string{{"launchctl", "bootstrap", "gui/501", file}}}
	var ran []string
	boots := 0
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		ran = append(ran, strings.Join(argv, " "))
		if argv[1] == "bootstrap" {
			boots++
			if boots == 1 {
				return []byte("bad plist"), 5, nil
			}
		}
		return nil, 0, nil
	}
	if err := ApplyService(context.Background(), e, p); err == nil {
		t.Fatal("a failed bootstrap passed")
	}
	if b, _ := os.ReadFile(file); string(b) != "old" {
		t.Errorf("plist %q", b)
	}
	if boots != 2 {
		t.Errorf("the old agent wasn't loaded again: %v", ran)
	}
	// An agent that wasn't running (bootout failed) stays unloaded.
	boots = 0
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		if argv[1] == "bootout" {
			return nil, 3, nil
		}
		boots++
		return nil, 5, nil
	}
	_ = ApplyService(context.Background(), e, p)
	if boots != 1 {
		t.Errorf("an agent that wasn't loaded was loaded: %d bootstraps", boots)
	}
}

func TestPresetPendingUntilRead(t *testing.T) {
	e := fakeEnv(t)
	if _, err := SetPreset(e, "org/m:Q4", 65536); err != nil {
		t.Fatal(err)
	}
	if !PresetPending(e, "org/m:Q4") {
		t.Error("a new preset isn't pending")
	}
	PresetsRead(e)
	if PresetPending(e, "org/m:Q4") {
		t.Error("still pending after a restart")
	}
	if changed, _ := SetPreset(e, "org/m:Q4", 65536); changed || PresetPending(e, "org/m:Q4") {
		t.Error("an unchanged preset became pending")
	}
	// Two changes before the router reads the file: it still has the
	// context from before the first.
	_, _ = SetPreset(e, "org/m:Q4", 32768)
	_, _ = SetPreset(e, "org/m:Q4", 40960)
	if was, ok := PresetPendingFrom(e, "org/m:Q4"); !ok || was != 65536 {
		t.Errorf("old context %d %v", was, ok)
	}
	PresetApplied(e, "org/m:Q4")
	if PresetPending(e, "org/m:Q4") {
		t.Error("still pending after it was seen applied")
	}
	// Older AFK wrote a plain list of ids.
	if err := os.WriteFile(pendingFile(e), []byte(`["org/m:Q4"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if was, ok := PresetPendingFrom(e, "org/m:Q4"); !ok || was != 0 {
		t.Errorf("old list: %d %v", was, ok)
	}
}

func TestPendingKnown(t *testing.T) {
	e := Env{State: t.TempDir()}
	if !PendingKnown(e) {
		t.Error("no file should count as known")
	}
	_ = os.MkdirAll(filepath.Dir(pendingFile(e)), 0o700)
	_ = os.WriteFile(pendingFile(e), []byte("{not json"), 0o600)
	if PendingKnown(e) {
		t.Error("a broken file should count as unknown")
	}
	_ = os.WriteFile(pendingFile(e), []byte(`["a/b:Q4"]`), 0o600)
	if !PendingKnown(e) {
		t.Error("the old list format should count as known")
	}
}

// A running unit whose new command line fails to restart comes back with
// its old file.
func TestApplyServiceRestartsOldUnitOnFailure(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	in := Info{Installed: true, Bin: "llama", Path: "/home/me/llama"}
	p, err := PlanService(e, man, in, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(p.File), 0o755)
	_ = os.WriteFile(p.File, []byte("old unit"), 0o644)
	var ran []string
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		s := strings.Join(argv, " ")
		ran = append(ran, s)
		if strings.Contains(s, " restart ") {
			return []byte("failed"), 1, nil
		}
		return nil, 0, nil
	}
	if err := ApplyService(context.Background(), e, p); err == nil {
		t.Fatal("a failed restart passed")
	}
	if b, _ := os.ReadFile(p.File); string(b) != "old unit" {
		t.Errorf("file %q", b)
	}
	if last := ran[len(ran)-1]; last != "systemctl --user start afk-llama-cpp.service" {
		t.Errorf("ran %v", ran)
	}
}

// A unit that was off before a failed plan is off again afterwards, and
// disabled again if it wasn't enabled.
func TestApplyServiceStopsUnitThatWasOff(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	in := Info{Installed: true, Bin: "llama", Path: "/home/me/llama"}
	p, err := PlanService(e, man, in, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(p.File), 0o755)
	_ = os.WriteFile(p.File, []byte("old unit"), 0o644)
	var ran []string
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		s := strings.Join(argv, " ")
		ran = append(ran, s)
		switch {
		case strings.Contains(s, " is-active "):
			return nil, 3, nil
		case strings.Contains(s, " is-enabled "):
			return nil, 1, nil
		case strings.Contains(s, " restart "):
			return []byte("failed"), 1, nil
		}
		return nil, 0, nil
	}
	if err := ApplyService(context.Background(), e, p); err == nil {
		t.Fatal("a failed restart passed")
	}
	all := strings.Join(ran, "\n")
	for _, want := range []string{"systemctl --user stop afk-llama-cpp.service", "systemctl --user reset-failed afk-llama-cpp.service", "systemctl --user disable afk-llama-cpp.service"} {
		if !strings.Contains(all, want) {
			t.Errorf("didn't run %q: %v", want, ran)
		}
	}
	if strings.Contains(all, "systemctl --user start ") {
		t.Errorf("started a unit that was off: %v", ran)
	}
}

// A preset changed while llama.cpp starts stays unread; the others are
// read.
func TestPresetMarksKeepChangeMadeDuringStart(t *testing.T) {
	e := fakeEnv(t)
	_, _ = SetPreset(e, "org/a:Q4", 8192)
	_, _ = SetPreset(e, "org/b:Q4", 8192)
	marks := SnapPresets(e)
	_, _ = SetPreset(e, "org/a:Q4", 16384) // while it starts
	marks.Read(e)
	if !PresetPending(e, "org/a:Q4") {
		t.Error("a change made while it started was marked read")
	}
	if PresetPending(e, "org/b:Q4") {
		t.Error("a preset it read is still pending")
	}
	// Marks AFK can't read go only when nothing changed meanwhile.
	if err := os.WriteFile(pendingFile(e), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	marks = SnapPresets(e)
	_, _ = SetPreset(e, "org/b:Q4", 4096)
	_ = os.WriteFile(pendingFile(e), []byte("{broken"), 0o600) // another AFK's write
	marks.Read(e)
	if PendingKnown(e) {
		t.Error("unreadable marks were dropped though a preset changed")
	}
	_ = os.WriteFile(pendingFile(e), []byte("{broken"), 0o600)
	marks = SnapPresets(e)
	marks.Read(e)
	if !PendingKnown(e) {
		t.Error("unreadable marks stayed though nothing changed")
	}
}

// A systemd probe that can't run leaves the unit file alone.
func TestApplyServiceStopsWhenProbeFails(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("llama.cpp")
	in := Info{Installed: true, Bin: "llama", Path: "/home/me/llama"}
	p, err := PlanService(e, man, in, true)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(p.File), 0o755)
	_ = os.WriteFile(p.File, []byte("old unit"), 0o644)
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		if strings.Contains(strings.Join(argv, " "), " is-active ") {
			return nil, -1, context.Canceled
		}
		return nil, 0, nil
	}
	if err := ApplyService(context.Background(), e, p); err == nil {
		t.Fatal("a failed probe passed")
	}
	if b, _ := os.ReadFile(p.File); string(b) != "old unit" {
		t.Errorf("file changed: %q", b)
	}
}

// lmServer answers like LM Studio's server.
func lmServer(t *testing.T) (*httptest.Server, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen/qwen3-8b","object":"model","owned_by":"organization_owner"}],"object":"list"}`))
		case "/api/v0/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen/qwen3-8b","type":"llm","state":"not-loaded"}],"object":"list"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return srv, port
}

func TestDetectLMStudio(t *testing.T) {
	e := fakeEnv(t)
	lms := filepath.Join(e.Home, ".lmstudio", "bin", "lms")
	touch(t, lms)
	touch(t, filepath.Join(e.Home, ".lmstudio", "llmster", "x"))
	if err := os.WriteFile(filepath.Join(e.Home, ".lmstudio", "settings.json"), []byte(`{"downloadsFolder":"/data/models"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var ran []string
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		ran = append(ran, strings.Join(argv[1:], " "))
		if argv[0] == lms && argv[1] == "daemon" {
			return []byte("llmster v0.1.4 is running (PID 4242)\n"), 0, nil
		}
		if argv[0] == lms && argv[1] == "server" {
			return []byte("Success! Server is now running on port\n"), 0, nil
		}
		return nil, 1, nil
	}
	_, port := lmServer(t)
	man, _ := Lookup("lmstudio")
	man.Port = port
	alive := map[int]string{4242: "t1"}
	// Each server start opens a new listening socket.
	sock := "socket:1"
	e.ListenID = func(p int) string {
		if p == port {
			return sock
		}
		return ""
	}
	e.Ident = func(pid int) string { return alive[pid] }
	e.Alive = func(p Proc) bool { return alive[p.PID] != "" && alive[p.PID] == p.Ident }
	writeInternal := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(e.Home, ".lmstudio", ".internal"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(e.Home, ".lmstudio", ".internal", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeInternal("http-server.json", `{"pid":4242,"port":41343}`)
	in := DetectOne(context.Background(), e, man, nil)
	if !in.Installed || in.Path != lms || in.Version != "0.1.4" || in.Method != "script" || in.Store != "/data/models" {
		t.Errorf("install %+v", in)
	}
	if !in.Running || strings.Join(in.Models, ",") != "qwen/qwen3-8b" || in.Started {
		t.Errorf("server %+v", in)
	}
	// A server AFK didn't start is left alone.
	if _, err := Stop(context.Background(), e, man, in); err == nil || !strings.Contains(err.Error(), "wasn't started by AFK") {
		t.Fatalf("stop: %v", err)
	}
	// Start through lms (here the server already answers, so start it
	// as if it were down), then it may be stopped.
	in.Running = false
	said, err := Start(context.Background(), e, man, in)
	if err != nil || !strings.Contains(said, "Started LM Studio's server") || !slices.Contains(ran, "server start --port "+strconv.Itoa(port)+" --bind 127.0.0.1") {
		t.Fatalf("start %q %v %v", said, err, ran)
	}
	in = DetectOne(context.Background(), e, man, nil)
	if !in.Started {
		t.Fatalf("not marked: %+v", in)
	}
	// A probe that failed once isn't a stopped server: the mark stays.
	if startedByAFK(e, man, Info{Port: port}) {
		t.Fatal("a server that didn't answer taken for running")
	}
	if _, err := os.Stat(filepath.Join(e.State, "lmstudio.started")); err != nil {
		t.Fatal("the mark went with one failed probe")
	}
	// The server stopped and started again in the same daemon (a new
	// listening socket; LM Studio's server record stays as it was): not
	// AFK's.
	sock = "socket:2"
	if in = DetectOne(context.Background(), e, man, nil); in.Started {
		t.Fatal("a later server run in the same daemon taken for AFK's")
	}
	in.Running = false
	sock = "socket:3"
	if _, err := Start(context.Background(), e, man, in); err != nil {
		t.Fatal(err)
	}
	if in = DetectOne(context.Background(), e, man, nil); !in.Started {
		t.Fatal("not marked again")
	}
	// LM Studio quit and started again (another daemon): not AFK's.
	alive = map[int]string{4242: "t2"}
	if in = DetectOne(context.Background(), e, man, nil); in.Started {
		t.Fatal("a later daemon taken for AFK's")
	}
	alive = map[int]string{4242: "t1"}
	in.Running = false
	if _, err := Start(context.Background(), e, man, in); err != nil {
		t.Fatal(err)
	}
	in = DetectOne(context.Background(), e, man, nil)
	if said, err := Stop(context.Background(), e, man, in); err != nil || !slices.Contains(ran, "server stop") || said != "Stopped LM Studio's server." {
		t.Fatalf("stop %q %v", said, err)
	}
	if in = DetectOne(context.Background(), e, man, nil); in.Started {
		t.Error("mark kept after stop")
	}
	// Without llmster's folder it's the app; with no settings, the default.
	_ = os.RemoveAll(filepath.Join(e.Home, ".lmstudio", "llmster"))
	_ = os.Remove(filepath.Join(e.Home, ".lmstudio", "settings.json"))
	in = DetectOne(context.Background(), e, man, nil)
	if in.Method != "app" || in.Store != filepath.Join(e.Home, ".lmstudio", "models") {
		t.Errorf("app %+v", in)
	}
}

func TestLMStudioPortAndKey(t *testing.T) {
	e := fakeEnv(t)
	touch(t, filepath.Join(e.Home, ".lmstudio", "bin", "lms"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	if err := os.MkdirAll(filepath.Join(e.Home, ".lmstudio", ".internal"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(e.Home, ".lmstudio", ".internal", "http-server-config.json")
	// LM Studio was set to another port: AFK looks there.
	if err := os.WriteFile(cfg, []byte(`{"port":`+u.Port()+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	man, _ := Lookup("lmstudio")
	in := DetectOne(context.Background(), e, man, nil)
	if strconv.Itoa(in.Port) != u.Port() || !in.Running || len(in.Notes) == 0 {
		t.Fatalf("%+v", in)
	}
	// Starting it uses the engine's default port (where routing looks),
	// not the one LM Studio kept from an earlier start, and lms keeps
	// the port it was given. A server that wants a key counts as up.
	man.Port, _ = strconv.Atoi(u.Port())
	if err := os.WriteFile(cfg, []byte(`{"port":1240}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var ran []string
	e.Run = func(_ context.Context, argv ...string) ([]byte, int, error) {
		ran = append(ran, strings.Join(argv[1:], " "))
		if i := slices.Index(argv, "--port"); i > 0 {
			_ = os.WriteFile(cfg, []byte(`{"port":`+argv[i+1]+`}`), 0o600)
		}
		return nil, 0, nil
	}
	if err := os.WriteFile(filepath.Join(e.Home, ".lmstudio", ".internal", "http-server.json"), []byte(`{"pid":4242}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.Ident = func(pid int) string {
		if pid == 4242 {
			return "t1"
		}
		return ""
	}
	e.Alive = func(p Proc) bool { return p.PID == 4242 && p.Ident == "t1" }
	e.ListenID = func(p int) string { return "socket:" + strconv.Itoa(p) }
	in.Running, in.Port = false, 1240
	if _, err := Start(context.Background(), e, man, in); err != nil || !slices.Contains(ran, "server start --port "+u.Port()+" --bind 127.0.0.1") {
		t.Fatalf("start %v %v", err, ran)
	}
	// The keyed server AFK started is marked as AFK's, on its port.
	if in = DetectOne(context.Background(), e, man, nil); !in.Started {
		t.Fatalf("keyed start not marked: %+v", in)
	}
}

func TestListenInode(t *testing.T) {
	f := filepath.Join(t.TempDir(), "tcp")
	body := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   2: 0A00000A:04D2 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 55555 1 0000000000000000 100 0 0 10 0
   0: 0100007F:04D2 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 98765 1 0000000000000000 100 0 0 10 0
   1: 0100007F:04D3 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 11111 1 0000000000000000 100 0 0 10 0
`
	if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := listenInode(f, 1234); got != "98765" {
		t.Errorf("listening 1234: %q", got)
	}
	if got := listenInode(f, 1235); got != "" {
		t.Errorf("an established socket read as listening: %q", got)
	}
}

func TestLMStudioHomeLinkAndSlash(t *testing.T) {
	e := fakeEnv(t)
	real := filepath.Join(t.TempDir(), "lms-home")
	touch(t, filepath.Join(real, "bin", "lms"))
	touch(t, filepath.Join(real, "llmster", "x"))
	// The pointer has a trailing slash, and names a link to the home.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if err := os.WriteFile(filepath.Join(e.Home, ".lmstudio-home-pointer"), []byte(link+"/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	man, _ := Lookup("lmstudio")
	if got, _ := method(context.Background(), e, man, filepath.Join(real, "bin", "lms")); got != "script" {
		t.Fatalf("method %q", got)
	}
}

func TestLMStudioMarkWithoutStampFailsClosed(t *testing.T) {
	e := fakeEnv(t)
	man, _ := Lookup("lmstudio")
	e.Alive = func(Proc) bool { return true }
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		t.Fatal(err)
	}
	// A mark with no server-run stamp can't tell runs apart: not AFK's.
	b, _ := json.Marshal(startedRec{Proc: Proc{PID: 42, Port: 1234, Ident: "t1"}})
	if err := os.WriteFile(startedFile(e, man), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if startedByAFK(e, man, Info{Running: true, Port: 1234}) {
		t.Fatal("unstamped mark taken for AFK's")
	}
}

// KoboldCpp unpacks itself each time it runs, so its version is asked
// once per file and kept.
func TestVersionKeptPerFile(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "koboldcpp")
	if err := os.WriteFile(prog, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	runs, says := 0, "1.126.2"
	e := Env{State: filepath.Join(dir, "state"), Run: func(context.Context, ...string) ([]byte, int, error) {
		runs++
		return []byte(says + "\n"), 0, nil
	}}
	b := Bin{Name: "koboldcpp", Version: []string{"--version"}, VersionKept: true}
	for i := 0; i < 3; i++ {
		if v := version(context.Background(), e, prog, b); v != "1.126.2" {
			t.Fatalf("version %q", v)
		}
	}
	if runs != 1 {
		t.Errorf("the program ran %d times", runs)
	}
	// A new file is asked again.
	says = "1.127.0"
	if err := os.WriteFile(prog, []byte("another one"), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := version(context.Background(), e, prog, b); v != "1.127.0" || runs != 2 {
		t.Errorf("after an update: %q, %d runs", v, runs)
	}
	// A note someone else wrote isn't shown.
	st, _ := os.Stat(prog)
	note, _ := json.Marshal(map[string]versionNote{prog: {Version: "\x1b[31mx", Size: st.Size(), Mod: st.ModTime()}})
	if err := os.WriteFile(versionsFile(e), note, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := version(context.Background(), e, prog, b); v != "1.127.0" || runs != 3 {
		t.Errorf("after a bad note: %q, %d runs", v, runs)
	}
	// One that isn't kept runs each time.
	b.VersionKept = false
	version(context.Background(), e, prog, b)
	version(context.Background(), e, prog, b)
	if runs != 5 {
		t.Errorf("an unkept version ran %d times in all", runs)
	}
}

// MLX's server lists models without saying whose they are. The one AFK
// started counts as up once it answers and its process has stayed; AFK
// starts nothing onto a port that something else already holds.
func TestStartUnnamedServer(t *testing.T) {
	e := fakeEnv(t)
	e.PortHeld = nil
	man, ok := Lookup("mlx")
	if !ok {
		t.Fatal("no mlx manifest")
	}
	unnamed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mlx-community/Qwen3-4B-4bit","object":"model"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	// A free port: the server comes up on it only when AFK starts it.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	man.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	serve := func(h http.Handler) *http.Server {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: h}
		go func() { _ = srv.Serve(l) }()
		return srv
	}
	var srv *http.Server
	started := 0
	e.Start = func([]string, []string, string) (int, error) { started++; srv = serve(unnamed); return 99, nil }
	e.Alive = func(Proc) bool { return true }
	e.Ident = func(int) string { return "x" }
	in := Info{Installed: true, Bin: "mlx_lm.server", Path: "/x/mlx_lm.server"}
	began := time.Now()
	if _, err := Start(context.Background(), e, man, in); err != nil {
		t.Fatalf("start: %v", err)
	}
	if d := time.Since(began); d < 2*time.Second || d > 20*time.Second {
		t.Errorf("counted as up after %s", d)
	}
	// An unnamed server already on the port is somebody else's: nothing
	// is started onto it, however alive AFK's process would be.
	_ = os.Remove(procFile(e, man))
	started = 0
	if _, err := Start(context.Background(), e, man, in); err == nil || !strings.Contains(err.Error(), "held by another server") || started != 0 {
		t.Errorf("start onto somebody else's unnamed server: %v (started %d)", err, started)
	}
	// Without a process of AFK's, an unnamed server is somebody else's.
	if err := waitUp(context.Background(), e, man, "http://"+addr, nil, 3*time.Second); err == nil {
		t.Error("an unnamed server nobody started counted as MLX")
	}
	srv.Close()
	// So is a program that holds the port and answers as no engine yet:
	// it could start answering as one while AFK's server comes up.
	quiet := serve(http.NotFoundHandler())
	defer quiet.Close()
	if _, err := Start(context.Background(), e, man, in); err == nil || !strings.Contains(err.Error(), "held by another program") || started != 0 {
		t.Errorf("start onto a port something else holds: %v (started %d)", err, started)
	}
	if _, ok := readProc(e, man); ok {
		t.Error("a refused start left a pid record")
	}
}

// A 200 from the health path isn't an engine: an installed MLX isn't
// "running" because another program answers /health on its port, and
// Lemonade is asked at its own liveness path.
func TestProbeNeedsAnEnginesAPI(t *testing.T) {
	e := fakeEnv(t)
	e.HTTP = &http.Client{Timeout: 2 * time.Second}
	bare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bare.Close()
	mlx, _ := Lookup("mlx")
	in := Info{Installed: true, URL: bare.URL, Port: 8080}
	probe(context.Background(), e, mlx, &in)
	if in.Running || len(in.Notes) != 1 || !strings.Contains(in.Notes[0], "but not as MLX") {
		t.Errorf("a bare /health read as MLX: %+v", in)
	}
	// The server AFK started itself is still its own while it has no
	// models API yet.
	in = Info{Installed: true, URL: bare.URL, Port: 8080, Proc: &Proc{PID: 7}}
	probe(context.Background(), e, mlx, &in)
	if !in.Running {
		t.Errorf("AFK's own server read as stopped: %+v", in)
	}
	lem := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.16.1"}`))
		case "/v1/health":
			_, _ = w.Write([]byte(`{"status":"ok","models_generation":1,"all_models_loaded":[]}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"Qwen3-0.6B-GGUF","owned_by":"lemonade"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer lem.Close()
	// An engine whose health path is its own stays running while its
	// model list doesn't answer.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/version" {
			_, _ = w.Write([]byte(`{"version":"0.40.19"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer slow.Close()
	oll, _ := Lookup("ollama")
	in = Info{Installed: true, URL: slow.URL, Port: 11434}
	probe(context.Background(), e, oll, &in)
	if !in.Running || !in.Unlisted || len(in.Notes) != 1 || !strings.Contains(in.Notes[0], "model list couldn't be read") {
		t.Errorf("Ollama with no model list read as stopped: %+v", in)
	}
	lemon, _ := Lookup("lemonade")
	in = Info{Installed: true, URL: lem.URL, Port: 13305}
	probe(context.Background(), e, lemon, &in)
	if !in.Running || len(in.Models) != 1 || in.Models[0] != "Qwen3-0.6B-GGUF" {
		t.Errorf("Lemonade: %+v", in)
	}
	// With an API key set, only /live answers without it.
	keyed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer keyed.Close()
	in = Info{URL: keyed.URL, Port: 13305}
	probe(context.Background(), e, lemon, &in)
	if !in.Running || len(in.Notes) != 1 || !strings.Contains(in.Notes[0], "asks for an API key") {
		t.Errorf("Lemonade with a key: %+v", in)
	}
}

// The same engine came up on the port since AFK last looked: a second
// one isn't started onto it and taken for AFK's own.
func TestStartRefusesWhenAlreadyUp(t *testing.T) {
	e := fakeEnv(t)
	e.PortHeld = nil
	_, port := llamaServer(t)
	man, _ := Lookup("llama.cpp")
	man.Port = port
	started := 0
	e.Start = func([]string, []string, string) (int, error) { started++; return 4245, nil }
	_, err := Start(context.Background(), e, man, Info{Installed: true, Bin: "llama", Path: "/x/llama"})
	if err == nil || !strings.Contains(err.Error(), "is already running at") || started != 0 {
		t.Errorf("start beside a running llama.cpp: %v (started %d)", err, started)
	}
	if _, ok := readProc(e, man); ok {
		t.Error("a refused start left a pid record")
	}
}
