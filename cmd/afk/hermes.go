package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const hermesUsage = `afk hermes — use AFK from Hermes Agent

  afk hermes [status] [--json]
  afk hermes connect [--dir <folder>] [--mode <mode>] [--keep-logins] [-y]

status says whether Hermes is installed, whether it has AFK as an MCP
server, and whether it takes over Claude Code's and Codex's logins.

connect makes the changes with Hermes's own commands, after showing them
and asking:
  hermes mcp add afk --command <afk> --args mcp serve [--dir ...] [--mode ...]
      Hermes can then hand tasks to your CLIs (run, run_result, route,
      usage, second_opinion), each on its own sign-in.
  hermes config set auth.adopt_external_logins false
      Hermes otherwise reads Claude Code's and Codex's saved logins and
      refreshes them itself. Their refresh tokens work once, so the CLI's
      own copy stops working. --keep-logins leaves this setting alone.

--dir and --mode are afk mcp serve's: where runs work (default: this
folder) and what they may do there (read-only by default).
`

// hermesOps is what afk hermes needs from the machine, so tests can
// stand in for it.
type hermesOps struct {
	lookPath func(string) (string, error)
	// run runs a hermes command with stdin as its input and gives its
	// stdout, its stderr and its exit code.
	run   func(ctx context.Context, argv []string, stdin string) (hermesOut, int, error)
	self  func() (string, error)
	cwd   string
	isTTY bool
	in    io.Reader
}

func defaultHermesOps() hermesOps {
	cwd, _ := os.Getwd()
	fi, _ := os.Stdin.Stat()
	return hermesOps{
		lookPath: exec.LookPath,
		run: func(ctx context.Context, argv []string, stdin string) (hermesOut, int, error) {
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			cmd.Stdin = strings.NewReader(stdin)
			var out, errOut strings.Builder
			cmd.Stdout, cmd.Stderr = &out, &errOut
			err := cmd.Run()
			o := hermesOut{out.String(), errOut.String()}
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return o, ee.ExitCode(), nil
			}
			return o, 0, err
		},
		self:  os.Executable,
		cwd:   cwd,
		isTTY: fi != nil && fi.Mode()&os.ModeCharDevice != 0,
		in:    os.Stdin,
	}
}

// hermesOut is what a hermes command printed.
type hermesOut struct{ stdout, stderr string }

func isHermesCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "hermes" {
		return false
	}
	if len(argv) == 1 || strings.HasPrefix(argv[1], "-") {
		return true
	}
	return slices.Contains([]string{"status", "connect", "help"}, argv[1])
}

func hermesCmd(argv []string, stdout, stderr io.Writer) int {
	return hermesRun(defaultHermesOps(), argv, stdout, stderr)
}

// hermesState is what afk hermes status finds.
type hermesState struct {
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	// Home is HERMES_HOME when it is set: the Hermes this looked at.
	Home string `json:"hermes_home,omitempty"`
	// MCP says Hermes has an MCP server called afk; MCPOff that it is
	// switched off there.
	MCP    bool `json:"afk_mcp_server"`
	MCPOff bool `json:"afk_mcp_server_disabled,omitempty"`
	// AdoptsLogins says Hermes takes over Claude Code's and Codex's
	// logins (auth.adopt_external_logins, true when unset). Unknown when
	// Hermes didn't answer.
	AdoptsLogins *bool  `json:"adopts_cli_logins"`
	Problem      string `json:"problem,omitempty"`
	// listFailed says hermes mcp list didn't answer, so MCP is a guess.
	listFailed bool
}

