//go:build unix

package localengine

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// killGroup kills the group of cmd, a child started in a session of its
// own and not yet reaped (so its pid is still its own).
func killGroup(cmd *exec.Cmd) error {
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// processIdent is what tells this run of pid from a later process given
// the same pid: its start time, from /proc on Linux and from ps
// elsewhere ("" when neither says).
func processIdent(pid int) string {
	if pid <= 0 {
		return ""
	}
	if t := procStartTicks(pid); t != "" {
		return "ticks:" + t
	}
	ctx, cancel := contextTimeout(3 * time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if s := strings.Join(strings.Fields(string(out)), " "); err == nil && s != "" {
		return "lstart:" + s
	}
	return ""
}

// procStartTicks is when pid started, in clock ticks since boot, from
// /proc/<pid>/stat ("" where there is no /proc).
func procStartTicks(pid int) string {
	st, t := procStat(pid)
	if st == "Z" {
		return ""
	}
	return t
}

// newProcessIdent is processIdent for a child just started and not yet
// reaped: one that already exited (a zombie) keeps its start time in
// /proc, which tells the workers it left from later processes.
func newProcessIdent(pid int) string {
	if _, t := procStat(pid); t != "" {
		return "ticks:" + t
	}
	return processIdent(pid)
}

// procStat is pid's state letter and start time from /proc ("" where
// there is no /proc).
func procStat(pid int) (string, string) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", ""
	}
	// The command name, in parentheses, may hold spaces: the fields
	// after it are counted from its closing parenthesis.
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return "", ""
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state); starttime is field 22.
	if len(f) < 20 {
		return "", ""
	}
	return f[0], f[19]
}

// processAlive reports whether p is still the process AFK started: the
// pid runs and has the start time recorded then. A process whose start
// time can't be read now, or that recorded none, isn't taken for AFK's.
func processAlive(p Proc) bool {
	if p.PID <= 0 || p.Ident == "" {
		return false
	}
	if err := syscall.Kill(p.PID, 0); err != nil && err != syscall.EPERM {
		return false
	}
	return processIdent(p.PID) == p.Ident
}

func signalProcess(pid int, kill bool) error {
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	return syscall.Kill(pid, sig)
}

// pidRuns reports whether some process has pid now.
func pidRuns(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
