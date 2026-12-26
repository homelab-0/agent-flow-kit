package companion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests start the panel the way Run does, by looking up quickshell on
// PATH. All they can find there is a link to the test binary, so no real
// Quickshell runs and no window opens.

// launched is how the stand-in was started.
type launched struct {
	Args, Env []string
	Pid       int
}

// Both are next to the link. The launcher passes on no variable that could
// tell the stand-in what to do.
const (
	launchReport = "launched.json"
	launchMode   = "mode" // see init, or a mode of the fake panel
)

// A process started as quickshell first writes down how, and then becomes the
// fake panel of the other tests. It stays the same process, so run accepts its
// connection. This can't be done in TestMain, which gets its orders from
// variables that the launcher has to drop.
func init() {
	if filepath.Base(os.Args[0]) != "quickshell" {
		return
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "ERROR: stand-in:", err)
		os.Exit(9)
	}
	if !filepath.IsAbs(os.Args[0]) {
		fail(errors.New("not started by its full path")) // the report would end up here
	}
	bin, socket := filepath.Dir(os.Args[0]), os.Getenv("AFK_COMPANION_SOCKET")
	if len(os.Args) == 2 && os.Args[1] == "child" {
		c, err := net.Dial("unix", socket)
		if err != nil {
			fail(err)
		}
		fmt.Fprint(c, "shown\nstop\nstart 1\nallow 1\n")
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := c.Read(make([]byte, 1)); n != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
			fail(errors.New("the child was let in"))
		}
		os.Exit(0)
	}
	report, err := json.Marshal(launched{os.Args, os.Environ(), os.Getpid()})
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(filepath.Join(bin, launchReport), report, 0o600); err != nil {
		fail(err)
	}
	mode, err := os.ReadFile(filepath.Join(bin, launchMode))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fail(err)
	}
	switch string(mode) {
	case "other": // some other program, which knows nothing of a panel
		os.Exit(0)
	case "parent": // connects only through a child
		if out, err := exec.Command(os.Args[0], "child").CombinedOutput(); err != nil {
			fail(fmt.Errorf("%v: %s", err, out))
		}
		fail(errors.New("the child was refused"))
	}
	self, err := os.Executable()
	if err != nil {
		fail(err)
	}
	panel, _ := standIn("", socket)
	fail(syscall.Exec(self, []string{self}, append(panel.Env, "AFK_TEST_PANEL_MODE="+string(mode))))
}

// desktop replaces the whole environment with a made-up Wayland session, in
// which the folder it returns is all of PATH.
func desktop(t *testing.T) (bin string) {
	t.Helper()
	runtimeDir(t)
	runtime, temp, bin, home := os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), t.TempDir(), t.TempDir()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		t.Setenv(name, "") // puts it back after the test
		os.Unsetenv(name)
	}
	for name, value := range map[string]string{
		"XDG_RUNTIME_DIR": runtime, "PATH": bin, "HOME": home, "WAYLAND_DISPLAY": "wayland-test", "LC_ALL": "C",
		// None of these may reach the panel.
		"TMPDIR": temp, "ANTHROPIC_API_KEY": "not-a-key", "LD_LIBRARY_PATH": "/nowhere", "QML_IMPORT_PATH": "/nowhere", "QT_PLUGIN_PATH": "/nowhere",
		"QS_CONFIG_PATH": "/nowhere", "QT_QPA_PLATFORM": "xcb", "AFK_COMPANION_SOCKET": "/nowhere", "DISPLAY": ":none",
	} {
		t.Setenv(name, value)
	}
	return bin
}

// place writes a file into the PATH folder that desktop made.
func place(t *testing.T, bin, name, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bin, name), []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// install puts the stand-in on the PATH that desktop made.
func install(t *testing.T, bin, mode string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "quickshell")); err != nil {
		t.Fatal(err)
	}
	place(t, bin, launchMode, mode, 0o600)
}

// launch opens a panel with Run. If found is set, it goes through run instead,
// which does the same, and found gets the command between lookup and start.
func launch(t *testing.T, found func(s *session, cmd *exec.Cmd)) *session {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{views: make(chan View), actions: make(chan string, 100), cancel: cancel, done: make(chan struct{})}
	action := func(word string) { s.actions <- word }
	go func() {
		defer close(s.done)
		if found == nil {
			s.err = Run(ctx, s.views, action)
			return
		}
		s.err = run(ctx, s.views, action, func(dir, socket string) (*exec.Cmd, error) {
			cmd, err := quickshell(dir, socket)
			found(s, cmd)
			return cmd, err
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("the panel was not closed after the test")
		}
	})
	return s
}

