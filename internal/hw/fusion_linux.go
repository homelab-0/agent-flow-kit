//go:build linux

package hw

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// From the kernel's include/uapi/drm/amdgpu_drm.h.
const (
	// DRM_IOCTL_AMDGPU_INFO: _IOW('d', DRM_COMMAND_BASE+DRM_AMDGPU_INFO,
	// struct drm_amdgpu_info), which is 32 bytes.
	ioctlAMDGPUInfo = 1<<30 | 32<<16 | 'd'<<8 | (0x40 + 0x05)
	amdgpuInfoDev   = 0x16 // AMDGPU_INFO_DEV_INFO
	// ids_flags' offset in struct drm_amdgpu_info_device, and the flag
	// the driver sets on a GPU that is part of the CPU.
	idsFlagsAt    = 136
	idsFlagFusion = 0x01
)

// amdgpuInfo is struct drm_amdgpu_info.
type amdgpuInfo struct {
	ReturnPointer uint64
	ReturnSize    uint32
	Query         uint32
	_             [16]byte
}

// amdFusion asks amdgpu, through a render node, whether the GPU is part
// of the CPU (AMDGPU_IDS_FLAGS_FUSION).
func amdFusion(node string) (fusion, ok bool) {
	if filepath.Base(node) != node {
		return false, false
	}
	f, err := os.OpenFile("/dev/dri/"+node, os.O_RDWR, 0)
	if err != nil {
		return false, false
	}
	defer f.Close()
	// The kernel writes its answer to an address handed over as a
	// number, which Go doesn't follow if it moves the memory (a stack
	// that grows). So the answer goes to memory Go doesn't manage.
	buf, err := unix.Mmap(-1, 0, os.Getpagesize(), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		return false, false
	}
	defer unix.Munmap(buf) //nolint:errcheck
	fd := f.Fd()
	req := &amdgpuInfo{ReturnPointer: uint64(uintptr(unsafe.Pointer(&buf[0]))), ReturnSize: idsFlagsAt + 8, Query: amdgpuInfoDev}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, ioctlAMDGPUInfo, uintptr(unsafe.Pointer(req)))
	runtime.KeepAlive(f)
	if errno != 0 {
		return false, false
	}
	return binary.NativeEndian.Uint64(buf[idsFlagsAt:])&idsFlagFusion != 0, true
}
