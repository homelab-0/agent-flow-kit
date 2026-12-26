package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// This test binary also plays Chromium. Launch starts it through a link in a private
// folder, which holds what it should do and the commands that it got.
func init() {
	if slices.Contains(os.Args, "--remote-debugging-pipe") {
		playChromium(filepath.Dir(os.Args[0]))
		os.Exit(0)
	}
}

// playChromium reports one page and accepts every command. The file "act" can name
// something else to do at one command.
func playChromium(dir string) {
	in, out := os.NewFile(3, "commands"), os.NewFile(4, "answers")
	log, err := os.OpenFile(filepath.Join(dir, "commands"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		os.Exit(1)
	}
	plan, _ := os.ReadFile(filepath.Join(dir, "act"))
	act, at, _ := strings.Cut(string(plan), " ")
	for r := bufio.NewReader(in); ; {
		data, err := r.ReadBytes(0)
		if err != nil {
			return
		}
		var f frame
		_ = json.Unmarshal(data[:len(data)-1], &f)
		session := "-"
		if f.Session != nil {
			session = *f.Session
		}
		_, _ = fmt.Fprintln(log, session, f.Method, string(f.Params))
		if f.Method == at {
			switch act {
			case "ignore":
				continue
			case "refuse":
				_, _ = fmt.Fprintf(out, "{\"id\":%d,%s}\x00", f.ID, refusal)
				continue
			case "sandbox":
				fmt.Fprintln(os.Stderr, "private: No usable sandbox! private")
				os.Exit(1)
			case "leave": // a descendant keeps the pipes open
				cmd := exec.Command("/bin/sleep", "60")
				cmd.ExtraFiles = []*os.File{in, out}
				_ = cmd.Start()
				os.Exit(1)
			case "hang": // without its pipes
				in.Close()
				out.Close()
				time.Sleep(time.Minute)
			}
		}
		if f.Method == "Target.setAutoAttach" {
			_, _ = fmt.Fprintf(out, attached+"\x00", "S", "main", "page")
		}
		_, _ = fmt.Fprintf(out, "{\"id\":%d,%s}\x00", f.ID, accepted)
	}
}

// standIn makes Launch start this test binary, away from this machine's desktop. The
// returned function lists the commands it got, as received does. In the end no process,
// pipe, goroutine or file of a browser may be left.
func standIn(t *testing.T, act string) func() []string {
	t.Helper()
	privateSession(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, temp := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)
	program := filepath.Join(dir, "chromium")
	if err := errors.Join(os.Symlink(self, program), os.WriteFile(filepath.Join(dir, "act"), []byte(act), 0o600)); err != nil {
		t.Fatal(err)
	}
	real, before := binaries, pipeCount(t)
	binaries = []string{program}
	t.Cleanup(func() {
		binaries = real
		if left, err := os.ReadDir(temp); err != nil || len(left) != 0 {
			t.Errorf("left behind: %v %v", left, err)
		}
		eventually(t, func() bool {
			return pipeCount(t) == before && !running("browser.(*conn).read(") && !running("browser.(*Browser).watch(")
		})
	})
	return func() []string {
		got, err := received(filepath.Join(dir, "commands"))
		if err != nil {
			t.Error(err)
		}
		return got
	}
}

// received lists the lines in the log of a stand-in, which opens it soon after it starts.
// Without a log it is nil. Without a command in the log it is empty, but not nil.
func received(log string) ([]string, error) {
	data, err := os.ReadFile(log)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case len(data) == 0:
		return []string{}, nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"), nil
}

// pipeCount is how many pipe ends this process has open.
func pipeCount(t *testing.T) (n int) {
	t.Helper()
	for _, link := range openFiles(t, os.Getpid()) {
		if strings.HasPrefix(link, "pipe:") {
			n++
		}
	}
	return n
}

func openFiles(t *testing.T, pid int) map[string]string {
	t.Helper()
	dir, links := fmt.Sprintf("/proc/%d/fd", pid), map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if link, err := os.Readlink(filepath.Join(dir, e.Name())); err == nil {
			links[e.Name()] = link
		}
	}
	return links
}

