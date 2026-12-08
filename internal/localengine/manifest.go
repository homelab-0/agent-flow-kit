// Package localengine finds, installs and runs the inference engines
// local models run on (Ollama, llama.cpp and LM Studio so far). Each engine is a TOML
// manifest (manifests/*.toml): the vendor's own ways to install it, in the
// vendor's order, the programs it ships, how its server is started, and
// the port it listens on. The rules for installing are harness installs'
// rules: a vendor script is downloaded and shown before anything runs, a
// step that needs root runs in your terminal so the vendor's own sudo
// asks you, and an engine AFK didn't install is managed where it is.
package localengine

import (
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Manifest is one engine.
type Manifest struct {
	// Name is AFK's id for it ("ollama", "llama.cpp"); Display the name
	// people know; Engine what AFK's router calls it.
	Name    string `toml:"name"`
	Display string `toml:"display"`
	Engine  string `toml:"engine"`
	// Port is where its server listens by default.
	Port int    `toml:"port"`
	Docs string `toml:"docs"`
	// Service is the system service the vendor's installer makes ("" for
	// none). AFK reads it and never changes it.
	Service string `toml:"service"`
	// UserService says AFK may write a user service for the engine (the
	// per-engine switch); the engine makes none of its own.
	UserService bool `toml:"user_service"`
	// SelfUpdates says its program rewrites itself (LM Studio's lms, on
	// the daemon's first start), so AFK knows its install by where it is
	// rather than by the file AFK left.
	SelfUpdates bool `toml:"self_updates"`
	// Bins are the programs it ships, the first one preferred.
	Bins    []Bin     `toml:"bin"`
	Install []Install `toml:"install"`
}

// Bin is one program an engine ships and how to run its server.
type Bin struct {
	Name string `toml:"name"`
	// Version are the arguments that make it print its version.
	Version []string `toml:"version"`
	// Serve are the arguments that start its server; {port} is the port.
	// ServeEnv is the environment the server is started with.
	Serve    []string `toml:"serve"`
	ServeEnv []string `toml:"serve_env"`
	// ServerOn and ServerOff start and stop a server that the engine's
	// own daemon runs (LM Studio): each runs and returns, so AFK keeps
	// no process of its own. {port} is the port.
	ServerOn  []string `toml:"server_on"`
	ServerOff []string `toml:"server_off"`
	// StartHint is the command to start a server AFK doesn't start
	// itself, as its start asks things only you can answer (Strata's
	// launch picks a model).
	StartHint string `toml:"start_hint"`
	// VersionKept says asking the program for its version is slow or
	// heavy (KoboldCpp unpacks itself, hundreds of MB, each time it
	// runs), so AFK asks once and keeps the answer for as long as the
	// file stays the same.
	VersionKept bool `toml:"version_kept"`
}

// Install is one way the vendor says to install the engine.
type Install struct {
	// Method is script (a script the vendor serves, which AFK downloads
	// and shows before it is run), brew, winget, uv (a Python tool that
	// uv installs for you alone), download (one program the vendor
	// publishes, saved to ~/.local/bin) or manual (steps AFK only shows:
	// a system package, or an installer with windows to click through).
	Method string   `toml:"method"`
	OS     []string `toml:"os"`
	// NotOn are os/arch pairs the way doesn't work on ("darwin/amd64").
	NotOn []string `toml:"not_on"`
	URL   string   `toml:"url"`
	Shell string   `toml:"shell"`
	Args  []string `toml:"args"`
	// Package is the formula, winget id or Python package.
	Package string `toml:"package"`
	// File is the name a download is saved under in ~/.local/bin.
	File string `toml:"file"`
	// Steps are the commands of a manual way, shown and never run.
	Steps []string `toml:"steps"`
	// Root says the way needs root (Ollama's Linux script): it runs in
	// your terminal, never from the web UI, and sudo is the vendor's.
	Root    bool   `toml:"root"`
	Note    string `toml:"note"`
	Checked string `toml:"checked"`
}

// Methods are the ways AFK can install an engine.
var Methods = []string{"script", "brew", "winget", "uv", "download", "manual"}

// On reports whether the way works on the system.
func (i Install) On(goos string) bool { return len(i.OS) == 0 || slices.Contains(i.OS, goos) }

// Tool is the program the way needs on PATH.
func (i Install) Tool() string {
	switch i.Method {
	case "script":
		return i.Shell
	case "download":
		return "curl"
	case "manual":
		return ""
	}
	return i.Method
}

// ServeArgs are b's server arguments for port.
func (b Bin) ServeArgs(port int) []string {
	out := make([]string, len(b.Serve))
	for i, a := range b.Serve {
		out[i] = strings.ReplaceAll(a, "{port}", strconv.Itoa(port))
	}
	return out
}

// ServerOnArgs are b's arguments that have its daemon start the server
// on port.
func (b Bin) ServerOnArgs(port int) []string {
	out := make([]string, len(b.ServerOn))
	for i, a := range b.ServerOn {
		out[i] = strings.ReplaceAll(a, "{port}", strconv.Itoa(port))
	}
	return out
}

// ServeEnvFor is b's server environment for port.
func (b Bin) ServeEnvFor(port int) []string {
	out := make([]string, len(b.ServeEnv))
	for i, a := range b.ServeEnv {
		out[i] = strings.ReplaceAll(a, "{port}", strconv.Itoa(port))
	}
	return out
}

//go:embed manifests/*.toml
var embedded embed.FS

var (
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9.-]*$`)
	binRE  = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)
	pkgRE  = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9@/._+-]*$`)
	argRE  = regexp.MustCompile(`^[A-Za-z0-9{][A-Za-z0-9._+{}=:/-]*$`)
	envRE  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*=[A-Za-z0-9._:{}/-]*$`)
)

func parse(path string, b []byte) (Manifest, error) {
	var m Manifest
	dec := toml.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%s: %v", path, err)
	}
	return m, m.validate(path)
}

func (m Manifest) validate(path string) error {
	switch {
	case !nameRE.MatchString(m.Name):
		return fmt.Errorf("%s: name must be lower case letters, digits, dots and dashes", path)
	case m.Display == "" || m.Engine == "":
		return fmt.Errorf("%s: display and engine are needed", path)
	case m.Port < 1 || m.Port > 65535:
		return fmt.Errorf("%s: port must be 1-65535", path)
	case len(m.Bins) == 0:
		return fmt.Errorf("%s: at least one [[bin]] is needed", path)
	}
	for _, b := range m.Bins {
		if !binRE.MatchString(b.Name) {
			return fmt.Errorf("%s: bin %q is no program name", path, b.Name)
		}
		for _, a := range slices.Concat(b.Version, b.Serve, b.ServerOn, b.ServerOff) {
			if !argRE.MatchString(a) && !strings.HasPrefix(a, "--") {
				return fmt.Errorf("%s: bin %s: argument %q isn't allowed", path, b.Name, a)
			}
		}
		if len(b.StartHint) > 120 || strings.ContainsFunc(b.StartHint, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return fmt.Errorf("%s: bin %s: start_hint isn't allowed", path, b.Name)
		}
		for _, e := range b.ServeEnv {
			if !envRE.MatchString(e) {
				return fmt.Errorf("%s: bin %s: serve_env %q must be NAME=value", path, b.Name, e)
			}
		}
	}
	for n, i := range m.Install {
		at := fmt.Sprintf("%s: install %d", path, n+1)
		if !slices.Contains(Methods, i.Method) {
			return fmt.Errorf("%s: method must be one of %s", at, strings.Join(Methods, ", "))
		}
		switch i.Method {
		case "script":
			if !strings.HasPrefix(i.URL, "https://") {
				return fmt.Errorf("%s: a script's url must be https", at)
			}
			if !slices.Contains([]string{"sh", "bash"}, i.Shell) {
				return fmt.Errorf("%s: a script's shell must be sh or bash", at)
			}
			for _, a := range i.Args {
				if !argRE.MatchString(a) {
					return fmt.Errorf("%s: argument %q isn't allowed", at, a)
				}
			}
		case "download":
			if !strings.HasPrefix(i.URL, "https://") {
				return fmt.Errorf("%s: a download's url must be https", at)
			}
			if !nameRE.MatchString(i.File) {
				return fmt.Errorf("%s: a download needs a file name", at)
			}
		case "manual":
			if len(i.Steps) == 0 {
				return fmt.Errorf("%s: a manual way needs its steps", at)
			}
			for _, s := range i.Steps {
				if s == "" || len(s) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
					return fmt.Errorf("%s: step %q isn't allowed", at, s)
				}
			}
		default:
			if !pkgRE.MatchString(i.Package) {
				return fmt.Errorf("%s: %s needs a package name", at, i.Method)
			}
		}
	}
	return nil
}

// All are the engines AFK knows, in the order they are shown.
func All() []Manifest {
	var out []Manifest
	for _, n := range []string{"ollama", "llamacpp", "lmstudio", "strata", "koboldcpp", "lemonade", "mlx"} {
		b, err := embedded.ReadFile("manifests/" + n + ".toml")
		if err != nil {
			panic(err)
		}
		m, err := parse("manifests/"+n+".toml", b)
		if err != nil {
			panic(err)
		}
		out = append(out, m)
	}
	return out
}

// Lookup finds an engine by its name, display name or router id
// ("llama.cpp", "llamacpp", "llama-cpp").
func Lookup(name string) (Manifest, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, m := range All() {
		if n == m.Name || n == strings.ToLower(m.Display) || n == m.Engine || n == strings.ReplaceAll(m.Name, ".", "-") {
			return m, true
		}
	}
	return Manifest{}, false
}

// Names are the engines' names.
func Names() []string {
	var out []string
	for _, m := range All() {
		out = append(out, m.Name)
	}
	return out
}
