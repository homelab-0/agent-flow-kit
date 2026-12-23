package core

import (
	"context"
	"os/exec"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/procgroup"
)

// A CLI may be a wrapper. Stop must reach the actual provider even when
// the wrapper exits first and its children have redirected their output.
func pilotHeadless(ctx context.Context, argv []string) (*exec.Cmd, func() error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	return cmd, func() error {
		_, err := procgroup.Run(ctx, cmd, nil, 250*time.Millisecond)
		return err
	}
}
