//go:build linux

package localrun

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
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
	st, _ := procStat(pid)
	return st
}

// procStat is pid's state letter and start time (clock ticks since boot)
// from /proc; "" when unreadable. A zombie keeps both until reaped.
func procStat(pid int) (string, uint64) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return "", 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 {
		return "", 0
	}
	t, _ := strconv.ParseUint(f[19], 10, 64)
	return f[0], t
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
	// While the run's own pid is taken by another process, its group is
	// that process's: Linux doesn't give out a pid that a live group still
	// uses, so the run's workers are gone. The run's own leader, killed
	// and not yet reaped (a zombie with its start time), still holds the
	// pid for its group.
	if err := syscall.Kill(pid, 0); err == nil || err == syscall.EPERM {
		if st, t := procStat(pid); st != "Z" || t != start {
			return nil
		}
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
		if inRunGroup(p, pid, start) {
			out = append(out, p)
		}
	}
	return out
}

// nativeReap kills what is left of a run once its first process is gone
// (a worker that outlived it would hold GPU memory), process by process.
// Each is pinned by a pidfd and checked again before the signal, so a
// pid given to another process in between is never signalled.
func nativeReap(ref string) error {
	pid, ident, _ := parseNativeRef(ref)
	start, _ := strconv.ParseUint(strings.TrimPrefix(ident, "ticks:"), 10, 64)
	var errs []error
	for _, p := range nativeLeft(ref) {
		fd, err := unix.PidfdOpen(p, 0)
		if err == unix.ESRCH {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("pid %d: %v", p, err))
			continue
		}
		if inRunGroup(p, pid, start) {
			if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil && err != unix.ESRCH {
				errs = append(errs, fmt.Errorf("pid %d: %v", p, err))
			}
		}
		_ = unix.Close(fd)
	}
	if len(errs) > 0 {
		return fmt.Errorf("couldn't stop what the run left: %v", errors.Join(errs...))
	}
	return nil
}

// inRunGroup says p is a live process in the session and group of the
// run whose first process was pid, started no earlier than start.
func inRunGroup(p, pid int, start uint64) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(p) + "/stat")
	if err != nil {
		return false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return false
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state), f[2] pgrp, f[3] session, f[19] starttime.
	if len(f) < 20 || f[0] == "Z" || f[2] != strconv.Itoa(pid) || f[3] != strconv.Itoa(pid) {
		return false
	}
	st, err := strconv.ParseUint(f[19], 10, 64)
	return err == nil && st >= start
}

// HoldVenv takes a shared hold on vLLM v's environment, to pass to the
// server it starts: the hold lasts as long as the server does, whoever
// started it and from whichever state folder, and afk local vllm rm
// can't take the environment while any is held.
func HoldVenv(data, v string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(data, "vllm", v+".inuse"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("vLLM %s is being removed", v)
	}
	return f, nil
}

// ClaimUnusedVenv is the hold afk local vllm rm takes: none while a
// server started on v still runs.
func ClaimUnusedVenv(data, v string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(data, "vllm", v+".inuse"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("a vLLM server started on %s still runs (from this or another AFK state folder); stop it first", v)
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}

// VenvInUse says a vLLM server started on v still holds its environment
// (from this or another AFK state folder). It reads /proc/locks rather
// than taking the lock itself, so asking never gets in the way of a run
// or an rm.
func VenvInUse(data, v string) bool {
	var st unix.Stat_t
	if err := unix.Stat(filepath.Join(data, "vllm", v+".inuse"), &st); err != nil {
		return false
	}
	b, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false
	}
	return locksHold(string(b), uint64(unix.Major(uint64(st.Dev))), uint64(unix.Minor(uint64(st.Dev))), st.Ino)
}

// locksHold says a server's shared FLOCK (HoldVenv's READ lock) in
// /proc/locks's text is on the file maj:min:ino. afk local vllm rm's
// WRITE lock on the same file isn't a server, and a blocked waiter holds
// nothing.
func locksHold(text string, maj, min, ino uint64) bool {
	for _, l := range strings.Split(text, "\n") {
		f := strings.Fields(l)
		// "1: FLOCK  ADVISORY  READ  1234 fd:01:5678 0 EOF"; a blocked
		// waiter's line has "->" after the number.
		if len(f) > 1 && f[1] == "->" {
			continue
		}
		if len(f) < 6 || f[1] != "FLOCK" || f[3] != "READ" {
			continue
		}
		parts := strings.Split(f[5], ":")
		if len(parts) != 3 {
			continue
		}
		// The device is in hex, the inode in decimal.
		ma, err1 := strconv.ParseUint(parts[0], 16, 64)
		mi, err2 := strconv.ParseUint(parts[1], 16, 64)
		n, err3 := strconv.ParseUint(parts[2], 10, 64)
		if err1 == nil && err2 == nil && err3 == nil && ma == maj && mi == min && n == ino {
			return true
		}
	}
	return false
}
