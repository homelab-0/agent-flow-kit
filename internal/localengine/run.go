package localengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/router"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// Starting and stopping engines. AFK starts an engine's server on demand
// in the background, on loopback, and keeps its pid and log in its state
// folder; it stops only a server it started. A system service (Ollama's)
// is the system's: AFK says the command and never runs it. A user service
// AFK wrote is started and stopped through systemd --user or launchd.

func procFile(e Env, man Manifest) string {
	return filepath.Join(e.State, strings.ReplaceAll(man.Name, ".", "-")+".json")
}

// LogFile is where the server AFK starts for man writes its output.
func LogFile(e Env, man Manifest) string {
	return filepath.Join(e.State, strings.ReplaceAll(man.Name, ".", "-")+".log")
}

// readProc reads the server AFK started for man, if it still runs. A pid
// file left by a server that is gone is removed.
func readProc(e Env, man Manifest) (Proc, bool) {
	var p Proc
	f := procFile(e, man)
	b, err := os.ReadFile(f)
	if err != nil {
		return p, false
	}
	if err := jsonUnmarshal(b, &p); err != nil || p.PID <= 0 {
		return p, false
	}
	alive := e.Alive
	if alive == nil {
		alive = processAlive
	}
	// A stale record is only read here: Start and Stop, under the
	// engine's lock, are what replace or remove it.
	return p, alive(p)
}

// lockEngine serializes starting and stopping one engine, so two of them
// (the CLI and the web UI) never race over its server or its record.
func lockEngine(e Env, man Manifest) (func(), error) {
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		return nil, err
	}
	l, err := statefile.Acquire(procFile(e, man)+".lock", 90*time.Second, 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("another start or stop of %s is under way: %v", man.Display, err)
	}
	return l.Release, nil
}

// ErrSystemService is returned for a server that a system service runs:
// AFK doesn't start or stop it.
type ErrSystemService struct {
	Display, Unit, Command string
}

func (e ErrSystemService) Error() string {
	return fmt.Sprintf("%s is run by the system service %s, which AFK leaves alone; run: %s", e.Display, e.Unit, e.Command)
}

