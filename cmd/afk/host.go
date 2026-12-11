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
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/bg"
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/core"
	"github.com/homelab-0/agent-flow-kit/internal/host"
	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/runevents"
	"github.com/homelab-0/agent-flow-kit/internal/secrets"
	"github.com/homelab-0/agent-flow-kit/internal/signin"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

const hostUsage = `afk host — the AFK that runs in the background

  afk host            run it here until ctrl+c
  afk host start      run it in the background (as its service, when
                      installed); it logs to ~/.local/state/afk/host.log
  afk host stop       stop it
  afk host restart    stop it and start it again, after an update
  afk host status [--json]
  afk host install    start it at login as a user service (systemd on
                      Linux, launchd on macOS), and start it now
  afk host uninstall  remove the service and stop it

afk host is one process per user. While it runs it:

  · runs background work (afk bg, afk queue) as soon as it is queued,
    instead of a supervisor that starts and leaves each time
  · reads your plans' usage every host.usage_every (10m), and shortly
    before and after each reset a CLI reported, so the usage history and
    afk report have readings near the end of every window. It reads what
    AFK always reads (each CLI's status command), never by sending a
    prompt
  · passes every run's events on as they come, to whatever follows them
  · answers the model API too, when host.serve is on (the same API as
    afk serve, on serve.listen)
  · offers AFK's local API on a socket only you can open:
      $XDG_RUNTIME_DIR/afk/host.sock (else the state folder)
    Every change made through it is written to audit.ndjson.

Nothing changes when it isn't running: AFK works as it always has.
`

