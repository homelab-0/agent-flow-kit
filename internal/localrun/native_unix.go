//go:build unix

package localrun

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/homelab-0/agent-flow-kit/internal/localengine"
)

// nativeCheck says whether the process ref names still runs and is the
// one AFK started (same pid, same start time). An error means it can't
// tell: the pid runs but its start time can't be read now, or not in the
// form recorded. Such a process is neither signalled nor taken for gone.
func nativeCheck(ref string) (bool, error) {
	pid, ident, ok := parseNativeRef(ref)
	if !ok {
		return false, nil
	}
	// No such process, or one of another user's (AFK's run is the
	// user's own), or a zombie: not the run.
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH || err == syscall.EPERM {
		return false, nil
	}
	if procState(pid) == "Z" {
		return false, nil
	}
	cur := localengine.ProcessIdent(pid)
	if cur == ident {
		return true, nil
	}
	kind, _, _ := strings.Cut(ident, ":")
	curKind, _, _ := strings.Cut(cur, ":")
	if cur == "" || kind != curKind {
		// Gone between the two looks, or still there but unreadable.
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return false, nil
		}
		return false, fmt.Errorf("can't read the start time of pid %d to tell whether it is still the run AFK started", pid)
	}
	return false, nil // a later process that got the pid
}

// procState is the state letter of pid in /proc ("" when unreadable).
func procState(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return ""
	}
	f := strings.Fields(s[i+1:])
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// nativeSignal signals the process group of the run ref names: AFK
// started it in a session of its own, so its pid is the group's, and
// vLLM's engine and worker processes are in it.
func nativeSignal(ref string, kill bool) error {
	pid, _, ok := parseNativeRef(ref)
	if !ok {
		return nil
	}
	alive, err := nativeCheck(ref)
	if err != nil || !alive {
		return err
	}
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(-pid, sig); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// nativeLeft are the processes of a run whose first process is gone but
// whose workers aren't: in its session and group (both its pid), and
// started no earlier than it. Read from /proc (Linux); elsewhere none.
func nativeLeft(ref string) []int {
	pid, ident, ok := parseNativeRef(ref)
	t, isTicks := strings.CutPrefix(ident, "ticks:")
	start, err := strconv.ParseUint(t, 10, 64)
	if !ok || !isTicks || err != nil {
		return nil
	}
	// While the run's own pid is taken by anyone, its group is that
	// process's: Linux doesn't give out a pid that a live group still
	// uses, so the run's workers are gone.
	if err := syscall.Kill(pid, 0); err == nil || err == syscall.EPERM {
		return nil
	}
	es, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range es {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		s := string(b)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		// f[0] is field 3 (state), f[2] pgrp, f[3] session, f[19] starttime.
		if len(f) < 20 || f[0] == "Z" || f[2] != strconv.Itoa(pid) || f[3] != strconv.Itoa(pid) {
			continue
		}
		if st, err := strconv.ParseUint(f[19], 10, 64); err == nil && st >= start {
			out = append(out, p)
		}
	}
	return out
}

// nativeReap kills what is left of a run once its first process is gone
// (a worker that outlived it would hold GPU memory), process by process.
func nativeReap(ref string) {
	for _, p := range nativeLeft(ref) {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
}

// KillNewGroup kills the process group of a run AFK started a moment ago
// and couldn't identify (most likely it exited at once).
func KillNewGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}
