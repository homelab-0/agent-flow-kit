package localengine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// Env is how the engines are read and run; tests replace it.
type Env struct {
	GOOS   string
	Home   string
	Getenv func(string) string
	Look   func(string) (string, error)
	// Run runs a command and returns its standard output and exit code;
	// it never asks anything (no terminal).
	Run  func(ctx context.Context, argv ...string) (out []byte, exit int, err error)
	HTTP *http.Client
	// State is AFK's folder for the engines it runs (pid and log files).
	State string
	Now   func() time.Time
	// Start starts a server in the background (nil: the real one).
	Start func(argv, env []string, log string) (pid int, err error)
	// Alive reports whether a process AFK started still runs (nil: the
	// real check); Signal stops it.
	Alive func(p Proc) bool
	// Ident reads what tells a process from a later one with its pid
	// (nil: the real one).
	Ident  func(pid int) string
	Signal func(pid int, kill bool) error
	// ListenID names the socket listening on a loopback port, so a server
	// started again on the same port reads differently (nil: the real
	// one; "" where it can't be read).
	ListenID func(port int) string
	// PortHeld says who holds an engine's port before AFK starts a
	// server on it (nil: the real check; a test's server is up before
	// its "start").
	PortHeld func(ctx context.Context, e Env, man Manifest, url string) error
}

// DefaultEnv reads and runs on the real machine; state is AFK's state
// folder.
func DefaultEnv(state string) Env {
	home, _ := os.UserHomeDir()
	return Env{
		GOOS: runtime.GOOS, Home: home, Getenv: os.Getenv, Look: exec.LookPath,
		Run: func(ctx context.Context, argv ...string) ([]byte, int, error) {
			// 8 seconds at most, unless the caller asked for longer
			// (LongRun: lms server start can take a while).
			if ctx.Value(longRunKey{}) == nil {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
			}
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.WaitDelay = time.Second
			// Combined: llama-server prints its version on stderr.
			out, err := cmd.CombinedOutput()
			if ee, ok := err.(*exec.ExitError); ok {
				return out, ee.ExitCode(), nil
			}
			if err != nil {
				return out, 127, err
			}
			return out, 0, nil
		},
		HTTP:  &http.Client{Timeout: 3 * time.Second},
		State: filepath.Join(state, "local-engines"),
		Now:   time.Now,
	}
}

