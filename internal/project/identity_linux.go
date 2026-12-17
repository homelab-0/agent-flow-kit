package project

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Inode numbers alone may be recycled immediately after a checkout is
// deleted. Without birth time, leave checkout weighting off.
func gitIdentity(path string) string {
	var st unix.Statx_t
	const need = unix.STATX_TYPE | unix.STATX_INO | unix.STATX_BTIME
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, need|unix.STATX_MTIME, &st); err != nil || st.Mask&need != need || st.Btime.Sec == 0 {
		return ""
	}
	id := fmt.Sprintf("linux:%d:%d:%d:%d:%d", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		return digest(id)
	case unix.S_IFREG:
		if st.Mask&unix.STATX_MTIME != 0 {
			return digest(fmt.Sprintf("%s:%d:%d", id, st.Mtime.Sec, st.Mtime.Nsec))
		}
	}
	return ""
}
