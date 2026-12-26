//go:build !linux

package companion

import (
	"context"
	"errors"
)

// Run is only available on Linux with Wayland. Here it returns an error at
// once, without any action.
func Run(context.Context, <-chan View, func(string)) error {
	return errors.New("the Pilot companion needs Linux with a Wayland desktop")
}
