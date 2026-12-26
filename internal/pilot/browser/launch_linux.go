package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/turn"
)

// ErrNoChromium means that none of the supported browsers is installed.
var ErrNoChromium = errors.New("install Chromium to use the Pilot browser")

var (
	errFocus = errors.New("the desktop gave it keyboard focus")
	errDesk  = errors.New("the compositor gave no usable answer")
)

// More reasons why Launch can fail. An error that includes one can say more, so callers
// that explain it to a person should use errors.Is and words of their own.
var (
	ErrFocus        = errFocus        // the window took the keyboard focus
	ErrNoVisibility = errNoVisibility // Hyprland doesn't say whether the window is visible
	// ErrFocusRule: the compositor did not accept the rule that prevents ErrFocus.
	ErrFocusRule = errors.New("refused the no-focus rule for the Pilot browser")
	ErrNoSandbox = errors.New("Chromium's sandbox is unavailable on this system")
	ErrSlow      = errors.New("the Pilot browser did not open in time")
)

const launchTime = 20 * time.Second

// binaries are the browsers themselves. The scripts that usually start them would
// add the person's own flags and extensions.
var binaries = []string{
	"/usr/lib/chromium/chromium",
	"/usr/lib64/chromium-browser/chromium-browser",
	"/usr/lib/chromium-browser/chromium-browser",
	"/opt/google/chrome/chrome",
}

// installed returns the browser to start, or nothing.
func installed() string {
	i := slices.IndexFunc(binaries, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
	})
	if i < 0 {
		return ""
	}
	return binaries[i]
}

// Available checks what Launch needs, without opening a window or asking the
// compositor anything.
func Available() error {
	if _, err := findCompositor(); err != nil {
		return err
	}
	if installed() == "" {
		return ErrNoChromium
	}
	return nil
}

// Launch opens a sandboxed browser with a new profile and one blank page, which
// contacts no site before the first action. It fails if the window takes the
// keyboard focus from an application. The window need not be visible yet.
//
// The browser lives until ctx ends, and closes by itself if its process or its
// connection does. A check of ctx is asked before the start and before each
// command, but one that refuses later closes nothing unless it also ends ctx.
//
// The caller must call Cleanup in the end, even after Done, and only that tells
// whether anything is left. If Launch fails, it has cleaned up already, and its
// error includes ErrLeftover if that did not work.
func Launch(ctx context.Context, cfg Config) (*Browser, error) {
	search, err := searchURL(cfg)
	if err != nil {
		return nil, err
	}
	desk, err := findCompositor()
	if err != nil {
		return nil, err
	}
	binary := installed()
	if binary == "" {
		return nil, ErrNoChromium
	}
	if err := turn.Check(ctx); err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, launchTime)
	defer cancel()
	id := make([]byte, 8)
	_, _ = rand.Read(id) // never fails
	b := &Browser{scope: scope{search}, desk: desk, app: appPrefix + hex.EncodeToString(id),
		exited: make(chan struct{}), ready: make(chan struct{}), turn: make(chan struct{}, 1)}

	if err := desk.quiet(limited, b.app); err != nil {
		// The compositor may have taken the rule even so, for example if only its
		// answer was lost.
		b.restore()
		return nil, launchError(ctx, deskError(err), nil)
	}
	s, ok := desk.(sway)
	free := ok && nothingFocused(limited, s)
	log, err := b.start(limited, binary)
	if err != nil {
		b.restore()
		var left error
		if os.RemoveAll(b.dir) != nil {
			left = ErrLeftover
		}
		return nil, launchError(ctx, err, left)
	}
	defer log.Close()
	go b.watch(ctx)
	if err := b.attach(limited, free); err != nil {
		left := b.Cleanup()
		return nil, launchError(ctx, explain(err, log), left)
	}
	return b, nil
}

// Done closes when the browser is closed or begins to close, for whatever reason.
func (b *Browser) Done() <-chan struct{} { return b.conn.done }

// watch closes the browser as soon as its process, its connection or ctx ends.
func (b *Browser) watch(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-b.exited:
	case <-b.conn.done:
	}
	b.Close()
}