// Start starts in's server: through the user service AFK wrote, or as a
// background process on loopback. It waits until the engine itself
// answers there.
func Start(ctx context.Context, e Env, man Manifest, in Info) (string, error) {
	unlock, err := lockEngine(e, man)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Read again under the lock: another start may have just run.
	if p, ok := readProc(e, man); ok {
		in.Proc = &p
	}
	switch {
	case !in.Installed:
		return "", fmt.Errorf("%s isn't installed; afk local engine add %s installs it", man.Display, man.Name)
	case in.Running:
		return "", fmt.Errorf("%s is already running at %s", man.Display, in.URL)
	case in.Proc != nil:
		// AFK's server is there but doesn't answer yet (a slow start):
		// a second one would only fight it for the port.
		return "", fmt.Errorf("the %s server AFK started (pid %d) is still starting or doesn't answer; see %s, or stop it with afk local engine stop %s", man.Display, in.Proc.PID, in.Proc.Log, man.Name)
	case in.Service != nil && in.Service.Scope == "system":
		return "", ErrSystemService{Display: man.Display, Unit: in.Service.Unit, Command: "sudo systemctl start " + in.Service.Unit}
	case in.Service != nil && !in.Service.ByAFK:
		return "", fmt.Errorf("%s has a user service, %s, that AFK didn't write; run: systemctl --user start %s", man.Display, in.Service.Unit, in.Service.Unit)
	case in.Service != nil:
		if err := serviceCtl(ctx, e, man, "start"); err != nil {
			return "", err
		}
		if err := waitUp(ctx, e, man, in.URL, nil, 30*time.Second); err != nil {
			return "", err
		}
		return fmt.Sprintf("Started %s's user service %s; it listens on %s.", man.Display, in.Service.Unit, in.URL), nil
	}
	var bin Bin
	for _, b := range man.Bins {
		if b.Name == in.Bin {
			bin = b
		}
	}
	if len(bin.ServerOn) > 0 {
		return startByDaemon(ctx, e, man, in, bin)
	}
	if len(bin.Serve) == 0 && bin.StartHint != "" {
		return "", fmt.Errorf("AFK doesn't start %s itself: its start asks which model to run. Run: %s", man.Display, bin.StartHint)
	}
	if len(bin.Serve) == 0 {
		return "", fmt.Errorf("AFK doesn't know how to start %s's %s", man.Display, in.Bin)
	}
	if err := os.MkdirAll(e.State, 0o700); err != nil {
		return "", err
	}
	path := in.Launch
	if path == "" {
		path = in.Path
	}
	// The marks this start clears are the ones there now, and only if
	// it gets the preset file.
	readsPresets := len(presetArgs(e, man, bin)) > 0
	marks := SnapPresets(e)
	argv := append(append([]string{path}, bin.ServeArgs(man.Port)...), presetArgs(e, man, bin)...)
	run := argv
	if e.GOOS == "linux" && e.Getenv("INVOCATION_ID") != "" {
		// Started from a systemd unit (afk host as a user service): a
		// scope of its own keeps the server alive when that unit stops
		// or restarts. systemd-run execs the server in place, so the pid
		// is the server's.
		// The user manager must answer, or systemd-run fails before the
		// server starts; without it the server starts plainly.
		if sr, err := e.Look("systemd-run"); err == nil && userManagerUp(ctx, e) {
			run = append([]string{sr, "--user", "--scope", "--quiet", "--collect", "--unit=" + UserUnit(man) + "-run-" + strconv.FormatInt(e.Now().Unix(), 10)}, argv...)
		}
	}
	env := bin.ServeEnvFor(man.Port)
	log := LogFile(e, man)
	start := e.Start
	if start == nil {
		start = startDetached
	}
	ident := e.Ident
	if ident == nil {
		ident = processIdent
	}
	url := "http://127.0.0.1:" + strconv.Itoa(man.Port)
	// The port must be free before the start: what answers there
	// afterwards is then the server AFK started, also when it doesn't
	// say what it is (MLX's doesn't).
	held := e.PortHeld
	if held == nil {
		held = portHeld
	}
	if err := held(ctx, e, man, url); err != nil {
		return "", err
	}
	pid, err := start(run, env, log)
	if err != nil {
		return "", fmt.Errorf("couldn't start %s: %v", man.Display, err)
	}
	p := Proc{PID: pid, Port: man.Port, Path: path, Argv: argv, Log: log, Started: e.Now().UTC(), Ident: ident(pid)}
	b, _ := json.Marshal(p)
	if err := statefile.WriteJSON(procFile(e, man), b); err != nil {
		// Without its record AFK could never stop it: it goes now.
		sig := e.Signal
		if sig == nil {
			sig = signalProcess
		}
		_ = sig(pid, true)
		return "", fmt.Errorf("couldn't keep the record of %s's server, so it was stopped again: %v", man.Display, err)
	}
	if err := waitUp(ctx, e, man, url, &p, 60*time.Second); err != nil {
		return "", fmt.Errorf("%v; its log is %s", err, log)
	}
	if readsPresets {
		marks.Read(e)
	}
	return fmt.Sprintf("Started %s (pid %d) on %s; its log is %s.", man.Display, pid, url, log), nil
}

