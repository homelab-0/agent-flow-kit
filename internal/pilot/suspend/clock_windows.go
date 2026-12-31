package suspend

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel     = windows.NewLazySystemDLL("kernelbase.dll")
	everything = kernel.NewProc("QueryInterruptTime")
	awake      = kernel.NewProc("QueryUnbiasedInterruptTime") // without sleep and hibernation
)

// System is the computer's own Clock. Unlike on Linux, Go's own clock goes on while
// Windows sleeps, so adding both counts that time twice.
func System() (time.Duration, error) {
	return difference(func(all bool) (time.Duration, error) {
		read := map[bool]*windows.LazyProc{true: everything, false: awake}[all]
		if err := read.Find(); err != nil { // Call would panic
			return 0, err
		}
		var ticks uint64 // of 100 nanoseconds. Neither call can fail
		read.Call(uintptr(unsafe.Pointer(&ticks)))
		return time.Duration(ticks) * 100, nil
	})
}
