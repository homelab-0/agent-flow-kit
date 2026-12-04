package harness

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Schema is the version of the JSON that Report marshals to.
const Schema = "afk-harnesses/3"

// Info is what discovery found for one CLI.
type Info struct {
	Name          string    `json:"name"`
	Display       string    `json:"display"`
	Vendor        string    `json:"vendor"`
	Installed     bool      `json:"installed"`
	Healthy       bool      `json:"healthy"`
	Problem       string    `json:"problem,omitempty"`
	Binary        string    `json:"binary,omitempty"`
	ResolvedPath  string    `json:"resolved_path,omitempty"`
	Version       string    `json:"version,omitempty"`
	InstallMethod string    `json:"install_method,omitempty"`
	Package       string    `json:"package,omitempty"`
	UpdateCommand []string  `json:"update_command,omitempty"`
	Auth          AuthState `json:"auth"`
	AuthNote      string    `json:"auth_note,omitempty"`
	// AuthChecked is how Auth was found: "status_command" (the CLI's own
	// status command said so), "login_file" (a login is, or isn't, on
	// disk) or "env_variable" (a variable the CLI takes a token from is
	// set); neither says whether it still works.
	AuthChecked string `json:"auth_checked,omitempty"`
	// AuthVia names the other program whose login the CLI is using, as
	// that program's own status command reported it ("gh" for Copilot on
	// the GitHub CLI's login). "" when the CLI answered for itself.
	AuthVia string `json:"auth_via,omitempty"`
	// AuthExpired: a login is saved on disk, but the CLI's own check says
	// it isn't signed in, so the saved login has run out or was revoked.
	// Auth is signed_out.
	AuthExpired bool   `json:"auth_expired,omitempty"`
	Login       string `json:"login,omitempty"`
	// APIKey, when set, says why the CLI's runs are billed per token to
	// an API key and not to its plan ("ANTHROPIC_API_KEY is set"). Auth
	// still says whether the CLI itself is signed in. Filled by
	// MarkAPIKeys, not by Inspect.
	APIKey     string   `json:"api_key,omitempty"`
	Efforts    []string `json:"efforts"`
	EffortFlag string   `json:"effort_flag,omitempty"`
}

// How a sign-in state was found (Info.AuthChecked).
const (
	AuthByStatus = "status_command"
	AuthByFile   = "login_file"
	// AuthByEnv: a variable the CLI takes a token or key from is set.
	AuthByEnv = "env_variable"
)

