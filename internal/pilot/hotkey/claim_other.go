//go:build !linux

package hotkey

import (
	"context"
	"fmt"
)

// Taken says what already uses k, or "" if nothing does. It is ErrUnknown if this desktop can't tell.
func Taken(context.Context, Key) (string, error) {
	return "", fmt.Errorf("%w: on this system AFK can't ask yet", ErrUnknown)
}

// Claim gives AFK the keys until Close. It never changes a file. A key that is taken is an error that names it.
func Claim(context.Context, ...Action) (*Claimed, error) {
	return nil, fmt.Errorf("%w: on this system AFK can't have keys of its own yet", ErrUnknown)
}
