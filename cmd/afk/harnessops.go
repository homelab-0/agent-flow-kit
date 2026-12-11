package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/harness"
	"github.com/homelab-0/agent-flow-kit/internal/launch"
	"github.com/homelab-0/agent-flow-kit/internal/selfupdate"
)

const harnessOpsHelp = `
  afk harness scan [--json]                 ask every installed CLI again for
                                            its plan, models and usage now
  afk harness doctor [name] [--json]        check each installed CLI: version,
                                            sign-in (its own status command,
                                            exit code only) and its mode flags
  afk harness login <name> [--device]       run the CLI's own sign-in in this
                                            terminal, then check it worked
  afk harness login <name> --remote         sign it in through afk host: the
                                            host runs the sign-in and AFK
                                            shows the vendor's link and code
                                            to open on any computer
  afk harness add <name> [--method M] [--version V] [-y] [--dry-run] [--json]
                                            install it the way its vendor says
                                            to: the first of the vendor's ways
                                            this machine can run (its install
                                            script, npm, brew or winget).
                                            --method picks one; --version pins
                                            an npm install
  afk harness update <name> [-y] [--dry-run] [--json]
                                            update it the way it was installed
  afk harness update --all [-y] [--dry-run] [--json]
                                            update every installed CLI that has
                                            something newer; asks once
  afk harness remove <name> [-y] [--dry-run] [--json]
                                            remove a CLI that AFK installed

add, update and remove show the command first and ask once; -y skips the
question. A vendor's install script is downloaded and kept for you to read
before it is run, and -y runs one only with --method script. AFK never
sees a password or token: a CLI's sign-in is its own.
`

// hops is how the harness commands reach the machine. Tests replace it.
type hops struct {
	env harness.Env
	// run runs a command with its output captured.
	run func(ctx context.Context, argv []string) (out []byte, exit int, err error)
	// tty runs a command in this terminal, for a sign-in.
	tty func(argv []string) (exit int, err error)
	// confirm asks a yes/no question; isTTY says whether anyone can answer.
	confirm func(q string) bool
	isTTY   bool
	lock    string
	now     func() time.Time
	// releases is where afk's own releases are read from, and look finds
	// a program on PATH.
	releases selfupdate.Source
	look     func(name string) (string, error)
	// fetch downloads an install script, and scripts is the folder it
	// is kept in.
	fetch   func(ctx context.Context, url string) (body []byte, final string, err error)
	scripts string
	// head asks for a URL's status without its body (nil: don't ask).
	head func(ctx context.Context, url string) (status int, err error)
	// host is afk host on this machine, for a sign-in run through it
	// (nil when none answers); line reads one line someone types.
	host func(ctx context.Context) hostCaller
	line func() (string, error)
}

// errNoLockChange ends an EditLock that has nothing to write.
var errNoLockChange = errors.New("afk.lock unchanged")

func hostOps() hops {
	home, _ := os.UserHomeDir()
	tty := term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
	in := bufio.NewReader(os.Stdin)
	return hops{
		env: harness.HostEnv(),
		run: func(ctx context.Context, argv []string) ([]byte, int, error) {
			// A caller that set its own deadline (a large download) keeps it.
			if _, ok := ctx.Deadline(); !ok {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
				defer cancel()
			}
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			// npm, and afk update's own mise commands, run from a folder
			// of AFK's own, so no project's .npmrc or mise.toml (its pins,
			// env or trust prompt) applies. mise upgrade for a CLI runs
			// where you are, so it upgrades the one you use there.
			if argv[0] == "npm" || globalMise(argv) {
				cmd.Dir = npmDir(home)
			}
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			// A command that exits but leaves a child holding its output
			// (Node CLIs do) is not waited on for long.
			cmd.WaitDelay = 2 * time.Second
			err := cmd.Run()
			if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Exited() {
				return out.Bytes(), cmd.ProcessState.ExitCode(), nil
			}
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return out.Bytes(), ee.ExitCode(), nil
			}
			if err != nil {
				return out.Bytes(), 127, err
			}
			return out.Bytes(), 0, nil
		},
		tty: func(argv []string) (int, error) {
			bin, err := exec.LookPath(argv[0])
			if err != nil {
				return 127, err
			}
			res, err := launch.Run(launch.Spec{Argv: append([]string{bin}, argv[1:]...), Env: os.Environ(), TTY: os.Stdin})
			return res.ExitCode, err
		},
		confirm: func(q string) bool {
			fmt.Fprint(os.Stdout, q+" [y/N] ")
			ans, _ := in.ReadString('\n')
			ans = strings.ToLower(strings.TrimSpace(ans))
			return ans == "y" || ans == "yes"
		},
		host: func(ctx context.Context) hostCaller {
			if c := hostClient(ctx); c != nil {
				return c
			}
			return nil
		},
		line: func() (string, error) {
			s, err := in.ReadString('\n')
			if err != nil && s == "" {
				return "", err
			}
			return strings.TrimSpace(s), nil
		},
		isTTY:   tty,
		lock:    config.PathsFor(home, os.Getenv).Lock,
		now:     time.Now,
		look:    exec.LookPath,
		fetch:   fetchScript,
		scripts: filepath.Join(stateDir(home), "install-scripts"),
		head:    headStatus,
	}
}

