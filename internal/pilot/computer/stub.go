//go:build !linux && !windows

package computer

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("computer: seeing the screen needs Windows or a Linux Wayland desktop")

// Computer cannot be opened on this system.
type Computer struct{}

// Window cannot be remembered on this system.
type Window struct{}

func (Window) SameList(Window) bool { return false }

func Open(context.Context, string) (*Computer, error)                { return nil, errUnsupported }
func Monitors(context.Context) ([]Monitor, error)                    { return nil, errUnsupported }
func (*Computer) Look(context.Context) (Frame, error)                { return Frame{}, errUnsupported }
func (*Computer) Move(context.Context, int, int) error               { return errUnsupported }
func (*Computer) Click(context.Context, int, int, string, int) error { return errUnsupported }
func (*Computer) Drag(context.Context, int, int, int, int) error     { return errUnsupported }
func (*Computer) Scroll(context.Context, int, int, int, int) error   { return errUnsupported }
func (*Computer) Type(context.Context, string) error                 { return errUnsupported }
func (*Computer) Press(context.Context, string) error                { return errUnsupported }
func (*Computer) DetectsLock() bool                                  { return false }
func (*Computer) Focused(context.Context) (*Window, error)           { return nil, errUnsupported }
func (*Computer) Refocus(context.Context, *Window) error             { return errUnsupported }
func (*Computer) Release() error                                     { return nil }
func (*Computer) Close() error                                       { return nil }
