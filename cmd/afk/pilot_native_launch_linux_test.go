package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/browser"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/companion"
	"github.com/homelab-0/agent-flow-kit/internal/pilot/voice"
	"golang.org/x/sys/unix"
)

func TestPilotNativeLaunchCheck(t *testing.T) {
	const (
		wayland, sway, hyprland = "WAYLAND_DISPLAY", "SWAYSOCK", "HYPRLAND_INSTANCE_SIGNATURE"
		noBrowser               = "no Chromium or Chrome"
		noPanel                 = "Quickshell is not on PATH"
	)
	missing := &exec.Error{Name: "quickshell", Err: exec.ErrNotFound}
	relative := &exec.Error{Name: "quickshell", Err: exec.ErrDot}
	odd := errors.New("/home/someone/secret is not an absolute path")
	for name, test := range map[string]struct {
		set       []string // variables
		available error
		path      string // of quickshell, normally absolute
		look      error
		want      string // "" to open, "text" to say nothing, or else a part of the text
		refuse    bool
	}{
		"Sway":                       {set: []string{wayland, sway}},
		"Hyprland":                   {set: []string{wayland, hyprland}},
		"no Wayland":                 {set: []string{sway}, want: "text"},
		"no desktop":                 {available: odd, look: relative, want: "text"},
		"another desktop":            {set: []string{wayland}, available: odd, want: "not Sway or Hyprland"},
		"no browser":                 {set: []string{wayland, sway}, available: browser.ErrNoChromium, want: noBrowser},
		"no panel":                   {set: []string{wayland, sway}, look: missing, want: noPanel},
		"neither":                    {set: []string{wayland, sway}, available: browser.ErrNoChromium, look: missing, want: noPanel + ", and there is " + noBrowser},
		"both desktops":              {set: []string{wayland, sway, hyprland}, want: "Unset SWAYSOCK", refuse: true},
		"both desktops, no browser":  {set: []string{wayland, sway, hyprland}, available: browser.ErrNoChromium, look: missing, want: "Unset SWAYSOCK", refuse: true},
		"unusable desktop":           {set: []string{wayland, sway}, available: odd, want: "Check SWAYSOCK", refuse: true},
		"unusable desktop, no panel": {set: []string{wayland, sway}, available: odd, look: missing, want: "Check SWAYSOCK", refuse: true},
		"more than no browser":       {set: []string{wayland, sway}, available: fmt.Errorf("%w: %w", browser.ErrNoChromium, odd), want: "Check SWAYSOCK", refuse: true},
		"relative folder":            {set: []string{wayland, sway}, path: "./quickshell", look: relative, want: "relative folder", refuse: true},
		"relative, execerrdot=0":     {set: []string{wayland, sway}, path: "./quickshell", want: "relative folder", refuse: true},
		"relative, no browser":       {set: []string{wayland, sway}, available: browser.ErrNoChromium, path: "./quickshell", want: "relative folder", refuse: true},
		"relative, another desktop":  {set: []string{wayland}, look: relative, want: "relative folder", refuse: true},
		"unreadable PATH":            {set: []string{wayland, sway}, look: &exec.Error{Name: "quickshell", Err: fs.ErrPermission}, want: "Check PATH", refuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := nativeCheck(func(name string) string {
				if slices.Contains(test.set, name) {
					return "set"
				}
				return ""
			}, func() error { return test.available }, func(name string) (string, error) {
				if name != "quickshell" {
					t.Errorf("looked for %q", name)
				}
				if test.path == "" && test.look == nil {
					return "/usr/bin/quickshell", nil
				}
				return test.path, test.look
			})
			absent, ok := err.(pilotAbsent)
			switch {
			case test.want == "":
				if err != nil {
					t.Fatalf("not ready: %v", err)
				}
			case test.want == "text":
				if !ok || absent != "" {
					t.Fatalf("got %v", err)
				}
			case err == nil || ok == test.refuse || !strings.Contains(err.Error(), test.want):
				t.Fatalf("got %T %v", err, err)
			case strings.Contains(err.Error(), "secret"):
				t.Fatalf("quotes a path: %v", err)
			}
		})
	}
}

// The terms must have everything that Start agrees to, and fit on a small screen, because
// the panel keeps Start off otherwise.
func TestPilotNativeLaunchTerms(t *testing.T) {
	for _, term := range []string{"First test your Stop key. Only then can Pilot go online and use this microphone", fmt.Sprintf("this microphone for up to %d minutes.", grantTime/time.Minute),
		"Any voice replies and speech recognition stay on this PC.", "Pilot saves no audio or transcripts.", "A new sandboxed Chromium opens Google or a public result only when you ask.",
		"You approve each Google search first.", "Pages may contact other sites.", "Mute closes the mic.", "Stop ends a task.", "End or your Stop key ends the session."} {
		if !strings.Contains(nativeScope, term) {
			t.Errorf("no %q", term)
		}
	}
	if !companion.FitsApproval(nativeScope) || strings.TrimSpace(nativeScope) != nativeScope {
		t.Error("the panel can't show the terms exactly")
	}
	// A screen with a height of 720 leaves 410 pixels for two blocks: the microphone, with a
	// name of up to 128 letters, and the terms. Each has 36 pixels besides its text, with 8
	// between them. A line takes 21 and has 40 to 42 letters, so count on one less.
	const room, block, gap, line, letters = 410, 36, 8, 21, 39
	lines := func(text string) (n int) {
		for paragraph := range strings.SplitSeq(text, "\n") {
			left := 0
			for word := range strings.FieldsSeq(paragraph) {
				if left < len(word) {
					n, left = n+1, letters
				}
				left -= len(word) + 1
			}
		}
		return n
	}
	name := lines(strings.Repeat("Microphone ", 12)[:128])
	if terms := lines(nativeScope); terms > 11 || 2*block+gap+(name+terms)*line > room {
		t.Errorf("%d lines of terms and %d of the name don't fit", terms, name)
	}
}