type hflags struct {
	json, yes, dryRun, device bool
	remote                    bool
	all                       bool
	version, method           string
	args                      []string
}

func parseHFlags(argv []string) (hflags, error) {
	var f hflags
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "--json":
			f.json = true
		case a == "--all" || a == "-a":
			f.all = true
		case a == "-y" || a == "--yes":
			f.yes = true
		case a == "--dry-run":
			f.dryRun = true
		case a == "--device":
			f.device = true
		case a == "--remote":
			f.remote = true
		case a == "--version":
			if i+1 >= len(argv) {
				return f, errors.New("--version needs a version")
			}
			f.version = argv[i+1]
			i++
		case strings.HasPrefix(a, "--version="):
			f.version = strings.TrimPrefix(a, "--version=")
		case a == "--method":
			if i+1 >= len(argv) {
				return f, errors.New("--method needs one of " + strings.Join(harness.InstallMethods, ", "))
			}
			f.method = argv[i+1]
			i++
		case strings.HasPrefix(a, "--method="):
			f.method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-"):
			return f, fmt.Errorf("unknown option %s", a)
		default:
			f.args = append(f.args, a)
		}
	}
	return f, nil
}

// harnessOp runs a harness subcommand other than list.
func harnessOp(o hops, verb string, argv []string, stdout, stderr io.Writer) int {
	f, err := parseHFlags(argv)
	if err != nil {
		fmt.Fprintln(stderr, "afk harness:", err)
		return 2
	}
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "afk harness "+verb+": "+format+"\n", a...)
		return code
	}
	needOne := func() (harness.Adapter, bool) {
		if len(f.args) != 1 {
			return harness.Adapter{}, false
		}
		a, ok := harness.Lookup(f.args[0])
		return a, ok
	}
	ctx := context.Background()
	switch verb {
	case "doctor":
		return doctor(o, f, stdout, stderr)
	case "login":
		a, ok := needOne()
		if !ok {
			return fail(2, "needs the name of a CLI AFK knows (afk harness --all)")
		}
		if f.remote {
			if f.device {
				return fail(2, "--remote and --device go separately: --remote already signs in with no browser here")
			}
			return loginRemote(ctx, o, a, stdout, stderr)
		}
		return login(o, a, f, stdout, stderr)
	case "add", "update", "remove":
		if verb == "update" && (f.all || len(f.args) == 1 && f.args[0] == "all") {
			return updateAll(ctx, o, f, stdout, stderr)
		}
		a, ok := needOne()
		if !ok {
			return fail(2, "needs the name of a CLI AFK knows (afk harness --all)")
		}
		in := harness.Inspect(ctx, o.env, a, harness.Options{})
		var p *plan
		switch verb {
		case "add":
			p, err = planAdd(ctx, o, a, in, f)
		case "update":
			if f.method != "" && f.method != "script" {
				return fail(2, "--method picks how add installs; update takes only --method script, which with -y agrees to running a vendor's script again")
			}
			p, err = planUpdate(ctx, o, a, in, f, false)
		default:
			p, err = planRemove(o, a, in)
		}
		if err != nil {
			var ue usageError
			if errors.As(err, &ue) {
				return fail(2, "%v", err)
			}
			return fail(1, "%v", err)
		}
		return carryOut(ctx, o, p, f, stdout, stderr)
	}
	return fail(2, "unknown command (see afk harness --help)")
}

// usageError is a command used the wrong way (exit code 2), not a
// failure to carry it out.
type usageError struct{ error }

func (e usageError) Unwrap() error { return e.error }

// plan is a change to the machine, shown before it is made.
type plan struct {
	Verb      string   `json:"verb"`
	Harness   string   `json:"harness"`
	Command   []string `json:"command"`
	Version   string   `json:"version,omitempty"`
	Source    string   `json:"source,omitempty"`
	Integrity string   `json:"integrity,omitempty"`
	// Method is how an add installs (script, npm, brew, winget), Script
	// the vendor's script when that is the way, and Others the other
	// methods this machine could use (--method).
	Method string      `json:"method,omitempty"`
	Script *scriptInfo `json:"script,omitempty"`
	Others []string    `json:"other_methods,omitempty"`
	// Scripts are the package's install scripts, which run on install.
	Scripts []string `json:"install_scripts,omitempty"`
	Notes   []string `json:"notes,omitempty"`
	// Missing says so when an install finished and AFK can't find the
	// CLI afterwards.
	Missing string `json:"missing,omitempty"`
	// record is what afk.lock gets afterwards, and drop takes the entry
	// out. attached runs the command in this terminal, so that an
	// installer can ask for what it needs.
	// forget takes out a record an install that isn't recorded
	// replaces, and refresh brings a kept record's version up to the
	// CLI's own after an update that afk.lock has no hash for.
	record   *lockRecord
	drop     bool
	forget   bool
	refresh  string
	attached bool
}

// npmDir is where npm runs: an empty directory of AFK's own under your
// home, never the project you happen to be in. npm reads a .npmrc from the
// directory it runs in, and a repository's .npmrc can name another
// registry; your own ~/.npmrc still applies.
func npmDir(home string) string {
	d := filepath.Join(stateDir(home), "npm")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return home
	}
	return d
}