// isHostCommand reports whether argv is afk host: alone, or followed by
// one of its commands and options. Anything else ("host the docs on
// Pages") is a prompt.
func isHostCommand(argv []string) bool {
	if len(argv) == 0 || argv[0] != "host" {
		return false
	}
	if len(argv) > 3 {
		return false
	}
	for i, a := range argv[1:] {
		switch a {
		case "--json", "-h", "--help", "help":
		case "start", "stop", "restart", "status", "install", "uninstall":
			if i != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// hostState is what a running afk host leaves for status and stop.
type hostState struct {
	PID     int    `json:"pid"`
	Socket  string `json:"socket"`
	Started string `json:"started"`
	Version string `json:"version"`
	// Serve is where it answers the model API ("" when it doesn't).
	Serve string `json:"serve,omitempty"`
	// Web is where it serves the web UI ("" when it doesn't).
	Web string `json:"web,omitempty"`
}

func hostStatePath(paths config.Paths) string { return filepath.Join(paths.State, "host.json") }
func hostLogPath(paths config.Paths) string   { return filepath.Join(paths.State, "host.log") }

// hostLogWhere is where the host's log is: systemd keeps a service's in
// its journal.
func hostLogWhere(paths config.Paths, svc hostService) string {
	if svc.installed() && svc.goos == "linux" {
		return "journalctl --user -u " + hostUnit
	}
	return hostLogPath(paths)
}

// readHostState is the running host's state; ok is false when none runs.
// A host runs while it holds its lock: a pid alone can't say, since a
// host that was killed leaves its pid to whatever process gets it next.
func readHostState(paths config.Paths) (hostState, bool) {
	var st hostState
	b, err := os.ReadFile(hostStatePath(paths))
	if err != nil || json.Unmarshal(b, &st) != nil || st.PID <= 0 {
		return hostState{}, false
	}
	if !host.Held(paths.State) {
		_ = os.Remove(hostStatePath(paths))
		return hostState{}, false
	}
	return st, true
}

// waitHostGone waits up to d for the running host to let its lock go.
func waitHostGone(paths config.Paths, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if !host.Held(paths.State) {
			return true
		}
	}
	return !host.Held(paths.State)
}

func hostPaths() (string, config.Paths) {
	home, _ := os.UserHomeDir()
	return home, config.PathsFor(home, os.Getenv)
}

func hostCmd(argv []string, stdout, stderr io.Writer) int {
	asJSON := false
	var args []string
	for _, a := range argv {
		switch {
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(stdout, hostUsage)
			return 0
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "afk host: unknown option %s\n", a)
			return 2
		default:
			args = append(args, a)
		}
	}
	_, paths := hostPaths()
	if len(args) == 0 {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return hostRun(ctx, stderr)
	}
	if len(args) > 1 {
		fmt.Fprintf(stderr, "afk host %s takes no arguments\n", args[0])
		return 2
	}
	svc := newHostService(paths)
	switch args[0] {
	case "status":
		st, ok := readHostState(paths)
		installed := svc.installed()
		if asJSON {
			return printJSON(stdout, stderr, map[string]any{"schema": "afk-host-status/1", "running": ok, "pid": st.PID, "socket": st.Socket, "started": st.Started, "version": st.Version, "serve": st.Serve, "service": installed})
		}
		svcNote := ""
		if installed {
			svcNote = " It starts at login (afk host uninstall stops that)."
		}
		if !ok {
			fmt.Fprintln(stdout, "afk host is not running."+svcNote)
			return 1
		}
		fmt.Fprintf(stdout, "afk host is running (pid %d, since %s), on %s.%s\n", st.PID, st.Started, st.Socket, svcNote)
		if st.Serve != "" {
			fmt.Fprintf(stdout, "It answers the model API on http://%s.\n", st.Serve)
		}
		return 0
	case "start":
		st, err := startHost(paths, svc)
		if err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		fmt.Fprintf(stdout, "afk host is running (pid %d). Log: %s\nStop it with: afk host stop\n", st.PID, hostLogWhere(paths, svc))
		return 0
	case "stop":
		msg, err := stopHost(paths, svc)
		if err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	case "restart":
		if _, err := stopHost(paths, svc); err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		st, err := startHost(paths, svc)
		if err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		fmt.Fprintf(stdout, "afk host restarted (pid %d).\n", st.PID)
		return 0
	case "install":
		msg, err := svc.install()
		if err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	case "uninstall":
		msg, err := svc.uninstall()
		if err != nil {
			fmt.Fprintln(stderr, "afk host:", err)
			return 1
		}
		fmt.Fprintln(stdout, msg)
		return 0
	}
	fmt.Fprintf(stderr, "afk host: unknown command %q\n\n%s", args[0], hostUsage)
	return 2
}

// hostExe is the afk a background host runs (tests replace it).
var hostExe = os.Executable

// startHost starts the host in the background: through its service when
// one is installed, else detached from this terminal. It waits until the
// host is up.
func startHost(paths config.Paths, svc hostService) (hostState, error) {
	if st, ok := readHostState(paths); ok {
		return st, nil
	}
	var exited chan struct{}
	if svc.installed() {
		if err := svc.start(); err != nil {
			return hostState{}, err
		}
	} else {
		exe, err := hostExe()
		if err != nil {
			return hostState{}, err
		}
		if err := os.MkdirAll(paths.State, 0o700); err != nil {
			return hostState{}, err
		}
		logf, err := openHostLog(paths)
		if err != nil {
			return hostState{}, err
		}
		defer logf.Close()
		cmd := exec.Command(exe, "host")
		cmd.Stdout, cmd.Stderr = logf, logf
		if home, err := os.UserHomeDir(); err == nil {
			cmd.Dir = home
		}
		detach(cmd)
		if err := cmd.Start(); err != nil {
			return hostState{}, err
		}
		exited = make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
	}
	for i := 0; i < 200; i++ {
		select {
		case <-exited:
			return hostState{}, lastLogLine(hostLogPath(paths), "afk host stopped as soon as it started")
		case <-time.After(50 * time.Millisecond):
		}
		if st, ok := readHostState(paths); ok {
			return st, nil
		}
	}
	return hostState{}, errors.New("afk host did not start within 10 seconds; see " + hostLogWhere(paths, svc))
}

func openHostLog(paths config.Paths) (*os.File, error) {
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(hostLogPath(paths)); err == nil && fi.Size() > 1<<20 {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	return os.OpenFile(hostLogPath(paths), flags, 0o600)
}

func lastLogLine(path, fallback string) error {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return errors.New(strings.TrimPrefix(last, "afk host: "))
	}
	return errors.New(fallback + "; see " + path)
}

// stopHost stops the running host and says what happened.
func stopHost(paths config.Paths, svc hostService) (string, error) {
	st, ok := readHostState(paths)
	if !ok {
		return "afk host is not running.", nil
	}
	// Running jobs are stopped and saved first, which can take a moment.
	if svc.installed() {
		if err := svc.stop(); err != nil {
			return "", err
		}
		if waitHostGone(paths, 15*time.Second) {
			return "Stopped afk host.", nil
		}
		// The service stopped, but a host you started by hand runs on.
	}
	if host.Held(paths.State) {
		if err := stopProcess(st.PID); err != nil {
			return "", err
		}
	}
	if !waitHostGone(paths, 15*time.Second) {
		return "", fmt.Errorf("pid %d is still stopping its runs", st.PID)
	}
	return "Stopped afk host.", nil
}

// hostLog writes one line of the host's log.
func hostLog(w io.Writer) func(format string, a ...any) {
	var mu sync.Mutex
	return func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintln(w, time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
	}
}

// hostRun is the host itself, until ctx ends (ctrl+c or SIGTERM).
func hostRun(ctx context.Context, stderr io.Writer) int {
	home, paths := hostPaths()
	logf := hostLog(stderr)
	c := core.New()
	settings, err := c.LoadSettings("")
	if err != nil {
		fmt.Fprintln(stderr, "afk host:", err)
		return 1
	}
	// One host at a time: the lock decides, so two started at once (the
	// service at login and afk host start) can't both take the socket.
	lock, err := host.Lock(paths.State)
	if errors.Is(err, host.ErrRunning) {
		// Not a failure: a service manager mustn't start it again and again.
		st, _ := readHostState(paths)
		fmt.Fprintf(stderr, "afk host: already running (pid %d); stop it with: afk host stop\n", st.PID)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "afk host:", err)
		return 1
	}
	defer host.Unlock(lock)
	// What a host that was killed left is stale now.
	_ = os.Remove(hostStatePath(paths))
	sock := host.SocketPath(os.Getenv, paths.State)
	ln, err := host.Listen(sock)
	if err != nil {
		fmt.Fprintln(stderr, "afk host:", err)
		return 1
	}
	// These go last, after everything below has stopped and saved: until
	// then afk host status still says it runs.
	defer os.Remove(sock)
	defer os.Remove(hostStatePath(paths))
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	bus := host.NewBus(0)
	machine, _ := os.Hostname()
	api := &host.API{Bus: bus, Audit: &host.Audit{Path: filepath.Join(paths.State, host.AuditFile)}, Machine: machine}
	h := &hostDeps{paths: paths, home: home, machine: machine, started: time.Now(), socket: sock, logf: logf, newCore: core.New}
	var wg sync.WaitGroup
	// Everything stops with the host, and is waited for.
	defer func() {
		stop()
		wg.Wait()
	}()

	// The model API, when host.serve is on and no afk serve has it.
	if settings.HostServe {
		if st, ok := readServeState(paths); ok {
			logf("host.serve is on, but afk serve already runs on %s (pid %d); leaving the model API to it", st.Listen, st.PID)
		} else if addr, done, err := hostServe(ctx, home, paths, settings.ServeListen, logf); err != nil {
			logf("the model API: %v", err)
		} else {
			h.serve = addr
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-done
			}()
		}
	}
	hostRoutes(api, h)
	webRoutes(api, h)
	relay := signin.New()
	defer relay.Stop()
	signinRoutes(api, h, relay)

	var stateMu sync.Mutex
	state := hostState{PID: os.Getpid(), Socket: sock, Started: h.started.Format(time.RFC3339), Version: afkVersion(), Serve: h.serve}
	writeState := func() {
		stateMu.Lock()
		defer stateMu.Unlock()
		if b, err := json.Marshal(state); err == nil {
			_ = statefile.WriteFile(hostStatePath(paths), b)
		}
	}
	// The web UI, when web.enabled is on (or later, when a sign-in link
	// is asked for after it was turned on).
	hw := &hostWeb{ctx: ctx, api: api, paths: paths, logf: logf, wg: &wg, onListen: func(addr string) {
		stateMu.Lock()
		state.Web = addr
		stateMu.Unlock()
		writeState()
	}}
	hw.routes()
	if settings.WebEnabled {
		if _, err := hw.start(); err != nil {
			logf("web UI: %v", err)
		}
	}
	writeState()

	// Background runs.
	wg.Add(1)
	go func() {
		defer wg.Done()
		hostSupervise(ctx, logf)
	}()
	// Every run's events, and the jobs' changes, onto the bus.
	wg.Add(1)
	go func() {
		defer wg.Done()
		hostTail(ctx, bus, eventsDir(), bgDir())
	}()
	// Plan usage.
	w := &host.Watcher{Every: settings.HostUsageEvery, Bus: bus, Log: logf, Read: h.readPlans}
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.Run(ctx)
	}()

	srv := &http.Server{
		Handler:           api.Handler(host.Socket, "cli", host.SocketWho),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	logf("afk host %s · socket %s · pid %d", afkVersion(), sock, os.Getpid())
	if h.serve != "" {
		logf("model API on http://%s", h.serve)
	}
	if settings.HostUsageEvery > 0 {
		logf("reading plan usage every %s", config.FormatSpan(settings.HostUsageEvery))
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("afk host: %v", err)
			return 1
		}
	case <-ctx.Done():
	}
	logf("stopping")
	shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shut)
	return 0
}