// Info is one engine as found on this machine.
type Info struct {
	// DataDir is where the engine keeps its own data (LM Studio's home).
	DataDir string `json:"-"`
	Name    string `json:"name"`
	Display string `json:"display"`
	Engine  string `json:"engine"`
	Docs    string `json:"docs,omitempty"`

	Installed bool `json:"installed"`
	// Bin is the program found and Path where it resolves to; Launch is
	// where it was found (a Homebrew link, say), which survives an
	// upgrade and is what AFK runs.
	Bin     string `json:"bin,omitempty"`
	Path    string `json:"path,omitempty"`
	Launch  string `json:"launch,omitempty"`
	Version string `json:"version,omitempty"`
	// Method is how it was installed (script, brew, winget, pacman, apt,
	// rpm, mise, app, other) and MethodText that in words.
	Method     string `json:"method,omitempty"`
	MethodText string `json:"method_text,omitempty"`
	// ByAFK says afk.lock records AFK installing it (filled in by the
	// caller, which reads afk.lock).
	ByAFK bool `json:"by_afk"`

	// Build is the build for this machine's GPU (llama.cpp).
	Build *Build `json:"build,omitempty"`

	// Service is the system or user service that runs it, if any.
	Service *Service `json:"service,omitempty"`
	// Proc is a server AFK started and is still running.
	Proc *Proc `json:"afk_process,omitempty"`
	// Started says AFK started the server its daemon runs (LM Studio's
	// lms server start), so AFK may stop it.
	Started bool `json:"afk_started,omitempty"`

	URL     string `json:"url"`
	Port    int    `json:"port"`
	Running bool   `json:"running"`
	// Unlisted: the server runs but AFK couldn't read its models (it
	// asks for a key, or the list didn't answer); Notes says which.
	Unlisted bool `json:"models_unread,omitempty"`
	// Messages says whether the running server has the Anthropic
	// Messages API (nil: not running, so not known).
	Messages *bool `json:"messages_api,omitempty"`
	// Models are the chat models it serves, Embedding its embedding ones.
	Models    []string `json:"models,omitempty"`
	Embedding []string `json:"embedding,omitempty"`
	// Store is where it keeps models and StoreFrom where that was read.
	Store     string   `json:"store,omitempty"`
	StoreFrom string   `json:"store_from,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// Service is a service that runs an engine.
type Service struct {
	// Scope is "system" (the vendor's or the distro's, never changed by
	// AFK) or "user" (one AFK wrote: systemd --user or launchd).
	Scope  string `json:"scope"`
	Unit   string `json:"unit"`
	Active bool   `json:"active"`
	// Enabled says it starts on its own (at boot or log-in).
	Enabled bool   `json:"enabled"`
	File    string `json:"file,omitempty"`
	ByAFK   bool   `json:"by_afk"`
	env     map[string]string
}

// Proc is a server AFK started in the background.
type Proc struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	Path    string    `json:"path"`
	Argv    []string  `json:"argv"`
	Log     string    `json:"log"`
	Started time.Time `json:"started"`
	// Ident is when it started, as the system says (/proc, ps, or
	// Windows' creation time), so a pid the system later gives to
	// another program is never taken for it.
	Ident string `json:"ident,omitempty"`
}

// Detect finds every engine AFK knows. m is the machine as read (for the
// build each engine would get); nil skips that.
func Detect(ctx context.Context, e Env, m *hw.Machine) []Info {
	// Side by side: each engine asks its program for a version and its
	// port for an answer, and one that is slow to answer (a listener that
	// says nothing) would hold up every engine after it.
	mans := All()
	out := make([]Info, len(mans))
	var wg sync.WaitGroup
	for i, man := range mans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = DetectOne(ctx, e, man, m)
		}()
	}
	wg.Wait()
	return out
}

// DetectOne finds one engine.
func DetectOne(ctx context.Context, e Env, man Manifest, m *hw.Machine) Info {
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 3 * time.Second}
	}
	in := Info{Name: man.Name, Display: man.Display, Engine: man.Engine, Docs: man.Docs, Port: man.Port}
	for _, b := range man.Bins {
		p, err := e.Look(b.Name)
		if err != nil {
			p = fallbackPath(e, man, b.Name)
			if p == "" {
				continue
			}
		}
		in.Launch = p
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		in.Installed, in.Bin, in.Path = true, b.Name, p
		in.Version = version(ctx, e, p, b)
		break
	}
	if in.Installed {
		in.Method, in.MethodText = method(ctx, e, man, in.Path)
	}
	if man.Name == "llama.cpp" && m != nil {
		b := ChooseBuild(*m, e.GOOS)
		if in.Installed && in.Method == "script" {
			b.Installed = installedBackend(e)
		}
		in.Build = &b
	}
	in.Service = service(ctx, e, man)
	if p, ok := readProc(e, man); ok {
		in.Proc = &p
	}
	in.Port = port(e, man, in)
	in.URL = "http://127.0.0.1:" + strconv.Itoa(in.Port)
	in.Store, in.StoreFrom = store(e, man, in)
	probe(ctx, e, man, &in)
	if hasServerOn(man) {
		in.Started = startedByAFK(e, man, in)
	}
	if man.Name == "lmstudio" {
		in.DataDir = LMStudioHome(e)
	}
	return in
}

// fallbackPath finds a program in the folders its installers use when
// PATH doesn't have them (llama.app's ~/.local/bin is often not on it).
func fallbackPath(e Env, man Manifest, bin string) string {
	var cands []string
	switch {
	case man.Name == "llama.cpp" && bin == "llama":
		cands = []string{filepath.Join(e.Home, ".local", "bin", "llama")}
	case man.Name == "lmstudio":
		exe := "lms"
		if e.GOOS == "windows" {
			exe = "lms.exe"
		}
		cands = []string{filepath.Join(LMStudioHome(e), "bin", exe)}
	case man.Name == "ollama" && e.GOOS == "darwin":
		cands = []string{"/Applications/Ollama.app/Contents/Resources/ollama"}
	case man.Name == "ollama" && e.GOOS == "windows":
		if la := e.Getenv("LOCALAPPDATA"); la != "" {
			cands = []string{filepath.Join(la, "Programs", "Ollama", "ollama.exe")}
		}
	}
	if len(cands) == 0 && e.GOOS != "windows" {
		// Where a per-user install puts a program, on PATH or not.
		cands = []string{filepath.Join(e.Home, ".local", "bin", bin)}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

var (
	semverRE = regexp.MustCompile(`\bv?(\d+\.\d+\.\d+)\b`)
	buildRE  = regexp.MustCompile(`(?:build|version:)\s*b?(\d{3,})`)
)

func version(ctx context.Context, e Env, path string, b Bin) string {
	if len(b.Version) == 0 {
		return ""
	}
	if b.VersionKept {
		if v, ok := keptVersion(e, path); ok {
			return v
		}
		v := parseVersion(runVersion(ctx, e, path, b))
		if v != "" {
			keepVersion(e, path, v)
		}
		return v
	}
	return parseVersion(runVersion(ctx, e, path, b))
}

func runVersion(ctx context.Context, e Env, path string, b Bin) string {
	out, _, err := e.Run(ctx, append([]string{path}, b.Version...)...)
	if err != nil {
		return ""
	}
	return string(out)
}

// versionNote is a program's version as AFK last read it, with the
// file's size and time then: a file that changed is asked again.
type versionNote struct {
	Version string    `json:"version"`
	Size    int64     `json:"size"`
	Mod     time.Time `json:"modified"`
}

// keptVersionRE is what version() returns: nothing else is read back.
var keptVersionRE = regexp.MustCompile(`^(b\d{1,9}|\d{1,6}\.\d{1,6}\.\d{1,6})$`)

func versionsFile(e Env) string { return filepath.Join(e.State, "versions.json") }

func keptVersion(e Env, path string) (string, bool) {
	st, err := os.Stat(path)
	if err != nil || e.State == "" {
		return "", false
	}
	b, err := os.ReadFile(versionsFile(e))
	if err != nil {
		return "", false
	}
	notes := map[string]versionNote{}
	if json.Unmarshal(b, &notes) != nil {
		return "", false
	}
	n, ok := notes[path]
	if !ok || n.Size != st.Size() || !n.Mod.Equal(st.ModTime()) || !keptVersionRE.MatchString(n.Version) {
		return "", false
	}
	return n.Version, true
}

// keepVersion is best effort: a note that can't be written only means
// the program is asked again.
// versionsMu keeps two engines read side by side from writing the notes
// over each other.
var versionsMu sync.Mutex

func keepVersion(e Env, path, v string) {
	versionsMu.Lock()
	defer versionsMu.Unlock()
	st, err := os.Stat(path)
	if err != nil || e.State == "" {
		return
	}
	notes := map[string]versionNote{}
	if b, err := os.ReadFile(versionsFile(e)); err == nil {
		_ = json.Unmarshal(b, &notes)
	}
	for p := range notes {
		// Programs that are gone drop out.
		if _, err := os.Stat(p); err != nil {
			delete(notes, p)
		}
	}
	notes[path] = versionNote{Version: v, Size: st.Size(), Mod: st.ModTime()}
	b, err := json.MarshalIndent(notes, "", "  ")
	if err != nil || os.MkdirAll(e.State, 0o700) != nil {
		return
	}
	tmp := versionsFile(e) + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, versionsFile(e))
	}
}

func parseVersion(s string) string {
	// llama.cpp's builds are numbered: "build 13004", "version: 13004".
	if m := buildRE.FindStringSubmatch(s); m != nil {
		return "b" + m[1]
	}
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(strings.ToLower(l), "version") {
			if m := semverRE.FindStringSubmatch(l); m != nil {
				return m[1]
			}
		}
	}
	if m := semverRE.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// method reads how the program at path was installed.
func method(ctx context.Context, e Env, man Manifest, path string) (string, string) {
	slash := filepath.ToSlash(path)
	home := e.Home
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	home = filepath.ToSlash(home)
	switch {
	case man.Name == "llama.cpp" && (slash == home+"/.local/bin/llama" || slash == filepath.ToSlash(e.Home)+"/.local/bin/llama"):
		if st, err := os.Stat(filepath.Join(e.Home, ".llama-app")); err == nil && st.IsDir() {
			return "script", "llama.app install script"
		}
		return "other", "in ~/.local/bin, from no installer AFK knows"
	case man.Name == "lmstudio" && under(e, resolvedSlash(path), lmStudioHomeResolved(e)+"/"):
		// lms keeps where llmster is installed in its home's .internal.
		if _, err := os.Stat(filepath.Join(LMStudioHome(e), ".internal", "llmster-install-location.json")); err == nil {
			return "script", "llmster (LM Studio's install script)"
		}
		if st, err := os.Stat(filepath.Join(LMStudioHome(e), "llmster")); err == nil && st.IsDir() {
			return "script", "llmster (LM Studio's install script)"
		}
		return "app", "LM Studio's app"
	case strings.Contains(slash, "/Cellar/") || strings.HasPrefix(slash, "/opt/homebrew/") || strings.HasPrefix(slash, "/home/linuxbrew/"):
		return "brew", "Homebrew"
	case strings.Contains(slash, "/uv/tools/") || strings.Contains(resolvedSlash(path), "/uv/tools/"):
		return "uv", "uv tool"
	case strings.Contains(slash, "/mise/installs/"):
		return "mise", "mise"
	case e.GOOS == "windows" && strings.Contains(strings.ToLower(slash), "/winget/"):
		return "winget", "winget"
	case e.GOOS == "windows" && man.Name == "ollama" && strings.Contains(strings.ToLower(slash), "/programs/ollama/"):
		return "app", "Ollama's Windows installer"
	case e.GOOS == "darwin" && strings.HasPrefix(slash, "/Applications/"):
		return "app", "the macOS app"
	}
	if e.GOOS == "linux" {
		for _, pm := range []struct {
			tool, name string
			argv       []string
		}{
			{"pacman", "pacman", []string{"pacman", "-Qqo", path}},
			{"dpkg-query", "apt", []string{"dpkg-query", "-S", path}},
			{"rpm", "rpm", []string{"rpm", "-qf", path}},
		} {
			if _, err := e.Look(pm.tool); err != nil {
				continue
			}
			if out, code, err := e.Run(ctx, pm.argv...); err == nil && code == 0 && len(strings.TrimSpace(string(out))) > 0 {
				pkg := strings.Fields(strings.TrimSpace(string(out)))[0]
				pkg = strings.TrimSuffix(pkg, ":")
				return pm.name, "system package " + pkg + " (" + pm.name + ")"
			}
		}
		if man.Name == "ollama" && strings.HasPrefix(slash, "/usr/local/bin/") {
			if _, err := os.Stat("/etc/systemd/system/ollama.service"); err == nil {
				return "script", "ollama.com install script"
			}
		}
	}
	return "other", "installed some way AFK can't tell"
}

// UserUnit is the name of the user service AFK writes for an engine.
func UserUnit(man Manifest) string {
	return "afk-" + strings.ReplaceAll(man.Name, ".", "-")
}

func service(ctx context.Context, e Env, man Manifest) *Service {
	switch e.GOOS {
	case "linux":
		if _, err := e.Look("systemctl"); err != nil {
			return nil
		}
		if man.Service != "" {
			if s := systemdShow(ctx, e, false, man.Service); s != nil {
				s.Scope = "system"
				return s
			}
			if s := systemdShow(ctx, e, true, man.Service); s != nil {
				s.Scope = "user"
				return s
			}
		}
		if man.UserService {
			if s := systemdShow(ctx, e, true, UserUnit(man)+".service"); s != nil {
				s.Scope, s.ByAFK = "user", true
				return s
			}
		}
	case "darwin":
		if !man.UserService {
			return nil
		}
		label := LaunchdLabel(man)
		file := launchdFile(e, man)
		if _, err := os.Stat(file); err != nil {
			return nil
		}
		s := &Service{Scope: "user", Unit: label, File: file, ByAFK: true, Enabled: true}
		if _, code, err := e.Run(ctx, "launchctl", "print", "gui/"+strconv.Itoa(os.Getuid())+"/"+label); err == nil && code == 0 {
			s.Active = true
		}
		return s
	}
	return nil
}

func systemdShow(ctx context.Context, e Env, user bool, unit string) *Service {
	argv := []string{"systemctl"}
	if user {
		argv = append(argv, "--user")
	}
	argv = append(argv, "show", unit, "--no-pager", "--property=LoadState,ActiveState,UnitFileState,FragmentPath,Environment")
	out, code, err := e.Run(ctx, argv...)
	if err != nil || code != 0 {
		return nil
	}
	props := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			props[k] = v
		}
	}
	if props["LoadState"] != "loaded" {
		return nil
	}
	s := &Service{Unit: unit, Active: props["ActiveState"] == "active", File: props["FragmentPath"],
		Enabled: strings.HasPrefix(props["UnitFileState"], "enabled"), env: map[string]string{}}
	for _, kv := range splitQuoted(props["Environment"]) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			s.env[k] = v
		}
	}
	return s
}

// LaunchdLabel is the launchd agent's label for an engine.
func LaunchdLabel(man Manifest) string {
	return "com.afk." + strings.ReplaceAll(man.Name, ".", "-")
}

func port(e Env, man Manifest, in Info) int {
	if in.Proc != nil && in.Proc.Port > 0 {
		return in.Proc.Port
	}
	if man.Name == "lmstudio" {
		// The port LM Studio's server was last set to.
		if p := lmStudioServerPort(e); p > 0 {
			return p
		}
	}
	host := ""
	if man.Name == "ollama" {
		if in.Service != nil {
			host = in.Service.env["OLLAMA_HOST"]
		}
		if host == "" && in.Service == nil {
			host = e.Getenv("OLLAMA_HOST")
		}
	}
	if host != "" {
		if !strings.Contains(host, "://") {
			host = "http://" + host
		}
		if u, err := url.Parse(host); err == nil {
			if p, err := strconv.Atoi(u.Port()); err == nil && p > 0 {
				return p
			}
		}
	}
	return man.Port
}

func store(e Env, man Manifest, in Info) (string, string) {
	if man.Name == "lmstudio" && in.Installed {
		return lmStudioModels(e)
	}
	if man.Name != "ollama" || !in.Installed {
		return "", ""
	}
	if in.Service != nil {
		if d := in.Service.env["OLLAMA_MODELS"]; d != "" {
			return d, "OLLAMA_MODELS in " + in.Service.Unit
		}
		if h := in.Service.env["HOME"]; h != "" {
			return filepath.Join(h, ".ollama", "models"), "HOME in " + in.Service.Unit
		}
		if in.Service.Scope == "system" && in.Method == "script" {
			return "/usr/share/ollama/.ollama/models", "the ollama user's home (its install script)"
		}
	}
	if d := e.Getenv("OLLAMA_MODELS"); d != "" {
		return d, "OLLAMA_MODELS"
	}
	if in.Service == nil || in.Service.Scope == "user" {
		return filepath.Join(e.Home, ".ollama", "models"), "Ollama's default"
	}
	return "", ""
}

// probe asks the engine's port what serves there.
func probe(ctx context.Context, e Env, man Manifest, in *Info) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	health := "/health"
	switch man.Name {
	case "ollama":
		health = "/api/version"
	case "lmstudio":
		health = "/v1/models"
	case "koboldcpp":
		// KoboldCpp has no /health; this says its name and version.
		health = "/api/extra/version"
	case "lemonade":
		// Lemonade's own liveness path; it has no /health at the root.
		health = "/live"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.URL+health, nil)
	if err != nil {
		return
	}
	resp, err := e.HTTP.Do(req)
	if err != nil {
		return
	}
	var body map[string]any
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body)
	resp.Body.Close()
	if man.Name == "lmstudio" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		// LM Studio with an API key on: its server is up.
		in.Running = true
		in.Unlisted = true
		in.Notes = append(in.Notes, "the server asks for an API key, so AFK can't list its models")
		return
	}
	if resp.StatusCode != http.StatusOK {
		// llama serve answers 503 while it loads a model.
		if resp.StatusCode == http.StatusServiceUnavailable {
			in.Running = true
			in.Notes = append(in.Notes, "the server is loading")
		}
		return
	}
	in.Running = true
	le, found, msgs := router.ProbeAt(ctx, e.HTTP, in.URL)
	if !found && man.Name == "lemonade" && asksForKey(ctx, e, in.URL+"/v1/models") {
		// Lemonade with LEMONADE_API_KEY set: /live answers without the
		// key, everything else asks for it.
		in.Unlisted = true
		in.Notes = append(in.Notes, "the server asks for an API key, so AFK can't list its models")
		return
	}
	// An engine AFK doesn't start (it has only a start hint) is running
	// only when what answers is an engine's API: a 200 from /health on a
	// port many programs use says nothing.
	hinted := false
	for _, b := range man.Bins {
		hinted = hinted || (b.StartHint != "" && len(b.Serve) == 0)
	}
	if (!in.Installed && (!found || le.Engine != man.Engine)) || (hinted && !found) {
		// Something answers on the port, but nothing says it is this
		// engine, which isn't installed (Strata and MLX share 8080 with
		// many other programs).
		in.Running = false
		return
	}
	if !found {
		// A 200 from a plain /health alone says little: other programs
		// answer there too. Without an engine's API behind it, only a
		// server AFK started itself counts as this engine's. A health
		// path of the engine's own (Ollama's, KoboldCpp's, Lemonade's)
		// already says who answers, also while its model list is slow.
		if in.Proc == nil && health == "/health" {
			in.Running = false
			in.Notes = append(in.Notes, "port "+strconv.Itoa(in.Port)+" answers, but not as "+man.Display+" or any engine AFK knows")
		} else if health != "/health" {
			in.Unlisted = true
			in.Notes = append(in.Notes, "it answers, but its model list couldn't be read")
		}
		return
	}
	if le.Engine != "" && le.Engine != man.Engine {
		in.Running = false
		in.Notes = append(in.Notes, "port "+strconv.Itoa(in.Port)+" is held by another engine ("+le.Engine+")")
		return
	}
	in.Messages = &msgs
	in.Models = le.Models
	in.Embedding = le.Embedding
	sort.Strings(in.Models)
}

// splitQuoted splits systemctl's Environment= list: assignments apart by
// spaces, one that holds a space in double quotes with \" and \\ inside.
func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	in, esc, quoted := false, false, false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\' && in:
			esc = true
		case r == '"':
			in, quoted = !in, true
		case (r == ' ' || r == '\t') && !in:
			if cur.Len() > 0 || quoted {
				out = append(out, cur.String())
			}
			cur.Reset()
			quoted = false
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 || quoted {
		out = append(out, cur.String())
	}
	return out
}

// LMStudioHome is LM Studio's folder: the one ~/.lmstudio-home-pointer
// names, as its installer reads it, else ~/.lmstudio.
func LMStudioHome(e Env) string {
	if b, err := os.ReadFile(filepath.Join(e.Home, ".lmstudio-home-pointer")); err == nil {
		if p := strings.TrimSpace(string(b)); filepath.IsAbs(p) {
			return p
		}
	}
	return filepath.Join(e.Home, ".lmstudio")
}

// lmStudioModels is where LM Studio keeps models: its settings'
// downloadsFolder, else its models folder.
func lmStudioModels(e Env) (string, string) {
	home := LMStudioHome(e)
	settings := filepath.Join(home, "settings.json")
	if b, err := os.ReadFile(settings); err == nil {
		var v struct {
			DownloadsFolder string `json:"downloadsFolder"`
		}
		if json.Unmarshal(b, &v) == nil && filepath.IsAbs(v.DownloadsFolder) {
			return v.DownloadsFolder, "downloadsFolder in " + settings
		}
	}
	return filepath.Join(home, "models"), "LM Studio's default"
}

// longRunKey marks a context whose deadline Env.Run keeps.
type longRunKey struct{}

// LongRun lets Env.Run go on until ctx's own deadline, past its usual
// 8 seconds.
func LongRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, longRunKey{}, true)
}

// under says slash is in dir (case aside on Windows).
// lmStudioHomeResolved is LM Studio's home, cleaned and with links
// followed, as a slash path to compare a resolved program path with.
func lmStudioHomeResolved(e Env) string {
	h := filepath.Clean(LMStudioHome(e))
	if r, err := filepath.EvalSymlinks(h); err == nil {
		h = r
	}
	return strings.TrimSuffix(filepath.ToSlash(h), "/")
}

// resolvedSlash is path with links followed, as a slash path.
func resolvedSlash(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	return filepath.ToSlash(filepath.Clean(path))
}

func under(e Env, slash, dir string) bool {
	if e.GOOS == "windows" {
		return strings.HasPrefix(strings.ToLower(slash), strings.ToLower(dir))
	}
	return strings.HasPrefix(slash, dir)
}

// lmStudioJSON reads a number from a JSON file in LM Studio's .internal.
func lmStudioJSON(e Env, file, key string) int {
	b, err := os.ReadFile(filepath.Join(LMStudioHome(e), ".internal", file))
	if err != nil {
		return 0
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return 0
	}
	if n, ok := v[key].(float64); ok && n > 0 && n < 1<<31 {
		return int(n)
	}
	return 0
}

func lmStudioServerPort(e Env) int {
	p := lmStudioJSON(e, "http-server-config.json", "port")
	if p > 65535 {
		return 0
	}
	return p
}

// LMStudioDaemonPID is the pid of LM Studio's daemon as it records it
// (0: unknown).
func LMStudioDaemonPID(e Env) int { return lmStudioJSON(e, "http-server.json", "pid") }

// lmStudioServerStamp tells one run of LM Studio's server from a later
// one in the same daemon: the socket it listens on, as each start opens a
// new one ("": unknown). LM Studio's own server record is written once
// per daemon, not per server start, so it can't.
func lmStudioServerStamp(e Env, port int) string {
	if port <= 0 {
		return ""
	}
	id := e.ListenID
	if id == nil {
		id = listenSocketID
	}
	return id(port)
}
