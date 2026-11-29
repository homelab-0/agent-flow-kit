//go:build windows

package bg

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockAt is the byte the lock is on: past the pid written at the start of
// the file, so others can still read it.
const lockAt = 1 << 20

// tryLock takes an exclusive lock on f without waiting. The system drops
// it when the process ends, however it ends, so a dead supervisor never
// holds the folder.
func tryLock(f *os.File) bool {
	ol := windows.Overlapped{Offset: lockAt}
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol) == nil
}

func unlock(f *os.File) {
	ol := windows.Overlapped{Offset: lockAt}
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
}