// startByDaemon has the engine's own daemon start its server (LM
// Studio: lms server start), and marks that AFK started it.
func startByDaemon(ctx context.Context, e Env, man Manifest, in Info, bin Bin) (string, error) {
	path := in.Launch
	if path == "" {
		path = in.Path
	}
	rctx, cancel := context.WithTimeout(LongRun(ctx), 2*time.Minute)
	defer cancel()
	// Always the engine's default port, which AFK's routing looks at: LM
	// Studio keeps the last port it was asked for, even a start that
	// failed because the port was taken.
	srvPort := man.Port
	moved := ""
	if in.Port > 0 && in.Port != srvPort {
		moved = fmt.Sprintf(" LM Studio was set to port %d; it now keeps %d, where AFK's routing looks.", in.Port, srvPort)
	}
	argv := append([]string{path}, bin.ServerOnArgs(srvPort)...)
	run := argv
	if e.GOOS == "linux" && e.Getenv("INVOCATION_ID") != "" {
		// Started from a systemd unit (afk host as a user service): lms
		// starts LM Studio's daemon as its child, so a scope of its own
		// keeps it alive when that unit stops.
		if sr, err := e.Look("systemd-run"); err == nil && userManagerUp(ctx, e) {
			run = append([]string{sr, "--user", "--scope", "--quiet", "--collect", "--unit=" + UserUnit(man) + "-run-" + strconv.FormatInt(e.Now().Unix(), 10)}, argv...)
		}
	}
	out, code, err := e.Run(rctx, run...)
	if err != nil || code != 0 {
		return "", fmt.Errorf("%s didn't start its server (%s exited %d): %s", man.Display, strings.Join(argv, " "), code, cleanOut(out, err))
	}
	url := "http://127.0.0.1:" + strconv.Itoa(srvPort)
	if err := waitUp(ctx, e, man, url, nil, 60*time.Second); err != nil {
		// The server may still be coming up: mark it as AFK's if it is
		// listening, so afk local engine stop can stop it later.
		markDaemonStart(e, man, srvPort)
		return "", err
	}
	note := ""
	if err := markDaemonStart(e, man, srvPort); err != nil {
		return "", err
	}
	if !startedMark(e, man) {
		note = fmt.Sprintf(" AFK couldn't tell which process or server run this is, so it won't stop it: %s server stop does", filepath.Base(path))
	}
	return fmt.Sprintf("Started %s's server on %s (%s).%s%s", man.Display, url, strings.Join(argv[1:], " "), moved, note), nil
}

// markDaemonStart leaves the mark that AFK started the server: the
// daemon that runs it now and the socket it listens on, so a server
// started later (after LM Studio quit, a reboot, or a stop and start in
// the same daemon) isn't AFK's. Without both it leaves none.
func markDaemonStart(e Env, man Manifest, srvPort int) error {
	if pid := LMStudioDaemonPID(e); pid > 0 {
		ident := e.Ident
		if ident == nil {
			ident = processIdent
		}
		// Without the server record's stamp AFK couldn't tell this run
		// from a later one, so it leaves no mark.
		if id, stamp := ident(pid), lmStudioServerStamp(e, srvPort); id != "" && stamp != "" {
			if err := os.MkdirAll(e.State, 0o700); err != nil {
				return err
			}
			b, _ := json.Marshal(startedRec{Proc: Proc{PID: pid, Port: srvPort, Ident: id, Started: e.Now().UTC()}, Server: stamp})
			_ = statefile.WriteJSON(startedFile(e, man), b)
			return nil
		}
	}
	// No mark: drop one an earlier run left, which this start replaces.
	_ = os.Remove(startedFile(e, man))
	return nil
}

func stopByDaemon(ctx context.Context, e Env, man Manifest, in Info, bin Bin) (string, error) {
	path := in.Launch
	if path == "" {
		path = in.Path
	}
	rctx, cancel := context.WithTimeout(LongRun(ctx), time.Minute)
	defer cancel()
	argv := append([]string{path}, bin.ServerOff...)
	out, code, err := e.Run(rctx, argv...)
	if err != nil || code != 0 {
		return "", fmt.Errorf("%s didn't stop its server (%s exited %d): %s", man.Display, strings.Join(argv, " "), code, cleanOut(out, err))
	}
	_ = os.Remove(startedFile(e, man))
	return fmt.Sprintf("Stopped %s's server.", man.Display), nil
}

func startedFile(e Env, man Manifest) string {
	return filepath.Join(e.State, strings.ReplaceAll(man.Name, ".", "-")+".started")
}

// startedMark says AFK left a mark that it started the server.
func startedMark(e Env, man Manifest) bool {
	_, err := os.Stat(startedFile(e, man))
	return err == nil
}

// startedRec is the mark AFK leaves when it starts a server through the
// engine's daemon: the daemon, and the socket that server run listens on.
type startedRec struct {
	Proc
	Server string `json:"server,omitempty"`
}