// unrunnable makes Launch find a file that cannot be started.
func unrunnable(t *testing.T) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "chromium")
	if err := os.WriteFile(file, []byte("not a program"), 0o700); err != nil {
		t.Fatal(err)
	}
	binaries = []string{file} // standIn restores it
}

// hyprlandPeer makes Launch find a scripted Hyprland. Keep test names short: they
// are part of the socket path, which the system limits to 107 bytes.
func hyprlandPeer(t *testing.T, answer func(request string) []byte) func() []string {
	t.Helper()
	path, stop := desktopPeer(t, answer)
	run := t.TempDir()
	if err := errors.Join(os.MkdirAll(filepath.Join(run, "hypr", "one"), 0o700),
		os.Symlink(path, filepath.Join(run, "hypr", "one", ".socket.sock"))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "one")
	return stop
}

const unfocused = `"mapped":true,"visible":true,"focusHistoryID":1`

// deskShows answers like a Hyprland that has the browser's window in this state.
func deskShows(state string) func(string) []byte {
	app := ""
	return func(request string) []byte {
		if on := ruleOn.FindStringSubmatch(request); on != nil {
			app = on[1]
		}
		if request == "j/clients" {
			return fmt.Appendf(nil, `[{"class":%q,%s}]`, app, state)
		}
		return []byte("ok")
	}
}

var (
	ruleOn  = regexp.MustCompile(`^/eval hl\.window_rule\(\{ name = "(afk-pilot-[0-9a-f]{16})", match = `)
	ruleOff = regexp.MustCompile(`^/eval hl\.window_rule\(\{ name = "(afk-pilot-[0-9a-f]{16})", enabled = false \}\)$`)
)

// undone wants the rule for one generated name first and its removal last. It
// returns the name.
func undone(t *testing.T, got []string) string {
	t.Helper()
	if len(got) < 2 {
		t.Fatalf("the rule was not turned off: %q", got)
	}
	on, off := ruleOn.FindStringSubmatch(got[0]), ruleOff.FindStringSubmatch(got[len(got)-1])
	if on == nil || off == nil || on[1] != off[1] {
		t.Fatalf("the rule was not turned off: %q", got)
	}
	if slices.ContainsFunc(got[:len(got)-1], ruleOff.MatchString) {
		t.Errorf("turned off early or twice: %q", got)
	}
	return on[1]
}

// launchCommands is everything that a blank page is told before anyone may use it.
var launchCommands = []string{
	`- Browser.setDownloadBehavior {"behavior":"deny","eventsEnabled":true}`,
	`- Target.setAutoAttach {"autoAttach":true,"filter":[{"type":"page"},{"exclude":true}],"flatten":true,"waitForDebuggerOnStart":true}`,
	`S Page.enable {}`,
	`S Network.enable {"maxResourceBufferSize":0,"maxTotalBufferSize":0}`,
	`S Network.setBypassServiceWorker {"bypass":true}`,
	`S Fetch.enable {"patterns":[{"resourceType":"Document","urlPattern":"*"}]}`,
	`S Page.setInterceptFileChooserDialog {"enabled":true}`,
	`S Emulation.setFocusEmulationEnabled {"enabled":true}`,
	`S Page.addScriptToEvaluateOnNewDocument {"source":"Object.defineProperty(window, 'open', {value: () =\u003e null})"}`,
	`S Runtime.runIfWaitingForDebugger {}`,
}

