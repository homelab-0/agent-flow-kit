//go:build windows

package signin

import (
	"context"
	"errors"
	"os/exec"
)

func command(ctx context.Context, bin string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, args...)
}

func killGroup(*exec.Cmd) {}

func supported() error {
	return errors.New("signing a CLI in from another machine isn't available on Windows hosts yet")
}
