//go:build !linux

package desktop

import (
	"context"
	"errors"
)

type windowRef struct{}

var errUnsupported = errors.New("desktop inspection is available on Linux only. Use afk pilot --text for the text companion")

func Discover(context.Context) (Inventory, error)        { return Inventory{}, errUnsupported }
func (Window) Inspect(context.Context) (Controls, error) { return Controls{}, errUnsupported }
func TestStop(context.Context, chan<- string) error {
	return errors.New("the global Stop test requires Linux")
}
