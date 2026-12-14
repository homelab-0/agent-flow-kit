package statefile

import (
	"errors"
	"os"
)

// OpenRegular opens a file relative to a pinned directory. A file may
// have been replaced since the caller checked its type, mode and size.
func OpenRegular(root *os.Root, name string, expected os.FileInfo) (*os.File, error) {
	file, err := openRead(root, name)
	if err != nil {
		return nil, err
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, expected) || st.Size() != expected.Size() || st.Mode() != expected.Mode() {
		file.Close()
		return nil, errors.New("file changed before opening")
	}
	return file, nil
}