// hostServe answers the model API inside the host, as afk serve would.
// done closes once it has stopped.
func hostServe(ctx context.Context, home string, paths config.Paths, listen string, logf func(string, ...any)) (string, chan struct{}, error) {
	if !config.ServeListenOK(listen) {
		return "", nil, fmt.Errorf("%q is not an address to listen on", listen)
	}
	vaultReady(ctx, secrets.StateDir(), stdSecretIO(), io.Discard)
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return "", nil, err
	}
	addr := ln.Addr().String()
	// Its own core: a served call's CLIs are told they run for afk serve.
	srv, _ := newServeServer(core.New(), paths, home, func(s string) { logf("serve: %s", s) })
	hs := &http.Server{
		Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	st := serveState{PID: os.Getpid(), Listen: addr, Started: time.Now().Format(time.RFC3339), Version: afkVersion(), Host: true}
	if b, err := json.Marshal(st); err == nil {
		_ = statefile.WriteFile(serveStatePath(paths), b)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		go func() {
			<-ctx.Done()
			shut, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_ = hs.Shutdown(shut)
		}()
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("serve: %v", err)
		}
		_ = os.Remove(serveStatePath(paths))
	}()
	return addr, done, nil
}

// hostSupervise runs the background jobs for as long as the host runs.
// A supervisor started before the host keeps the folder until its jobs
// are done; the host takes over then.
func hostSupervise(ctx context.Context, logf func(string, ...any)) {
	s := &bg.Supervisor{Dir: bgDir(), Run: runBGJob(core.New, logf), Abandon: abandonBG(logf), Admit: admitBG(core.New), Log: logf, Stay: true}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		logf("background runs: %v", err)
	}
	waiting := false
	for {
		held, err := s.Serve(ctx)
		if err != nil {
			logf("background runs: %v", err)
		}
		if ctx.Err() != nil {
			return
		}
		if !held && !waiting {
			logf("another supervisor has the background runs; taking over once it leaves")
		}
		waiting = !held
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// hostTail passes every run's new events, and each change to the
// background jobs, onto the bus. It also clears old events files once a
// day.
func hostTail(ctx context.Context, bus *host.Bus, events, jobs string) {
	t := &runevents.Tailer{Dir: events}
	t.Poll()
	last := jobsSig(jobs)
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, e := range t.Poll() {
			bus.Publish(host.RunEvent, e.Run, e)
		}
		if n++; n%3 == 0 {
			if sig := jobsSig(jobs); sig != last {
				last = sig
				bus.Publish(host.RunsChanged, "", nil)
			}
		}
		if n%200 == 1 {
			pruneEvents(events, time.Now())
		}
	}
}