// readLaunch waits for the stand-in to start.
func readLaunch(t *testing.T, bin string) launched {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		var l launched
		report, err := os.ReadFile(filepath.Join(bin, launchReport))
		if err == nil {
			err = json.Unmarshal(report, &l) // it can be half written
		}
		if err == nil {
			return l
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

func neverLaunched(t *testing.T, bin string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(bin, launchReport)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the stand-in was started: %v", err)
	}
}

func (l launched) gone(t *testing.T) {
	t.Helper()
	if err := syscall.Kill(l.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("the panel's process is still there: %v", err)
	}
}

// tempting is a view that offers all there is to press.
func tempting(script string) View {
	return with(terms(1), func(v *View) { v.ApprovalID, v.Approval, v.Transcript = 1, "send A", script })
}

func TestRunLaunchesQuickshell(t *testing.T) {
	bin := desktop(t)
	install(t, bin, "")
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	s := launch(t, nil)
	// The number of the terms on offer starts a session, once.
	s.send(t, with(terms(4), func(v *View) { v.Transcript = "start,start 3,start 5,start 4,start 4,allow 4,stop" }))
	s.want(t, "shown", "start 4", "stop")
	s.send(t, View{ApprovalID: 1, Approval: "send A", Transcript: "start 4,stale,whole?,allow,allow,decline,stop"})
	s.want(t, "mute", "allow 1", "stop") // mute: it can be allowed

	l := readLaunch(t, bin)
	if len(l.Args) != 4 {
		t.Fatalf("arguments: %q", l.Args)
	}
	config := l.Args[3]
	dir := filepath.Dir(config)
	if want := []string{filepath.Join(bin, "quickshell"), "--no-color", "--path", filepath.Join(dir, "shell.qml")}; !slices.Equal(l.Args, want) {
		t.Errorf("arguments: %q, want %q", l.Args, want)
	}
	if filepath.Dir(dir) != runtime {
		t.Errorf("%s is not in the runtime folder", dir)
	}
	if got, err := os.ReadFile(config); err != nil || !bytes.Equal(got, qml) || string(got) != panelSource {
		t.Errorf("the config is not the embedded panel: %d bytes, %v", len(got), err)
	}
	for path, want := range map[string]os.FileMode{dir: os.ModeDir | 0o700, config: 0o600} {
		if info, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if info.Mode() != want {
			t.Errorf("%s has mode %v, want %v", path, info.Mode(), want)
		}
	}
	want := []string{
		"AFK_COMPANION_SOCKET=" + filepath.Join(dir, "s"),
		"HOME=" + os.Getenv("HOME"),
		"LC_ALL=C",
		"PATH=" + bin,
		"QML_DISABLE_DISK_CACHE=1",
		"QS_DISABLE_CRASH_HANDLER=1",
		"QS_DISABLE_FILE_WATCHER=1",
		"QS_NO_RELOAD_POPUP=1",
		"QT_QPA_PLATFORM=wayland",
		"WAYLAND_DISPLAY=wayland-test",
		"XDG_RUNTIME_DIR=" + runtime,
	}
	if slices.Sort(l.Env); !slices.Equal(l.Env, want) {
		t.Errorf("environment:\n%q, want\n%q", l.Env, want)
	}

	// After the question the same terms need a new number.
	s.send(t, with(terms(4), func(v *View) { v.Transcript = "start 4,stop" }))
	s.want(t, "stop")
	s.send(t, with(terms(5), func(v *View) { v.Transcript = "start 5,stop" }))
	s.want(t, "start 5", "stop")
	// One answer for each question. Text that is cut can only be declined.
	s.send(t, View{ApprovalID: 2, Approval: "send B", Transcript: "stale,decline,allow,stop"})
	s.want(t, "decline 2", "stop")
	s.send(t, View{ApprovalID: 3, Approval: strings.Repeat("a", maxAsk+1), Transcript: "whole?,allow,decline,stop"})
	s.want(t, "unmute", "decline 3", "stop")

	s.cancel()
	if rest, err := s.result(t); err != nil || len(rest) != 0 {
		t.Errorf("%v, then %q", err, rest)
	}
	l.gone(t)
}

// The panel leaves when its connection closes. One that is stuck is killed.
func TestLaunchedPanelEndsWithTheSession(t *testing.T) {
	for name, script := range map[string]string{"leaves": "stop", "stuck": "stop,deaf"} {
		t.Run(name, func(t *testing.T) {
			install(t, desktop(t), "")
			s := launch(t, func(s *session, cmd *exec.Cmd) { s.panel = cmd })
			s.send(t, View{Transcript: script})
			s.want(t, "shown", "stop")
			s.cancel()
			if rest, err := s.result(t); err != nil || len(rest) != 0 {
				t.Errorf("%v, then %q", err, rest)
			}
			if state := s.state(t); name == "leaves" && !state.Success() || name == "stuck" && state.Exited() {
				t.Errorf("the panel ended with: %v", state)
			}
		})
	}
}

func TestLostQuickshellGivesItsReason(t *testing.T) {
	install(t, desktop(t), "")
	s := launch(t, nil)
	s.send(t, View{Transcript: "fail"})
	rest, err := s.result(t)
	if err == nil || !strings.HasSuffix(err.Error(), "ERROR: lost the screen") {
		t.Errorf("Run returned %v", err)
	}
	if !slices.Equal(rest, []string{"shown", "quit"}) {
		t.Errorf("got %q", rest)
	}
}

// Without a panel there is no session, and no action either.
func TestQuickshellThatCannotStart(t *testing.T) {
	const missing, broken = "needs Quickshell", "could not open the Pilot companion"
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, bin string)
		want    string
	}{
		"no display": {func(t *testing.T, bin string) {
			install(t, bin, "")
			t.Setenv("WAYLAND_DISPLAY", "")
		}, "needs a Wayland desktop"},
		"not installed": {func(*testing.T, string) {}, missing},
		"a folder": {func(t *testing.T, bin string) {
			if err := os.Mkdir(filepath.Join(bin, "quickshell"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, missing},
		"not executable": {func(t *testing.T, bin string) { place(t, bin, "quickshell", "", 0o600) }, missing},
		"relative folder": {func(t *testing.T, bin string) {
			install(t, bin, "")
			t.Chdir(filepath.Dir(bin))
			t.Setenv("PATH", filepath.Base(bin))
			t.Setenv("GODEBUG", "execerrdot=0") // Go would run it
		}, "relative folder in PATH"},
		"not a program":  {func(t *testing.T, bin string) { place(t, bin, "quickshell", "not a program", 0o700) }, broken},
		"no interpreter": {func(t *testing.T, bin string) { place(t, bin, "quickshell", "#!"+bin+"/none\n", 0o700) }, broken},
	} {
		t.Run(name, func(t *testing.T) {
			bin := desktop(t)
			tc.prepare(t, bin)
			s := launch(t, nil)
			s.send(t, tempting("start 1,allow,stop"))
			rest, err := s.result(t)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Run returned %v, want %q", err, tc.want)
			}
			if len(rest) != 0 {
				t.Errorf("got %q", rest)
			}
			neverLaunched(t, bin)
		})
	}
}

// A program that is not the panel can press nothing, not even through a child
// that knows the socket. The caller only hears that the panel is gone.
func TestWrongProgramIsNoPanel(t *testing.T) {
	for mode, want := range map[string]string{"other": "closed (exit status 0)", "parent": "ERROR: stand-in: the child was refused"} {
		t.Run(mode, func(t *testing.T) {
			bin := desktop(t)
			install(t, bin, mode)
			s := launch(t, nil)
			s.send(t, tempting(""))
			rest, err := s.result(t)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Run returned %v, want %q", err, want)
			}
			if !slices.Equal(rest, []string{"quit"}) {
				t.Errorf("got %q", rest)
			}
			readLaunch(t, bin).gone(t)
		})
	}
}

