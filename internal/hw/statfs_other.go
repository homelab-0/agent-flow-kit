//go:build !linux && !darwin && !freebsd && !windows

package hw

import "errors"

// statfs isn't read on these systems; their model folders show no disk
// row rather than a wrong one.
func statfs(string) (free, total int64, dev uint64, err error) {
	return 0, 0, 0, errors.New("disk space isn't read on this system")
}

func sysMem() (total, avail int64, ok bool) { return 0, 0, false }
