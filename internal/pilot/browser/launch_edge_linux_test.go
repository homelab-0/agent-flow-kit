package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// refusedLaunch wants an error that names no file or socket and quotes nothing.
func refusedLaunch(t *testing.T, b *Browser, err error) {
	t.Helper()
	if b != nil {
		b.Close()
	}
	if b != nil || err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "/") {
		t.Errorf("launched %v: %v", b != nil, err)
	}
}

// Hyprland may have taken the rule although the request for it failed.
func TestFailedRule(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answer   func(request string) string
		requests int
	}{
		{"no answer", func(string) string { return "" }, 3},
		{"refused", func(string) string { return "private" }, 3},
		{"half accepted", func(request string) string {
			if strings.Contains(request, "no_initial_focus on") {
				return "ok"
			}
			return "private"
		}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, "")
			stop := hyprlandPeer(t, func(request string) []byte { return []byte(tc.answer(request)) })
			b, err := Launch(t.Context(), Config{})
			refusedLaunch(t, b, err)
			got := stop()
			if undone(t, got); len(got) != tc.requests || commands() != nil {
				t.Errorf("sent %q, requests: %q", commands(), got)
			}
		})
	}
}

// Stop can arrive while Hyprland is still working on the rule. The rule must go
// without the cancelled context, and a stuck compositor must not hold up Stop for long.
func TestInterruptedRule(t *testing.T) {
	for name, stuck := range map[string]bool{"working": false, "stuck": true} {
		t.Run(name, func(t *testing.T) {
			commands := standIn(t, "")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop := hyprlandPeer(t, func(request string) []byte {
				if cancel(); stuck || !ruleOff.MatchString(request) {
					return nil
				}
				return []byte("ok")
			})
			done := make(chan error, 1)
			go func() { _, err := Launch(ctx, Config{}); done <- err }()
			if err := receive(t, done); err != context.Canceled {
				t.Error("not reported as cancelled:", err)
			}
			got := stop()
			if undone(t, got); len(got) != 2 || commands() != nil {
				t.Errorf("sent %q, requests: %q", commands(), got)
			}
		})
	}
}

// A Sway that breaks off, answers with something else or not at all gets no browser. The
// socket's own error would name the path after a time limit.
func TestUnreadableSwayRule(t *testing.T) {
	for name, reply := range map[string]string{
		"nothing": "", "cut short": "i3-ipc", "not JSON": swayBody("private"), "not a list": swayBody(`{"success":"private"}`),
		"refused": swayBody(`[{"success":false,"error":"private"}]`), "stuck": "",
	} {
		t.Run(name, func(t *testing.T) {
			commands := standIn(t, "")
			answer := swayAlways(reply)
			if name == "stuck" {
				answer = func(string) []byte { return nil }
			}
			path, stop := desktopPeer(t, answer)
			t.Setenv("SWAYSOCK", path)
			b, err := Launch(t.Context(), Config{})
			if refusedLaunch(t, b, err); len(stop()) != 1 || commands() != nil {
				t.Errorf("sent %q", commands())
			}
			// Now nobody listens there.
			b, err = Launch(t.Context(), Config{})
			refusedLaunch(t, b, err)
		})
	}
}