func TestLaunchedProcess(t *testing.T) {
	// Simulate a runner that left a pipe open across exec.
	var inherited [2]int
	if err := syscall.Pipe(inherited[:]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(inherited[0]) })
	t.Cleanup(func() { syscall.Close(inherited[1]) })
	var names []string
	for range 2 {
		commands := standIn(t, "")
		stop := hyprlandPeer(t, deskShows(unfocused))
		t.Setenv("WAYLAND_DISPLAY", "wayland-test")
		t.Setenv("AFK_TEST_SECRET", "private")
		b, err := Launch(t.Context(), Config{})
		if err != nil {
			t.Fatal(err)
		}
		pid, home, profile := b.cmd.Process.Pid, filepath.Join(b.dir, "home"), filepath.Join(b.dir, "profile")
		list := func(name string) []string {
			data, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, name))
			if err != nil {
				t.Fatal(err)
			}
			return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
		}
		if got, want := list("cmdline"), []string{binaries[0], "--remote-debugging-pipe", "--enable-automation",
			"--user-data-dir=" + profile, "--class=" + b.app, "--ozone-platform=wayland", "--mute-audio",
			"--deny-permission-prompts", "--password-store=basic", "--lang=en-US", "--no-first-run", "--no-default-browser-check",
			"--disable-extensions", "--disable-default-apps", "--disable-sync", "--disable-background-networking",
			"--disable-component-update", "--disable-domain-reliability", "--disable-breakpad", "--no-pings",
			"--disable-features=Translate,Prerender2,MediaRouter,OptimizationHints", "about:blank"}; !slices.Equal(got, want) {
			t.Errorf("arguments %q", got)
		}
		if got, want := list("environ"), []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + b.dir, "LANG=en_US.UTF-8",
			"DBUS_SESSION_BUS_ADDRESS=disabled:", "XDG_RUNTIME_DIR=" + os.Getenv("XDG_RUNTIME_DIR"), "WAYLAND_DISPLAY=wayland-test"}; !slices.Equal(got, want) {
			t.Errorf("environment %q", got)
		}
		resolved, err := filepath.EvalSymlinks(b.dir) // as /proc shows it, if TMPDIR leads through a link
		if err != nil {
			t.Fatal(err)
		}
		if dir, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err != nil || dir != filepath.Join(resolved, "home") {
			t.Errorf("working directory %q %v", dir, err)
		}
		if group, err := syscall.Getpgid(pid); err != nil || group != pid {
			t.Errorf("group %d of %d, %v", group, pid, err)
		}
		files := openFiles(t, pid)
		if files["0"] != os.DevNull || files["1"] != os.DevNull || files["2"] != filepath.Join(resolved, "log") {
			t.Errorf("standard files %q", files)
		}
		for fd, link := range files {
			if pipe := strings.HasPrefix(link, "pipe:"); pipe != (fd == "3" || fd == "4") || strings.HasPrefix(link, "socket:") {
				t.Errorf("file %s is %s", fd, link)
			}
		}
		for path, mode := range map[string]os.FileMode{b.dir: 0o700, home: 0o700, profile: 0o700,
			filepath.Join(profile, "Default", "Preferences"): 0o600, filepath.Join(b.dir, "log"): 0o600} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
				t.Errorf("%s: %v %v", path, info, err)
			}
		}
		var saved struct {
			Downloads int `json:"download_restrictions"`
			Profile   struct {
				Defaults map[string]int `json:"default_content_setting_values"`
			}
		}
		data, _ := os.ReadFile(filepath.Join(profile, "Default", "Preferences"))
		if err := json.Unmarshal(data, &saved); err != nil || saved.Downloads != 3 || len(saved.Profile.Defaults) != 7 {
			t.Errorf("preferences %+v %v", saved, err)
		}
		for name, value := range saved.Profile.Defaults {
			if value != 2 {
				t.Errorf("%s is not blocked", name)
			}
		}
		if got := commands(); !slices.Equal(got, launchCommands) {
			t.Errorf("sent %q", got)
		}
		select {
		case <-b.Done():
			t.Error("already closed")
		default:
		}
		if err := errors.Join(b.Cleanup(), b.Cleanup()); err != nil {
			t.Error(err)
		}
		receive(t, b.Done())
		names = append(names, undone(t, stop()))
	}
	if names[0] == names[1] {
		t.Errorf("the same name twice: %q", names)
	}
}

