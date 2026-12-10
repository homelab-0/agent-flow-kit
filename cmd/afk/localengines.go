package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/hw"
	"github.com/homelab-0/agent-flow-kit/internal/localengine"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const localEnginesUsage = `afk local engines: the inference engines local models run on

  afk local engines [--json]
                            the engines AFK knows, here: installed
                            or not, version and how it was installed, the
                            build for this GPU, running or not, its address,
                            whether it has the Messages API, its models
  afk local engine add <engine> [--method script|brew|winget|uv|download|manual] [-y] [--dry-run] [--json]
                            install it the way its vendor says to; where
                            that is a system package or an installer to
                            click through, AFK shows the steps and runs none
  afk local engine update <engine> [-y] [--dry-run] [--json]
                            update it the way it was installed
  afk local engine remove <engine> [-y] [--dry-run] [--json]
                            remove an engine AFK installed
  afk local engine start <engine> [--json]
                            start its server on this machine only
                            (127.0.0.1) and keep it running in the background
  afk local engine stop <engine> [--json]
                            stop a server AFK started
  afk local engine url [add|rm <address>]
                            an engine of your own, one AFK doesn't know:
                            the address its server listens on, on this
                            machine (http://127.0.0.1:PORT). AFK looks
                            there for models from then on
  afk local engine service <engine> on|off [-y] [--dry-run] [--json]
                            run it as your own user service (systemd --user
                            or launchd), so it starts when you log in

<engine> is ollama, llama.cpp, lmstudio, strata, koboldcpp, lemonade or mlx. add, update, remove and service show
what they will run and ask once; -y skips the question. A vendor's
install script is downloaded and kept for you to read first, and -y runs
one only with --method script. A step that needs root (Ollama's Linux
installer) runs in this terminal, so the password prompt is sudo's own.
An engine AFK didn't install is left where it is: AFK reads it, starts
nothing a system service runs, and says the command to update it.
local.installs = off (or AFK_LOCAL_INSTALLS=off) turns installs off.
`

// engineOps is how the engine commands reach the machine; tests replace
// parts of it.
var engineOps = func() (hops, localengine.Env) {
	o := hostOps()
	home, _ := os.UserHomeDir()
	e := localengine.DefaultEnv(stateDir(home))
	return o, e
}

// detectOne reads one engine after an install; tests replace it.
var detectOne = localengine.DetectOne

// probeEngines reads every engine; tests replace it.
var probeEngines = func(ctx context.Context, e localengine.Env, m *hw.Machine) []localengine.Info {
	infos := applyRecords(e, localengine.Detect(ctx, e, m))
	rememberEngines(e, infos)
	return infos
}

// applyRecords marks the engines AFK installed, from its records.
func applyRecords(e localengine.Env, out []localengine.Info) []localengine.Info {
	recs := readEngineRecords(e)
	for i := range out {
		r, ok := recs[out[i].Name]
		if !ok || !out[i].Installed {
			continue
		}
		man, _ := localengine.Lookup(out[i].Name)
		if man.SelfUpdates {
			// Its program rewrites itself, so only where AFK put it says
			// it's still AFK's install.
			if !(r.Path != "" && r.Path == out[i].Path) && !r.sameLink(e, out[i]) {
				continue
			}
		} else if !r.sameProgram(out[i].Path) {
			continue
		}
		switch {
		case r.Method == out[i].Method:
			out[i].ByAFK = true
		case r.Path != "" && r.Path == out[i].Path, man.SelfUpdates && r.sameLink(e, out[i]):
			// The program AFK installed, where it put it: an installer
			// whose files read as another way (winget's Ollama lands in
			// Ollama's own folder) is still the way AFK used.
			out[i].ByAFK = true
			out[i].Method = r.Method
			out[i].MethodText = r.Method
		}
	}
	return out
}

func localEnginesCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	for _, a := range argv {
		switch a {
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Fprint(stdout, localEnginesUsage)
			return 0
		default:
			fmt.Fprintf(stderr, "afk local engines: unknown option %q\n", a)
			return 2
		}
	}
	_, e := engineOps()
	ctx := context.Background()
	m := probeMachine(ctx)
	infos := probeEngines(ctx, e, &m)
	if asJSON {
		return printHJSON(stdout, stderr, map[string]any{"schema": "afk-local-engines/1", "engines": infos})
	}
	if err := printEngines(stdout, e, infos); err != nil {
		fmt.Fprintln(stderr, "afk:", err)
		return 1
	}
	return 0
}

// EngineState is an engine's installed and running state in words, for
// the CLI, the TUI and the web UI.
func engineInstalled(in localengine.Info) string {
	if !in.Installed {
		return "not installed"
	}
	s := in.Version
	if s == "" {
		s = "version unknown"
	}
	s += " · " + in.MethodText
	if in.ByAFK {
		s += " (by AFK)"
	}
	return s
}

func engineRunning(in localengine.Info) string {
	switch {
	case in.Running && in.Proc != nil:
		return fmt.Sprintf("running at %s (started by AFK, pid %d)", in.URL, in.Proc.PID)
	case in.Running && in.Started:
		// LM Studio: AFK started the server; its daemon runs it.
		return fmt.Sprintf("running at %s (started by AFK in %s's daemon)", in.URL, in.Display)
	case in.Running && in.Service != nil && in.Service.Active:
		return fmt.Sprintf("running at %s (%s service %s)", in.URL, in.Service.Scope, in.Service.Unit)
	case in.Running:
		return "running at " + in.URL
	case in.Service != nil && in.Service.Active:
		return fmt.Sprintf("service %s is active, but nothing answers at %s", in.Service.Unit, in.URL)
	case !in.Installed:
		return "—"
	}
	return "stopped"
}

func engineAPI(in localengine.Info) string {
	switch {
	case in.Messages == nil:
		return "—"
	case *in.Messages:
		return "Messages API"
	}
	return "no Messages API"
}