// Sway gives the first window on an empty workspace focus in spite of the rule. Only a
// tree that proves there was nothing to take it from excuses that.
func TestFocusNeedsAProvenEmptyWorkspace(t *testing.T) {
	const (
		empty = `{"type":"workspace","focused":true,"nodes":[],"floating_nodes":[]}`
		busy  = `{"type":"workspace","focused":false,"nodes":[{"type":"con","app_id":"other","visible":true,"focused":%s,"nodes":[],"floating_nodes":[]}],"floating_nodes":[]}`
	)
	root := func(workspaces ...string) string {
		return `{"type":"root","focused":false,"nodes":[{"type":"output","focused":false,"nodes":[` + strings.Join(workspaces, ",") + `]}]}`
	}
	rule := regexp.MustCompile(`"\^(afk-pilot-[0-9a-f]{16})\$"`)
	for _, tc := range []struct {
		name, before string
		focused, ok  bool // the new window has focus, and Launch accepts it
	}{
		{"empty workspace", root(empty), true, true},
		{"empty beside a busy one", root(empty, fmt.Sprintf(busy, "false")), true, true},
		{"unusable but no focus taken", "null", false, true},
		{"another application", root(fmt.Sprintf(busy, "true")), true, false},
		{"another application too", root(empty, fmt.Sprintf(busy, "true")), true, false},
		{"another one unknown", root(empty, fmt.Sprintf(busy, "null")), true, false},
		{"two focused workspaces", root(empty, empty), true, false},
		{"focus unknown", root(`{"type":"workspace","nodes":[],"floating_nodes":[]}`), true, false},
		{"windows unknown", root(`{"type":"workspace","focused":true,"floating_nodes":[]}`), true, false},
		{"floating windows unknown", root(`{"type":"workspace","focused":true,"nodes":[]}`), true, false},
		{"root without type", strings.Replace(root(empty), `"type":"root",`, "", 1), true, false},
		{"workspace as root", empty, true, false},
		{"root as child", root(empty, `{"type":"root","focused":false,"nodes":[]}`), true, false},
		{"child without type", root(empty, `{"focused":false,"nodes":[]}`), true, false},
		{"null child", root(empty, "null"), true, false},
		{"null", "null", true, false},
		{"not JSON", "no", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, "")
			app, trees := "", 0
			path, _ := desktopPeer(t, func(request string) []byte {
				reply := `[{"success":true}]`
				if name := rule.FindStringSubmatch(request); name != nil {
					app = name[1]
				} else if trees++; trees == 1 {
					reply = tc.before
				} else {
					reply = swayTree(fmt.Sprintf(`{"type":"con","app_id":%q,"visible":true,"focused":%v}`, app, tc.focused), "")
				}
				return swayAlways(swayBody(reply))(request)
			})
			t.Setenv("SWAYSOCK", path)
			b, err := Launch(t.Context(), Config{})
			if b != nil {
				b.Close()
			}
			if (err == nil) != tc.ok || err != nil && !errors.Is(err, errFocus) {
				t.Error(err)
			}
			if !slices.Equal(commands(), launchCommands) {
				t.Errorf("sent %q", commands())
			}
		})
	}
}

// Every check can be the one that refuses. Nothing at all happens after it, but what
// was already done is undone.
func TestLaunchAsksBeforeEachStep(t *testing.T) {
	over := errors.New("no longer allowed")
	try := func(t *testing.T, at int, ends bool) (checks int) {
		commands := standIn(t, "")
		stop := hyprlandPeer(t, deskShows(unfocused))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var sent []string // when it refused
		b, err := Launch(turn.WithCheck(ctx, func() error {
			if checks++; checks != at {
				return nil
			}
			if sent = commands(); ends {
				cancel()
			}
			return over
		}), Config{})
		requests := stop()
		if at == 0 {
			if err != nil {
				t.Fatal(err)
			}
			b.Close()
			return checks
		}
		refusedLaunch(t, b, err)
		if ends && err != context.Canceled || !ends && !errors.Is(err, over) || checks != at {
			t.Errorf("after %d checks: %v", checks, err)
		}
		if got := commands(); !slices.Equal(got, sent) || len(got) > len(launchCommands) || !slices.Equal(got, launchCommands[:len(got)]) {
			t.Errorf("sent %q, and before the refusal %q", got, sent)
		}
		if at <= 2 && commands() != nil { // the rule or the start was refused
			t.Error("started after the refusal")
		}
		if at == 1 {
			if len(requests) != 0 {
				t.Errorf("asked %q", requests)
			}
			return checks
		}
		undone(t, requests)
		return checks
	}
	all := 0
	t.Run("allowed", func(t *testing.T) { all = try(t, 0, false) })
	if all < len(launchCommands)+3 { // the rule, the start, each command and the window
		t.Fatalf("only %d checks", all)
	}
	for at := 1; at <= all; at++ {
		for _, ends := range []bool{false, true} {
			t.Run(fmt.Sprint(at, ends), func(t *testing.T) { try(t, at, ends) })
		}
	}
}

