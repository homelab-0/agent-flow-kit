package main

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// nativeCrashStep is one setting of this process. safe reads it from the kernel.
type nativeCrashStep struct {
	safe func() (bool, error)
	set  func() error
}

// nativeCrashOff keeps what is said to Pilot out of ordinary crash dumps, those of the
// programs that Pilot starts from then on included. Call it before there is anything to
// hide or anything started, and go no further if it fails.
//
//   - A soft limit of zero prevents core files. Linux ignores it if core_pattern hands
//     dumps to a program, as systemd-coredump and Apport have it.
//   - A coredump_filter of zero leaves all ordinary memory out of any dump: heap, stacks,
//     shared memory and mapped files. Programs inherit it, also through exec.
//   - Linux makes no dump at all of a process that is not dumpable. An exec resets this, so
//     it is only for Pilot itself.
//
// So a dump of a helper can still be made. It has the registers, which can hold a few bytes
// of anything, the command line and the names of mapped files. Out of reach are a program
// that changes its own settings, and a privileged crash service or anyone else who may read
// the memory of a process directly.
//
// Nothing here can be undone, because the memory keeps old words until the process ends.
// Other programs of the same user can't inspect Pilot any more. A desktop portal may want
// to, so don't combine this with the shortcut portal.
func nativeCrashOff() error {
	return nativeCrashSteps(nativeCrashLimit, nativeCrashFilter("/proc/self/coredump_filter"), nativeCrashDump)
}

// nativeCrashSteps takes the steps in order. It leaves alone what is safe already, believes
// only what it reads back, and after a failure keeps what it has done.
func nativeCrashSteps(steps ...nativeCrashStep) error {
	for _, step := range steps {
		safe, err := step.safe()
		if err == nil && !safe {
			if err = step.set(); err == nil {
				safe, err = step.safe()
			}
		}
		if err != nil || !safe {
			return nativeShown{"Could not keep what you say out of crash dumps, so Pilot did not open.", err}
		}
	}
	return nil
}

var nativeCrashLimit = nativeCrashStep{
	safe: func() (bool, error) {
		var core unix.Rlimit
		err := unix.Getrlimit(unix.RLIMIT_CORE, &core)
		return core.Cur == 0, err
	},
	set: func() error {
		var core unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_CORE, &core); err != nil {
			return err
		}
		return unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Max: core.Max})
	},
}

// nativeCrashFilter must come before nativeCrashDump, after which the file belongs to root.
func nativeCrashFilter(path string) nativeCrashStep {
	return nativeCrashStep{
		safe: func() (bool, error) {
			text, err := os.ReadFile(path)
			if err != nil {
				return false, err
			}
			filter, err := strconv.ParseUint(strings.TrimSpace(string(text)), 16, 64)
			return filter == 0, err
		},
		set: func() error {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteString("0")
			return errors.Join(err, f.Close())
		},
	}
}

var nativeCrashDump = nativeCrashStep{
	safe: func() (bool, error) {
		dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		return dumpable == 0, err
	},
	set: func() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) },
}
