//go:build !unix && !windows

package runevents

import "os"

// tryLock can't lock here: a writer can't be told from a dead one.
func tryLock(*os.File) bool { return true }

func unlock(*os.File) {}
