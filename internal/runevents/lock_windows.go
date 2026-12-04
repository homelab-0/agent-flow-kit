//go:build windows

package runevents

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockAt is the byte the lock is on (the lock file holds nothing).
const lockAt = 0

// locksWork is true: a held lock tells a live writer from a dead one.
const locksWork = true

// tryLock takes an exclusive lock on f without waiting. The system drops
// it when the process ends, however it ends, so a writer that was killed
// never looks alive.
func tryLock(f *os.File) bool {
	ol := windows.Overlapped{Offset: lockAt}
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol) == nil
}

func unlock(f *os.File) {
	ol := windows.Overlapped{Offset: lockAt}
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
}