func hermesRun(o hermesOps, argv []string, stdout, stderr io.Writer) int {
	verb := "status"
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		verb, argv = argv[0], argv[1:]
	}
	if verb == "help" || slices.Contains(argv, "-h") || slices.Contains(argv, "--help") {
		fmt.Fprint(stdout, hermesUsage)
		return 0
	}
	switch verb {
	case "status":
		asJSON := false
		for _, a := range argv {
			if a != "--json" {
				fmt.Fprintf(stderr, "afk hermes status: unknown option %q\n", a)
				return 2
			}
			asJSON = true
		}
		st := hermesFind(o)
		if asJSON {
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Fprintln(stdout, string(b))
			return 0
		}
		fmt.Fprint(stdout, hermesStatusText(st))
		return 0
	case "connect":
		return hermesConnect(o, argv, stdout, stderr)
	}
	fmt.Fprintf(stderr, "afk hermes: unknown command %q (afk hermes --help)\n", verb)
	return 2
}

func hermesFind(o hermesOps) hermesState {
	var st hermesState
	p, err := o.lookPath("hermes")
	if err != nil {
		return st
	}
	st.Installed, st.Path, st.Home = true, p, os.Getenv("HERMES_HOME")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, code, err := o.run(ctx, []string{p, "mcp", "list", "--json"}, "")
	if err != nil || code != 0 {
		st.Problem, st.listFailed = "hermes mcp list failed: "+hermesErr(out, err), true
	} else {
		st.MCP, st.MCPOff = hermesListsAFK(out.stdout)
	}
	out, code, err = o.run(ctx, []string{p, "config", "get", "auth.adopt_external_logins", "--json"}, "")
	if err != nil || code != 0 {
		if st.Problem == "" {
			st.Problem = "hermes config get failed: " + hermesErr(out, err)
		}
		return st
	}
	st.AdoptsLogins = hermesAdopts(out.stdout)
	return st
}

// hermesErr is the first line of what a failed hermes command said,
// stderr first.
func hermesErr(out hermesOut, err error) string {
	if err != nil {
		return err.Error()
	}
	for _, t := range []string{out.stderr, out.stdout} {
		if t = strings.TrimSpace(t); t != "" {
			l, _, _ := strings.Cut(t, "\n")
			return strings.TrimSpace(l)
		}
	}
	return "no output"
}

// hermesListsAFK reads hermes mcp list --json, a list of {name,
// enabled}: whether there is a server called afk, and whether it is
// switched off. Without JSON (an older Hermes) a server called afk is a
// line whose first word is afk.
func hermesListsAFK(out string) (found, off bool) {
	var list []struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if t := strings.TrimSpace(out); strings.HasPrefix(t, "[") && json.Unmarshal([]byte(t), &list) == nil {
		for _, s := range list {
			if s.Name == "afk" {
				return true, s.Enabled != nil && !*s.Enabled
			}
		}
		return false, false
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(strings.Trim(sc.Text(), " │|•*-"))
		if len(f) > 0 && strings.Trim(f[0], ":") == "afk" {
			return true, false
		}
	}
	return false, false
}

// hermesAdopts reads hermes config get --json for the setting: Hermes
// adopts the logins unless it says false. JSON it can't read is unknown.
func hermesAdopts(out string) *bool {
	t := true
	// Hermes may print a notice before the value: the value is the
	// last line.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var v any
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &v); err != nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		v = m["value"]
	}
	switch x := v.(type) {
	case nil:
		return &t
	case bool:
		return &x
	case string:
		f := strings.EqualFold(x, "false")
		if f || strings.EqualFold(x, "true") {
			b := !f
			return &b
		}
	}
	return nil
}

func hermesStatusText(st hermesState) string {
	if !st.Installed {
		return "Hermes Agent: not found on PATH.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Hermes Agent: %s\n", st.Path)
	if st.Home != "" {
		fmt.Fprintf(&b, "  Hermes home (HERMES_HOME): %s\n", st.Home)
	}
	switch {
	case st.MCP && st.MCPOff:
		b.WriteString("  ! AFK as an MCP server: switched off (afk hermes connect switches it on)\n")
	case st.MCP:
		b.WriteString("  AFK as an MCP server: yes\n")
	default:
		b.WriteString("  AFK as an MCP server: no (afk hermes connect adds it)\n")
	}
	switch {
	case st.AdoptsLogins == nil:
		b.WriteString("  Takes over Claude Code's and Codex's logins: unknown\n")
	case *st.AdoptsLogins:
		b.WriteString("  ! Takes over Claude Code's and Codex's logins: yes. Hermes refreshes them itself and the CLIs' own copies stop working; afk hermes connect turns this off\n")
	default:
		b.WriteString("  Takes over Claude Code's and Codex's logins: no\n")
	}
	if st.Problem != "" {
		b.WriteString("  ! " + st.Problem + "\n")
	}
	return b.String()
}

