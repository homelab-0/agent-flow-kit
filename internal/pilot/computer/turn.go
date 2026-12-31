//go:build linux || windows

package computer

import (
	"context"
	"errors"
	"time"
)

var errReleased = errors.New("computer: stopped by release")

// do runs one action and afterwards lets go of whatever it left held.
func (c *Computer) do(ctx context.Context, action func(context.Context) error) (err error) {
	c.mu.Lock()
	before := c.released
	c.mu.Unlock()
	select {
	case c.lock <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.lock }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	c.cancel = cancel
	stopped := before != c.released
	c.mu.Unlock()
	if stopped {
		return errReleased
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.letGo()) }()
	return action(ctx)
}

// Release stops the running action and any waiting one, and lets go of every
// key and button.
func (c *Computer) Release() error {
	c.mu.Lock()
	c.released++
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.lock <- struct{}{}
	defer func() { <-c.lock }()
	return c.letGo()
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
	return ctx.Err()
}