// envNoteRE matches the note a login check gives when the answer is a
// variable being set ("GH_TOKEN is set, ...").
var envNoteRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]* is set`)

// Report is the result of discovering every known CLI.
type Report struct {
	Schema    string `json:"schema"`
	OS        string `json:"os"`
	CheckedAt string `json:"checked_at"`
	Harnesses []Info `json:"harnesses"`
}

// Installed returns only the CLIs found on this machine.
func (r Report) Installed() []Info {
	var out []Info
	for _, h := range r.Harnesses {
		if h.Installed {
			out = append(out, h)
		}
	}
	return out
}

// Options tune discovery.
type Options struct {
	// VersionTimeout bounds each "<cli> --version" call (default 5s).
	VersionTimeout time.Duration
	// SkipVersion leaves versions out and runs nothing, the sign-in
	// status command included.
	SkipVersion bool
	// StatusTimeout bounds each sign-in status command (default 5s).
	StatusTimeout time.Duration
	// Now is the clock (tests).
	Now func() time.Time
}

// Discover inspects every known CLI. Version checks run in parallel, so the
// whole call takes about as long as the slowest CLI.
func Discover(ctx context.Context, e Env, o Options) Report {
	ads := All()
	out := make([]Info, len(ads))
	var wg sync.WaitGroup
	for i, a := range ads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = Inspect(ctx, e, a, o)
		}()
	}
	wg.Wait()
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	return Report{Schema: Schema, OS: e.OS, CheckedAt: now().UTC().Format(time.RFC3339), Harnesses: out}
}

// Inspect looks at one CLI.
func Inspect(ctx context.Context, e Env, a Adapter, o Options) Info {
	efforts := a.Efforts
	if efforts == nil {
		efforts = []string{}
	}
	in := Info{
		Name: a.Name, Display: a.Display, Vendor: a.Vendor,
		Auth: AuthNotInstalled, Efforts: efforts, EffortFlag: a.EffortFlag,
	}
	bin := Locate(e, a)
	if bin == "" {
		return in
	}
	in.Installed, in.Healthy, in.Binary, in.Login = true, true, bin, a.Login
	in.ResolvedPath = resolve(bin)
	in.InstallMethod, in.Package, in.UpdateCommand = classify(a, bin, in.ResolvedPath)
	// mise knows which of its tools the CLI came from and its version,
	// without running anything that could download or upgrade it.
	mi, fromMise := MiseProvider(e, bin)
	// A CLI that npm put under mise's node is not node, and upgrading
	// node is not how it updates: classify's answer stays.
	if fromMise && mi.Tool != "" && !(runtimes[mi.Tool] && !namesCLI(mi.Tool, filepath.Base(bin))) {
		in.InstallMethod, in.Package = "mise", mi.Tool
		in.UpdateCommand = []string{"mise", "upgrade", mi.Tool}
		if mi.Bin != filepath.ToSlash(bin) && mi.Bin != bin {
			in.ResolvedPath = resolve(mi.Bin)
		}
	}

	if a.auth != nil {
		in.Auth, in.AuthNote = a.auth(e)
		in.AuthChecked = AuthByFile
		if in.Auth == AuthOK && envNoteRE.MatchString(in.AuthNote) {
			in.AuthChecked = AuthByEnv
		}
	} else {
		in.Auth = AuthUnknown
	}
	// The CLI's own word wins over what is on disk: it knows about logins
	// AFK can't see (a keychain) and about a login file that is no longer
	// one.
	// A fallback login (status_via) is only asked about when the CLI has
	// no login of its own that AFK can see: its own one wins.
	if !o.SkipVersion && (a.Manifest.Auth.StatusVia == "" || in.Auth != AuthOK) {
		if ans := StatusCheck(ctx, e, a, o.StatusTimeout); ans.Known {
			savedLogin := in.Auth == AuthOK && in.AuthChecked == AuthByFile
			in.Auth, in.AuthChecked, in.AuthNote, in.AuthVia = ans.State, AuthByStatus, "", ans.Via
			if ans.State == AuthSignedOut {
				in.AuthNote = strings.Join(a.Manifest.Auth.Status, " ") + " says it isn't signed in"
				// Only a CLI that said in words or JSON that it isn't
				// signed in is believed about an expired login: a bare
				// non-zero exit can be any failure.
				if savedLogin && a.Manifest.Auth.ReadsAnswer() {
					// A login is saved, but the CLI won't use it: it
					// has run out or was revoked. Renewing it is the
					// CLI's job.
					in.AuthExpired = true
					in.AuthNote = a.Manifest.Display + "'s saved login has expired or was revoked (" + strings.Join(a.Manifest.Auth.Status, " ") + " says it isn't signed in); sign in again with " + a.Login
				}
			}
		} else if via := a.Manifest.Auth.StatusVia; via != "" && in.Auth != AuthOK && in.AuthNote == "" {
			in.AuthNote = "no " + a.Manifest.Display + " login AFK can see, and " + via + " didn't say it is signed in"
		}
	}

	// A mise shim or command wrapper is never run for its version: with
	// auto_update on, mise may upgrade the tool before running it. mise's
	// own answer is used, or the version stays unknown.
	if isMiseShim(bin) {
		if fromMise {
			in.Version = mi.Version
		}
	} else if !o.SkipVersion {
		t := o.VersionTimeout
		if t <= 0 {
			t = 5 * time.Second
		}
		v, problem := version(ctx, bin, t)
		in.Version = v
		if problem != "" {
			in.Healthy, in.Problem = false, problem
		}
	}
	return in
}

// extraDirs are where installers put CLIs that are often missing from PATH
// in non-login shells.
var extraDirs = []string{
	".local/bin", ".grok/bin", ".opencode/bin", ".bun/bin", ".cargo/bin",
	".npm-global/bin", ".local/share/mise/shims",
}

var systemDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"}

// Locate finds the CLI's executable: on PATH first, then in the usual
// install directories. It returns "" when the CLI is not installed.
func Locate(e Env, a Adapter) string {
	var dirs []string
	if e.BinDir != "" {
		dirs = []string{e.BinDir}
	} else {
		// A relative PATH entry ("." or an empty one) means "wherever I
		// am", which for afk is a project that may ship a file named
		// claude. Those are skipped; AFK_HARNESS_BIN_DIR is the way to
		// point at a directory on purpose.
		for _, d := range filepath.SplitList(e.Path) {
			if filepath.IsAbs(d) {
				dirs = append(dirs, d)
			}
		}
		for _, d := range extraDirs {
			dirs = append(dirs, filepath.Join(e.Home, d))
		}
		dirs = append(dirs, systemDirs...)
	}
	for _, name := range a.Bins {
		for _, d := range dirs {
			if d == "" {
				continue
			}
			for _, cand := range exeNames(e.OS, name) {
				p := filepath.Join(d, cand)
				if isExecutable(e.OS, p) {
					// A mise shim for a tool mise hasn't downloaded is
					// not the CLI: running it would install it.
					if isMiseShim(p) {
						if _, ok := MiseProvider(e, p); !ok {
							continue
						}
					}
					// An absolute path keeps a relative override such as
					// AFK_HARNESS_BIN_DIR=. pointing at this file when the
					// version check runs it, instead of a new PATH lookup.
					if abs, err := filepath.Abs(p); err == nil {
						return abs
					}
					return p
				}
			}
		}
	}
	return ""
}

func exeNames(goos, name string) []string {
	if goos == "windows" {
		return []string{name + ".exe", name + ".cmd", name + ".bat", name}
	}
	return []string{name}
}

func isExecutable(goos, p string) bool {
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	if goos == "windows" {
		return true
	}
	return fi.Mode().Perm()&0o111 != 0
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

var semverRE = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9._-]+)?`)

