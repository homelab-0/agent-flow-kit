package computer

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"time"
)

func (c *Computer) learnKeymap(ctx context.Context) error {
	if c.keyboard == 0 && c.seatKeyboard {
		c.keyboard = c.wl.id(func(opcode uint16, a *args) {
			if opcode != 0 {
				return
			}
			format, size := a.u32(), a.u32()
			if len(c.wl.fds) == 0 {
				return
			}
			f := os.NewFile(uintptr(c.wl.fds[0]), "keymap")
			c.wl.fds = c.wl.fds[1:]
			defer f.Close()
			if format == 1 && size < 1<<22 && !c.mapped {
				data := make([]byte, size)
				if _, err := f.ReadAt(data, 0); err == nil || errors.Is(err, io.EOF) {
					c.theirs = data
				}
			}
		})
		c.wl.send(c.seat, 1, c.keyboard)
	}
	return c.wl.sync(ctx)
}

// restoreKeymap puts the person's key map back on the seat.
func (c *Computer) restoreKeymap(ctx context.Context) error {
	c.setModifiers(0)
	// Give programs time to read the last keys with our map.
	if err := errors.Join(c.wl.sync(ctx), pause(ctx, 50*time.Millisecond)); err != nil || c.theirs == nil {
		return err
	}
	err := c.setKeymap(c.theirs)
	c.setModifiers(0)
	return err
}

func (c *Computer) setKeymap(data []byte) error {
	file, err := memory(0)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	c.wl.sendFile(file, c.typer, 0, uint32(1), uint32(len(data)))
	return nil
}

func (c *Computer) modEvent(mask uint32) []byte {
	return request(c.typer, 2, mask, uint32(0), uint32(0), uint32(0))
}

func (c *Computer) keyEvent(code int, state uint32) []byte {
	return request(c.typer, 1, c.now(), uint32(code), state)
}

func (c *Computer) setModifiers(mask uint32) { c.wl.write(c.modEvent(mask), nil) }

// useKeymap puts our keys in place and waits until programs can have read them,
// so the first key is not lost.
func (c *Computer) useKeymap(ctx context.Context, keys []key) error {
	if err := c.unlocked(ctx); err != nil {
		return err
	}
	c.mapped = true
	if err := c.setKeymap([]byte(keymap(keys))); err != nil {
		return err
	}
	c.setModifiers(0)
	return c.settle(ctx, 60*time.Millisecond)
}

// tap presses and lets go of a key in one write, so that not even a killed
// process can leave it down.
func (c *Computer) tap(ctx context.Context, code int) error {
	if err := c.unlocked(ctx); err != nil {
		return err
	}
	c.wl.write(append(c.keyEvent(code, 1), c.keyEvent(code, 0)...), nil)
	return c.settle(ctx, 4*time.Millisecond)
}

// Type types text exactly. A newline is the Enter key.
func (c *Computer) Type(ctx context.Context, text string) error {
	runs, err := spell(text)
	if err != nil || len(runs) == 0 {
		return err
	}
	return c.do(ctx, func(ctx context.Context) error {
		if err := c.learnKeymap(ctx); err != nil {
			return err
		}
		for _, r := range runs {
			if err := c.useKeymap(ctx, r.keys); err != nil {
				return err
			}
			for _, code := range r.codes {
				if err := c.tap(ctx, code); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// Press taps a key with its modifiers, such as "ctrl+l", "enter" or "super".
func (c *Computer) Press(ctx context.Context, s string) error {
	mods, main, err := chord(s)
	if err != nil {
		return err
	}
	return c.do(ctx, func(ctx context.Context) error {
		if err := c.learnKeymap(ctx); err != nil {
			return err
		}
		if err := c.useKeymap(ctx, main); err != nil {
			return err
		}
		if err := c.unlocked(ctx); err != nil {
			return err
		}
		// The whole chord goes in one write, so no key can be left down.
		var down, up []byte
		mask := uint32(0)
		for _, m := range mods {
			up = slices.Concat(c.modEvent(mask), c.keyEvent(m.code, 0), up)
			mask |= m.mask
			down = slices.Concat(down, c.keyEvent(m.code, 1), c.modEvent(mask))
		}
		for _, k := range main {
			down = append(down, c.keyEvent(k.code, 1)...)
			up = append(c.keyEvent(k.code, 0), up...)
		}
		c.wl.write(append(down, up...), nil)
		return c.settle(ctx, 4*time.Millisecond)
	})
}
