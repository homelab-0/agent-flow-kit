package core

import (
	"context"
	"os/exec"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// A CLI may be a batch file or start others. Stop must reach them all, at once.
func pilotHeadless(ctx context.Context, argv []string) (*exec.Cmd, func() error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	return cmd, func() error { return procgroup.Run(ctx, cmd) }
}
