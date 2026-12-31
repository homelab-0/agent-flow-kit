//go:build !linux && !windows

package core

import (
	"context"
	"os/exec"
)

func pilotHeadless(ctx context.Context, argv []string) (*exec.Cmd, func() error) {
	return defaultHeadless(ctx, argv)
}
