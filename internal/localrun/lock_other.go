//go:build !unix && !windows

package localrun

import "os"

// tryLock can't lock here; containers AFK runs need Linux anyway.
func tryLock(*os.File) bool { return true }

func unlock(*os.File) {}