// version runs "<bin> --version" with a time limit and pulls out the first
// version number. A CLI that fails or hangs is reported, not fatal.
// VersionOf asks the CLI at bin for its version ("" when it doesn't
// answer in time or prints none).
func VersionOf(ctx context.Context, bin string, limit time.Duration) string {
	v, _ := version(ctx, bin, limit)
	return v
}

func version(ctx context.Context, bin string, limit time.Duration) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = QuietEnv()
	out := &capWriter{max: maxVersionOutput}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Stdin = nil
	// Node CLIs can leave children holding the pipe; don't wait on them.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	text := out.String()
	v := semverRE.FindString(text)
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return v, "--version did not answer within " + limit.String()
	case err != nil:
		return v, "--version failed: " + firstLine(text, err.Error())
	}
	return v, ""
}

const maxVersionOutput = 4096

// capWriter keeps the first max bytes written to it and drops the rest,
// while still reporting every write as successful so the child keeps
// draining its output instead of blocking. A CLI that floods --version
// can't grow memory past max. It is safe for stdout and stderr to share.
type capWriter struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		w.buf.Write(p[:room])
	}
	return len(p), nil
}

func (w *capWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func firstLine(text, fallback string) string {
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if len(l) > 90 {
				l = l[:90]
			}
			return l
		}
	}
	return fallback
}

