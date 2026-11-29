//go:build unix

package bg

import (
	"os"
	"syscall"
)

// tryLock takes an exclusive lock on f without waiting. The system drops
// it when the process ends, however it ends, so a dead supervisor never
// holds the folder.
func tryLock(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

func unlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