// stateDir is AFK's state folder for what it installs: AFK_STATE_DIR, or
// one under your home. It is not made here.
func stateDir(home string) string {
	return statedir.Dir(home, os.Getenv)
}

// npmInfo is what npm says about one version of a package.
type npmInfo struct {
	Version   string
	Integrity string
	Scripts   []string
	// Published is when this version was published; Times is every
	// version's publish time. Both are empty when npm gave none.
	Published time.Time
	Times     map[string]time.Time
}

// npmVersion pins a package version and reads what npm says about it.
func npmVersion(ctx context.Context, o hops, pkg, want string) (npmInfo, error) {
	if want == "" {
		want = "latest"
	}
	out, code, err := o.run(ctx, []string{"npm", "view", pkg + "@" + want, "version", "dist.integrity", "scripts", "time", "--json"})
	if err != nil || code != 0 {
		return npmInfo{}, fmt.Errorf("npm couldn't resolve %s@%s: %s", pkg, want, strings.TrimSpace(firstLines(out, 3)))
	}
	var v struct {
		Version   string            `json:"version"`
		Integrity string            `json:"dist.integrity"`
		Scripts   map[string]string `json:"scripts"`
		Time      map[string]string `json:"time"`
	}
	// npm's notices (a new npm is out, a warning) share the output with
	// the answer: read the one JSON object and leave the rest.
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&v); err != nil || v.Version == "" {
		return npmInfo{}, fmt.Errorf("npm's answer for %s@%s wasn't one version (give an exact one with --version)", pkg, want)
	}
	in := npmInfo{Version: v.Version, Integrity: v.Integrity, Times: map[string]time.Time{}}
	for _, k := range []string{"preinstall", "install", "postinstall"} {
		if s, ok := v.Scripts[k]; ok {
			in.Scripts = append(in.Scripts, k+": "+s)
		}
	}
	for ver, at := range v.Time {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			in.Times[ver] = t
		}
	}
	in.Published = in.Times[v.Version]
	return in, nil
}

// defaultCooldown is how long a release waits before AFK installs it as
// "latest". A bad or hijacked release is usually pulled within days, so a
// short wait keeps most of them off your machine.
const defaultCooldown = 3

// cooldown is the wait in days: AFK_RELEASE_COOLDOWN_DAYS, 0 for none.
func cooldown(o hops) time.Duration {
	days := defaultCooldown
	if o.env.Getenv != nil {
		if v := strings.TrimSpace(o.env.Getenv("AFK_RELEASE_COOLDOWN_DAYS")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				days = n
			}
		}
	}
	return time.Duration(days) * 24 * time.Hour
}

var plainVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
var anyVersion = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// versionOf reads x.y.z, with ok false for anything else (a prerelease, a
// nightly, a tag).
func versionOf(re *regexp.Regexp, s string) (v [3]int, ok bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func versionLess(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// settled is the newest plain release below latest that was published
// before the cutoff, or "" when there is none.
func settled(in npmInfo, cutoff time.Time) string {
	top, ok := versionOf(plainVersion, in.Version)
	if !ok {
		return ""
	}
	best, bestV := "", [3]int{}
	for ver, at := range in.Times {
		v, ok := versionOf(plainVersion, ver)
		if !ok || at.After(cutoff) || !versionLess(v, top) {
			continue
		}
		if best == "" || versionLess(bestV, v) {
			best, bestV = ver, v
		}
	}
	return best
}

func age(d time.Duration) string {
	switch {
	case d < time.Hour:
		return "less than an hour ago"
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func firstLines(b []byte, n int) string {
	lines := strings.SplitN(string(b), "\n", n+1)
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " ")
}

// planAdd plans installing a CLI the way its vendor says to: the first
// of the vendor's ways that this machine can run, or the one asked for.
func planAdd(ctx context.Context, o hops, a harness.Adapter, in harness.Info, f hflags) (*plan, error) {
	if in.Installed {
		return nil, fmt.Errorf("%s is already installed (%s); use afk harness update %s", a.Name, in.ResolvedPath, a.Name)
	}
	if f.method != "" && !slices.Contains(harness.InstallMethods, f.method) {
		return nil, usageError{fmt.Errorf("--method takes one of %s", strings.Join(harness.InstallMethods, ", "))}
	}
	w, others, err := chooseInstall(o, a, f.method)
	if err != nil {
		return nil, err
	}
	if f.version != "" && w.Method != "npm" {
		hint := ""
		if slices.Contains(others, "npm") {
			hint = "; add --method npm"
		}
		return nil, usageError{fmt.Errorf("--version pins an npm install, and %s would be installed with %s%s", a.Name, wayText(w), hint)}
	}
	// A script that was not asked for by name is never run unasked: -y
	// agrees to a command, not to a program nobody has looked at.
	if w.Method == "script" && f.yes && !f.dryRun && f.method != "script" {
		hint := ""
		if len(others) > 0 {
			hint = ", or --method " + strings.Join(others, " or --method ") + " for another way"
		}
		return nil, usageError{fmt.Errorf("%s's vendor installs it with a script (%s), and -y doesn't run a downloaded script unless you name it: add --method script%s", a.Name, w.URL, hint)}
	}
	var p *plan
	switch w.Method {
	case "npm":
		p, err = npmPlan(ctx, o, "add", a, w.Package, f.version, "")
	case "script":
		p, err = scriptPlan(ctx, o, a, w)
	default:
		// forget: an older record of this CLI (an npm install since
		// removed by hand) would have update and remove act on npm.
		p = &plan{Verb: "add", Harness: a.Name, Command: wayCommand(w), attached: true, forget: true,
			Notes: []string{w.Method + " gives AFK no hash of what it installs, so afk.lock doesn't list it; " + w.Method + " removes and updates it"}}
	}
	if err != nil {
		return nil, err
	}
	p.Method, p.Others = w.Method, others
	if w.Note != "" {
		p.Notes = append(p.Notes, w.Note)
	}
	if len(others) > 0 {
		p.Notes = append(p.Notes, "other ways here: --method "+strings.Join(others, ", --method "))
	}
	return p, nil
}

// npmPlan plans an npm install of a's package. want is a version, or ""
// or "latest" for the newest release that has been out for the cooldown;
// have is the version installed now, which an update never goes below.
func npmPlan(ctx context.Context, o hops, verb string, a harness.Adapter, pkg, want, have string) (*plan, error) {
	if pkg == "" {
		pkg = a.NPMPackage
	}
	in, err := npmVersion(ctx, o, pkg, want)
	if err != nil {
		return nil, err
	}
	var notes []string
	latest := want == "" || want == "latest"
	wait := cooldown(o)
	if !in.Published.IsZero() && wait > 0 && o.now().Sub(in.Published) < wait {
		days := int(wait.Hours() / 24)
		young := fmt.Sprintf("%s was published %s", in.Version, age(o.now().Sub(in.Published)))
		older := ""
		if latest {
			older = settled(in, o.now().Add(-wait))
		}
		switch {
		case !latest:
			notes = append(notes, young+"; you asked for it by version, so the "+strconv.Itoa(days)+"-day wait for new releases doesn't apply")
		case older == "":
			notes = append(notes, young+" and there is no older release to install instead")
		default:
			skip := fmt.Sprintf("latest is %s, published %s; AFK waits %d days before installing a new release (--version %s installs it now, AFK_RELEASE_COOLDOWN_DAYS=0 turns the wait off)", in.Version, age(o.now().Sub(in.Published)), days, in.Version)
			if hv, ok := versionOf(anyVersion, have); ok {
				if ov, _ := versionOf(plainVersion, older); !versionLess(hv, ov) {
					return nil, fmt.Errorf("%s is on %s and nothing newer is ready: %s", a.Name, have, skip)
				}
			}
			if in, err = npmVersion(ctx, o, pkg, older); err != nil {
				return nil, err
			}
			notes = append(notes, skip)
			latest = false
		}
	}
	ver, integ := in.Version, in.Integrity
	// Whatever was chosen, an update never installs something older than
	// what is here (a CLI that updated itself can be ahead of npm's
	// latest, or of every release that has waited long enough).
	if hv, ok := versionOf(anyVersion, have); ok {
		if nv, ok := versionOf(anyVersion, ver); ok && versionLess(nv, hv) {
			return nil, fmt.Errorf("%s is on %s, which is newer than the %s npm offers; nothing to update", a.Name, have, ver)
		}
	}
	src := "npm:" + pkg + "@" + ver
	// A published version's contents never change. If the registry now
	// gives another hash for the version afk.lock recorded, something
	// replaced it.
	if lock, err := config.ReadLock(o.lock); err == nil {
		if e := lockEntry(lock, a.Name); e != nil && e.Source == src && e.Integrity != "" && integ != "" && e.Integrity != integ {
			return nil, fmt.Errorf("the registry's %s@%s is not the one AFK installed: afk.lock recorded %s and npm now says %s. A published version shouldn't change, so nothing was installed; check your npm registry setting (npm config get registry) and the package's page", pkg, ver, e.Integrity, integ)
		}
	}
	p := &plan{Verb: verb, Harness: a.Name, Command: []string{"npm", "install", "-g", pkg + "@" + ver},
		Version: ver, Source: src, Integrity: integ, Scripts: in.Scripts, Notes: notes}
	if latest {
		p.Notes = append(p.Notes, "latest is "+ver+"; that exact version is installed and recorded")
	}
	if integ == "" {
		p.Notes = append(p.Notes, "npm gave no integrity hash, so it can't be recorded in afk.lock")
		// An add takes out an older record (a script install), which
		// would have update and remove act on the wrong way. An update
		// keeps AFK's own npm record, so it still owns the install.
		p.forget = verb == "add"
	} else {
		p.record = &lockRecord{Version: ver, Source: src, Integrity: integ}
	}
	return p, nil
}

func planUpdate(ctx context.Context, o hops, a harness.Adapter, in harness.Info, f hflags, all bool) (*plan, error) {
	if !in.Installed {
		return nil, fmt.Errorf("%s isn't installed; use afk harness add %s", a.Name, a.Name)
	}
	lock, err := config.ReadLock(o.lock)
	if err != nil {
		return nil, err
	}
	// What AFK installed from npm is updated from npm, as the package
	// it was installed as. Anything else is updated the way it is
	// installed now.
	e := lockEntry(lock, a.Name)
	if e != nil && npmPackageOf(e.Source) != "" {
		return npmPlan(ctx, o, "update", a, npmPackageOf(e.Source), "latest", in.Version)
	}
	if in.InstallMethod == "npm" && a.NPMPackage != "" {
		// The package is the one that is installed: a CLI whose vendor
		// renamed its package is not moved to the new name by an update.
		pkg := ""
		if npmNameRE.MatchString(in.Package) {
			pkg = in.Package
		}
		return npmPlan(ctx, o, "update", a, pkg, "latest", in.Version)
	}
	if len(in.UpdateCommand) > 0 {
		note := "installed with " + in.InstallMethod + ", so it is updated the same way"
		if in.InstallMethod == "self-managed" {
			note = "it updates itself"
		}
		p := &plan{Verb: "update", Harness: a.Name, Command: in.UpdateCommand, Notes: []string{note}}
		return p, nil
	}
	// AFK installed it with the vendor's script and the CLI has no
	// updater of its own: the vendor's way to update is the script
	// again, under the same rules as the first time.
	if e != nil {
		if kind, url := lockSource(e.Source); kind == "script" {
			return rerunScript(ctx, o, a, url, f, all)
		}
	}
	return nil, fmt.Errorf("AFK doesn't know how %s was installed here (%s); update it that way", a.Name, in.ResolvedPath)
}

// npmNameRE is an npm package name as it is read from a path.
var npmNameRE = regexp.MustCompile(`^(@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._-]*$`)

// rerunScript plans running the vendor's install script again for a CLI
// AFK installed with it.
func rerunScript(ctx context.Context, o hops, a harness.Adapter, url string, f hflags, all bool) (*plan, error) {
	var w harness.Install
	found := false
	for _, x := range a.Manifest.Installs() {
		// The script AFK ran before, when the vendor still names it;
		// else the script the vendor names now.
		if x.Method != "script" || wayBlocked(o, x) != "" || (found && x.URL != url) {
			continue
		}
		w, found = x, true
		if x.URL == url {
			break
		}
	}
	switch {
	case !found:
		return nil, fmt.Errorf("AFK installed %s with its vendor's script (%s), which it can't run here now; update it the way its vendor describes", a.Name, url)
	case all:
		return nil, fmt.Errorf("it is updated by its vendor's install script, which update --all doesn't run; run afk harness update %s", a.Name)
	case f.yes && !f.dryRun && f.method != "script":
		return nil, usageError{fmt.Errorf("%s has no update command of its own, so updating it runs its vendor's install script again (%s), and -y doesn't run a downloaded script unless you name it: add --method script", a.Name, w.URL)}
	}
	p, err := scriptPlan(ctx, o, a, w)
	if err != nil {
		return nil, err
	}
	p.Verb, p.Method = "update", "script"
	p.Notes = append([]string{a.Name + " has no update command of its own; its vendor's install script installs the current release over it"}, p.Notes...)
	return p, nil
}

func planRemove(o hops, a harness.Adapter, in harness.Info) (*plan, error) {
	lock, err := config.ReadLock(o.lock)
	if err != nil {
		return nil, err
	}
	e := lockEntry(lock, a.Name)
	if e == nil {
		if !in.Installed {
			return nil, fmt.Errorf("%s isn't installed, and afk.lock has no record of it", a.Name)
		}
		return nil, fmt.Errorf("afk.lock has no record of %s, so AFK won't remove it; %s", a.Name, removeHint(in))
	}
	if pkg := npmPackageOf(e.Source); pkg != "" {
		return &plan{Verb: "remove", Harness: a.Name, Command: []string{"npm", "uninstall", "-g", pkg},
			Version: e.Version, Source: e.Source, drop: true}, nil
	}
	// Installed with the vendor's script. No vendor gives a command that
	// undoes its script, so AFK runs none. Once the CLI is gone, the
	// record of installing it goes too.
	_, url := lockSource(e.Source)
	if in.Installed {
		return nil, fmt.Errorf("AFK installed %s with its vendor's script (%s), and the vendor gives no command that removes it; %s. Run this again afterwards and AFK drops its record", a.Name, url, removeHint(in))
	}
	return &plan{Verb: "remove", Harness: a.Name, Version: e.Version, Source: e.Source, drop: true,
		Notes: []string{"AFK doesn't see " + a.Name + " on this machine; this drops AFK's record of installing it"}}, nil
}

// removeHint says how to remove a CLI that AFK did not install.
func removeHint(in harness.Info) string {
	cmd := map[string]string{
		"npm": "npm uninstall -g ", "bun": "bun remove -g ", "pnpm": "pnpm remove -g ",
		"mise": "mise uninstall ", "homebrew": "brew uninstall ", "uv": "uv tool uninstall ",
		"pipx": "pipx uninstall ", "cargo": "cargo uninstall ", "winget": "winget uninstall --exact --id ",
	}[in.InstallMethod]
	where := in.ResolvedPath
	if where == "" {
		where = in.Binary
	}
	switch {
	case cmd != "" && in.Package != "":
		return "it is installed with " + in.InstallMethod + ", so remove it with: " + cmd + in.Package
	case in.InstallMethod != "" && in.InstallMethod != "self-managed":
		return "it is installed with " + in.InstallMethod + " (" + where + "); remove it with " + in.InstallMethod
	}
	return "it manages its own install (" + where + "); remove it with the vendor's uninstall steps or by deleting that file"
}

func lockEntry(l *config.Lock, name string) *config.Install {
	for i, x := range l.Installs {
		if x.Kind == "harness" && x.Name == name {
			return &l.Installs[i]
		}
	}
	return nil
}

// carryOut shows the plan, asks once, runs it and records it.
func carryOut(ctx context.Context, o hops, p *plan, f hflags, stdout, stderr io.Writer) int {
	show := func(w io.Writer) {
		if len(p.Command) == 0 {
			fmt.Fprintf(w, "afk harness %s %s runs nothing:\n", p.Verb, p.Harness)
		} else {
			fmt.Fprintf(w, "afk harness %s %s will run:\n  %s\n", p.Verb, p.Harness, strings.Join(p.Command, " "))
		}
		for _, s := range p.Scripts {
			fmt.Fprintf(w, "  the package runs this on install: %s\n", s)
		}
		for _, n := range p.Notes {
			fmt.Fprintf(w, "  (%s)\n", n)
		}
	}
	if f.dryRun {
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"plan": p, "dry_run": true})
		}
		show(stdout)
		fmt.Fprintln(stdout, "(dry run: nothing was run)")
		return 0
	}
	// With --json, stdout holds only the JSON, so the plan shown before
	// asking goes to stderr: nobody is asked to agree to a command they
	// haven't seen.
	msgs := stdout
	if f.json {
		msgs = stderr
	}
	if !f.json || !f.yes {
		show(msgs)
	}
	if !f.yes {
		if !o.isTTY {
			hint := "-y"
			if p.Method == "script" {
				hint = "-y --method script"
			}
			fmt.Fprintln(stderr, "afk harness: nobody to ask here; run it again with "+hint+" to go ahead")
			return 2
		}
		if !o.confirm("Go ahead?") {
			fmt.Fprintln(msgs, "Nothing was changed.")
			return 1
		}
	}
	// What runs is the script that was shown. A file that changed while
	// the question was open is not that script.
	if p.Script != nil {
		if err := sameScript(p.Script); err != nil {
			fmt.Fprintf(stderr, "afk harness %s: %v; nothing was run\n", p.Verb, err)
			return 1
		}
	}
	switch {
	case len(p.Command) == 0:
	case p.attached && o.isTTY && !f.json:
		// An installer may ask for something (a password for a cask, a
		// licence), so it gets the terminal.
		code, err := o.tty(p.Command)
		if err != nil || code != 0 {
			fmt.Fprintf(stderr, "afk harness %s: %s failed (exit %d)\n", p.Verb, strings.Join(p.Command, " "), code)
			return 1
		}
	default:
		out, code, err := o.run(ctx, p.Command)
		if err != nil || code != 0 {
			fmt.Fprintf(stderr, "afk harness %s: %s failed (exit %d): %s\n", p.Verb, strings.Join(p.Command, " "), code, strings.TrimSpace(firstLines(out, 6)))
			return 1
		}
	}
	// What a script, a package manager or the CLI's own updater left is
	// read from the CLI itself, and said when AFK can't find it. npm's
	// version is known before it runs.
	if a, ok := harness.Lookup(p.Harness); ok && p.Verb != "remove" && len(p.Command) > 0 && npmPackageOf(p.Source) == "" {
		in := harness.Inspect(ctx, o.env, a, harness.Options{})
		switch {
		case !in.Installed && p.Verb == "add":
			p.Missing = "The install finished, but AFK doesn't see " + a.Bins[0] + " yet. An installer often adds a folder to PATH: open a new terminal and run afk harness scan."
		case !in.Installed:
		case p.record != nil && p.record.Version == "":
			p.record.Version = in.Version
			p.Version = in.Version
		case p.record == nil:
			p.refresh = in.Version
		}
	}
	if !p.drop && !p.forget && p.record == nil && p.refresh != "" {
		// A refresh that finds nothing to change needn't take the lock
		// (afk.lock's folder may not be writable).
		if lock, err := config.ReadLock(o.lock); err == nil {
			if e := lockEntry(lock, p.Harness); e == nil || npmPackageOf(e.Source) != "" || e.Version == p.refresh {
				p.refresh = ""
			}
		}
	}
	if p.record != nil || p.drop || p.forget || p.refresh != "" {
		// Under afk.lock's lock: afk pack writes the same file.
		err := config.EditLock(o.lock, func(lock *config.Lock) error {
			changed := true
			switch e := lockEntry(lock, p.Harness); {
			case p.drop || p.forget:
				changed = lock.Remove("harness", p.Harness)
			case p.record != nil:
				lock.Put(config.Install{Name: p.Harness, Kind: "harness", Version: p.record.Version, Source: p.record.Source,
					Integrity: p.record.Integrity, Harnesses: []string{p.Harness}, InstalledAt: o.now().UTC()})
			case e != nil && npmPackageOf(e.Source) == "" && e.Version != p.refresh:
				// A script's record follows the CLI: the vendor's own
				// updater moved it on.
				e.Version = p.refresh
			default:
				changed = false
			}
			if !changed && !p.drop {
				return errNoLockChange
			}
			return nil
		})
		if errors.Is(err, errNoLockChange) {
			err = nil
		}
		if err != nil {
			fmt.Fprintf(stderr, "afk harness %s: done, but afk.lock wasn't updated: %v\n", p.Verb, err)
			return 1
		}
	}
	if f.json {
		return printHJSON(stdout, stderr, map[string]any{"plan": p, "dry_run": false, "done": true})
	}
	if p.Missing != "" {
		fmt.Fprintln(stdout, p.Missing)
		return 0
	}
	fmt.Fprintf(stdout, "Done.")
	if a, ok := harness.Lookup(p.Harness); ok && p.Verb == "add" && a.Login != "" {
		fmt.Fprintf(stdout, " Sign in with: afk harness login %s", p.Harness)
	}
	fmt.Fprintln(stdout)
	return 0
}

