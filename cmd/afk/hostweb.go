package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
	"github.com/homelab-0/agent-flow-kit/internal/web"
	"github.com/homelab-0/agent-flow-kit/internal/webui"
)

// hostWeb is the web UI's listener inside afk host: opened when the host
// starts with web.enabled on, or later when a sign-in link is asked for
// after it was turned on.
type hostWeb struct {
	ctx   context.Context
	api   *host.API
	paths config.Paths
	logf  func(string, ...any)
	wg    *sync.WaitGroup
	// onListen is told the address once the listener is open.
	onListen func(addr string)

	mu   sync.Mutex
	addr string
	auth *web.Auth

	lvlMu   sync.Mutex
	lvl     host.Level
	on      bool
	lvlRead time.Time
}

// read reads web.control and web.enabled again when the last read is a
// few seconds old, so a change on the Config tab applies without a
// restart. A config that doesn't load leaves the web UI on but at look.
func (w *hostWeb) read() (host.Level, bool) {
	w.lvlMu.Lock()
	defer w.lvlMu.Unlock()
	if !w.lvlRead.IsZero() && time.Since(w.lvlRead) < 3*time.Second {
		return w.lvl, w.on
	}
	w.lvlRead = time.Now()
	w.lvl, w.on = host.Look, true
	if st, err := core.New().LoadSettings(""); err == nil {
		w.on = st.WebEnabled
		if l, ok := host.LevelOf(st.WebControl); ok {
			w.lvl = l
		}
	}
	return w.lvl, w.on
}

// level is what a browser may do now (web.control).
func (w *hostWeb) level() host.Level { l, _ := w.read(); return l }

// enabled is web.enabled now: turned off, the listener refuses every
// request until it is turned on again.
func (w *hostWeb) enabled() bool { _, on := w.read(); return on }

// start opens the listener when web.enabled is on and it isn't open yet.
func (w *hostWeb) start() (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	st, err := core.New().LoadSettings("")
	if err != nil {
		return "", err
	}
	// Off is off, even with the listener still open: it refuses every
	// request, and no new link is made for it.
	if !st.WebEnabled {
		return "", errWebOff
	}
	if w.addr != "" {
		return w.addr, nil
	}
	if !config.WebListenOK(st.WebListen) {
		return "", fmt.Errorf("web.listen %q is not a port on this machine", st.WebListen)
	}
	listen := st.WebListen
	// localhost is bound as 127.0.0.1: a resolver could say otherwise.
	if h, port, err := net.SplitHostPort(listen); err == nil && strings.EqualFold(h, "localhost") {
		listen = net.JoinHostPort("127.0.0.1", port)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return "", err
	}
	addr := ln.Addr().String()
	if w.auth == nil {
		w.auth = &web.Auth{Path: filepath.Join(w.paths.State, "web-sessions.json")}
	}
	srv := &web.Server{
		API: w.api, Auth: w.auth, Files: webui.Files(), Addr: addr, Level: w.level, On: w.enabled,
		Extra: map[string]http.HandlerFunc{"/v1/afk/web/esc": escFrames},
	}
	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return w.ctx }}
	w.addr = addr
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		served := make(chan error, 1)
		go func() { served <- hs.Serve(ln) }()
		select {
		case <-w.ctx.Done():
			// The host waits for the browsers' requests to finish, for
			// a few seconds at most, before it lets go of its state.
			shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = hs.Shutdown(shut)
			<-served
		case err := <-served:
			// The listener stopped by itself: forget it, so the next
			// link opens it again.
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				w.logf("web UI: %v", err)
			}
			w.mu.Lock()
			if w.addr == addr {
				w.addr = ""
			}
			w.mu.Unlock()
			if w.onListen != nil {
				w.onListen("")
			}
		}
	}()
	w.logf("web UI on http://%s (afk web open signs a browser in)", addr)
	if w.onListen != nil {
		w.onListen(addr)
	}
	return addr, nil
}