func printEngines(out io.Writer, e localengine.Env, infos []localengine.Info) error {
	w := &errWriter{w: out}
	for i, in := range infos {
		if i > 0 {
			fmt.Fprintln(w)
		}
		d := describeEngine(in)
		fmt.Fprintln(w, d.Display)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		row := func(k, v string) {
			if v != "" {
				fmt.Fprintf(tw, "  %s\t%s\n", k, v)
			}
		}
		row("installed", d.InstalledText)
		row("program", d.Program)
		row("build", d.Build)
		row("service", d.Service)
		row("server", d.Server)
		row("api", d.API)
		row("models", d.Models)
		row("embedding", d.Embedding)
		row("models kept in", d.Store)
		for _, c := range engineChecks(e, in) {
			row("checked", c)
		}
		for _, c := range engineSpeeds(e, in) {
			row("speed", c)
		}
		for _, n := range d.Notes {
			row("note", n)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if d.Next != "" {
			fmt.Fprintf(w, "  %s\n", d.Next)
		}
	}
	return w.err
}

// engineAddHint says what afk local engine add does for an engine on
// this system: installs it, only shows the vendor's steps, or nothing.
func engineAddHint(name, goos, goarch string) string {
	man, ok := localengine.Lookup(name)
	if !ok {
		return ""
	}
	runs, shows := false, false
	for _, w := range man.Install {
		if !w.On(goos) || slices.Contains(w.NotOn, goos+"/"+goarch) {
			continue
		}
		if w.Method == "manual" {
			shows = true
		} else {
			runs = true
		}
	}
	switch {
	case runs:
		return "afk local engine add " + man.Name + " installs it"
	case shows:
		return "afk local engine add " + man.Name + " shows how its vendor installs it"
	}
	return man.Display + " isn't made for this system (" + man.Docs + ")"
}

// engineNext is the next useful command for an engine.
func engineNext(in localengine.Info) string {
	switch {
	case !in.Installed:
		return engineAddHint(in.Name, runtime.GOOS, runtime.GOARCH)
	case !in.Running && in.Service != nil && in.Service.Scope == "system":
		return "start it with: sudo systemctl start " + in.Service.Unit
	case !in.Running:
		if man, ok := localengine.Lookup(in.Name); ok {
			for _, b := range man.Bins {
				if b.Name == in.Bin && len(b.Serve) == 0 && b.StartHint != "" {
					return "start it with: " + b.StartHint
				}
			}
		}
		return "afk local engine start " + in.Name + " starts it"
	}
	return ""
}

func firstN(ss []string, n int) []string {
	if len(ss) <= n {
		return ss
	}
	return ss[:n]
}

// engineRecord is AFK's note that it installed an engine, kept in its
// state folder (not afk.lock, which older AFK builds would refuse with a
// kind they don't know).
type engineRecord struct {
	Method    string `json:"method"`
	Source    string `json:"source,omitempty"`
	Integrity string `json:"integrity,omitempty"`
	Path      string `json:"path,omitempty"`
	// Launch is the program as it is found on PATH when that is a link
	// to Path (Strata's ~/.local/bin/strata): what stays put when the
	// engine updates itself.
	Launch      string    `json:"launch,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
	// Size and Mod are the program's as AFK left it: one put there by
	// something else since (a reinstall by hand) isn't AFK's any more.
	Size int64     `json:"size,omitempty"`
	Mod  time.Time `json:"modified,omitempty"`
}

// sameProgram reports whether path is still the program r recorded.
func (r engineRecord) sameProgram(path string) bool {
	if r.Size == 0 && r.Mod.IsZero() {
		return true
	}
	st, err := os.Stat(path)
	return err == nil && st.Size() == r.Size && st.ModTime().Equal(r.Mod)
}

// sameLink reports whether the program found is the link r recorded,
// still pointing into the folder the install put its program in: what
// an engine that updates itself leaves the same. Another program put at
// the link's place (a file, or a link elsewhere) isn't AFK's install.
func (r engineRecord) sameLink(e localengine.Env, in localengine.Info) bool {
	if r.Launch == "" || r.Launch != in.Launch || r.Path == "" {
		return false
	}
	if fi, err := os.Lstat(in.Launch); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	// The folder both programs are under, which has to be the engine's
	// own: at least two folders inside the home folder
	// (~/.local/share/strata, ~/.lmstudio/bin).
	a, b := strings.Split(filepath.ToSlash(r.Path), "/"), strings.Split(filepath.ToSlash(in.Path), "/")
	n := 0
	for n < len(a)-1 && n < len(b)-1 && a[n] == b[n] {
		n++
	}
	rel, err := filepath.Rel(e.Home, filepath.FromSlash(strings.Join(a[:n], "/")))
	return err == nil && !strings.HasPrefix(rel, "..") && len(strings.Split(filepath.ToSlash(rel), "/")) >= 3
}

func engineRecordsFile(e localengine.Env) string { return filepath.Join(e.State, "installed.json") }

func readEngineRecords(e localengine.Env) map[string]engineRecord {
	out := map[string]engineRecord{}
	b, err := os.ReadFile(engineRecordsFile(e))
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeEngineRecord(e localengine.Env, name string, r *engineRecord) error {
	recs := readEngineRecords(e)
	if r == nil {
		if _, ok := recs[name]; !ok {
			return nil
		}
		delete(recs, name)
	} else {
		recs[name] = *r
	}
	b, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	return statefile.WriteJSON(engineRecordsFile(e), b)
}

// enginePlan is a change to an engine, shown before it is made.
type enginePlan struct {
	Verb    string             `json:"verb"`
	Engine  string             `json:"engine"`
	Command []string           `json:"command,omitempty"`
	Method  string             `json:"method,omitempty"`
	Script  *scriptInfo        `json:"script,omitempty"`
	Build   *localengine.Build `json:"build,omitempty"`
	// Root says the command needs root: it runs in this terminal, where
	// sudo asks for the password.
	Root   bool     `json:"needs_root,omitempty"`
	Others []string `json:"other_methods,omitempty"`
	// Delete are files and folders AFK deletes itself.
	Delete []string `json:"delete,omitempty"`
	// Install is a file the command downloads, which AFK then puts in
	// place and makes runnable.
	Install *installFile             `json:"install,omitempty"`
	Service *localengine.ServicePlan `json:"service,omitempty"`
	Notes   []string                 `json:"notes,omitempty"`
	// Nothing says there is nothing AFK will run: Notes say what to do.
	Nothing bool `json:"nothing_to_run,omitempty"`

	record  *engineRecord
	drop    bool
	stop    bool
	restart bool
}

// installFile is a downloaded program and where it goes.
type installFile struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type eflags struct {
	json, yes, dryRun, help bool
	method                  string
	args                    []string
}

func parseEFlags(argv []string) (eflags, error) {
	var f eflags
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "--json":
			f.json = true
		case a == "-y" || a == "--yes":
			f.yes = true
		case a == "--dry-run":
			f.dryRun = true
		case a == "-h" || a == "--help":
			f.help = true
		case a == "--method":
			if i+1 >= len(argv) {
				return f, errors.New("--method needs a value")
			}
			i++
			f.method = argv[i]
		case strings.HasPrefix(a, "--method="):
			f.method = strings.TrimPrefix(a, "--method=")
		case strings.HasPrefix(a, "-") && a != "-":
			return f, fmt.Errorf("unknown option %q", a)
		default:
			f.args = append(f.args, a)
		}
	}
	return f, nil
}

func localEngineCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Fprint(stdout, localEnginesUsage)
		return 0
	}
	verb := argv[0]
	if verb == "url" {
		return localEngineURLCmd(argv[1:], stdout, stderr)
	}
	if !slices.Contains([]string{"add", "install", "update", "remove", "rm", "start", "stop", "service"}, verb) {
		fmt.Fprintf(stderr, "afk local engine: unknown command %q\n\n", verb)
		fmt.Fprint(stderr, localEnginesUsage)
		return 2
	}
	switch verb {
	case "install":
		verb = "add"
	case "rm":
		verb = "remove"
	}
	f, err := parseEFlags(argv[1:])
	if err != nil {
		fmt.Fprintf(stderr, "afk local engine %s: %v\n", verb, err)
		return 2
	}
	if f.help {
		fmt.Fprint(stdout, localEnginesUsage)
		return 0
	}
	want := 1
	if verb == "service" {
		want = 2
	}
	if len(f.args) != want {
		usage := "afk local engine " + verb + " <engine>"
		if verb == "service" {
			usage += " on|off"
		}
		fmt.Fprintf(stderr, "usage: %s (engines: %s)\n", usage, strings.Join(localengine.Names(), ", "))
		return 2
	}
	man, ok := localengine.Lookup(f.args[0])
	if !ok {
		fmt.Fprintf(stderr, "afk local engine: AFK doesn't know an engine %q (it knows %s)\n", f.args[0], strings.Join(localengine.Names(), ", "))
		return 2
	}
	o, e := engineOps()
	ctx := context.Background()
	m := probeMachine(ctx)
	var in localengine.Info
	for _, x := range probeEngines(ctx, e, &m) {
		if x.Name == man.Name {
			in = x
		}
	}
	switch verb {
	case "start", "stop":
		if f.dryRun || f.yes || f.method != "" {
			fmt.Fprintf(stderr, "afk local engine %s: takes only --json; it asks nothing and has nothing to preview\n", verb)
			return 2
		}
		var msg string
		if verb == "start" {
			msg, err = localengine.Start(ctx, e, man, in)
		} else {
			msg, err = localengine.Stop(ctx, e, man, in)
		}
		if err != nil {
			if f.json {
				_ = printHJSON(stdout, stderr, map[string]any{"engine": man.Name, "verb": verb, "done": false, "error": err.Error()})
				return 1
			}
			fmt.Fprintf(stderr, "afk local engine %s: %v\n", verb, err)
			return 1
		}
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"engine": man.Name, "verb": verb, "done": true, "message": msg})
		}
		fmt.Fprintln(stdout, msg)
		return 0
	}
	if verb != "service" {
		if ok, why := installsAllowed(); !ok {
			fmt.Fprintf(stderr, "afk local engine %s: %s\n", verb, why)
			return 1
		}
	}
	var p *enginePlan
	switch verb {
	case "add":
		p, err = planEngineAdd(ctx, o, e, man, in, f)
	case "update":
		p, err = planEngineUpdate(ctx, o, e, man, in, f)
	case "remove":
		p, err = planEngineRemove(e, man, in)
	case "service":
		var on bool
		switch f.args[1] {
		case "on":
			on = true
		case "off":
		default:
			fmt.Fprintln(stderr, "usage: afk local engine service <engine> on|off")
			return 2
		}
		var sp localengine.ServicePlan
		sp, err = localengine.PlanService(e, man, in, on)
		if err == nil {
			p = &enginePlan{Verb: "service " + f.args[1], Engine: man.Name, Service: &sp, stop: on && in.Proc != nil}
			if on {
				p.Notes = append(p.Notes, "the server listens on 127.0.0.1:"+fmt.Sprint(man.Port)+" only, starts when you log in, and restarts if it fails")
				if in.Proc != nil {
					p.Notes = append(p.Notes, fmt.Sprintf("the server AFK started (pid %d) is stopped first", in.Proc.PID))
				}
				if in.Service != nil && in.Service.Active {
					p.Notes = append(p.Notes, "the running service restarts, which unloads its loaded models")
				}
			}
		}
	}
	if err != nil {
		var ue usageError
		if errors.As(err, &ue) {
			fmt.Fprintf(stderr, "afk local engine %s: %v\n", verb, err)
			return 2
		}
		if f.json {
			_ = printHJSON(stdout, stderr, map[string]any{"engine": man.Name, "verb": verb, "done": false, "error": err.Error()})
			return 1
		}
		fmt.Fprintf(stderr, "afk local engine %s: %v\n", verb, err)
		return 1
	}
	return carryOutEngine(ctx, o, e, man, p, f, stdout, stderr)
}

// installsAllowed reads local.installs; tests replace it.
var installsAllowed = func() (bool, string) {
	if os.Getenv("AFK_LOCAL_INSTALLS") == "off" {
		return false, "engine installs are off here (AFK_LOCAL_INSTALLS=off)"
	}
	home, _ := os.UserHomeDir()
	s, err := config.Resolve(config.Env{Home: home, Getenv: os.Getenv})
	if err != nil {
		// A config that can't be read may be the one that turns
		// installs off: nothing is installed until it reads again.
		return false, "AFK's config can't be read, so it can't tell whether local.installs is off; fix it first (afk config edit): " + err.Error()
	}
	if !s.LocalInstalls {
		return false, "engine installs are off on this machine (local.installs = off)"
	}
	return true, ""
}

func engineWayText(w localengine.Install) string {
	switch w.Method {
	case "script":
		return "the vendor's install script (" + w.URL + ")"
	case "brew":
		return "brew install " + w.Package
	case "winget":
		return "winget install --id " + w.Package
	case "uv":
		return "uv tool install " + w.Package
	case "download":
		return "the vendor's program (" + w.URL + ")"
	case "manual":
		return "by hand: " + strings.Join(w.Steps, "; ")
	}
	return w.Method
}

func chooseEngineWay(o hops, man localengine.Manifest, method string) (localengine.Install, []string, error) {
	var pick localengine.Install
	found := false
	var others, why []string
	var manual *localengine.Install
	listed := map[string]bool{}
	for _, w := range man.Install {
		if !w.On(o.env.OS) || slices.Contains(w.NotOn, o.env.OS+"/"+runtime.GOARCH) {
			continue
		}
		listed[w.Method] = true
		if w.Method == "manual" {
			// Shown, never run: it is picked only when asked for, or
			// when the vendor gives no other way here.
			if method == "manual" && !found {
				pick, found = w, true
			} else if manual == nil {
				manual = &w
			}
			continue
		}
		_, lerr := o.look(w.Tool())
		usable := lerr == nil
		if method != "" && w.Method != method {
			if usable && !slices.Contains(others, w.Method) {
				others = append(others, w.Method)
			}
			continue
		}
		if !usable {
			why = append(why, engineWayText(w)+": "+w.Tool()+" isn't on this machine")
			continue
		}
		if !found {
			pick, found = w, true
		} else if w.Method != pick.Method && !slices.Contains(others, w.Method) {
			others = append(others, w.Method)
		}
	}
	switch {
	case found:
		return pick, others, nil
	case manual != nil && method == "":
		return *manual, others, nil
	case method != "" && !listed[method]:
		return pick, nil, usageError{fmt.Errorf("%s isn't a way %s's vendor gives to install it on this system", method, man.Display)}
	case len(why) == 0:
		return pick, nil, fmt.Errorf("AFK knows no way to install %s on this system; see %s", man.Display, man.Docs)
	}
	return pick, others, fmt.Errorf("none of the ways to install %s works here:\n  %s", man.Display, strings.Join(why, "\n  "))
}

func planEngineAdd(ctx context.Context, o hops, e localengine.Env, man localengine.Manifest, in localengine.Info, f eflags) (*enginePlan, error) {
	if in.Installed {
		if in.ByAFK {
			return nil, fmt.Errorf("%s is already installed (%s, %s); afk local engine update %s updates it", man.Display, in.Path, in.MethodText, man.Name)
		}
		return nil, fmt.Errorf("%s is already installed (%s, %s); AFK uses it where it is", man.Display, in.Path, in.MethodText)
	}
	if f.method != "" && !slices.Contains(localengine.Methods, f.method) {
		return nil, usageError{fmt.Errorf("--method takes one of %s", strings.Join(localengine.Methods, ", "))}
	}
	w, others, err := chooseEngineWay(o, man, f.method)
	if err != nil {
		return nil, err
	}
	if w.Method == "script" && f.yes && !f.dryRun && f.method != "script" {
		return nil, usageError{fmt.Errorf("%s's vendor installs it with a script (%s), and -y doesn't run a downloaded script unless you name it: add --method script", man.Display, w.URL)}
	}
	p, err := engineWayPlan(ctx, o, e, man, in, w, "add")
	if err != nil {
		return nil, err
	}
	p.Others = others
	if len(others) > 0 {
		p.Notes = append(p.Notes, "other ways here: --method "+strings.Join(others, ", --method "))
	}
	return p, nil
}

// engineWayPlan plans running one install way (an add, or an update
// through the way it was installed).
func engineWayPlan(ctx context.Context, o hops, e localengine.Env, man localengine.Manifest, in localengine.Info, w localengine.Install, verb string) (*enginePlan, error) {
	p := &enginePlan{Verb: verb, Engine: man.Name, Method: w.Method, Root: w.Root}
	switch w.Method {
	case "script":
		si, err := fetchEngineScript(ctx, o, man, w)
		if err != nil {
			return nil, err
		}
		p.Script = si
		p.Command = append([]string{w.Shell, si.Path}, w.Args...)
		if b := in.Build; b != nil && man.Name == "llama.cpp" {
			p.Build = b
			if len(b.Skip) > 0 {
				env := []string{"env"}
				for _, s := range b.Skip {
					env = append(env, s+"=1")
				}
				p.Command = append(env, p.Command...)
			}
			note := localengine.BackendName(b.Backend) + " build: " + b.Why
			if len(b.Skip) > 0 {
				note += "; " + strings.Join(b.Skip, ", ") + " tell the installer to skip the builds before it"
			}
			p.Notes = append(p.Notes, note)
		}
		from := w.URL
		if si.Final != "" {
			// Without its query: a release link's is a long signature.
			final := si.Final
			if i := strings.IndexByte(final, '?'); i >= 0 {
				final = final[:i]
			}
			from += ", which redirects to " + final
		}
		p.Notes = append(p.Notes,
			fmt.Sprintf("this is %s's own install script, downloaded from %s (%d bytes, sha256 %s)", man.Display, from, si.Bytes, si.SHA256),
			"read it before you go ahead: "+si.Path,
			"it installs whatever the vendor serves when it runs; AFK can't pin a version or check a hash of that")
		sum, _ := hex.DecodeString(si.SHA256)
		p.record = &engineRecord{Method: "script", Source: "script:" + w.URL, Integrity: "sha256-" + base64.StdEncoding.EncodeToString(sum)}
	case "brew":
		p.Command = []string{"brew", "install", w.Package}
		if verb == "update" {
			p.Command = []string{"brew", "upgrade", w.Package}
		}
		p.record = &engineRecord{Method: "brew", Source: "brew:" + w.Package}
	case "winget":
		p.Command = []string{"winget", "install", "--id", w.Package, "--exact"}
		if verb == "update" {
			p.Command = []string{"winget", "upgrade", "--id", w.Package, "--exact"}
		}
		p.record = &engineRecord{Method: "winget", Source: "winget:" + w.Package}
	case "uv":
		p.Command = []string{"uv", "tool", "install", w.Package}
		if verb == "update" {
			p.Command = []string{"uv", "tool", "upgrade", w.Package}
		}
		p.Notes = append(p.Notes, "uv installs it for you alone, in its own Python environment, and puts its programs in uv's tool folder (uv tool dir --bin)")
		p.record = &engineRecord{Method: "uv", Source: "uv:" + w.Package}
	case "download":
		dest := filepath.Join(e.Home, ".local", "bin", w.File)
		// --proto and --proto-redir keep every hop on https; the program
		// lands under another name and takes its place only when whole.
		// -q: no ~/.curlrc, so nothing there changes where it goes.
		// The pid keeps two downloads at once out of each other's file.
		part := fmt.Sprintf("%s.%d.part", dest, os.Getpid())
		p.Command = []string{"curl", "-q", "--fail", "--location", "--proto", "=https", "--proto-redir", "=https", "--output", part, w.URL}
		p.Install = &installFile{From: part, To: dest}
		p.Notes = append(p.Notes,
			"this is "+man.Display+"'s own program, saved as "+dest+" and made runnable",
			"its vendor publishes no checksum for it, so AFK can't check it beyond the https download; it is whatever the vendor serves when this runs")
		p.record = &engineRecord{Method: "download", Source: "download:" + w.URL}
	case "manual":
		p.Nothing = true
		p.Notes = append(p.Notes, "AFK doesn't install "+man.Display+" itself here. Its vendor's way on this system:")
		for _, s := range w.Steps {
			p.Notes = append(p.Notes, "  "+s)
		}
		p.Notes = append(p.Notes, "afterwards AFK finds it by itself (afk local engines)")
	}
	if w.Root {
		p.Notes = append(p.Notes, "it needs root: it runs in this terminal, and sudo asks for your password itself (AFK never sees it)")
	}
	if w.Note != "" {
		p.Notes = append(p.Notes, w.Note)
	}
	return p, nil
}

func fetchEngineScript(ctx context.Context, o hops, man localengine.Manifest, w localengine.Install) (*scriptInfo, error) {
	if o.fetch == nil {
		return nil, errors.New("AFK can't download here")
	}
	body, final, err := o.fetch(ctx, w.URL)
	if err != nil {
		return nil, fmt.Errorf("couldn't download %s: %v", w.URL, err)
	}
	head := strings.TrimSpace(string(body[:min(len(body), 512)]))
	switch {
	case len(body) == 0:
		return nil, fmt.Errorf("%s answered with nothing", w.URL)
	case len(body) > maxScript:
		return nil, fmt.Errorf("%s is larger than %d MB, which is no install script AFK will run", w.URL, maxScript>>20)
	case strings.HasPrefix(head, "<"):
		return nil, fmt.Errorf("%s answered with a web page, not a script; install %s the way its vendor describes (%s)", w.URL, man.Display, man.Docs)
	}
	sum := sha256.Sum256(body)
	hexsum := hex.EncodeToString(sum[:])
	if err := os.MkdirAll(o.scripts, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(o.scripts, "engine-"+strings.ReplaceAll(man.Name, ".", "")+"-"+hexsum[:12]+".sh")
	if err := writeScript(path, body); err != nil {
		return nil, err
	}
	si := &scriptInfo{URL: w.URL, Path: path, Bytes: len(body), SHA256: hexsum}
	if final != "" && final != w.URL {
		si.Final = final
	}
	return si, nil
}

// planEngineUpdate updates an engine the way it was installed: a vendor
// script is run again (it installs the newest), brew and winget upgrade
// it. A system package, mise or an install AFK can't tell is updated by
// what installed it: AFK says the command and runs nothing.
func planEngineUpdate(ctx context.Context, o hops, e localengine.Env, man localengine.Manifest, in localengine.Info, f eflags) (*enginePlan, error) {
	if !in.Installed {
		return nil, fmt.Errorf("%s isn't installed; afk local engine add %s installs it", man.Display, man.Name)
	}
	if f.method != "" {
		return nil, usageError{errors.New("update goes through the way it was installed; --method is for add")}
	}
	nothing := func(note string) *enginePlan {
		return &enginePlan{Verb: "update", Engine: man.Name, Method: in.Method, Nothing: true, Notes: []string{note}}
	}
	if note, ok := engineUpdateLeftToYou(man, in, o.env.OS); ok {
		return nothing(note), nil
	}
	for _, w := range man.Install {
		if w.Method != in.Method || !w.On(o.env.OS) {
			continue
		}
		if w.Method == "script" && f.yes && !f.dryRun {
			return nil, usageError{fmt.Errorf("an update runs %s's install script again, and -y doesn't run a downloaded script; run it without -y to read it first", man.Display)}
		}
		if _, err := o.look(w.Tool()); err != nil {
			return nil, fmt.Errorf("%s was installed with %s, which isn't on this machine now", man.Display, w.Tool())
		}
		p, err := engineWayPlan(ctx, o, e, man, in, w, "update")
		if err != nil {
			return nil, err
		}
		// llama.app's installer deletes and unpacks its folder again:
		// a server running from it is stopped first.
		if man.Name == "llama.cpp" {
			p.stop = in.Proc != nil
			if p.stop {
				p.Notes = append(p.Notes, fmt.Sprintf("the server AFK started (pid %d) is stopped first; start it again afterwards", in.Proc.PID))
			}
			if in.Service != nil && in.Service.ByAFK && in.Service.Active {
				p.restart = true
				p.Notes = append(p.Notes, "AFK's user service "+in.Service.Unit+" is stopped first and started again afterwards")
			}
		}
		return p, nil
	}
	return nothing("AFK has no " + in.Method + " way to update " + man.Display + " on this system; see " + man.Docs), nil
}

// engineUpdateLeftToYou says how to update an engine AFK doesn't update:
// one a system package, mise or an app keeps, or one AFK didn't install.
// ok is false when AFK updates it itself.
func engineUpdateLeftToYou(man localengine.Manifest, in localengine.Info, goos string) (string, bool) {
	switch in.Method {
	case "pacman":
		return man.Display + " comes from the " + in.MethodText + "; update it with your system: sudo pacman -Syu", true
	case "apt":
		return man.Display + " comes from the " + in.MethodText + "; update it with: sudo apt update && sudo apt install --only-upgrade " + pkgOf(in.MethodText), true
	case "rpm":
		return man.Display + " comes from the " + in.MethodText + "; update it with your system's package manager (dnf upgrade " + pkgOf(in.MethodText) + ")", true
	case "mise":
		return man.Display + " comes from mise; update it with: mise upgrade", true
	case "app":
		return man.Display + "'s app updates itself; open it to update", true
	case "other", "":
		return "AFK can't tell how " + man.Display + " at " + in.Path + " was installed, so it leaves updating it to you; see " + man.Docs, true
	}
	if in.ByAFK {
		return "", false
	}
	for _, w := range man.Install {
		if w.Method != in.Method || !w.On(goos) {
			continue
		}
		// Not AFK's to change: the command is said, not run.
		cmd := engineWayText(w)
		switch w.Method {
		case "brew":
			cmd = "brew upgrade " + w.Package
		case "winget":
			cmd = "winget upgrade --id " + w.Package + " --exact"
		case "uv":
			cmd = "uv tool upgrade " + w.Package
		case "download":
			cmd = "download it again from " + w.URL
		case "script":
			cmd = "run " + man.Display + "'s install script again: " + w.URL
			if w.Root {
				cmd += " (it needs sudo)"
			}
		}
		return "AFK didn't install " + man.Display + " (" + in.MethodText + "), so it leaves updating it to you: " + cmd, true
	}
	return "AFK didn't install " + man.Display + " (" + in.MethodText + "), so it leaves updating it to you; see " + man.Docs, true
}

// engineRemoveLeftToYou says why AFK won't remove an engine and how to
// remove it yourself; "" when AFK removes it. AFK removes only what it
// installed, and of that only what it can undo: llama.cpp's own script
// install, or a Homebrew or winget package.
func engineRemoveLeftToYou(man localengine.Manifest, in localengine.Info) string {
	pkg := func(method string) string {
		for _, w := range man.Install {
			if w.Method == method && w.Package != "" {
				return w.Package
			}
		}
		return ""
	}
	if man.Name == "lmstudio" && in.Installed {
		// However it came: LM Studio's folder holds the user's models.
		dir := in.DataDir
		if dir == "" {
			dir = in.Launch
			if dir == "" {
				dir = in.Path
			}
			dir = filepath.Dir(filepath.Dir(dir))
		}
		models := ""
		if in.Store != "" {
			models = "; your models are in " + in.Store
		}
		return fmt.Sprintf("AFK doesn't remove %s: its folder (%s) holds your LM Studio settings%s. Remove it the way its vendor describes: %s", man.Display, dir, models, man.Docs)
	}
	if in.ByAFK {
		switch {
		case in.Method == "script" && (man.Name == "llama.cpp" || man.Name == "strata"), in.Method == "brew", in.Method == "winget", in.Method == "uv", in.Method == "download":
			return ""
		case in.Method == "script":
			return fmt.Sprintf("%s's install script made a system install; remove it the way its vendor describes: %s", man.Display, man.Docs)
		}
		return fmt.Sprintf("AFK can't remove a %s install of %s; see %s", in.Method, man.Display, man.Docs)
	}
	hint := "see " + man.Docs
	switch in.Method {
	case "pacman":
		hint = "sudo pacman -R " + pkgOf(in.MethodText)
	case "apt":
		hint = "sudo apt remove " + pkgOf(in.MethodText)
	case "rpm":
		hint = "sudo dnf remove " + pkgOf(in.MethodText)
	case "brew":
		name := pkg("brew")
		if name == "" {
			name = filepath.Base(in.Path)
		}
		hint = "brew uninstall " + name
	case "winget":
		if name := pkg("winget"); name != "" {
			hint = "winget uninstall --id " + name + " --exact"
		}
	}
	return fmt.Sprintf("AFK didn't install %s (%s, %s), so it doesn't remove it; to remove it yourself: %s", man.Display, in.Path, in.MethodText, hint)
}

func pkgOf(methodText string) string {
	f := strings.Fields(strings.TrimPrefix(methodText, "system package "))
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// planEngineRemove removes an engine AFK installed. An engine installed
// some other way is left alone, with the way to remove it.
func planEngineRemove(e localengine.Env, man localengine.Manifest, in localengine.Info) (*enginePlan, error) {
	if !in.Installed {
		return nil, fmt.Errorf("%s isn't installed", man.Display)
	}
	if why := engineRemoveLeftToYou(man, in); why != "" {
		return nil, errors.New(why)
	}
	p := &enginePlan{Verb: "remove", Engine: man.Name, Method: in.Method, drop: true, stop: in.Proc != nil}
	if in.Service != nil && in.Service.ByAFK {
		sp, err := localengine.PlanService(e, man, in, false)
		if err == nil {
			p.Service = &sp
			p.Notes = append(p.Notes, "AFK's user service "+in.Service.Unit+" is turned off and removed first")
		}
	}
	if in.Proc != nil {
		p.Notes = append(p.Notes, fmt.Sprintf("the server AFK started (pid %d) is stopped first", in.Proc.PID))
	}
	switch in.Method {
	case "script":
		switch man.Name {
		case "llama.cpp":
			p.Delete = []string{in.Path, filepath.Join(e.Home, ".llama-app")}
			p.Notes = append(p.Notes, "models it downloaded stay where they are, and so do its log ("+localengine.LogFile(e, man)+") and AFK's copy of the install script")
		case "strata":
			// Strata has no uninstall of its own. Its folders hold the
			// engine and the models it downloaded, so they are yours to
			// delete.
			// The command is a link into Strata's folder: the link goes,
			// what it points to stays.
			// Only a link is ever deleted: never the program it leads to.
			fi, err := os.Lstat(in.Launch)
			if in.Launch == "" || err != nil || fi.Mode()&os.ModeSymlink == 0 {
				return nil, fmt.Errorf("AFK removes only the strata link its installer made, and %s isn't one; Strata has no uninstall, so delete it and its folders (~/.local/share/strata, ~/.local/state/strata) yourself", cmp.Or(in.Launch, in.Path))
			}
			p.Delete = []string{in.Launch}
			p.Notes = append(p.Notes, "only the strata command is removed: the program, its engine and the models it downloaded stay under ~/.local/share/strata and ~/.local/state/strata (or where STRATA_DATA_DIR points); delete those folders to remove everything")
		default:
			return nil, fmt.Errorf("AFK can't remove a script install of %s; see %s", man.Display, man.Docs)
		}
	case "brew":
		p.Command = []string{"brew", "uninstall", filepath.Base(in.Path)}
		for _, w := range man.Install {
			if w.Method == "brew" {
				p.Command = []string{"brew", "uninstall", w.Package}
			}
		}
	case "winget":
		for _, w := range man.Install {
			if w.Method == "winget" {
				p.Command = []string{"winget", "uninstall", "--id", w.Package, "--exact"}
			}
		}
	case "uv":
		for _, w := range man.Install {
			if w.Method == "uv" {
				p.Command = []string{"uv", "tool", "uninstall", w.Package}
			}
		}
		p.Notes = append(p.Notes, "models it downloaded stay in the Hugging Face cache")
	case "download":
		p.Delete = []string{in.Path}
		p.Notes = append(p.Notes, "your models stay where they are")
	default:
		return nil, fmt.Errorf("AFK can't remove a %s install of %s; see %s", in.Method, man.Display, man.Docs)
	}
	return p, nil
}

// carryOutEngine shows the plan, asks once, runs it and records it.
func carryOutEngine(ctx context.Context, o hops, e localengine.Env, man localengine.Manifest, p *enginePlan, f eflags, stdout, stderr io.Writer) int {
	show := func(w io.Writer) {
		head := "afk local engine " + p.Verb + " " + p.Engine
		if v, ok := strings.CutPrefix(p.Verb, "service "); ok {
			head = "afk local engine service " + p.Engine + " " + v
		}
		switch {
		case p.Nothing:
			fmt.Fprintf(w, "%s runs nothing:\n", head)
		case len(p.Command) > 0:
			fmt.Fprintf(w, "%s will run:\n  %s\n", head, strings.Join(p.Command, " "))
		default:
			fmt.Fprintf(w, "%s will:\n", head)
		}
		if p.Service != nil {
			if !p.Service.Remove {
				fmt.Fprintf(w, "  write %s:\n", p.Service.File)
				for _, l := range strings.Split(strings.TrimRight(p.Service.Content, "\n"), "\n") {
					fmt.Fprintf(w, "    %s\n", l)
				}
			}
			for _, c := range p.Service.Commands {
				fmt.Fprintf(w, "  run %s\n", strings.Join(c, " "))
			}
			if p.Service.Remove {
				fmt.Fprintf(w, "  remove %s\n", p.Service.File)
			}
		}
		if p.Install != nil {
			fmt.Fprintf(w, "  then put it at %s and make it runnable\n", p.Install.To)
		}
		for _, d := range p.Delete {
			fmt.Fprintf(w, "  delete %s\n", d)
		}
		for _, n := range p.Notes {
			fmt.Fprintf(w, "  (%s)\n", n)
		}
	}
	if p.Nothing {
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"plan": p, "dry_run": f.dryRun, "done": false})
		}
		show(stdout)
		return 0
	}
	if f.dryRun {
		if f.json {
			return printHJSON(stdout, stderr, map[string]any{"plan": p, "dry_run": true})
		}
		show(stdout)
		fmt.Fprintln(stdout, "(dry run: nothing was run)")
		return 0
	}
	msgs := stdout
	if f.json {
		msgs = stderr
	}
	if !f.json || !f.yes {
		show(msgs)
	}
	if p.Root && (!o.isTTY || f.json) {
		fmt.Fprintf(stderr, "afk local engine %s: this needs root, and sudo needs a terminal to ask for your password: run it in a terminal without --json\n", p.Verb)
		return 2
	}
	if !f.yes {
		if !o.isTTY {
			hint := "-y"
			switch {
			case p.Method == "script" && p.Verb == "update":
				// An update never runs a script unread (-y is refused).
				fmt.Fprintln(stderr, "afk local engine: nobody to ask here, and an update runs the install script again, which AFK does only once you have seen it: run it in a terminal")
				return 2
			case p.Method == "script":
				hint = "-y --method script"
			}
			fmt.Fprintln(stderr, "afk local engine: nobody to ask here; run it again with "+hint+" to go ahead")
			return 2
		}
		if !o.confirm("Go ahead?") {
			fmt.Fprintln(msgs, "Nothing was changed.")
			return 1
		}
	}
	if p.Script != nil {
		if err := sameScript(p.Script); err != nil {
			fmt.Fprintf(stderr, "afk local engine %s: %v; nothing was run\n", p.Verb, err)
			return 1
		}
	}
	fail := func(err error) int {
		if f.json {
			_ = printHJSON(stdout, stderr, map[string]any{"plan": p, "done": false, "error": err.Error()})
			return 1
		}
		fmt.Fprintf(stderr, "afk local engine %s: %v\n", p.Verb, err)
		return 1
	}
	if p.Service != nil && !p.Service.Remove && e.GOOS == "linux" && !localengine.UserManagerUp(ctx, e) {
		return fail(errors.New("your user's systemd doesn't answer (systemctl --user show-environment failed), so a user service can't run here; nothing was changed"))
	}
	stopped := false
	if p.stop {
		in := localengine.DetectOne(ctx, e, man, nil)
		if in.Proc != nil {
			if _, err := localengine.Stop(ctx, e, man, in); err != nil {
				return fail(err)
			}
			stopped = true
		}
	}
	if p.Service != nil {
		marks := localengine.SnapPresets(e)
		if err := localengine.ApplyService(ctx, e, *p.Service); err != nil {
			if stopped {
				// Put the server that was running back.
				in := localengine.DetectOne(ctx, e, man, nil)
				if _, serr := localengine.Start(ctx, e, man, in); serr != nil {
					fmt.Fprintf(stderr, "afk local engine %s: the server AFK stopped didn't start again: %v\n", p.Verb, serr)
				}
			}
			return fail(err)
		}
		// A service that came on started llama.cpp with the preset
		// file as it is now.
		if !p.Service.Remove && strings.Contains(p.Service.Content, "--models-preset") {
			marks.Read(e)
		}
	}
	if p.restart {
		in := localengine.DetectOne(ctx, e, man, nil)
		if _, err := localengine.Stop(ctx, e, man, in); err != nil {
			return fail(err)
		}
		defer func() {
			in := localengine.DetectOne(ctx, e, man, nil)
			if _, err := localengine.Start(ctx, e, man, in); err != nil {
				fmt.Fprintf(stderr, "afk local engine %s: the user service didn't start again: %v\n", p.Verb, err)
			}
		}()
	}
	if p.Install != nil {
		if err := os.MkdirAll(filepath.Dir(p.Install.From), 0o755); err != nil {
			return fail(err)
		}
	}
	if len(p.Command) > 0 {
		if p.Install != nil {
			// A download that stops leaves no half of a program behind.
			part := p.Install.From
			defer os.Remove(part)
			// Halves left by a download that was killed: none is still
			// being written after the two hours a download may take.
			if old, _ := filepath.Glob(p.Install.To + ".*.part"); len(old) > 0 {
				for _, f := range old {
					if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > 3*time.Hour {
						_ = os.Remove(f)
					}
				}
			}
		}
		if o.isTTY && !f.json {
			code, err := o.tty(p.Command)
			if err != nil || code != 0 {
				return fail(fmt.Errorf("%s failed (exit %d)", strings.Join(p.Command, " "), code))
			}
		} else {
			rctx := ctx
			if p.Install != nil {
				// Hundreds of MB on a slow line take longer than a
				// command's usual ten minutes.
				var cancel context.CancelFunc
				rctx, cancel = context.WithTimeout(ctx, 2*time.Hour)
				defer cancel()
			}
			out, code, err := o.run(rctx, p.Command)
			if err != nil || code != 0 {
				return fail(fmt.Errorf("%s failed (exit %d): %s", strings.Join(p.Command, " "), code, strings.TrimSpace(firstLines(out, 6))))
			}
		}
	}
	if p.Install != nil {
		if err := os.Chmod(p.Install.From, 0o755); err != nil {
			return fail(err)
		}
		if err := os.Rename(p.Install.From, p.Install.To); err != nil {
			return fail(err)
		}
	}
	for _, d := range p.Delete {
		if err := os.RemoveAll(d); err != nil {
			return fail(err)
		}
	}
	// What the installer left is read from the machine.
	after := detectOne(ctx, e, man, nil)
	switch {
	case p.drop:
		if err := writeEngineRecord(e, man.Name, nil); err != nil {
			return fail(err)
		}
		forgetEngine(e, man.Name)
	case p.record != nil && after.Installed:
		r := *p.record
		r.Path, r.InstalledAt = after.Path, time.Now().UTC()
		if after.Launch != "" && after.Launch != after.Path {
			r.Launch = after.Launch
		}
		if st, err := os.Stat(after.Path); err == nil && !man.SelfUpdates {
			r.Size, r.Mod = st.Size(), st.ModTime()
		}
		if p.Verb == "update" {
			// An update keeps the record of who installed it.
			if old, ok := readEngineRecords(e)[man.Name]; ok {
				r.InstalledAt = old.InstalledAt
			} else {
				break
			}
		}
		if after.Method != r.Method && slices.Contains([]string{"pacman", "apt", "rpm", "mise"}, after.Method) {
			// The program found afterwards is a system package's or
			// mise's (one first on PATH), not what AFK installed: no
			// record. Another reading (winget's Ollama in its own folder)
			// is kept by its path.
			break
		}
		if err := writeEngineRecord(e, man.Name, &r); err != nil {
			return fail(err)
		}
	}
	res := map[string]any{"plan": p, "dry_run": false, "done": true, "engine": after}
	if f.json {
		return printHJSON(stdout, stderr, res)
	}
	switch {
	case p.Verb == "add" && !after.Installed:
		fmt.Fprintf(stdout, "The install finished, but AFK doesn't see %s yet. An installer often adds a folder to PATH: open a new terminal and run afk local engines.\n", man.Display)
	case p.Verb == "add" || p.Verb == "update":
		fmt.Fprintf(stdout, "Done: %s %s at %s.", man.Display, orVersion(after.Version), after.Path)
		if next := engineNext(after); !after.Running && strings.HasPrefix(next, "start it with: ") {
			// One whose start asks which model to run, or a system service.
			fmt.Fprintf(stdout, " S%s", strings.TrimPrefix(next, "s"))
		} else if !after.Running {
			fmt.Fprintf(stdout, " Start it with: afk local engine start %s", man.Name)
		}
		fmt.Fprintln(stdout)
	default:
		fmt.Fprintln(stdout, "Done.")
	}
	return 0
}

func orVersion(s string) string {
	if s == "" {
		return "(version unknown)"
	}
	return s
}

// engineText is one engine in words, for the TUI and the web UI.
type engineText struct {
	Name          string `json:"name"`
	Display       string `json:"display"`
	Installed     bool   `json:"installed"`
	Running       bool   `json:"running"`
	InstalledText string `json:"installed_text"`
	Program       string `json:"program,omitempty"`
	Build         string `json:"build,omitempty"`
	Service       string `json:"service,omitempty"`
	Server        string `json:"server"`
	API           string `json:"api,omitempty"`
	Models        string `json:"models,omitempty"`
	Embedding     string `json:"embedding,omitempty"`
	Store         string `json:"store,omitempty"`
	Next          string `json:"next,omitempty"`
	// Add says what afk local engine add does here for an engine that
	// isn't installed: "installs", "shows" (the vendor's steps only) or
	// "" (not made for this system).
	Add string `json:"add,omitempty"`
	// StartHint is the engine's own start command, for one AFK doesn't
	// start itself.
	StartHint  string   `json:"start_hint,omitempty"`
	UpdateHint string   `json:"update_hint,omitempty"`
	RemoveHint string   `json:"remove_hint,omitempty"`
	Notes      []string `json:"notes,omitempty"`
	// Checks are the loads AFK made of this engine's models (afk local
	// load), measured on this PC.
	Checks []string `json:"checks,omitempty"`
	// Speeds are AFK's benches of this engine's models (afk local bench).
	Speeds        []string `json:"speeds,omitempty"`
	CanStop       bool     `json:"can_stop"`
	SystemService bool     `json:"system_service"`
	UserService   bool     `json:"user_service"`
	UserServiceOn bool     `json:"user_service_on"`
}

func describeEngine(in localengine.Info) engineText { return describeEngineOn(in, runtime.GOOS) }

// describeEngineOn is describeEngine for the named OS, which picks the
// vendor's update command.
func describeEngineOn(in localengine.Info, goos string) engineText {
	man, _ := localengine.Lookup(in.Name)
	t := engineText{Name: in.Name, Display: in.Display, Installed: in.Installed, Running: in.Running,
		InstalledText: engineInstalled(in), Server: engineRunning(in), Notes: in.Notes,
		UserService: man.UserService, CanStop: in.Proc != nil || in.Started || (in.Service != nil && in.Service.ByAFK && in.Service.Active),
		SystemService: in.Service != nil && in.Service.Scope == "system"}
	if in.Installed {
		t.Program = in.Path
		if note, ok := engineUpdateLeftToYou(man, in, goos); ok {
			t.UpdateHint = note
		}
		t.RemoveHint = engineRemoveLeftToYou(man, in)
	}
	if b := in.Build; b != nil {
		t.Build = localengine.BackendName(b.Backend) + " build: " + b.Why
		if b.Installed != "" && b.Installed != b.Backend {
			t.Build += "; the installer's files point to the " + localengine.BackendName(b.Installed) + " build here"
		} else if b.Installed != "" {
			t.Build += " (the installer's files point to that build here)"
		}
	}
	if s := in.Service; s != nil {
		st := "inactive"
		if s.Active {
			st = "active"
		}
		if s.Enabled && s.Scope == "system" {
			st += ", starts at boot"
		} else if s.Enabled {
			st += ", starts at log-in"
		}
		who := "the system's; AFK leaves it alone"
		if s.ByAFK {
			who = "AFK's"
			t.UserServiceOn = true
		} else if s.Scope == "user" {
			who = "yours"
		}
		t.Service = fmt.Sprintf("%s %s (%s, %s)", s.Scope, s.Unit, st, who)
	}
	if in.Running {
		t.API = engineAPI(in)
		t.Models = "none yet"
		if in.Unlisted {
			t.Models = "not read (see the note)"
		}
		if n := len(in.Models); n > 0 {
			t.Models = strings.Join(firstN(in.Models, 6), ", ")
			if n > 6 {
				t.Models += fmt.Sprintf(", … (%d in all)", n)
			}
		}
		if len(in.Embedding) > 0 {
			t.Embedding = strings.Join(in.Embedding, ", ")
		}
	}
	if in.Store != "" {
		t.Store = in.Store + " (" + in.StoreFrom + ")"
	}
	t.Next = engineNext(in)
	switch {
	case in.Installed:
	case strings.HasSuffix(t.Next, " shows how its vendor installs it"):
		t.Add = "shows"
	case strings.HasPrefix(t.Next, "afk local engine add "):
		t.Add = "installs"
	}
	if in.Installed && !in.Running {
		for _, b := range man.Bins {
			if b.Name == in.Bin && len(b.Serve) == 0 {
				t.StartHint = b.StartHint
			}
		}
	}
	return t
}

// engineChecks are the checks AFK kept for the engine's models, in words.
func engineChecks(e localengine.Env, in localengine.Info) []string {
	var out []string
	for _, c := range readChecks(e) {
		if c.Engine != in.Name || c.Model == "" {
			continue
		}
		out = append(out, c.Model+": "+c.text()+"; measured on this PC "+c.At.Local().Format("2006-01-02 15:04"))
	}
	sort.Strings(out)
	return out
}

// engineSpeeds are the benches AFK kept for the engine's models, in words.
func engineSpeeds(e localengine.Env, in localengine.Info) []string {
	var out []string
	for _, b := range readBenches(e) {
		if b.Engine != in.Name || b.Recipe != "" {
			continue
		}
		out = append(out, b.Model+": "+b.text())
	}
	sort.Strings(out)
	return out
}

// recipeSpeeds are the benches AFK kept for recipes, in words, by recipe.
func recipeSpeeds(e localengine.Env) map[string]string {
	out := map[string]string{}
	for _, b := range readBenches(e) {
		if b.Recipe != "" {
			out[b.Recipe] = b.text()
		}
	}
	return out
}

func engineRows(e localengine.Env, infos []localengine.Info) []tui.LocalEngineRow {
	out := make([]tui.LocalEngineRow, 0, len(infos))
	for _, in := range infos {
		d := describeEngine(in)
		d.Checks = engineChecks(e, in)
		d.Speeds = engineSpeeds(e, in)
		out = append(out, tui.LocalEngineRow{Name: d.Name, Display: d.Display, Installed: d.Installed, Running: d.Running,
			InstalledText: d.InstalledText, Program: d.Program, Build: d.Build, Service: d.Service, Server: d.Server,
			API: d.API, Models: d.Models, Embedding: d.Embedding, Store: d.Store, Next: d.Next, Notes: d.Notes, CanStop: d.CanStop,
			SystemService: d.SystemService, UserService: d.UserService, UserServiceOn: d.UserServiceOn, Checks: d.Checks, Speeds: d.Speeds})
	}
	return out
}

// localEngineURLCmd lists, adds or removes the addresses of engines of
// your own ([local] urls): servers AFK doesn't know by name, which it
// looks at for models beside the usual ports.
func localEngineURLCmd(argv []string, stdout, stderr io.Writer) int {
	home, _ := os.UserHomeDir()
	paths := config.PathsFor(home, os.Getenv)
	var have []string
	if f, err := config.Load(paths.Config); err == nil && f != nil {
		have = f.Local.URLs
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "afk local engine url: AFK's config can't be read; fix it first (afk config edit): %v\n", err)
		return 1
	}
	switch {
	case len(argv) == 0:
		if len(have) == 0 {
			fmt.Fprintln(stdout, "No engine of your own is listed. afk local engine url add http://127.0.0.1:PORT adds one.")
			return 0
		}
		for _, u := range have {
			fmt.Fprintln(stdout, u)
		}
		fmt.Fprintln(stdout, "AFK looks at these beside the usual ports; the Usage tab's Gateways & local models view shows what answers.")
		return 0
	case len(argv) == 2 && (argv[0] == "add" || argv[0] == "rm" || argv[0] == "remove"):
	default:
		fmt.Fprintln(stderr, "usage: afk local engine url [add|rm <address>]")
		return 2
	}
	addr := strings.TrimRight(strings.TrimSpace(argv[1]), "/")
	// One address: a scheme, a host and a port, and nothing after them
	// (AFK adds /v1/... itself).
	// Removing takes whatever is listed, also an address with a path
	// that was put in the config by hand.
	if u, err := url.Parse(addr); argv[0] == "add" && (err != nil || strings.HasPrefix(addr, "-") || strings.ContainsAny(addr, ", \t") || u.Host == "" ||
		u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil) {
		fmt.Fprintf(stderr, "afk local engine url: %q isn't an address like http://127.0.0.1:8081 (no path after the port: AFK adds /v1 itself)\n", argv[1])
		return 2
	}
	next := slices.Clone(have)
	said := ""
	// localhost and 127.0.0.1 are one server, and a / at the end
	// changes nothing.
	same := func(u string) string {
		return strings.Replace(strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/")), "//localhost", "//127.0.0.1", 1)
	}
	at := slices.IndexFunc(have, func(u string) bool { return same(u) == same(addr) })
	if argv[0] == "add" {
		if at >= 0 {
			fmt.Fprintf(stdout, "%s is listed already.\n", have[at])
			return 0
		}
		next = append(next, addr)
		said = "AFK looks for an engine at " + addr + " from now on. Its models are routed to when it has the Messages API; the Usage tab's Gateways & local models view shows what answers."
	} else {
		if at < 0 {
			fmt.Fprintf(stderr, "afk local engine url: %s isn't listed\n", addr)
			return 1
		}
		next = slices.Delete(next, at, at+1)
		said = "AFK no longer looks at " + have[at] + "."
	}
	// config.toml refuses an address that isn't on this machine.
	if _, err := config.SetKey(paths, "local.urls", strings.Join(next, ","), false); err != nil {
		fmt.Fprintf(stderr, "afk local engine url: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, said)
	return 0
}