// startedByAFK says the server running now is the one AFK started: the
// daemon AFK marked still runs (same pid, same start), on the same port,
// and it listens on the same socket (a server stopped and started again in
// the same daemon opens a new one).
func startedByAFK(e Env, man Manifest, in Info) bool {
	b, err := os.ReadFile(startedFile(e, man))
	if err != nil {
		return false
	}
	var r startedRec
	alive := e.Alive
	if alive == nil {
		alive = processAlive
	}
	if json.Unmarshal(b, &r) != nil || r.PID <= 0 || r.Ident == "" || r.Server == "" || !alive(r.Proc) {
		return false
	}
	// A mark that no longer fits is left for the next start or stop to
	// replace under the engine's lock: removing it here could race a start
	// writing a new one. It can't match a later run, whose daemon or
	// socket differ.
	return in.Running && r.Port == in.Port && lmStudioServerStamp(e, r.Port) == r.Server
}

func hasServerOn(man Manifest) bool {
	for _, b := range man.Bins {
		if len(b.ServerOn) > 0 || len(b.ServerOff) > 0 {
			return true
		}
	}
	return false
}

// cleanOut is a command's last line of output, printable, for an error.
func cleanOut(out []byte, err error) string {
	s := strings.TrimSpace(string(out))
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	if s == "" {
		s = "no output"
	}
	return s
}

// asksForKey says a server at url answers, but wants an API key.
func asksForKey(ctx context.Context, e Env, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := e.HTTP.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
}

// portHeld says who answers on man's port, or nil when nobody does.
func portHeld(ctx context.Context, e Env, man Manifest, url string) error {
	hc := e.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 3 * time.Second}
	}
	// A listener that never answers shouldn't hold the start up long.
	pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	le, found, _ := router.ProbeAt(pctx, hc, url)
	cancel()
	switch {
	case found && le.Engine == man.Engine:
		// One that came up since AFK last looked.
		return fmt.Errorf("%s is already running at %s, so AFK didn't start another", man.Display, url)
	case found && le.Engine != "":
		return fmt.Errorf("port %d is held by %s, so AFK didn't start %s", man.Port, le.Engine, man.Display)
	case found:
		return fmt.Errorf("port %d is held by another server, so AFK didn't start %s", man.Port, man.Display)
	case portTaken(ctx, man.Port):
		// Something listens there that isn't an engine, or isn't one
		// yet: it could start answering while AFK's server comes up.
		return fmt.Errorf("port %d is held by another program, so AFK didn't start %s", man.Port, man.Display)
	}
	return nil
}

