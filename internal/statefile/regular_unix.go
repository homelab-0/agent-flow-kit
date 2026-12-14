//go:build unix

package statefile

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// os.Root follows in-tree links. Open the final component relative to
// its pinned parent so even a replacement link or FIFO is harmless.
func openRead(root *os.Root, name string) (*os.File, error) {
	parent, err := root.OpenFile(filepath.Dir(name), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), filepath.Base(name), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