// Nothing else checks these, because no test may run them.
func TestPilotNativeLaunchParts(t *testing.T) {
	opts := nativeOptions()
	for name, pair := range map[string][2]any{"panel": {opts.panel, companion.Run}, "input": {opts.input, voice.DefaultInput}, "session": {opts.run, runNativeSession}} {
		if reflect.ValueOf(pair[0]).Pointer() != reflect.ValueOf(pair[1]).Pointer() {
			t.Error("another", name)
		}
	}
	if opts.scope != nativeScope || opts.clock != nil {
		t.Error("other terms or another clock")
	}
}

// launchRig runs runNativePilot in real time, because signals don't work in a synctest bubble.
type launchRig struct {
	t     *testing.T
	views chan companion.View // the newest one
	press func(string)
	lose  chan error // the window is gone
	code  chan int

	mu        sync.Mutex
	out, errs strings.Builder
}

type lockedWriter struct {
	mu *sync.Mutex
	io.Writer
}

func (w lockedWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Writer.Write(b)
}

func launchRigged(t *testing.T, input func(context.Context) (voice.Input, error), run func(context.Context, voice.Input, nativeControls) error) *launchRig {
	keepCrashState(t)
	r := &launchRig{t: t, lose: make(chan error, 1), code: make(chan int, 1)}
	opened := make(chan struct{})
	opts := nativePanelOptions{scope: nativeScope, input: input, run: run,
		panel: func(ctx context.Context, views <-chan companion.View, action func(string)) error {
			r.views, r.press = make(chan companion.View, 1), action
			close(opened)
			for {
				select {
				case v := <-views:
					select {
					case <-r.views:
					default:
					}
					r.views <- v
				case err := <-r.lose:
					action("quit")
					return err
				case <-ctx.Done():
					return nil
				}
			}
		}}
	go func() { r.code <- runNativePilot(lockedWriter{&r.mu, &r.out}, lockedWriter{&r.mu, &r.errs}, opts) }()
	soon(t, "opened the panel", opened)
	return r
}

// soon receives from c, or ends the test.
func soon[T any](t *testing.T, what string, c <-chan T) (v T) {
	t.Helper()
	select {
	case v = <-c:
	case <-time.After(20 * time.Second):
		t.Fatal("never", what)
	}
	return v
}

func findsHeadset(context.Context) (voice.Input, error) { return headset, nil }

func (r *launchRig) until(what string, ok func(companion.View) bool) companion.View {
	r.t.Helper()
	limit := time.After(20 * time.Second)
	for {
		select {
		case v := <-r.views:
			if ok(v) {
				return v
			}
		case <-limit:
			r.t.Fatal("never", what)
		}
	}
}

func (r *launchRig) start() {
	r.t.Helper()
	v := r.until("offered", func(v companion.View) bool { return v.ConsentID != 0 })
	if v.State != "Ready" || v.Scope != nativeScope || v.Microphone != headset.Name || v.Active {
		r.t.Fatalf("offered %+v", v)
	}
	r.press("start " + strconv.Itoa(v.ConsentID))
}

func (r *launchRig) said() (out, errs string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.out.String(), r.errs.String()
}

func (r *launchRig) ends(code int, errs string) {
	r.t.Helper()
	got := soon(r.t, "returned", r.code)
	if _, said := r.said(); got != code || said != errs {
		r.t.Fatalf("returned %d with %q", got, said)
	}
}

func noSession(context.Context, voice.Input, nativeControls) error {
	return errors.New("no session was started")
}

// Whoever started Pilot waits for a line, so there is one only once the panel is visible.
func TestPilotNativeLaunchReady(t *testing.T) {
	r := launchRigged(t, findsHeadset, noSession)
	r.until("offered", func(v companion.View) bool { return v.ConsentID != 0 })
	if out, _ := r.said(); out != "" {
		t.Fatalf("said %q too early", out)
	}
	for range 2 {
		r.press("shown")
		if out, _ := r.said(); out != nativeOpened+"\n" {
			t.Fatalf("said %q", out)
		}
	}
	r.press("quit")
	r.ends(0, "")
}