// launchError is the error of a Launch. The end of ctx hides every reason but ErrLeftover.
func launchError(ctx context.Context, err, left error) error {
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case errors.Is(err, context.DeadlineExceeded):
		err = ErrSlow
	default:
		err = fmt.Errorf("could not open the Pilot browser: %w", err)
	}
	if left != nil {
		return fmt.Errorf("%w: %w", err, left)
	}
	return err
}

// deskError replaces errors that can quote the socket's path or a reply.
func deskError(err error) error {
	var (
		socket *net.OpError
		syntax *json.SyntaxError
		kind   *json.UnmarshalTypeError
	)
	if errors.As(err, &socket) || errors.As(err, &syntax) || errors.As(err, &kind) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errDesk
	}
	return err
}

// pathless removes the path from an error about a file.
func pathless(err error) error {
	var file *fs.PathError
	if errors.As(err, &file) {
		return file.Err
	}
	return err
}

// explain adds the one reason for an early exit that a person can do something
// about. It never quotes the log. The open file outlives the profile, so this works
// after Close, when the log is complete.
func explain(err error, log *os.File) error {
	text, _ := io.ReadAll(io.NewSectionReader(log, 0, 1<<20))
	if errors.Is(err, ErrClosed) && bytes.Contains(text, []byte("No usable sandbox")) {
		return fmt.Errorf("%w: %w", err, ErrNoSandbox)
	}
	return err
}

// nothingFocused reports whether Sway's focus is on an empty workspace, so that no
// application can lose it. A tree that is incomplete, or that names any other focus
// as well, proves nothing.
func nothingFocused(ctx context.Context, s sway) bool {
	var root swayNode
	if s.ask(ctx, 4, "", &root) != nil || root.Type != "root" {
		return false
	}
	focused := 0
	var known func(swayNode) bool
	known = func(n swayNode) bool {
		if n.Focused == nil || *n.Focused && (n.Nodes == nil || n.Floating == nil) {
			return false
		}
		if *n.Focused {
			focused++
		}
		return !slices.ContainsFunc(slices.Concat(n.Nodes, n.Floating), func(c swayNode) bool {
			return c.Type == "" || c.Type == "root" || !known(c)
		})
	}
	return known(root) && focused == 1 && root.emptyFocus()
}

const preferences = `{"net":{"network_prediction_options":2},"credentials_enable_service":false,
"autofill":{"profile_enabled":false,"credit_card_enabled":false},"search":{"suggest_enabled":false},
"translate":{"enabled":false},"download":{"prompt_for_download":false},"download_restrictions":3,
"profile":{"password_manager_enabled":false,"default_content_setting_values":{"notifications":2,"geolocation":2,
"media_stream_mic":2,"media_stream_camera":2,"popups":2,"automatic_downloads":2,"local_network_access":2}}}`

