//go:build !unix && !windows

package runevents

import "os"

// locksWork is false here: Writing goes by the lock file alone.
const locksWork = false

// tryLock can't lock here: a writer can't be told from a dead one.
func tryLock(*os.File) bool { return true }

func unlock(*os.File) {}
