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
	// The volume stands for the filesystem: paths on the same volume
	// share it. A link or mounted folder can put a path on another
	// volume than its drive letter says, so the volume is found from
	// the folder the link leads to.
	vol := volumeID(path)
	var h uint64
	for _, r := range vol {
		h = h*31 + uint64(r)
	}
	return int64(avail), int64(tot), h, nil
}

// volumeID names the volume holding path: its GUID path when Windows
// gives one, else the mount folder, else the drive letter.
func volumeID(path string) string {
	real := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		real = r
	}
	p, err := windows.UTF16PtrFromString(real)
	if err != nil {
		return strings.ToUpper(filepath.VolumeName(path))
	}
	root := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p, &root[0], uint32(len(root))); err != nil {
		return strings.ToUpper(filepath.VolumeName(real))
	}
	guid := make([]uint16, 64)
	if err := windows.GetVolumeNameForVolumeMountPoint(&root[0], &guid[0], uint32(len(guid))); err == nil {
		return windows.UTF16ToString(guid)
	}
	return strings.ToUpper(windows.UTF16ToString(root))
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