// jobsSig sums up the background jobs: it changes when one is queued,
// starts, waits for another reason, ends or goes.
func jobsSig(dir string) string {
	jobs, err := bg.List(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, j := range jobs {
		fmt.Fprintf(&b, "%s:%s:%s;", j.ID, j.Status, j.Waiting)
	}
	return b.String()
}

// hostDeps is what the host's API reads from.
type hostDeps struct {
	paths   config.Paths
	home    string
	machine string
	started time.Time
	socket  string
	serve   string
	logf    func(string, ...any)
	newCore func() *core.Core
	// forgetWeb drops the web UI's kept views, after a change they show.
	forgetWeb func()

	mu     sync.Mutex
	probe  *router.Probe
	readAt time.Time
	// reading lets one probe run at a time: a second asker waits for it
	// and takes what it read.
	reading sync.Mutex
}

// readPlans reads the plans' usage once: the probe keeps what it read in
// the usage history. It returns the resets the CLIs reported.
func (h *hostDeps) readPlans(ctx context.Context) ([]time.Time, error) {
	c := h.newCore()
	p, err := c.Probe(ctx)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.probe, h.readAt = p, time.Now()
	h.mu.Unlock()
	return probeResets(p), nil
}

// probeResets are the resets a probe's plans reported.
func probeResets(p *router.Probe) []time.Time {
	if p == nil {
		return nil
	}
	var out []time.Time
	for _, pl := range p.Pools {
		for _, s := range []*string{pl.ResetsAt, pl.FiveHourResetsAt, pl.WeeklyResetsAt} {
			if s == nil {
				continue
			}
			if t, err := time.Parse(time.RFC3339, *s); err == nil {
				out = append(out, t)
			}
		}
	}
	return out
}

// plans is the last probe the watcher read, or a fresh one when it has
// read none yet (or is off).
func (h *hostDeps) plans(ctx context.Context) (*router.Probe, time.Time, error) {
	h.mu.Lock()
	p, at := h.probe, h.readAt
	h.mu.Unlock()
	if p != nil && time.Since(at) < 15*time.Minute {
		return p, at, nil
	}
	h.reading.Lock()
	defer h.reading.Unlock()
	h.mu.Lock()
	p, at = h.probe, h.readAt
	h.mu.Unlock()
	if p != nil && time.Since(at) < 15*time.Minute {
		return p, at, nil
	}
	c := h.newCore()
	c.ReuseSignIn = true
	p, err := c.Probe(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	h.mu.Lock()
	h.probe, h.readAt = p, time.Now()
	h.mu.Unlock()
	return p, time.Now(), nil
}

// hostServiceKey is the Config tab's row that installs afk host as a
// service; it is no setting in config.toml (the service is its own
// record of being on).
const hostServiceKey = "host.service"

// hostRows are the Config tab's rows for afk host.
func (s panelSource) hostRows(st config.Settings, add func(k, v string), edit map[string]tui.ConfigEdit) {
	paths := config.PathsFor(s.c.Home, s.getenv)
	svc := newHostService(paths)
	_, running := readHostState(paths)
	state := "off"
	switch {
	case svc.installed() && running:
		state = "on · running"
	case svc.installed():
		state = "on · not running (afk host start)"
	case running:
		state = "off · running until you stop it or log out"
	}
	if svc.file() == "" {
		add(hostServiceKey, "not on this system · afk host start runs it")
	} else {
		add(hostServiceKey, state)
		edit[hostServiceKey] = tui.ConfigEdit{Choices: []string{"on", "off"}, Value: map[bool]string{true: "on", false: "off"}[svc.installed()],
			Confirm: "afk host will run in the background from now on, and start each time you log in (" + svc.file() + "). It runs your background work, reads your plans' usage every " + config.FormatSpan(st.HostUsageEvery) + " (each CLI's status command, never a prompt) and offers AFK's API on a socket only you can open. Turn it off here or with afk host uninstall."}
	}
	yes := map[bool]string{true: "on", false: "off"}
	add("host.serve", yes[st.HostServe])
	edit["host.serve"] = tui.ConfigEdit{Choices: []string{"on", "off"}, Confirm: "afk host will also answer the model API (afk serve) on " + st.ServeListen + ", from its next start, for the keys you made with afk keys. It applies once afk host restarts."}
	every := "off"
	if st.HostUsageEvery > 0 {
		every = config.FormatSpan(st.HostUsageEvery)
	}
	add("host.usage_every", every)
	edit["host.usage_every"] = tui.ConfigEdit{Value: every, Hint: "how often afk host reads the plans' usage, such as 10m or 1h (from 2m), or off; from its next start"}
}

// setHostService installs or removes afk host's service from the Config
// tab.
func (s panelSource) setHostService(value string) (string, error) {
	svc := newHostService(config.PathsFor(s.c.Home, s.getenv))
	switch value {
	case "on":
		return svc.install()
	case "off":
		return svc.uninstall()
	}
	return "", errors.New("on or off")
}