var errWebOff = errors.New("the web UI is off: turn it on with afk config set web.enabled true, or on the Config tab (Web UI)")

// routes adds what only the socket may ask for: a sign-in link, and
// signing every browser out.
func (w *hostWeb) routes() {
	w.api.Do(http.MethodPost, "/v1/afk/web/link", "web.link", host.Socket, func(*host.Request) string { return "" }, func(context.Context, *host.Request) (any, error) {
		addr, err := w.start()
		if errors.Is(err, errWebOff) {
			return nil, host.Errorf(http.StatusConflict, "%v", err)
		}
		if err != nil {
			return nil, err
		}
		t, exp := w.auth.NewLink()
		return map[string]string{"url": "http://" + addr + "/signin?t=" + t, "expires": exp.UTC().Format(time.RFC3339)}, nil
	})
	w.api.Do(http.MethodPost, "/v1/afk/web/signout-all", "web.signout_all", host.Socket, func(*host.Request) string { return "" }, func(context.Context, *host.Request) (any, error) {
		w.mu.Lock()
		a := w.auth
		w.mu.Unlock()
		if a == nil {
			a = &web.Auth{Path: filepath.Join(w.paths.State, "web-sessions.json")}
		}
		n, err := a.EndAll()
		if err != nil {
			return nil, fmt.Errorf("signed out %d browsers until the host stops, but couldn't save that: %w", n, err)
		}
		return map[string]int{"signed_out": n}, nil
	})
}

// escFrames are Esc's frames for the web UI, from the TUI's own pixel
// grid: asleep in the hammock (swaying, with its z's), and awake.
func escFrames(w http.ResponseWriter, _ *http.Request) {
	type frames struct {
		Sleep []tui.EscPixels `json:"sleep"`
		Awake []tui.EscPixels `json:"awake"`
	}
	var f frames
	// Sway every 900 ms and a z every 650 ms: every pair, as sway*4+z.
	for sway := 0; sway < 2; sway++ {
		for z := 0; z < 4; z++ {
			f.Sleep = append(f.Sleep, tui.EscFrame(tui.Pose{Sway: sway, Z: z}))
		}
	}
	f.Awake = []tui.EscPixels{tui.EscFrame(tui.Pose{Eyes: "peek"}), tui.EscFrame(tui.Pose{Eyes: "happy"})}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_ = json.NewEncoder(w).Encode(f)
}

const webUsage = `afk web — AFK in your browser

  afk web open [--print]   sign this computer's browser in and open the web
                           UI; --print only prints the link
  afk web status [--json]  is it on, and where
  afk web signout          sign every browser out

The web UI is served by afk host, on web.listen (127.0.0.1:8485), on this
computer only. It's off until you turn it on:

  afk config set web.enabled true     (or Config tab → Web UI)

You get in with a one-time link that works for two minutes, once, from
this computer: afk web open makes one and opens it. A browser stays
signed in for 30 days. web.control decides what it may do: look,
manage (the default) or manage+start-runs. Every change made from it is
written to audit.ndjson.
`

// isWebCommand reports whether argv is afk web with one of its commands;
// anything else ("web scraping for the docs") is a prompt.
func isWebCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "web" || len(argv) > 3 {
		return false
	}
	if len(argv) == 1 {
		return true
	}
	switch argv[1] {
	case "open", "status", "signout", "--help", "-h", "help":
	default:
		return false
	}
	for _, a := range argv[2:] {
		if a != "--print" && a != "--json" && a != "--help" && a != "-h" {
			return false
		}
	}
	return true
}

