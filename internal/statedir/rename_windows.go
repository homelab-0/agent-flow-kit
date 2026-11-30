package statedir

import (
	"os"

	"golang.org/x/sys/windows"
)

// renameNoReplace renames old to new only if new doesn't exist
// (fs.ErrExist otherwise): MoveFileEx without MOVEFILE_REPLACE_EXISTING.
func renameNoReplace(old, new string) error {
	from, err := windows.UTF16PtrFromString(old)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(new)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: old, New: new, Err: err}
	}
	return nil
}