func printHJSON(stdout, stderr io.Writer, v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(stderr, "afk harness:", err)
		return 1
	}
	fmt.Fprintln(stdout, string(b))
	return 0
}

// statusOf runs a CLI's own sign-in check and reads its answer the way
// its manifest says (harness.ReadStatus): the exit code, or for a CLI that
// exits 0 either way, its JSON field or words. The output is only
// matched, then dropped. For a check of a fallback login (Copilot asks
// gh), only a yes is an answer, and it isn't asked when the CLI's own
// login is already there.
func statusOf(ctx context.Context, o hops, a harness.Adapter) (checked, signedIn bool) {
	au := a.Manifest.Auth
	if len(au.Status) < 2 {
		return false, false
	}
	if au.StatusVia != "" && a.OwnLogin(o.env) == harness.AuthOK {
		return false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, code, err := o.run(ctx, au.Status)
	if err != nil {
		return false, false
	}
	st, known := harness.ReadStatus(au, code, out)
	clear(out)
	if au.StatusVia != "" && st != harness.AuthOK {
		return false, false
	}
	return known, st == harness.AuthOK
}

func login(o hops, a harness.Adapter, f hflags, stdout, stderr io.Writer) int {
	argv := a.Manifest.Auth.Login
	if f.device {
		argv = a.Manifest.Auth.DeviceLogin
		if len(argv) == 0 {
			fmt.Fprintf(stderr, "afk harness login: %s has no sign-in without a browser in its manifest\n", a.Name)
			return 2
		}
	}
	if len(argv) == 0 {
		note := a.Manifest.LoginNote
		if note == "" {
			note = "see its own documentation"
		}
		fmt.Fprintf(stderr, "afk harness login: %s has no sign-in command AFK can run; %s\n", a.Name, note)
		return 2
	}
	if !o.isTTY {
		fmt.Fprintf(stderr, "afk harness login: signing in needs a terminal; run %s yourself\n", strings.Join(argv, " "))
		return 2
	}
	fmt.Fprintf(stdout, "Running %s. Its prompts are its own; AFK sees nothing you type.\n", strings.Join(argv, " "))
	code, err := o.tty(argv)
	if err != nil {
		fmt.Fprintf(stderr, "afk harness login: %v\n", err)
		return 127
	}
	// Whatever AFK had written down about who is signed in is out of
	// date now, even after a cancel (the login may have been saved just
	// before it). When that can't be dropped, say so: a kept "signed out"
	// would go on being given.
	if err := core.ForgetSignIns(o.env.Home, o.env.Getenv); err != nil {
		fmt.Fprintf(stderr, "afk harness login: could not drop the sign-in answers AFK had kept (%v); run afk harness scan so the CLIs are asked again\n", err)
	}
	if interrupted(code) {
		// ctrl+c: you stopped it, which is not a failure.
		fmt.Fprintf(stdout, "Sign-in cancelled.\n")
		return 0
	}
	checked, ok := statusOf(context.Background(), o, a)
	switch {
	case checked && ok:
		fmt.Fprintf(stdout, "%s is signed in.\n", a.Name)
		return 0
	case checked:
		fmt.Fprintf(stdout, "%s still reports it isn't signed in (%s says so).\n", a.Name, strings.Join(a.Manifest.Auth.Status, " "))
		return 1
	}
	if code != 0 {
		fmt.Fprintf(stdout, "%s exited %d.\n", strings.Join(argv, " "), code)
		return 1
	}
	if au := a.Manifest.Auth; au.StatusVia != "" && a.OwnLogin(o.env) == harness.AuthOK {
		fmt.Fprintf(stdout, "Done. %s's own login is there; AFK can't confirm it still works.\n", a.Name)
		return 0
	}
	if len(a.Manifest.Auth.Status) > 1 {
		fmt.Fprintf(stdout, "Done. %s didn't give an answer AFK can read, so AFK can't confirm the sign-in.\n", strings.Join(a.Manifest.Auth.Status, " "))
		return 0
	}
	fmt.Fprintf(stdout, "Done. %s has no status command, so AFK can't confirm the sign-in.\n", a.Name)
	return 0
}

// doctorRow is one CLI's check.
type doctorRow struct {
	Name     string   `json:"name"`
	Version  string   `json:"version,omitempty"`
	Verified string   `json:"modes_verified,omitempty"`
	Auth     string   `json:"auth"`
	Status   string   `json:"auth_status"` // signed_in, signed_out, not_checked
	Expired  bool     `json:"auth_expired,omitempty"`
	Missing  []string `json:"missing_flags,omitempty"`
	Problems []string `json:"problems,omitempty"`
}

func doctor(o hops, f hflags, stdout, stderr io.Writer) int {
	ctx := context.Background()
	var rows []doctorRow
	for _, a := range harness.All() {
		if len(f.args) > 0 && a.Name != f.args[0] {
			continue
		}
		in := harness.Inspect(ctx, o.env, a, harness.Options{})
		if !in.Installed {
			if len(f.args) > 0 {
				fmt.Fprintf(stderr, "afk harness doctor: %s isn't installed\n", a.Name)
				return 1
			}
			continue
		}
		r := doctorRow{Name: a.Name, Version: in.Version, Verified: a.Manifest.Modes.Verified, Auth: string(in.Auth), Status: "not_checked"}
		if !in.Healthy {
			r.Problems = append(r.Problems, in.Problem)
		}
		if checked, ok := statusOf(ctx, o, a); checked {
			r.Status = map[bool]string{true: "signed_in", false: "signed_out"}[ok]
			switch {
			case !ok && in.AuthExpired:
				// A login is saved, but the CLI says it isn't signed in.
				r.Expired = true
				r.Problems = append(r.Problems, "its saved login has expired or was revoked; sign in again with: "+a.Login)
			case !ok:
				r.Problems = append(r.Problems, "not signed in; run afk harness login "+a.Name)
			}
		}
		if r.Verified != "" && in.Version != "" && !strings.Contains(in.Version, r.Verified) {
			r.Problems = append(r.Problems, "its mode flags were checked against "+r.Verified+", this is "+in.Version)
		}
		r.Missing = missingFlags(ctx, o, in.Binary, a.Manifest)
		if len(r.Missing) > 0 {
			r.Problems = append(r.Problems, "its --help doesn't mention "+strings.Join(r.Missing, ", ")+"; a mode that uses them may fail")
		}
		rows = append(rows, r)
	}
	if rows == nil {
		rows = []doctorRow{}
	}
	if f.json {
		if code := printHJSON(stdout, stderr, map[string]any{"harnesses": rows}); code != 0 {
			return code
		}
		for _, r := range rows {
			if len(r.Problems) > 0 {
				return 1
			}
		}
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "None of the supported CLIs is installed.")
		return 0
	}
	bad := 0
	for _, r := range rows {
		mark := "ok"
		if len(r.Problems) > 0 {
			mark, bad = "!!", bad+1
		}
		state := strings.ReplaceAll(r.Status, "_", " ")
		if r.Expired {
			state = "login expired"
		}
		fmt.Fprintf(stdout, "%s %-9s %s  sign-in %s", mark, r.Name, r.Version, state)
		if r.Verified != "" {
			fmt.Fprintf(stdout, "  modes checked on %s", r.Verified)
		}
		fmt.Fprintln(stdout)
		for _, p := range r.Problems {
			fmt.Fprintln(stdout, "     "+p)
		}
	}
	if bad > 0 {
		return 1
	}
	return 0
}

