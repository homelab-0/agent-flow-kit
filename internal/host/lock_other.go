//go:build !unix && !windows

package host

import "os"

// tryLock can't lock here: the lock file alone says a host runs.
func tryLock(*os.File) bool { return true }

func unlock(*os.File) {}

const locksWork = false