// Speech holds the start. Permission can still end then.
func TestLaunchWaitsForSpeech(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelled), func(t *testing.T) {
			commands := standIn(t, "")
			stop := hyprlandPeer(t, deskShows(unfocused))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, hold := turn.New(ctx)
			hold.Set(true)
			done := make(chan error, 1)
			go func() {
				b, err := Launch(ctx, Config{})
				if b != nil {
					b.Close()
				}
				done <- err
			}()
			eventually(t, func() bool { return running("browser.(*Browser).start(", "turn.askOnce(") })
			if commands() != nil {
				t.Error("started during speech")
			}
			var want error
			if cancelled {
				want = context.Canceled
				cancel()
			} else {
				hold.Set(false)
			}
			if err := receive(t, done); err != want {
				t.Error(err)
			}
			undone(t, stop())
			if (commands() == nil) != cancelled {
				t.Errorf("sent %q", commands())
			}
		})
	}
}

// A page without one of its restrictions is not used.
func TestEachRestrictionIsNeeded(t *testing.T) {
	for i, line := range launchCommands {
		method := strings.Fields(line)[1]
		t.Run(fmt.Sprint(i), func(t *testing.T) { // the method would make the socket's path too long
			commands := standIn(t, "refuse "+method)
			stop := hyprlandPeer(t, deskShows(unfocused))
			b, err := Launch(t.Context(), Config{})
			refusedLaunch(t, b, err)
			if !errors.Is(err, errProtocol) || !slices.Equal(commands(), launchCommands[:i+1]) {
				t.Errorf("%s: %v, sent %q", method, err, commands())
			}
			undone(t, stop())
		})
	}
}

// Stop ends a launch that waits for an answer, and so does the time limit.
func TestStuckLaunch(t *testing.T) {
	for name, method := range map[string]string{"first": "Browser.setDownloadBehavior", "page": "Target.setAutoAttach", "last": "Runtime.runIfWaitingForDebugger"} {
		t.Run(name, func(t *testing.T) {
			commands := standIn(t, "ignore "+method)
			stop := hyprlandPeer(t, deskShows(unfocused))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := Launch(ctx, Config{}); done <- err }()
			eventually(t, func() bool {
				got := commands()
				return len(got) > 0 && strings.Contains(got[len(got)-1], method)
			})
			cancel()
			if err := receive(t, done); err != context.Canceled {
				t.Error(err)
			}
			undone(t, stop())
		})
	}
	slow := launchError(t.Context(), denial{context.DeadlineExceeded}, ErrLeftover)
	if errors.Is(slow, context.DeadlineExceeded) || !errors.Is(slow, ErrLeftover) || !strings.Contains(slow.Error(), "in time") {
		t.Error(slow)
	}
}

// Files that cannot be deleted are reported together with the reason, whether or not
// the browser had started. The end of the context does not hide them.
func TestLaunchReportsLeftovers(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can delete the file")
	}
	over := errors.New("no longer allowed")
	for _, tc := range []struct {
		name string
		at   int // the check that refuses
		ends bool
		want error
	}{
		{"before", 2, false, over},
		{"before, ended", 2, true, context.Canceled},
		{"after", 4, false, over},
		{"after, ended", 4, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := standIn(t, "")
			stop := hyprlandPeer(t, deskShows(unfocused))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			checks, locked := 0, ""
			b, err := Launch(turn.WithCheck(ctx, func() error {
				if checks++; checks < tc.at {
					return nil
				}
				if found, _ := filepath.Glob(filepath.Join(os.TempDir(), "*", "profile", "Default")); len(found) == 1 {
					locked = found[0]
				}
				if err := os.Chmod(locked, 0o500); err != nil {
					t.Error(err)
				}
				if tc.ends {
					cancel()
				}
				return over
			}), Config{})
			refusedLaunch(t, b, err)
			if !errors.Is(err, tc.want) || !errors.Is(err, ErrLeftover) {
				t.Error(err)
			}
			if (commands() != nil) != (tc.at > 2) {
				t.Errorf("sent %q", commands())
			}
			undone(t, stop())
			dir := filepath.Dir(filepath.Dir(locked))
			if err := errors.Join(os.Chmod(locked, 0o700), os.RemoveAll(dir)); err != nil {
				t.Error(err)
			}
		})
	}
}