// prepare creates b.dir, which the caller must delete even after an error, with a
// new home and profile. The browser writes its messages to log.
func (b *Browser) prepare() (home, profile string, log *os.File, err error) {
	temp, err := filepath.Abs(os.TempDir()) // the browser has another working directory
	if err != nil {
		return "", "", nil, err
	}
	if b.dir, err = os.MkdirTemp(temp, "afk-pilot-browser-"); err != nil {
		return "", "", nil, err
	}
	home, profile = filepath.Join(b.dir, "home"), filepath.Join(b.dir, "profile")
	first := filepath.Join(profile, "Default")
	if err = os.Mkdir(home, 0o700); err != nil {
		return "", "", nil, err
	}
	if err = os.MkdirAll(first, 0o700); err != nil {
		return "", "", nil, err
	}
	if err = os.WriteFile(filepath.Join(first, "Preferences"), []byte(preferences), 0o600); err != nil {
		return "", "", nil, err
	}
	log, err = os.OpenFile(filepath.Join(b.dir, "log"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	return home, profile, log, err
}

// start runs the browser with its own process group and connects to it. After an
// error there is no process, but b.dir may exist. The caller must close log, which
// the browser keeps open for itself.
func (b *Browser) start(ctx context.Context, binary string) (log *os.File, err error) {
	home, profile, log, err := b.prepare()
	if err != nil {
		return nil, fmt.Errorf("could not make a new profile: %w", pathless(err))
	}
	ours, theirs := []*os.File{log}, []*os.File{}
	defer func() {
		if err != nil {
			theirs = append(theirs, ours...)
		}
		for _, f := range theirs {
			f.Close()
		}
	}()
	// Never call Fd on in or out. See newConn.
	childIn, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ours, theirs = append(ours, in), append(theirs, childIn)
	out, childOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	ours, theirs = append(ours, out), append(theirs, childOut)

	// The sandbox stays on. A Chromium that cannot start it exits.
	b.cmd = exec.Command(binary, "--remote-debugging-pipe", "--enable-automation", "--user-data-dir="+profile, "--class="+b.app,
		"--ozone-platform=wayland", "--mute-audio", "--deny-permission-prompts", "--password-store=basic", "--lang=en-US",
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-default-apps", "--disable-sync",
		"--disable-background-networking", "--disable-component-update", "--disable-domain-reliability", "--disable-breakpad",
		"--no-pings", "--disable-features=Translate,Prerender2,MediaRouter,OptimizationHints", "about:blank")
	b.cmd.Dir = home
	b.cmd.Stderr = log
	// Chromium reads on 3, writes on 4 and exits when 3 closes.
	// Nil slots close any other inherited descriptors in the child alone.
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil, fmt.Errorf("could not check open files: %w", pathless(err))
	}
	last := 4
	for _, file := range files {
		fd, _ := strconv.Atoi(file.Name())
		last = max(last, fd)
	}
	b.cmd.ExtraFiles = make([]*os.File, last-2)
	b.cmd.ExtraFiles[0], b.cmd.ExtraFiles[1] = childIn, childOut
	b.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Keep Chromium's single-instance socket under the same cleanup as the profile.
	b.cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "TMPDIR=" + b.dir, "LANG=en_US.UTF-8", "DBUS_SESSION_BUS_ADDRESS=disabled:"}
	for _, name := range []string{"XDG_RUNTIME_DIR", "WAYLAND_DISPLAY"} {
		b.cmd.Env = append(b.cmd.Env, name+"="+os.Getenv(name))
	}
	// The computer can have slept while the compositor took the rule.
	if err = turn.Wait(ctx); err != nil {
		return nil, err
	}
	if err = b.cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not start Chromium: %w", pathless(err))
	}
	go func() { _ = b.cmd.Wait(); close(b.exited) }()
	b.conn = newConn(out, in, b.event)
	return log, nil
}

// attach takes over the page, restricts it and waits for its window. free means that
// no application had the focus, so the window may have it.
func (b *Browser) attach(ctx context.Context, free bool) error {
	if err := b.conn.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "eventsEnabled": true}, nil); err != nil {
		return err
	}
	// New pages arrive paused, before their first request.
	if err := b.conn.call(ctx, "", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
		"filter": []map[string]any{{"type": "page"}, {"exclude": true}}}, nil); err != nil {
		return err
	}
	select {
	case <-b.ready:
	case <-ctx.Done():
		return ctx.Err()
	case <-b.conn.done:
		return ErrClosed
	}
	for _, c := range []struct {
		method string
		params any
	}{
		{"Page.enable", nil},
		// Gives paused requests the ID of the document they become. A service
		// worker could otherwise answer a navigation unseen.
		{"Network.enable", map[string]any{"maxTotalBufferSize": 0, "maxResourceBufferSize": 0}},
		{"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "resourceType": "Document"}}}},
		{"Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}},
		// The page behaves as focused while the window is not.
		{"Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}},
		{"Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": "Object.defineProperty(window, 'open', {value: () => null})"}},
		{"Runtime.runIfWaitingForDebugger", nil},
	} {
		if err := b.call(ctx, c.method, c.params, nil); err != nil {
			return err
		}
	}
	for {
		w, ok, err := b.desk.find(ctx, b.app)
		// First, because the end of ctx also closes the socket.
		if err := turn.Check(ctx); err != nil {
			return err
		}
		switch {
		case err != nil:
			return deskError(err)
		case ok && w.focused && !free:
			return errFocus
		case b.ended():
			return ErrClosed
		case ok:
			return nil
		}
		if err := sleep(ctx, poll); err != nil {
			return err
		}
	}
}
