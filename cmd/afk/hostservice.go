package main

import (
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

// hostUnit is the systemd user unit's name, and hostAgent the launchd
// agent's label.
const (
	hostUnit  = "afk-host.service"
	hostAgent = "dev.afk.host"
)

// hostService installs afk host as a user service: a systemd user unit
// on Linux, a launchd agent on macOS.
type hostService struct {
	goos  string
	home  string
	paths config.Paths
	// getenv reads XDG_CONFIG_HOME and PATH; run runs systemctl or
	// launchctl; exe is the afk the service runs. Tests replace them.
	getenv func(string) string
	run    func(name string, args ...string) error
	exe    func() (string, error)
}

func newHostService(paths config.Paths) hostService {
	home, _ := os.UserHomeDir()
	return hostService{goos: runtime.GOOS, home: home, paths: paths, getenv: os.Getenv, exe: hostExePath,
		run: func(name string, args ...string) error {
			out, err := exec.Command(name, args...).CombinedOutput()
			if err != nil {
				if msg := strings.TrimSpace(string(out)); msg != "" {
					return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), msg)
				}
				return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
			}
			return nil
		}}
}

// hostExePath is the afk a service runs: this binary, with links
// followed, so an install through a version manager's shim still points
// at a real file.
func hostExePath() (string, error) {
	exe, err := hostExe()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe, nil
}

// file is where the service's definition goes ("" where AFK has none).
func (s hostService) file() string {
	switch s.goos {
	case "linux":
		dir := s.getenv("XDG_CONFIG_HOME")
		if dir == "" || !filepath.IsAbs(dir) {
			dir = filepath.Join(s.home, ".config")
		}
		return filepath.Join(dir, "systemd", "user", hostUnit)
	case "darwin":
		return filepath.Join(s.home, "Library", "LaunchAgents", hostAgent+".plist")
	}
	return ""
}

func (s hostService) installed() bool {
	f := s.file()
	if f == "" {
		return false
	}
	_, err := os.Stat(f)
	return err == nil
}

var errNoService = errors.New("AFK can install afk host as a service on Linux (systemd) and macOS (launchd); here, run afk host start after you log in")

// definition is the unit or plist that runs exe.
func (s hostService) definition(exe string) string {
	path := s.getenv("PATH")
	switch s.goos {
	case "linux":
		// The CLIs AFK runs are found on the PATH you installed it from:
		// a user service otherwise gets a bare one.
		q := func(v string) string {
			v = strings.ReplaceAll(v, `\`, `\\`)
			v = strings.ReplaceAll(v, `"`, `\"`)
			return `"` + strings.ReplaceAll(v, "%", "%%") + `"`
		}
		return "[Unit]\n" +
			"Description=AFK host: background runs, plan usage readings and AFK's local API\n" +
			"Documentation=https://github.com/homelab-0/agent-flow-kit/blob/master/docs/guides/host.md\n\n" +
			"[Service]\n" +
			"ExecStart=" + strings.ReplaceAll(q(exe), "$", "$$") + " host\n" +
			"Restart=on-failure\n" +
			"RestartSec=5\n" +
			"Environment=" + q("PATH="+path) + "\n\n" +
			"[Install]\n" +
			"WantedBy=default.target\n"
	case "darwin":
		x := html.EscapeString
		return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + hostAgent + `</string>
  <key>ProgramArguments</key>
  <array><string>` + x(exe) + `</string><string>host</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>` + x(path) + `</string></dict>
  <key>StandardOutPath</key><string>` + x(hostLogPath(s.paths)) + `</string>
  <key>StandardErrorPath</key><string>` + x(hostLogPath(s.paths)) + `</string>
</dict>
</plist>
`
	}
	return ""
}

func (s hostService) uid() string { return strconv.Itoa(os.Getuid()) }

// install writes the service, and starts it. A host already running on
// its own is stopped first, so the service's takes over.
func (s hostService) install() (string, error) {
	f := s.file()
	if f == "" {
		return "", errNoService
	}
	exe, err := s.exe()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.paths.State, 0o700); err != nil {
		return "", err
	}
	if st, ok := readHostState(s.paths); ok && !s.installed() {
		if err := stopProcess(st.PID); err != nil {
			return "", err
		}
		if !waitHostGone(s.paths, 15*time.Second) {
			return "", fmt.Errorf("afk host (pid %d) is still stopping its runs; try again in a moment", st.PID)
		}
	}
	if strings.ContainsAny(exe+s.getenv("PATH"), "\n\r\x00") {
		return "", errors.New("afk's path or your PATH holds a line break, which a service definition can't carry")
	}
	if err := statefile.WriteFile(f, []byte(s.definition(exe))); err != nil {
		return "", err
	}
	switch s.goos {
	case "linux":
		if err := s.run("systemctl", "--user", "daemon-reload"); err != nil {
			return "", err
		}
		if err := s.run("systemctl", "--user", "enable", "--now", hostUnit); err != nil {
			return "", err
		}
		return "afk host is installed (" + f + ") and running. It starts when you log in.\n" +
			"To keep it running while you're logged out too: loginctl enable-linger", nil
	default:
		_ = s.run("launchctl", "bootout", "gui/"+s.uid()+"/"+hostAgent)
		if err := s.run("launchctl", "bootstrap", "gui/"+s.uid(), f); err != nil {
			return "", err
		}
		return "afk host is installed (" + f + ") and running. It starts when you log in.", nil
	}
}

// uninstall stops the service and removes it.
func (s hostService) uninstall() (string, error) {
	f := s.file()
	if f == "" {
		return "", errNoService
	}
	if !s.installed() {
		return "afk host isn't installed as a service.", nil
	}
	switch s.goos {
	case "linux":
		if err := s.run("systemctl", "--user", "disable", "--now", hostUnit); err != nil {
			return "", err
		}
	default:
		_ = s.run("launchctl", "bootout", "gui/"+s.uid()+"/"+hostAgent)
	}
	if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if s.goos == "linux" {
		_ = s.run("systemctl", "--user", "daemon-reload")
	}
	return "afk host is no longer a service, and it has stopped.", nil
}

func (s hostService) start() error {
	if s.goos == "linux" {
		return s.run("systemctl", "--user", "start", hostUnit)
	}
	return s.run("launchctl", "kickstart", "gui/"+s.uid()+"/"+hostAgent)
}

func (s hostService) stop() error {
	if s.goos == "linux" {
		return s.run("systemctl", "--user", "stop", hostUnit)
	}
	// KeepAlive starts it again only after a failure: a clean stop
	// stays stopped.
	return s.run("launchctl", "kill", "TERM", "gui/"+s.uid()+"/"+hostAgent)
}
