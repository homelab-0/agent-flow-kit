//go:build windows

package hw

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func statfs(path string) (free, total int64, dev uint64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, 0, err
	}
	var avail, tot, all uint64
	if err = windows.GetDiskFreeSpaceEx(p, &avail, &tot, &all); err != nil {
		return 0, 0, 0, err
	}
	// The volume stands for the filesystem: paths on the same drive
	// share it.
	vol := strings.ToUpper(filepath.VolumeName(path))
	var h uint64
	for _, r := range vol {
		h = h*31 + uint64(r)
	}
	return int64(avail), int64(tot), h, nil
}

type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func sysMem() (total, avail int64, ok bool) {
	var m memoryStatusEx
	m.length = uint32(unsafe.Sizeof(m))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, 0, false
	}
	return int64(m.totalPhys), int64(m.availPhys), true
}
