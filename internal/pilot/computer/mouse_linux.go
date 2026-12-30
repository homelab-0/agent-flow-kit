package computer

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var buttonCodes = map[string]uint32{"left": 0x110, "right": 0x111, "middle": 0x112, "": 0x110}

// to puts the mouse on pixel x,y of the last picture.
func (c *Computer) to(ctx context.Context, x, y int) error {
	// This also hears whether the screen has been locked.
	if err := c.refresh(ctx); err != nil {
		return err
	}
	if c.locked {
		return ErrLocked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.width == 0 {
		return errors.New("computer: look at the screen before using the mouse")
	}
	if x < 0 || y < 0 || x >= c.width || y >= c.height {
		return fmt.Errorf("computer: %d,%d is outside the %dx%d picture", x, y, c.width, c.height)
	}
	m, err := c.choose()
	if err != nil {
		return err
	}
	if *m != c.seen {
		return errors.New("computer: the monitor changed since the last picture, look again")
	}
	all := make([]box, len(c.monitors))
	for i, o := range c.monitors {
		all[i] = o.box
	}
	px, py, width, height := place(m.box, all, x, y, c.width, c.height)
	c.wl.send(c.pointer, 1, c.now(), px, py, width, height)
	c.wl.send(c.pointer, 4)
	return c.settle(ctx, 20*time.Millisecond)
}

func (c *Computer) button(ctx context.Context, code uint32, down bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	state := uint32(0)
	if down {
		// Letting go is always allowed; pressing is not.
		if err := c.unlocked(ctx); err != nil {
			return err
		}
		state, c.buttons = 1, []uint32{code}
	}
	c.wl.send(c.pointer, 2, c.now(), code, state)
	c.wl.send(c.pointer, 4)
	if !down {
		c.buttons = nil
	}
	return c.settle(ctx, 40*time.Millisecond)
}

func (c *Computer) Move(ctx context.Context, x, y int) error {
	return c.do(ctx, func(ctx context.Context) error { return c.to(ctx, x, y) })
}

func (c *Computer) Click(ctx context.Context, x, y int, button string, count int) error {
	code, ok := buttonCodes[button]
	if !ok || count < 1 || count > 5 {
		return fmt.Errorf("computer: cannot click %q %d times", button, count)
	}
	return c.do(ctx, func(ctx context.Context) error {
		err := c.to(ctx, x, y)
		for i := 0; i < count && err == nil; i++ {
			if err = c.button(ctx, code, true); err == nil {
				err = c.button(ctx, code, false)
			}
		}
		return err
	})
}

func (c *Computer) Drag(ctx context.Context, x1, y1, x2, y2 int) error {
	return c.do(ctx, func(ctx context.Context) error {
		if c.width > 0 && (x2 < 0 || y2 < 0 || x2 >= c.width || y2 >= c.height) {
			return fmt.Errorf("computer: drag ends outside the picture at %d,%d", x2, y2)
		}
		if err := c.to(ctx, x1, y1); err != nil {
			return err
		}
		if err := c.button(ctx, buttonCodes["left"], true); err != nil {
			return err
		}
		const steps = 16
		for i := 1; i <= steps; i++ {
			if err := c.to(ctx, x1+(x2-x1)*i/steps, y1+(y2-y1)*i/steps); err != nil {
				return err
			}
		}
		return c.button(ctx, buttonCodes["left"], false)
	})
}

// Scroll turns the wheel dx notches right and dy notches down at x,y.
func (c *Computer) Scroll(ctx context.Context, x, y, dx, dy int) error {
	if max(dx, -dx, dy, -dy) > 100 {
		return errors.New("computer: scroll at most 100 notches at a time")
	}
	return c.do(ctx, func(ctx context.Context) error {
		if err := c.to(ctx, x, y); err != nil {
			return err
		}
		for axis, n := range []int{dy, dx} {
			step := 1
			if n < 0 {
				step, n = -1, -n
			}
			for range n {
				if err := c.unlocked(ctx); err != nil {
					return err
				}
				c.wl.send(c.pointer, 5, uint32(0))                                // from a wheel
				c.wl.send(c.pointer, 7, c.now(), uint32(axis), step*15*256, step) // 15 units, fixed point
				c.wl.send(c.pointer, 4)
				if err := c.settle(ctx, 10*time.Millisecond); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
