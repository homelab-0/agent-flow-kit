package hw

import "golang.org/x/sys/unix"

// blockSize is the unit Linux counts f_bavail and f_blocks in: the
// fragment size, which FUSE and network filesystems can set apart from
// the block size (df uses it too).
func blockSize(s *unix.Statfs_t) int64 {
	if s.Frsize > 0 {
		return s.Frsize
	}
	return s.Bsize
}
