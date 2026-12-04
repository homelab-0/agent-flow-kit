package host

import (
	"os"
	"path/filepath"
)

// LockFile is the file a running host holds a lock on for its whole life.
// The system drops the lock when the process ends, however it ends, so a
// host that was killed never looks alive, even when its pid has gone to
// another process since.
const LockFile = "host.lock"

// Lock takes the host's lock in the state folder, or returns ErrRunning
// when another host holds it. The lock lasts until f is closed or the
// process ends.
func Lock(state string) (*os.File, error) {
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(state, LockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if !tryLock(f) {
		f.Close()
		return nil, ErrRunning
	}
	return f, nil
}

// Held reports whether a running host holds the lock in the state folder.
func Held(state string) bool {
	f, err := os.OpenFile(filepath.Join(state, LockFile), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if !locksWork {
		return true
	}
	if tryLock(f) {
		unlock(f)
		return false
	}
	return true
}

// Unlock lets the lock go when the host stops.
func Unlock(f *os.File) {
	if f == nil {
		return
	}
	unlock(f)
	name := f.Name()
	f.Close()
	if !locksWork {
		_ = os.Remove(name)
	}
}
