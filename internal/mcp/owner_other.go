//go:build !unix

package mcp

import (
	"context"
	"os"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/statefile"
)

func ownedByMe(os.FileInfo) bool { return true }

// readLock takes the one-read-at-a-time lock. Without flock this is a
// lock directory, which a killed bridge leaves for its stale time.
func readLock(ctx context.Context, path string) (func(), error) {
	wait := 3 * time.Minute
	if dl, ok := ctx.Deadline(); ok {
		wait = time.Until(dl)
	}
	l, err := statefile.Acquire(path+".d", wait, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	return l.Release, nil
}

func runtimeDir() string { return os.Getenv("XDG_RUNTIME_DIR") }