func hermesConnect(o hermesOps, argv []string, stdout, stderr io.Writer) int {
	var dir, mode string
	yes, keep, dirMode := false, false, false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		next := func() (string, bool) {
			if i+1 >= len(argv) {
				fmt.Fprintf(stderr, "afk hermes connect: %s needs a value\n", a)
				return "", false
			}
			i++
			return argv[i], true
		}
		var ok bool
		switch a {
		case "--dir":
			if dir, ok = next(); !ok {
				return 2
			}
			dirMode = true
		case "--mode":
			if mode, ok = next(); !ok {
				return 2
			}
			dirMode = true
		case "-y", "--yes":
			yes = true
		case "--keep-logins":
			keep = true
		default:
			fmt.Fprintf(stderr, "afk hermes connect: unknown option %q (afk hermes --help)\n", a)
			return 2
		}
	}
	// afk mcp serve's own checks, so a bad flag fails here, not in Hermes.
	serveArgs := []string{"mcp", "serve"}
	if dir == "" && mode != "answer" {
		dir = o.cwd
		// afk mcp serve refuses to make the root of the disk its folder
		// unasked: so does connect.
		if dir != "" && filepath.Dir(dir) == dir {
			fmt.Fprintf(stderr, "afk hermes connect: you are in %s, the root of the disk; give runs a folder with --dir <folder>, or --mode answer for none\n", dir)
			return 2
		}
	}
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			fmt.Fprintf(stderr, "afk hermes connect: %v\n", err)
			return 2
		}
		dir = abs
	}
	if mode == "answer" {
		if dir != "" {
			fmt.Fprintln(stderr, "afk hermes connect: --mode answer runs with no folder; leave out --dir")
			return 2
		}
		dir = ""
	}
	if dir != "" {
		serveArgs = append(serveArgs, "--dir", dir)
	}
	if mode != "" {
		serveArgs = append(serveArgs, "--mode", mode)
	}
	if _, err := parseMCPServe(serveArgs[2:]); err != nil {
		fmt.Fprintf(stderr, "afk hermes connect: %v\n", err)
		return 2
	}
	st := hermesFind(o)
	if !st.Installed {
		fmt.Fprintln(stderr, "afk hermes connect: Hermes Agent (hermes) is not on PATH")
		return 1
	}
	if st.listFailed {
		// Without the list, an add could meet an afk already there and
		// Hermes's "overwrite?" prompt: stop instead of guessing.
		fmt.Fprintf(stderr, "afk hermes connect: %s\n", st.Problem)
		return 1
	}
	self, err := hermesSelf(o)
	if err != nil {
		fmt.Fprintf(stderr, "afk hermes connect: can't tell where afk is: %v\n", err)
		return 1
	}
	var steps [][]string
	if !st.MCP {
		steps = append(steps, append([]string{st.Path, "mcp", "add", "afk", "--command", self, "--args"}, serveArgs...))
	} else if st.MCPOff {
		steps = append(steps, []string{st.Path, "mcp", "enable", "afk"})
	}
	if !keep && (st.AdoptsLogins == nil || *st.AdoptsLogins) {
		steps = append(steps, []string{st.Path, "config", "set", "auth.adopt_external_logins", "false"})
	}
	kept := ""
	if st.MCP {
		kept = "Hermes already has an MCP server called afk; it is kept as it is."
		if dirMode {
			kept += " --dir and --mode apply only to a new one: hermes mcp remove afk, then connect again, to change them."
		}
	}
	if len(steps) == 0 {
		fmt.Fprintln(stdout, kept)
		if code := hermesTest(o, st.Path, stderr); code != 0 {
			return code
		}
		if st.AdoptsLogins != nil && !*st.AdoptsLogins {
			fmt.Fprintln(stdout, "Hermes reaches AFK and leaves your CLIs' logins alone. Nothing to do.")
		} else {
			fmt.Fprintln(stdout, "Hermes reaches AFK. Nothing to do (--keep-logins leaves Hermes's login setting as it is).")
		}
		return 0
	}
	fmt.Fprintln(stdout, "afk hermes connect will run:")
	for _, s := range steps {
		fmt.Fprintln(stdout, "  "+shellJoin(s))
	}
	if kept != "" {
		fmt.Fprintln(stdout, "("+kept+")")
	}
	if !yes {
		if !o.isTTY {
			fmt.Fprintln(stderr, "afk hermes connect: not in a terminal; pass -y to go ahead")
			return 2
		}
		fmt.Fprint(stdout, "Go ahead? [y/N] ")
		line, _ := bufio.NewReader(o.in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(stdout, "Nothing changed.")
			return 1
		}
	}
	for _, s := range steps {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		// hermes mcp add reaches the server, lists its tools and asks
		// "Enable all N tools? [Y/n/select]"; the y answers that.
		out, code, err := o.run(ctx, s, "y\n")
		cancel()
		if err != nil || code != 0 {
			fmt.Fprintf(stderr, "afk hermes connect: %s failed: %s\n", shellJoin(s[1:3]), hermesErr(out, err))
			return 1
		}
	}
	// hermes mcp add can exit 0 without saving, and the y above also
	// answers "save anyway?" when it can't reach the server: look again,
	// then have Hermes reach AFK.
	if !st.MCP {
		retry := shellJoin(append([]string{"hermes", "mcp", "add", "afk", "--command", self, "--args"}, serveArgs...))
		after := hermesFind(o)
		if after.listFailed {
			fmt.Fprintf(stderr, "afk hermes connect: can't check Hermes saved the afk MCP server: %s\n", after.Problem)
			return 1
		}
		if !after.MCP {
			fmt.Fprintf(stderr, "afk hermes connect: Hermes didn't save the afk MCP server; run %s to see why\n", retry)
			return 1
		}
		if after.MCPOff {
			// Saved switched off (hermes mcp add can save it that way when
			// it couldn't reach the server): switch it on.
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			out, code, err := o.run(ctx, []string{st.Path, "mcp", "enable", "afk"}, "y\n")
			cancel()
			if err != nil || code != 0 {
				fmt.Fprintf(stderr, "afk hermes connect: Hermes saved the afk MCP server switched off and hermes mcp enable afk failed: %s\n", hermesErr(out, err))
				return 1
			}
		}
	}
	if code := hermesTest(o, st.Path, stderr); code != 0 {
		return code
	}
	fmt.Fprintln(stdout, "Done. Restart Hermes's gateway (hermes gateway restart) if it is running, so it picks up the change.")
	return 0
}

// hermesTest has Hermes reach the afk MCP server.
func hermesTest(o hermesOps, hermes string, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, code, err := o.run(ctx, []string{hermes, "mcp", "test", "afk"}, "")
	if err != nil || code != 0 {
		fmt.Fprintf(stderr, "afk hermes connect: Hermes has the afk MCP server but can't reach it: %s\n(hermes mcp test afk tries again; hermes mcp remove afk takes it out)\n", hermesErr(out, err))
		return 1
	}
	return 0
}

// hermesSelf is the afk Hermes should start: the afk on PATH when it is
// this same program, since that path survives an upgrade (os.Executable
// gives the resolved, often versioned, file), else this program.
func hermesSelf(o hermesOps) (string, error) {
	self, err := o.self()
	if err != nil {
		return "", err
	}
	p, err := o.lookPath("afk")
	if err != nil {
		return self, nil
	}
	a, err1 := os.Stat(p)
	b, err2 := os.Stat(self)
	if err1 == nil && err2 == nil && os.SameFile(a, b) {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, nil
		}
	}
	return self, nil
}