func webCmd(argv []string, stdout, stderr io.Writer) int {
	if len(argv) == 0 || argv[0] == "-h" || argv[0] == "--help" || argv[0] == "help" {
		fmt.Fprint(stdout, webUsage)
		return 0
	}
	print, asJSON := false, false
	for _, a := range argv[1:] {
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, webUsage)
			return 0
		case a == "--print" && argv[0] == "open":
			print = true
		case a == "--json" && argv[0] == "status":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "afk web %s: unknown option %s\n\n%s", argv[0], a, webUsage)
			return 2
		}
	}
	_, paths := hostPaths()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if argv[0] == "signout" {
		// Signing out needs no settings: it works with a broken config.
		return webSignout(ctx, paths, stdout, stderr)
	}
	st, err := core.New().LoadSettings("")
	if err != nil {
		fmt.Fprintln(stderr, "afk web:", err)
		return 1
	}
	switch argv[0] {
	case "status":
		hs, running := readHostState(paths)
		if asJSON {
			return printJSON(stdout, stderr, map[string]any{"schema": "afk-web-status/1", "enabled": st.WebEnabled, "listen": st.WebListen, "control": st.WebControl, "host": running, "url": hostWebURL(hs)})
		}
		switch {
		case !st.WebEnabled:
			fmt.Fprintln(stdout, "The web UI is off. Turn it on with: afk config set web.enabled true")
		case !running:
			fmt.Fprintf(stdout, "The web UI is on (%s, control %s), but afk host isn't running: afk web open starts it.\n", st.WebListen, st.WebControl)
		case hs.Web == "":
			fmt.Fprintf(stdout, "The web UI is on, and opens on %s with the next afk web open.\n", st.WebListen)
		default:
			fmt.Fprintf(stdout, "The web UI is on http://%s (control %s). afk web open signs a browser in.\n", hs.Web, st.WebControl)
		}
		return 0
	case "open":
		if !st.WebEnabled {
			fmt.Fprintln(stderr, "afk web:", errWebOff)
			return 1
		}
		url, err := webLink(ctx, paths)
		if err != nil {
			fmt.Fprintln(stderr, "afk web:", err)
			return 1
		}
		if print {
			fmt.Fprintln(stdout, url)
			return 0
		}
		if err := openBrowser(paths, url); err != nil {
			fmt.Fprintf(stdout, "Open this link in your browser within two minutes (it works once):\n%s\n", url)
			return 0
		}
		fmt.Fprintln(stdout, "Opened AFK in your browser. If it didn't, run afk web open --print and open the link (it works once, within two minutes).")
		return 0
	}
	fmt.Fprintf(stderr, "afk web: unknown command %q\n\n%s", argv[0], webUsage)
	return 2
}

func hostWebURL(hs hostState) string {
	if hs.Web == "" {
		return ""
	}
	return "http://" + hs.Web
}

// hostClient is a client of the running host, or nil when none answers.
func hostClient(ctx context.Context) *host.Client {
	_, paths := hostPaths()
	st, ok := readHostState(paths)
	if !ok {
		return nil
	}
	c := host.NewClient(st.Socket, "cli")
	if !c.Up(ctx) {
		return nil
	}
	return c
}

// webLink asks the host for a sign-in link, starting the host first when
// it isn't running.
func webLink(ctx context.Context, paths config.Paths) (string, error) {
	c := hostClient(ctx)
	if c == nil {
		if _, err := startHost(paths, newHostService(paths)); err != nil {
			return "", fmt.Errorf("afk host couldn't start: %w", err)
		}
		if c = hostClient(ctx); c == nil {
			return "", errors.New("afk host started but doesn't answer on its socket; see " + hostLogPath(paths))
		}
	}
	var out map[string]string
	if err := c.Call(ctx, http.MethodPost, "/v1/afk/web/link", nil, &out); err != nil {
		return "", err
	}
	if out["url"] == "" {
		return "", errors.New("afk host sent no link")
	}
	return out["url"], nil
}