// A session that is cancelled before its panel is up ends without an action.
func TestCancelledStartup(t *testing.T) {
	t.Run("before the first view", func(t *testing.T) {
		bin := desktop(t)
		install(t, bin, "")
		for range 20 { // select picks at random
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			views := make(chan View, 1)
			views <- tempting("start 1,allow,stop")
			if err := Run(ctx, views, func(word string) { t.Errorf("action %q", word) }); err != nil {
				t.Error(err)
			}
		}
		neverLaunched(t, bin)
	})
	t.Run("before it is started", func(t *testing.T) {
		bin := desktop(t)
		install(t, bin, "")
		s := launch(t, func(s *session, cmd *exec.Cmd) {
			if cmd == nil {
				t.Error("the stand-in was not found")
			}
			s.cancel()
		})
		s.send(t, tempting("start 1,allow,stop"))
		if rest, err := s.result(t); err != nil || len(rest) != 0 {
			t.Errorf("%v, then %q", err, rest)
		}
		neverLaunched(t, bin)
	})
	t.Run("before it connects", func(t *testing.T) {
		bin := desktop(t)
		install(t, bin, "silent")
		s := launch(t, nil)
		s.send(t, tempting("start 1,allow,stop"))
		l := readLaunch(t, bin)
		s.cancel()
		if rest, err := s.result(t); err != nil || len(rest) != 0 {
			t.Errorf("%v, then %q", err, rest)
		}
		l.gone(t)
	})
}