// The window can take a while. Each look counts, not only the first.
func TestLateWindow(t *testing.T) {
	const none = `[]`
	for _, tc := range []struct {
		name string
		then string // what the third look shows
		want string
	}{
		{"opened", unfocused, ""},
		{"took focus", `"mapped":true,"visible":true,"focusHistoryID":0`, errFocus.Error()},
		{"two windows", unfocused + `},{"class":"%[1]s",` + unfocused, ErrAmbiguous.Error()},
		{"not JSON", `private`, errDesk.Error()},
		{"wrong kind", `"mapped":"private"`, errDesk.Error()},
		{"no answer", "", errDesk.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			standIn(t, "")
			looks, app := 0, ""
			stop := hyprlandPeer(t, func(request string) []byte {
				if on := ruleOn.FindStringSubmatch(request); on != nil {
					app = on[1]
				}
				if request != "j/clients" {
					return []byte("ok")
				}
				if looks++; looks < 3 {
					return []byte(none)
				}
				if tc.then == "" {
					return []byte{}
				}
				return []byte(`[{"class":"` + app + `",` + strings.ReplaceAll(tc.then, "%[1]s", app) + `}]`)
			})
			b, err := Launch(t.Context(), Config{})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				b.Close()
			} else if refusedLaunch(t, b, err); err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Error(err)
			}
			undone(t, stop())
			if looks != 3 {
				t.Errorf("%d looks", looks)
			}
		})
	}
}

// Permission can end, or the browser, while no window has opened yet.
func TestWindowThatNeverOpens(t *testing.T) {
	over := errors.New("no longer allowed")
	for name, want := range map[string]error{"permission": over, "exit": ErrClosed} {
		t.Run(name, func(t *testing.T) {
			commands := standIn(t, "")
			var refuse atomic.Bool
			var looks atomic.Int32
			stop := hyprlandPeer(t, func(request string) []byte {
				if request != "j/clients" {
					return []byte("ok")
				}
				if looks.Add(1) == 3 {
					refuse.Store(name == "permission")
					if name == "exit" {
						killStandIns(t)
					}
				}
				return []byte("[]")
			})
			b, err := Launch(turn.WithCheck(t.Context(), func() error {
				if refuse.Load() {
					return over
				}
				return nil
			}), Config{})
			if refusedLaunch(t, b, err); !errors.Is(err, want) || !slices.Equal(commands(), launchCommands) {
				t.Errorf("%v, sent %q", err, commands())
			}
			got := stop()
			if got[len(got)-1] == "j/clients" { // asked while the browser was being closed
				got = got[:len(got)-1]
			}
			undone(t, got)
		})
	}
}

// killStandIns ends the browser that this test has started, found by its profile.
func killStandIns(t *testing.T) {
	t.Helper()
	mine, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, file := range mine {
		data, _ := os.ReadFile(file)
		if strings.HasPrefix(string(data), binaries[0]+"\x00") && strings.Contains(string(data), os.TempDir()) {
			var pid int
			if _, err := fmt.Sscanf(file, "/proc/%d/", &pid); err != nil || syscall.Kill(pid, syscall.SIGKILL) != nil {
				t.Errorf("could not end %s", file)
			}
		}
	}
}

