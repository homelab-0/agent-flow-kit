//go:build unix

package mcp

import (
	"context"
	"errors"
	"os"
	"strconv"
	"syscall"
	"time"
)

func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// readLock takes the one-read-at-a-time lock: an flock on a file, which
// the kernel drops when the process ends however it ends, so a bridge
// killed while 1Password was asking can't leave the others locked out.
func readLock(ctx context.Context, path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// runtimeDir is the user's runtime directory, found without the
// environment: some CLIs (Codex) start an MCP server with only a few
// variables, and every bridge must agree on where the lock is.
func runtimeDir() string {
	d := "/run/user/" + strconv.Itoa(os.Getuid())
	if fi, err := os.Stat(d); err == nil && fi.IsDir() && ownedByMe(fi) {
		return d
	}
	return os.Getenv("XDG_RUNTIME_DIR")
}
