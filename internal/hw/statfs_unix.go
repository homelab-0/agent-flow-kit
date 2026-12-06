//go:build linux || darwin || freebsd

package hw

import "golang.org/x/sys/unix"

func statfs(path string) (free, total int64, dev uint64, err error) {
	var s unix.Statfs_t
	if err = unix.Statfs(path, &s); err != nil {
		return 0, 0, 0, err
	}
	var st unix.Stat_t
	if err = unix.Stat(path, &st); err != nil {
		return 0, 0, 0, err
	}
	bs := blockSize(&s)
	return int64(s.Bavail) * bs, int64(s.Blocks) * bs, uint64(st.Dev), nil //nolint:unconvert // types differ by OS
}

// sysMem is for systems without /proc/meminfo or sysctl's figure.
func sysMem() (total, avail int64, ok bool) { return 0, 0, false }
