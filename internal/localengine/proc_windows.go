//go:build windows

package localengine

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	const detachedProcess, newProcessGroup = 0x00000008, 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | newProcessGroup, HideWindow: true}
}

// processIdent is pid's creation time, which tells it from a later
// process given the same pid ("" when it can't be read).
func processIdent(pid int) string {
	// The limited right is enough for the exit code and the times, and
	// an unelevated AFK has it on an elevated one too.
	h, err := syscall.OpenProcess(processQueryLimited, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
	return handleIdent(h)
}

const processQueryLimited = 0x1000 // PROCESS_QUERY_LIMITED_INFORMATION

func handleIdent(h syscall.Handle) string {
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil || code != 259 { // STILL_ACTIVE
		return ""
	}
	var c, e, k, u syscall.Filetime
	if err := syscall.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return ""
	}
	return "created:" + strconv.FormatInt(c.Nanoseconds(), 10)
}

func processAlive(p Proc) bool {
	return p.PID > 0 && p.Ident != "" && processIdent(p.PID) == p.Ident
}

func signalProcess(pid int, _ bool) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

// ownedSignal ends p through one process handle: its creation time is
// checked and the process ended through the same handle, so a pid
// reused in between can't be hit. Windows has no gentle stop for a
// detached console program, so both steps end it.
func ownedSignal(p Proc, _ bool) (bool, error) {
	if p.PID <= 0 || p.Ident == "" {
		return true, nil
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION|syscall.PROCESS_TERMINATE, false, uint32(p.PID))
	if err != nil {
		if err == syscall.Errno(87) { // ERROR_INVALID_PARAMETER: no such process, so gone
			return true, nil
		}
		return true, err
	}
	defer syscall.CloseHandle(h)
	if handleIdent(h) != p.Ident {
		return true, nil
	}
	return true, syscall.TerminateProcess(h, 1)
}

func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }

func newProcessIdent(pid int) string { return processIdent(pid) }

// pidRuns says a process runs as pid: it opens and hasn't exited. A
// process AFK may not open at all (access denied) runs too.
func pidRuns(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimited, false, uint32(pid))
	if err != nil {
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer syscall.CloseHandle(h)
	var code uint32
	return syscall.GetExitCodeProcess(h, &code) == nil && code == 259 // STILL_ACTIVE
}