// Nothing is asked of the compositor, and nothing starts.
func TestLaunchRefusals(t *testing.T) {
	over := errors.New("no longer allowed")
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		cfg  Config
		path func(dir string) string // of the browser, if not the stand-in
		desk bool
		want string
	}{
		{"address", t.Context(), Config{SearchURL: "https://example.com/"}, nil, true, "Google or a loopback"},
		{"compositor", t.Context(), Config{}, nil, false, "needs Hyprland or Sway"},
		{"absent", t.Context(), Config{}, func(dir string) string { return filepath.Join(dir, "none") }, true, ErrNoChromium.Error()},
		{"folder", t.Context(), Config{}, func(dir string) string { return dir }, true, ErrNoChromium.Error()},
		{"plain file", t.Context(), Config{}, func(dir string) string {
			_ = os.WriteFile(filepath.Join(dir, "plain"), nil, 0o600)
			return filepath.Join(dir, "plain")
		}, true, ErrNoChromium.Error()},
		{"ended", ended, Config{}, nil, true, context.Canceled.Error()},
		{"permission", turn.WithCheck(t.Context(), func() error { return over }), Config{}, nil, true, over.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, "")
			stop := hyprlandPeer(t, deskShows(unfocused))
			if !tc.desk {
				t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")
			}
			if tc.path != nil {
				binaries = []string{tc.path(t.TempDir())}
			}
			if err := Available(); (err == nil) != (tc.desk && tc.path == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Error("available:", err)
			}
			if b, err := Launch(tc.ctx, tc.cfg); b != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Error(err)
			}
			if got := stop(); len(got) != 0 || commands() != nil {
				t.Errorf("asked %q, sent %q", got, commands())
			}
		})
	}
}

// Whatever ends first, the browser closes by itself and leaves nothing.
func TestLaunchedBrowserEnds(t *testing.T) {
	for _, act := range []string{"context", "sandbox", "leave", "hang"} {
		t.Run(act, func(t *testing.T) {
			standIn(t, act+" Test.now")
			stop := hyprlandPeer(t, deskShows(unfocused))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			b, err := Launch(ctx, Config{})
			if err != nil {
				t.Fatal(err)
			}
			if act == "context" {
				cancel()
			} else {
				b.conn.post("", "Test.now", nil)
			}
			receive(t, b.Done())
			receive(t, b.exited)
			eventually(t, func() bool { return !running("browser.(*Browser).watch(") }) // before anyone else calls Close
			undone(t, stop())
			if err := b.Cleanup(); err != nil {
				t.Error(err)
			}
			eventually(t, func() bool { return syscall.Kill(-b.cmd.Process.Pid, 0) == syscall.ESRCH })
		})
	}
}

// The rule also goes when the window takes focus or the browser does not start.
func TestRuleAfterLaunch(t *testing.T) {
	for _, tc := range []struct{ name, window, act, want string }{
		{"hidden", `"mapped":true,"visible":false,"focusHistoryID":1`, "", ""},
		{"took focus", `"mapped":true,"visible":true,"focusHistoryID":0`, "", "keyboard focus"},
		{"unknown", `"mapped":true,"focusHistoryID":1`, "", "report whether a window is visible"},
		{"not a program", unfocused, "", "exec format error"},
		{"no sandbox", unfocused, "sandbox Page.enable", "sandbox is unavailable"},
		{"exited", unfocused, "leave Target.setAutoAttach", "browser is closed"},
		{"hung up", unfocused, "hang Browser.setDownloadBehavior", "browser is closed"},
		{"refused", unfocused, "refuse Fetch.enable", "refused a command (Fetch.enable)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, tc.act)
			if tc.name == "not a program" {
				unrunnable(t)
			}
			stop := hyprlandPeer(t, deskShows(tc.window))
			b, err := Launch(t.Context(), Config{})
			if b != nil {
				b.Close()
			}
			if (err == nil) != (tc.want == "") || (b == nil) != (err != nil) ||
				err != nil && (!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "/")) {
				t.Error(err)
			}
			undone(t, stop())
			if (commands() == nil) != (tc.name == "not a program") {
				t.Errorf("sent %q", commands())
			}
		})
	}
}