// webSignout signs every browser out: through the host when it runs, or
// in its sessions file, holding the host's lock so it can't start
// meanwhile, when it doesn't. Sessions outlive the host, so none comes
// back when it starts again.
func webSignout(ctx context.Context, paths config.Paths, stdout, stderr io.Writer) int {
	if c := hostClient(ctx); c != nil {
		var out map[string]int
		if err := c.Call(ctx, http.MethodPost, "/v1/afk/web/signout-all", nil, &out); err != nil {
			fmt.Fprintln(stderr, "afk web:", err)
			return 1
		}
		fmt.Fprintln(stdout, signedOutText(out["signed_out"]))
		return 0
	}
	lock, err := host.Lock(paths.State)
	if err != nil {
		fmt.Fprintln(stderr, "afk web: afk host is starting; run afk web signout again in a moment:", err)
		return 1
	}
	defer host.Unlock(lock)
	n, err := (&web.Auth{Path: filepath.Join(paths.State, "web-sessions.json")}).EndAll()
	if err != nil {
		fmt.Fprintln(stderr, "afk web: couldn't save the signed-out sessions file:", err)
		return 1
	}
	fmt.Fprintln(stdout, signedOutText(n))
	return 0
}

// openBrowser opens the link through a page only you can read, so the
// one-time link never shows in the process list, where another user on
// this computer could read it first.
func openBrowser(paths config.Paths, url string) error {
	dir := filepath.Join(paths.State, "web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	page := filepath.Join(dir, "open.html")
	html := `<!doctype html><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=` + strings.ReplaceAll(url, `"`, "") + `"><title>AFK</title>Opening AFK…`
	if err := os.WriteFile(page, []byte(html), 0o600); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", page)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", page)
	default:
		cmd = exec.Command("xdg-open", page)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// The opener hands the page to the browser and exits: one that fails
	// says so here, so the caller can give the link another way. One
	// still running after a few seconds is left to it.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s couldn't open a browser: %w", filepath.Base(cmd.Path), err)
		}
	case <-time.After(3 * time.Second):
	}
	return nil
}

// webOpenKey is the Config tab's row that signs this computer's browser in
// to the web UI and opens it.
const webOpenKey = "web.open"

// webRows are the Config tab's rows for the web UI.
func (s panelSource) webRows(st config.Settings, add func(k, v string), edit map[string]tui.ConfigEdit) {
	yes := map[bool]string{true: "on", false: "off"}
	add("web.enabled", yes[st.WebEnabled])
	edit["web.enabled"] = tui.ConfigEdit{Choices: []string{"on", "off"}, Confirm: "afk host will serve the web UI on " + st.WebListen + ", on this computer only. A browser gets in only with a one-time link from afk web open (or the row below), and stays signed in for 30 days. What it may do is web.control (" + st.WebControl + ")."}
	add("web.listen", st.WebListen)
	edit["web.listen"] = tui.ConfigEdit{Value: st.WebListen, Hint: "an address on this computer, such as 127.0.0.1:8485; from afk host's next start"}
	add("web.control", st.WebControl)
	edit["web.control"] = tui.ConfigEdit{Choices: config.WebControls, Value: st.WebControl}
	if st.WebEnabled {
		add(webOpenKey, "signs this computer's browser in")
		edit[webOpenKey] = tui.ConfigEdit{Action: "open it", Confirm: "AFK will make a one-time sign-in link and open the web UI in your browser, starting afk host if it isn't running."}
	}
}

// openWeb signs this computer's browser in from the Config tab.
func (s panelSource) openWeb(ctx context.Context) (string, error) {
	paths := config.PathsFor(s.c.Home, s.getenv)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	url, err := webLink(ctx, paths)
	if err != nil {
		return "", err
	}
	if err := openBrowser(paths, url); err != nil {
		return "", fmt.Errorf("couldn't open a browser here: afk web open --print prints a link to open")
	}
	return "opened AFK in your browser", nil
}

func signedOutText(n int) string {
	switch n {
	case 0:
		return "No browser was signed in."
	case 1:
		return "Signed out 1 browser session."
	}
	return fmt.Sprintf("Signed out %d browser sessions.", n)
}
