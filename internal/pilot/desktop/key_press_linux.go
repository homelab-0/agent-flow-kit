package desktop

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var errUnproven = errors.New("could not tell when that Stop press began. Retry and wait for the prompt. This check needs Linux 6.5 or later.")

// clockTick is the unit of process start times in /proc. The kernel's USER_HZ
// is 100 on every Linux architecture that Go supports.
const clockTick = 10 * time.Millisecond

// bootTime reads the clock that process start times use. It includes sleep.
func bootTime() (time.Duration, error) {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts)
	return time.Duration(ts.Nano()), err
}

// startTime finds a process's start in its /proc stat line, rounded down to a
// clockTick. The program name comes first and may itself contain ") ".
func startTime(stat string) (time.Duration, bool) {
	fields := strings.Fields(stat[strings.LastIndex(stat, ")")+1:])
	if len(fields) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	return time.Duration(ticks) * clockTick, err == nil && ticks > 0
}

// peerStart reads when the process behind pidfd started. A later process can
// have taken over its pid, so the pid alone proves nothing.
func peerStart(pid, pidfd int) (time.Duration, bool) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	// Signal 0 only checks. If the peer still has its pid now, then it had it
	// during the read.
	if err != nil || unix.PidfdSendSignal(pidfd, 0, nil, 0) != nil {
		return 0, false
	}
	return startTime(string(stat))
}

// startedSince returns nil only if the process that connected c is known to
// have started after armed. When it connected proves nothing: a key press can
// launch a process that is then held up until another session is listening.
//
// It reads nothing from c and never waits for the peer. A peer that is gone,
// hidden or in the same clockTick as armed is refused.
func startedSince(c *net.UnixConn, armed time.Duration) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return errUnproven
	}
	var peer *unix.Ucred
	var pidfd int
	var pidErr, fdErr error
	if raw.Control(func(s uintptr) {
		peer, pidErr = unix.GetsockoptUcred(int(s), unix.SOL_SOCKET, unix.SO_PEERCRED)
		pidfd, fdErr = unix.GetsockoptInt(int(s), unix.SOL_SOCKET, unix.SO_PEERPIDFD)
	}) != nil {
		return errUnproven
	}
	if fdErr == nil {
		defer unix.Close(pidfd)
	}
	if pidErr != nil || peer.Pid <= 0 {
		return errUnproven
	}
	// A direct call in the guard's own process was not launched by a key, so
	// there is no launch to be late. This process holds its pid.
	if int(peer.Pid) == os.Getpid() {
		return nil
	}
	if fdErr != nil {
		return errUnproven
	}
	started, ok := peerStart(int(peer.Pid), pidfd)
	if !ok {
		return errUnproven
	}
	if started < armed {
		return errEarly
	}
	return nil
}
