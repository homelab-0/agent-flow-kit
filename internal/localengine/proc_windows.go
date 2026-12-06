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
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)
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