func TestPilotNativeLaunchPanelFails(t *testing.T) {
	secret := errors.New("ERROR: /run/user/1000/afk-companion-1/shell.qml: private words")
	t.Run("before it opens", func(t *testing.T) {
		r := launchRigged(t, findsHeadset, noSession)
		r.lose <- secret
		r.ends(1, "afk pilot: The Pilot panel did not open. Check that Quickshell works on this desktop, or run afk pilot --text.\n")
		if out, _ := r.said(); out != "" {
			t.Fatalf("said %q", out)
		}
	})
	t.Run("in a session", func(t *testing.T) {
		closed := false
		r := launchRigged(t, findsHeadset, func(ctx context.Context, _ voice.Input, _ nativeControls) error {
			<-ctx.Done()
			closed = true
			return errors.Join(ctx.Err(), browser.ErrLeftover)
		})
		r.press("shown")
		r.start()
		r.until("starting", func(v companion.View) bool { return v.State == "Starting" })
		r.lose <- secret
		r.ends(1, "afk pilot: The Pilot panel closed unexpectedly, so Pilot ended. Run afk pilot to open it again.\n"+
			nativeSentence(browser.ErrLeftover)+"\n")
		if !closed {
			t.Fatal("returned before the session")
		}
	})
	wrapped := nativeWindow(io.Discard, func(context.Context, <-chan companion.View, func(string)) error { return secret })
	if err := wrapped(t.Context(), nil, nil); !errors.Is(err, secret) {
		t.Fatalf("lost the reason: %v", err)
	}
}

func TestPilotNativeLaunchInput(t *testing.T) {
	broken := errors.New("could not list microphones. Check that PipeWire is running")
	found := make(chan bool, 1)
	r := launchRigged(t, func(context.Context) (voice.Input, error) {
		select {
		case <-found:
			return headset, nil
		default:
			return voice.Input{}, broken
		}
	}, noSession)
	v := r.until("unavailable", func(v companion.View) bool { return v.State == "Unavailable" })
	if v.Detail != "Pilot can't use a microphone yet: could not list microphones. Check that PipeWire is running. Then press Retry." {
		t.Fatalf("shows %q", v.Detail)
	}
	found <- true
	r.press("start " + strconv.Itoa(v.ConsentID)) // Retry
	r.until("offered", func(v companion.View) bool { return v.State == "Ready" && v.Microphone == headset.Name })
	r.press("quit")
	r.ends(0, "")

	ended, cancel := context.WithCancel(t.Context())
	cancel()
	look := nativeInput(func(ctx context.Context) (voice.Input, error) { return voice.Input{}, ctx.Err() })
	if _, err := look(ended); err != context.Canceled {
		t.Fatalf("the end of a context became %v", err)
	}
	if _, err := nativeInput(func(context.Context) (voice.Input, error) { return voice.Input{}, broken })(t.Context()); !errors.Is(err, broken) {
		t.Fatalf("lost the reason: %v", err)
	}
}

// A signal takes the permission away at once, and Pilot returns only after the cleanup.
// From then on too, no crash dump can have what was said, because the memory still does.
func TestPilotNativeLaunchSignals(t *testing.T) {
	keepCrashState(t)
	before := readCrashState(t).exposed()
	before.set(t)
	safe := crashState{unix.Rlimit{Max: before.limit.Max}, "00000000", 0}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGTSTP, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			if now := readCrashState(t); now != before {
				t.Fatalf("starts with %v", now)
			}
			running, ended, cleaned := make(chan struct{}), make(chan struct{}), make(chan struct{})
			r := launchRigged(t, findsHeadset, func(ctx context.Context, _ voice.Input, _ nativeControls) error {
				close(running)
				<-ctx.Done()
				close(ended)
				<-cleaned
				return ctx.Err()
			})
			r.start()
			soon(t, "started", running)
			if now := readCrashState(t); now != safe {
				t.Error("a session has", now)
			}
			if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			soon(t, "ended the session", ended)
			select {
			case <-r.code:
				t.Fatal("did not wait for the cleanup")
			case <-time.After(20 * time.Millisecond):
			}
			close(cleaned)
			r.ends(0, "")
			if now := readCrashState(t); now != safe {
				t.Error("after the session, Pilot has", now)
			}
		})
	}
}

// Nothing opens if a crash dump could have what is said.
func TestPilotNativeLaunchExposed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can always change the filter")
	}
	keepCrashState(t)
	exposed := readCrashState(t).exposed()
	exposed.dumpable = 0 // now the filter belongs to root
	exposed.set(t)
	var out, errs strings.Builder
	code := runNativePilot(&out, &errs, nativePanelOptions{scope: nativeScope, run: noSession,
		panel: func(context.Context, <-chan companion.View, func(string)) error {
			t.Error("opened the panel")
			return nil
		},
		input: func(context.Context) (voice.Input, error) {
			t.Error("looked for a microphone")
			return headset, nil
		}})
	if code != 1 || out.String() != "" || errs.String() != "afk pilot: Could not keep what you say out of crash dumps, so Pilot did not open.\n" {
		t.Fatalf("returned %d with %q and %q", code, out.String(), errs.String())
	}
}