// missingFlags lists the mode flags a CLI's --help doesn't mention.
func missingFlags(ctx context.Context, o hops, bin string, m harness.Manifest) []string {
	if bin == "" || !m.HasModes() {
		return nil
	}
	out, _, err := o.run(ctx, []string{bin, "--help"})
	if err != nil {
		return nil
	}
	help := string(out)
	seen := map[string]bool{}
	var missing []string
	for _, print := range []bool{false, true} {
		for _, mode := range harness.PermissionModes {
			flags, _, _, ok := m.ModeFlags(mode, print)
			if !ok {
				continue
			}
			for _, fl := range flags {
				if strings.HasPrefix(fl, "--") && !seen[fl] {
					seen[fl] = true
					if !strings.Contains(help, fl) {
						missing = append(missing, fl)
					}
				}
			}
		}
	}
	return missing
}

// globalMise says whether argv is one of afk update's mise commands,
// which act on mise's global config: mise use -g, or mise current.
func globalMise(argv []string) bool {
	if len(argv) < 2 || argv[0] != "mise" {
		return false
	}
	return argv[1] == "current" || len(argv) > 2 && argv[1] == "use" && argv[2] == "-g"
}

// interrupted reports whether a CLI's exit code means ctrl+c stopped it:
// 130 (128 + SIGINT, or a CLI that exits so on its own), or on Windows
// STATUS_CONTROL_C_EXIT.
func interrupted(code int) bool {
	c := int64(code)
	return c == 130 || c == 0xC000013A || c == -1073741510
}

// headStatus is a URL's HTTP status from a HEAD request, after redirects.
func headStatus(ctx context.Context, url string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
