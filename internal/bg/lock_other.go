//go:build !unix && !windows

package bg

import "os"

// tryLock can't lock here; one supervisor at a time is then up to you.
func tryLock(*os.File) bool { return true }

func unlock(*os.File) {}