// The profile stays where it was made, whatever folder AFK or the browser is in.
func TestRelativeTemporaryFolder(t *testing.T) {
	standIn(t, "")
	stop := hyprlandPeer(t, deskShows(unfocused))
	temp := os.Getenv("TMPDIR")
	t.Chdir(temp)
	t.Setenv("TMPDIR", ".")
	b, err := Launch(t.Context(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir("/")
	if filepath.Dir(b.dir) != temp || !slices.Contains(b.cmd.Args, "--user-data-dir="+filepath.Join(b.dir, "profile")) {
		t.Errorf("%s in %s, started with %q", b.dir, temp, b.cmd.Args)
	}
	if err := b.Cleanup(); err != nil {
		t.Error(err)
	}
	undone(t, stop())
}

// Without a private folder nothing starts, and the error does not say where it was.
func TestNoPrivateFolder(t *testing.T) {
	commands := standIn(t, "")
	stop := hyprlandPeer(t, deskShows(unfocused))
	t.Setenv("TMPDIR", filepath.Join(os.Getenv("TMPDIR"), "private"))
	b, err := Launch(t.Context(), Config{})
	if refusedLaunch(t, b, err); !errors.Is(err, syscall.ENOENT) || commands() != nil {
		t.Errorf("%v, sent %q", err, commands())
	}
	undone(t, stop())
}

// A reply that doesn't settle where the window is, or whether it has focus, stops both
// an action and a launch. It must not read as a hidden window, which the person would
// be asked to bring into view.
func TestUnclearWindowIsRefused(t *testing.T) {
	const good = `{"type":"con","app_id":"app","visible":true,"focused":false}`
	for name, tree := range map[string]string{
		"focus unknown":      swayTree(`{"type":"con","app_id":"app","visible":true}`, ""),
		"visibility unknown": swayTree(`{"type":"con","app_id":"app","focused":false}`, ""),
		"two windows":        swayTree(good, good),
		"no tree":            "null",
	} {
		t.Run(name, func(t *testing.T) {
			b, p := fake(t, nil)
			path, _ := desktopPeer(t, swayAlways(swayBody(tree)))
			desk := b.desk
			b.desk = sway(path)
			t.Cleanup(func() { b.desk = desk })
			if err := b.Home(t.Context()); err == nil || errors.Is(err, ErrHidden) || len(p.commands()) != 0 {
				t.Errorf("action: %v, sent %v", err, p.commands())
			}
			close(b.ready)
			if err := b.attach(t.Context(), true); err == nil || errors.Is(err, ErrHidden) {
				t.Error("launch:", err)
			}
		})
	}
}

// outOfTime is a context whose end counts as its time limit. A test can then choose the
// moment, which a short real limit would leave to the speed of the machine.
type outOfTime struct{ context.Context }

func (c outOfTime) Err() error {
	if c.Context.Err() == nil {
		return nil
	}
	return context.DeadlineExceeded
}

// Closing the socket is how a cancelled request ends. The caller must see the
// cancellation or the time limit, not the closed socket. Both come here while the
// compositor has the request for the windows, however long the way there took.
func TestInterruptedWindowCheck(t *testing.T) {
	for name, desk := range map[string]struct {
		at      func(path string) compositor
		request string
	}{
		"sway":     {func(path string) compositor { return sway(path) }, swayReply("i3-ipc", 0, 4, "")},
		"hyprland": {func(path string) compositor { return hyprland(path) }, "j/clients"},
	} {
		for check, run := range map[string]func(*Browser, context.Context) error{
			"action": (*Browser).visible,
			"launch": func(b *Browser, ctx context.Context) error { return b.attach(ctx, false) },
		} {
			t.Run(name+" "+check, func(t *testing.T) {
				b, _ := fake(t, nil)
				close(b.ready)
				for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
					ctx, cancel := context.WithTimeout(t.Context(), limit) // only if nothing is asked
					defer cancel()
					path, stop := desktopPeer(t, func(string) []byte { cancel(); return nil })
					b.desk = desk.at(path)
					if want == context.DeadlineExceeded {
						ctx = outOfTime{ctx}
					}
					if err := run(b, ctx); err != want {
						t.Errorf("%v, not %v", err, want)
					}
					if got := stop(); !slices.Equal(got, []string{desk.request}) {
						t.Errorf("%v: asked %q", want, got)
					}
				}
				b.desk = fakeDesk{restored: make(chan string, 8)} // which Close can restore at once
			})
		}
	}
}