// portTaken reports whether anything accepts connections on the
// loopback port.
func portTaken(ctx context.Context, port int) bool {
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// waitUp waits until man itself answers at url: something else holding
// the port doesn't count. p, when AFK started the server, must still run.
func waitUp(ctx context.Context, e Env, man Manifest, url string, p *Proc, limit time.Duration) error {
	if e.HTTP == nil {
		e.HTTP = &http.Client{Timeout: 3 * time.Second}
	}
	alive := e.Alive
	if alive == nil {
		alive = processAlive
	}
	deadline := time.Now().Add(limit)
	other := ""
	var unnamed time.Time
	for time.Now().Before(deadline) {
		if p != nil && !alive(*p) {
			_ = os.Remove(procFile(e, man))
			if other != "" {
				return fmt.Errorf("%s exited: port %d is held by %s", man.Display, man.Port, other)
			}
			return fmt.Errorf("%s exited before it answered", man.Display)
		}
		if le, found, _ := router.ProbeAt(ctx, e.HTTP, url); found {
			if le.Engine == man.Engine {
				return nil
			}
			// A server that doesn't say what it is (MLX's lists models
			// with no owner) counts when it is the one AFK started and
			// that process has stayed up beside it. Start saw the port
			// free of other servers first, and a process that loses the
			// port to another program exits.
			if le.Engine == "" && p != nil {
				if unnamed.IsZero() {
					unnamed = time.Now()
				} else if time.Since(unnamed) >= 2*time.Second {
					return nil
				}
			} else {
				unnamed = time.Time{}
			}
			other = "another engine"
			if le.Engine != "" {
				other = le.Engine
			}
		} else if man.Name == "lmstudio" && asksForKey(ctx, e, url+"/v1/models") {
			// LM Studio with an API key on: lms server start just
			// started it here, and it turns away AFK's unkeyed probe.
			return nil
		} else if man.Name == "lemonade" && p != nil && asksForKey(ctx, e, url+"/v1/models") {
			// Lemonade with LEMONADE_API_KEY set: the server AFK started
			// is up and turns away AFK's unkeyed probe.
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if other != "" {
		return fmt.Errorf("port %d answers as %s, not %s", man.Port, other, man.Display)
	}
	return fmt.Errorf("%s didn't answer at %s within %s", man.Display, url, limit)
}

// Stop stops a server AFK started, or AFK's user service.
func Stop(ctx context.Context, e Env, man Manifest, in Info) (string, error) {
	unlock, err := lockEngine(e, man)
	if err != nil {
		return "", err
	}
	defer unlock()
	// The record is read again right before any signal: the process
	// read a moment ago may have exited, and its pid gone to another.
	if p, ok := readProc(e, man); ok {
		in.Proc = &p
	} else if in.Proc != nil {
		in.Proc = nil
		_ = os.Remove(procFile(e, man))
	}
	if hasServerOn(man) {
		switch {
		case !in.Running:
			return "", fmt.Errorf("%s's server isn't running", man.Display)
		case !startedByAFK(e, man, in):
			own := "its own command stops it"
			for _, b := range man.Bins {
				if b.Name == in.Bin && len(b.ServerOff) > 0 {
					own = b.Name + " " + strings.Join(b.ServerOff, " ") + " stops it"
				}
			}
			return "", fmt.Errorf("%s's server at %s wasn't started by AFK (or AFK can't tell that it was), so AFK leaves it running; %s", man.Display, in.URL, own)
		}
		for _, b := range man.Bins {
			if b.Name == in.Bin && len(b.ServerOff) > 0 {
				return stopByDaemon(ctx, e, man, in, b)
			}
		}
		return "", fmt.Errorf("AFK doesn't know how to stop %s's server", man.Display)
	}
	switch {
	case in.Proc != nil:
		proc := *in.Proc
		sig := e.Signal
		if sig == nil {
			sig = func(_ int, kill bool) error { return signalOwned(proc, kill) }
		}
		alive := e.Alive
		if alive == nil {
			alive = processAlive
		}
		if err := sig(in.Proc.PID, false); err != nil {
			return "", fmt.Errorf("couldn't stop %s (pid %d): %v", man.Display, in.Proc.PID, err)
		}
		for i := 0; i < 40 && alive(*in.Proc); i++ {
			time.Sleep(250 * time.Millisecond)
		}
		if alive(*in.Proc) {
			if err := sig(in.Proc.PID, true); err != nil {
				return "", fmt.Errorf("couldn't stop %s (pid %d): %v", man.Display, in.Proc.PID, err)
			}
			for i := 0; i < 20 && alive(*in.Proc); i++ {
				time.Sleep(250 * time.Millisecond)
			}
			if alive(*in.Proc) {
				return "", fmt.Errorf("%s (pid %d) is still running after SIGKILL; AFK keeps its record", man.Display, in.Proc.PID)
			}
		}
		_ = os.Remove(procFile(e, man))
		return fmt.Sprintf("Stopped %s (pid %d).", man.Display, in.Proc.PID), nil
	case in.Service != nil && in.Service.Scope == "system":
		return "", ErrSystemService{Display: man.Display, Unit: in.Service.Unit, Command: "sudo systemctl stop " + in.Service.Unit}
	case in.Service != nil && in.Service.ByAFK && in.Service.Active:
		if err := serviceCtl(ctx, e, man, "stop"); err != nil {
			return "", err
		}
		return fmt.Sprintf("Stopped %s's user service %s.", man.Display, in.Service.Unit), nil
	case in.Running:
		return "", fmt.Errorf("%s at %s wasn't started by AFK, so AFK leaves it running", man.Display, in.URL)
	}
	return "", fmt.Errorf("%s isn't running", man.Display)
}

func serviceCtl(ctx context.Context, e Env, man Manifest, verb string) error {
	var argv []string
	switch e.GOOS {
	case "linux":
		argv = []string{"systemctl", "--user", verb, UserUnit(man) + ".service"}
	case "darwin":
		// The agent keeps the server alive, so stopping it is taking
		// the agent out (bootout) and starting it putting it back.
		domain := "gui/" + strconv.Itoa(os.Getuid())
		if verb == "start" {
			argv = []string{"launchctl", "bootstrap", domain, launchdFile(e, man)}
		} else {
			argv = []string{"launchctl", "bootout", domain + "/" + LaunchdLabel(man)}
		}
	default:
		return errors.New("AFK writes user services on Linux and macOS only")
	}
	out, code, err := e.Run(ctx, argv...)
	if err != nil || code != 0 {
		return fmt.Errorf("%s failed (exit %d): %s", strings.Join(argv, " "), code, strings.TrimSpace(string(out)))
	}
	return nil
}

// ServicePlan is what turning an engine's user service on or off does.
type ServicePlan struct {
	File    string `json:"file,omitempty"`
	Content string `json:"content,omitempty"`
	// Before run first, and may fail (taking out an agent that isn't
	// loaded); Commands must succeed.
	Before   [][]string `json:"before,omitempty"`
	Commands [][]string `json:"commands"`
	Remove   bool       `json:"remove"`
}

func launchdFile(e Env, man Manifest) string {
	return filepath.Join(e.Home, "Library", "LaunchAgents", LaunchdLabel(man)+".plist")
}

// PlanService plans turning man's user service on (it starts the server
// at log-in and keeps it running) or off (stops it and removes the file).
func PlanService(e Env, man Manifest, in Info, on bool) (ServicePlan, error) {
	if !man.UserService {
		if in.Service != nil {
			return ServicePlan{}, fmt.Errorf("%s has its own service, %s; AFK leaves it to the system", man.Display, in.Service.Unit)
		}
		return ServicePlan{}, fmt.Errorf("%s starts its own service when installed the vendor's way; AFK writes none for it", man.Display)
	}
	if on && !in.Installed {
		return ServicePlan{}, fmt.Errorf("%s isn't installed", man.Display)
	}
	if in.Service != nil && !in.Service.ByAFK {
		return ServicePlan{}, fmt.Errorf("%s already has a service AFK didn't write (%s)", man.Display, in.Service.Unit)
	}
	var bin Bin
	for _, b := range man.Bins {
		if b.Name == in.Bin {
			bin = b
		}
	}
	path := in.Launch
	if path == "" {
		path = in.Path
	}
	argv := append(append([]string{path}, bin.ServeArgs(man.Port)...), presetArgs(e, man, bin)...)
	if on && strings.ContainsFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return ServicePlan{}, fmt.Errorf("%s's path has a control character in it, which AFK won't write into a service: %q", man.Display, path)
	}
	switch e.GOOS {
	case "linux":
		unit := UserUnit(man) + ".service"
		cfg := e.Getenv("XDG_CONFIG_HOME")
		if cfg == "" {
			cfg = filepath.Join(e.Home, ".config")
		}
		file := filepath.Join(cfg, "systemd", "user", unit)
		if !on {
			if in.Service == nil {
				return ServicePlan{}, fmt.Errorf("%s has no user service to turn off", man.Display)
			}
			// ApplyService reloads systemd once the file is gone.
			return ServicePlan{File: file, Remove: true, Commands: [][]string{
				{"systemctl", "--user", "disable", "--now", unit}}}, nil
		}
		var env strings.Builder
		for _, kv := range bin.ServeEnvFor(man.Port) {
			env.WriteString("Environment=" + kv + "\n")
		}
		content := "# Written by AFK (afk local engine service " + man.Name + " on).\n" +
			"# afk local engine service " + man.Name + " off removes it.\n" +
			"[Unit]\nDescription=" + man.Display + " server for AFK\n\n" +
			"[Service]\n" + env.String() + "ExecStart=" + systemdQuote(argv) + "\nRestart=on-failure\n\n" +
			"[Install]\nWantedBy=default.target\n"
		return ServicePlan{File: file, Content: content, Commands: [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", unit},
			// restart starts a stopped unit and restarts a running one,
			// so the server always runs the command line just written
			// and reads the preset file as it is now.
			{"systemctl", "--user", "restart", unit}}}, nil
	case "darwin":
		label := LaunchdLabel(man)
		file := launchdFile(e, man)
		domain := "gui/" + strconv.Itoa(os.Getuid())
		if !on {
			if in.Service == nil {
				return ServicePlan{}, fmt.Errorf("%s has no user service to turn off", man.Display)
			}
			return ServicePlan{File: file, Remove: true, Commands: [][]string{{"launchctl", "bootout", domain + "/" + label}}}, nil
		}
		var args, env strings.Builder
		for _, a := range argv {
			args.WriteString("    <string>" + xmlEscape(a) + "</string>\n")
		}
		if kvs := bin.ServeEnvFor(man.Port); len(kvs) > 0 {
			env.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
			for _, kv := range kvs {
				k, v, _ := strings.Cut(kv, "=")
				env.WriteString("    <key>" + xmlEscape(k) + "</key><string>" + xmlEscape(v) + "</string>\n")
			}
			env.WriteString("  </dict>\n")
		}
		content := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by AFK (afk local engine service ` + man.Name + ` on). -->
<plist version="1.0">
<dict>
  <key>Label</key><string>` + label + `</string>
  <key>ProgramArguments</key>
  <array>
` + args.String() + `  </array>
` + env.String() + `  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>` + xmlEscape(LogFile(e, man)) + `</string>
  <key>StandardErrorPath</key><string>` + xmlEscape(LogFile(e, man)) + `</string>
</dict>
</plist>
`
		return ServicePlan{File: file, Content: content, Before: [][]string{{"launchctl", "bootout", domain + "/" + label}},
			Commands: [][]string{{"launchctl", "bootstrap", domain, file}}}, nil
	}
	return ServicePlan{}, errors.New("AFK writes user services on Linux (systemd --user) and macOS (launchd) only")
}

// ApplyService carries out a ServicePlan. The file is written before
// the commands run and removed after them.
func ApplyService(ctx context.Context, e Env, p ServicePlan) (err error) {
	// bootedOut is a launchd agent that was running and that p's Before
	// unloaded: a failed plan loads it again.
	bootedOut := false
	// wasActive is a systemd unit that ran before the plan: its restart
	// stops it, so a failed plan starts it again from the old file.
	wasActive := false
	// wasEnabled is whether it was enabled: a failed plan that enabled
	// a unit that was off disables it again.
	wasEnabled := false
	if !p.Remove && strings.HasSuffix(p.File, ".service") {
		// A probe that couldn't run says nothing about the unit, and a
		// rollback built on a guess could leave it wrong: nothing is
		// changed then.
		_, code, rerr := e.Run(ctx, "systemctl", "--user", "is-active", "--quiet", filepath.Base(p.File))
		if rerr != nil {
			return fmt.Errorf("couldn't ask systemd whether %s runs, so nothing was changed: %v", filepath.Base(p.File), rerr)
		}
		wasActive = code == 0
		_, code, rerr = e.Run(ctx, "systemctl", "--user", "is-enabled", "--quiet", filepath.Base(p.File))
		if rerr != nil {
			return fmt.Errorf("couldn't ask systemd whether %s is enabled, so nothing was changed: %v", filepath.Base(p.File), rerr)
		}
		wasEnabled = code == 0
	}
	if !p.Remove {
		old, readErr := os.ReadFile(p.File)
		if err := os.MkdirAll(filepath.Dir(p.File), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p.File, []byte(p.Content), 0o644); err != nil {
			return err
		}
		// A service that didn't come on leaves no file behind (or the
		// one that was there before).
		defer func() {
			if err == nil {
				return
			}
			rctx := context.WithoutCancel(ctx)
			unit := filepath.Base(p.File)
			if readErr == nil {
				_ = os.WriteFile(p.File, old, 0o644)
				if bootedOut {
					for _, argv := range p.Commands {
						if len(argv) >= 3 && argv[0] == "launchctl" && argv[1] == "bootstrap" {
							if out, code, rerr := e.Run(rctx, argv...); rerr != nil || code != 0 {
								err = fmt.Errorf("%v; the service as it was couldn't be started again either (exit %d): %s", err, code, strings.TrimSpace(string(out)))
							}
						}
					}
				}
			} else {
				if strings.HasSuffix(p.File, ".service") {
					// enable may have linked it before start failed.
					_, _, _ = e.Run(rctx, "systemctl", "--user", "disable", unit)
				}
				_ = os.Remove(p.File)
			}
			if strings.HasSuffix(p.File, ".service") {
				_, _, _ = e.Run(rctx, "systemctl", "--user", "daemon-reload")
				if wasActive && readErr == nil {
					if out, code, rerr := e.Run(rctx, "systemctl", "--user", "start", unit); rerr != nil || code != 0 {
						err = fmt.Errorf("%v; the service as it was couldn't be started again either (exit %d): %s", err, code, strings.TrimSpace(string(out)))
					}
				} else if readErr == nil {
					// It was off before: the plan's restart may have
					// started it, so it goes off again, as it was.
					_, _, _ = e.Run(rctx, "systemctl", "--user", "stop", unit)
					_, _, _ = e.Run(rctx, "systemctl", "--user", "reset-failed", unit)
					if !wasEnabled {
						_, _, _ = e.Run(rctx, "systemctl", "--user", "disable", unit)
					}
				}
			}
		}()
	}
	for _, argv := range p.Before {
		if _, code, rerr := e.Run(ctx, argv...); rerr == nil && code == 0 && len(argv) >= 2 && argv[0] == "launchctl" && argv[1] == "bootout" {
			bootedOut = true
		}
	}
	for _, argv := range p.Commands {
		out, code, err := e.Run(ctx, argv...)
		if err != nil || code != 0 {
			return fmt.Errorf("%s failed (exit %d): %s", strings.Join(argv, " "), code, strings.TrimSpace(string(out)))
		}
	}
	if p.Remove {
		if err := os.Remove(p.File); err != nil && !os.IsNotExist(err) {
			return err
		}
		if strings.HasSuffix(p.File, ".service") {
			_, _, _ = e.Run(ctx, "systemctl", "--user", "daemon-reload")
		}
	}
	return nil
}

// userManagerUp reports whether this user's systemd manager answers,
// which systemd-run --user needs.
// UserManagerUp reports whether this user's systemd manager answers,
// which a user service needs.
func UserManagerUp(ctx context.Context, e Env) bool { return userManagerUp(ctx, e) }

func userManagerUp(ctx context.Context, e Env) bool {
	if e.Run == nil {
		return false
	}
	_, code, err := e.Run(ctx, "systemctl", "--user", "show-environment")
	return err == nil && code == 0
}

func systemdQuote(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		if strings.ContainsAny(a, " \t\"'\\$%") {
			a = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`).Replace(a) + `"`
		}
		q[i] = a
	}
	return strings.Join(q, " ")
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// PresetFile is where AFK keeps llama.cpp's model presets: one section
// per model AFK set up, with the context it loads at.
func PresetFile(e Env) string { return filepath.Join(e.State, "llama-presets.ini") }

// presetArgs points llama.cpp's router at AFK's presets, when there are
// any. Only `llama serve` runs as a router.
func presetArgs(e Env, man Manifest, bin Bin) []string {
	if man.Name != "llama.cpp" || (bin.Name != "llama" && bin.Name != "llama-server") {
		return nil
	}
	// Once there, the file stays (with no models in it at worst), so a
	// user service written with the flag keeps starting.
	if _, err := os.Stat(PresetFile(e)); err != nil {
		return nil
	}
	return []string{"--models-preset", PresetFile(e)}
}
