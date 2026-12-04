//go:build unix

package runevents

import (
	"os"
	"syscall"
)

// locksWork is true: a held lock tells a live writer from a dead one.
const locksWork = true

// tryLock takes an exclusive lock on f without waiting. The system drops
// it when the process ends, however it ends, so a writer that was killed
// never looks alive.
func tryLock(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

func unlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