// classify works out how the CLI was installed, from where its executable
// lives, and the command that updates it. The command is a list of words,
// never a shell string.
func classify(a Adapter, bin, resolved string) (method, pkg string, update []string) {
	paths := []string{filepath.ToSlash(bin), filepath.ToSlash(resolved)}
	has := func(sub string) bool {
		for _, p := range paths {
			if strings.Contains(p, sub) {
				return true
			}
		}
		return false
	}
	npmPkg := a.NPMPackage
	if npmPkg == "" {
		npmPkg = a.Bins[0]
	}
	r := filepath.ToSlash(resolved)
	switch {
	// A CLI npm installed under mise's node lives in that node's
	// node_modules: npm updates it, and upgrading node would leave it
	// behind.
	case has("/mise/installs/") && has("/node_modules/") && runtimes[after(r, "/mise/installs/")]:
		p := nodePkg(r, npmPkg)
		return "npm", p, []string{"npm", "install", "-g", p + "@latest"}
	case has("/mise/installs/"):
		tool := after(r, "/mise/installs/")
		if tool == "" {
			tool = after(filepath.ToSlash(bin), "/mise/installs/")
		}
		return "mise", tool, []string{"mise", "upgrade", tool}
	case has("/mise/shims/") || has("/mise/command-wrappers/") || strings.HasSuffix(r, "/mise"):
		// A mise shim does not say which tool backs it, and a bare
		// "mise upgrade" would upgrade every tool, so no command is given.
		return "mise", "", nil
	case strings.Contains(r, "/Cellar/"):
		// A Homebrew keg. A formula for a Node CLI keeps the package in
		// the keg's own libexec/lib/node_modules, so this is checked
		// before the Node package managers: brew put it there, and
		// brew upgrades it.
		p := after(r, "/Cellar/")
		return "homebrew", p, []string{"brew", "upgrade", p}
	case has("/.bun/"):
		p := nodePkg(r, npmPkg)
		return "bun", p, []string{"bun", "add", "-g", p + "@latest"}
	case has("/pnpm/"):
		p := nodePkg(r, npmPkg)
		return "pnpm", p, []string{"pnpm", "add", "-g", p + "@latest"}
	case has("/node_modules/"):
		p := nodePkg(r, npmPkg)
		return "npm", p, []string{"npm", "install", "-g", p + "@latest"}
	// The Homebrew prefix is checked after the Node package managers:
	// npm, bun and pnpm can install under /opt/homebrew too (in the
	// prefix's lib/node_modules, never in a keg), and the package layout
	// says who manages the CLI better than the prefix does.
	case has("/Cellar/") || has("/Caskroom/") || has("/opt/homebrew/") || has("/home/linuxbrew/.linuxbrew/"):
		p := after(r, "/Cellar/")
		if p == "" {
			p = after(r, "/Caskroom/")
		}
		if p == "" {
			p = a.Bins[0]
		}
		return "homebrew", p, []string{"brew", "upgrade", p}
	case has("/uv/tools/"):
		p := after(r, "/uv/tools/")
		return "uv", p, []string{"uv", "tool", "upgrade", p}
	case has("/pipx/venvs/"):
		p := after(r, "/pipx/venvs/")
		return "pipx", p, []string{"pipx", "upgrade", p}
	case has("/.cargo/bin/"):
		return "cargo", a.Bins[0], []string{"cargo", "install", a.Bins[0]}
	case strings.Contains(strings.ToLower(paths[0]), "/microsoft/winget/") || strings.Contains(strings.ToLower(paths[1]), "/microsoft/winget/"):
		// WinGet's links and packages folders. The package id is the one
		// the manifest's winget way names; without one, no command.
		for _, w := range a.Manifest.Install {
			if w.Method == "winget" && w.Package != "" {
				return "winget", w.Package, []string{"winget", "upgrade", "--id", w.Package, "--exact"}
			}
		}
		return "winget", "", nil
	}
	if a.SelfUpdate != "" {
		return "self-managed", "", []string{bin, a.SelfUpdate}
	}
	return "self-managed", "", nil
}

// after returns the path segment right after marker, or "".
func after(p, marker string) string {
	i := strings.Index(p, marker)
	if i < 0 {
		return ""
	}
	rest := p[i+len(marker):]
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// nodePkg reads the package name out of a .../node_modules/<pkg>/... path.
// A .bin link names no package, so the adapter's own name is used.
func nodePkg(p, fallback string) string {
	i := strings.Index(p, "/node_modules/")
	if i < 0 {
		return fallback
	}
	parts := strings.Split(p[i+len("/node_modules/"):], "/")
	switch {
	case len(parts) == 0 || parts[0] == "" || parts[0] == ".bin":
		return fallback
	case strings.HasPrefix(parts[0], "@") && len(parts) > 1:
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// MarkAPIKeys fills APIKey for each installed CLI in only whose runs a
// key pays for, by the same rules routing uses: a variable from the
// manifest's auth.api_key_env is set (only whether it is set is looked
// at), or Codex says it is signed in with an API key. codexMode answers
// that (`codex login status`, or a kept answer); it is asked only when
// Codex looks signed in, and nil asks nothing.
func MarkAPIKeys(ctx context.Context, e Env, r *Report, only []string, codexMode func(context.Context) string) {
	for i := range r.Harnesses {
		h := &r.Harnesses[i]
		h.APIKey = ""
		if !h.Installed || !slices.Contains(only, h.Name) {
			continue
		}
		if h.Name == "codex" && codexMode != nil && h.Auth == AuthOK && codexMode(ctx) == "apikey" {
			h.APIKey = "signed in with an API key"
			continue
		}
		saved := h.Name == "grok" && GrokLoginSaved(e)
		h.APIKey = APIKeyReason(h.Name, e.getenv, saved)
	}
}
