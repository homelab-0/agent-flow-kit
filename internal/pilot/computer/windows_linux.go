package computer

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

const toplevels = "zwlr_foreign_toplevel_manager_v1"

// Window remembers one window so that it can be given the focus again. It says
// nothing about the window: titles and program names are never even read.
// Every call of Focused returns a new pointer, so compare what two point to,
// *a == *b, to learn whether they are the same window.
type Window struct {
	of   *toplevel
	from *windows
}

type toplevel struct {
	id           uint32
	active, gone bool
}

// windows follows the desktop's windows on a connection of its own. That one is
// read all the time, because a program that keeps changing its title would
// otherwise fill an idle connection until the compositor dropped it.
type windows struct {
	mu      sync.Mutex // guards wl, its handlers and every toplevel
	wl      *conn
	seat    uint32
	open    map[*toplevel]bool
	changed chan struct{} // closed after each batch of events
	done    chan struct{} // closed when reading ends
}

func followWindows(ctx context.Context) (*windows, error) {
	wl, err := dial()
	if err != nil {
		return nil, err
	}
	w := &windows{wl: wl, open: map[*toplevel]bool{}, changed: make(chan struct{}), done: make(chan struct{})}
	found := map[string][2]uint32{}
	registry := wl.id(func(opcode uint16, a *args) {
		if opcode == 0 {
			name, kind := a.u32(), a.str()
			found[kind] = [2]uint32{name, a.u32()}
		}
	})
	go w.read()
	w.mu.Lock()
	wl.send(1, 1, registry)
	if err = w.sync(ctx); err == nil {
		bind := func(kind string, version uint32, h handler) uint32 {
			id := wl.id(h)
			wl.send(registry, 0, found[kind][0], kind, min(version, found[kind][1]), id)
			return id
		}
		w.seat = bind("wl_seat", 5, nil)
		bind(toplevels, 3, w.announce)
		err = w.sync(ctx)
	}
	w.mu.Unlock()
	if err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

// announce takes up a window the compositor tells of, under the number it chose.
func (w *windows) announce(opcode uint16, a *args) {
	if opcode != 0 {
		return
	}
	t := &toplevel{id: a.u32()}
	w.open[t] = true
	w.wl.handlers[t.id] = func(opcode uint16, a *args) {
		switch opcode {
		case 4: // the states it is in; 2 is activated
			t.active = false
			for n := a.u32() / 4; n > 0 && !a.bad; n-- {
				t.active = a.u32() == 2 || t.active
			}
		case 6: // closed
			t.active, t.gone = false, true
			delete(w.open, t)
			delete(w.wl.handlers, t.id)
			w.wl.send(t.id, 7)
		}
	}
}

func (w *windows) read() {
	defer close(w.done)
	buf := make([]byte, 4096)
	for {
		n, err := w.wl.sock.Read(buf)
		w.mu.Lock()
		w.wl.in = append(w.wl.in, buf[:max(n, 0)]...)
		w.wl.handle()
		if w.wl.dead == nil && err != nil {
			w.wl.dead = fmt.Errorf("computer: lost the compositor: %v", err)
		}
		close(w.changed)
		w.changed = make(chan struct{})
		dead := w.wl.dead
		w.mu.Unlock()
		if dead != nil {
			return
		}
	}
}

// until waits for done to report true. The caller holds mu.
func (w *windows) until(ctx context.Context, done func() bool) error {
	for w.wl.dead == nil {
		if done() {
			return ctx.Err()
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		w.mu.Lock()
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return w.wl.dead
}

func (w *windows) sync(ctx context.Context) error {
	done := false
	w.wl.send(1, 0, w.wl.id(func(uint16, *args) { done = true }))
	return w.until(ctx, func() bool { return done })
}

func (w *windows) close() {
	_ = w.wl.sock.Close()
	<-w.done
}

// withWindows runs action with the window list, on an unlocked screen.
func (c *Computer) withWindows(ctx context.Context, action func(context.Context, *windows) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.do(ctx, func(ctx context.Context) error {
		if err := c.unlocked(ctx); err != nil {
			return err
		}
		if _, offered := c.globals[toplevels]; !offered {
			return ErrNoFocusControl
		}
		// A list whose connection alone was lost is dropped and read anew.
		if old := c.windows; old != nil {
			old.mu.Lock()
			lost := old.wl.dead != nil
			old.mu.Unlock()
			if lost {
				old.close()
				c.windows = nil
			}
		}
		if c.windows == nil {
			w, err := followWindows(ctx)
			if err != nil {
				return err
			}
			c.windows = w
		}
		c.windows.mu.Lock()
		defer c.windows.mu.Unlock()
		// action may let go of mu, but holds it again when it returns.
		if err := c.windows.sync(ctx); err != nil {
			return err
		}
		return action(ctx, c.windows)
	})
}

// Focused remembers the window that has the focus now.
func (c *Computer) Focused(ctx context.Context) (focused *Window, err error) {
	err = c.withWindows(ctx, func(_ context.Context, w *windows) error {
		var active []*toplevel
		for t := range w.open {
			if t.active {
				active = append(active, t)
			}
		}
		if len(active) != 1 {
			return ErrNoFocus
		}
		focused = &Window{of: active[0], from: w}
		return nil
	})
	return focused, err
}

// Refocus gives a remembered window the focus and waits until the desktop says
// it has it. On some desktops, Hyprland among them, a panel or launcher can
// hold the keyboard although the window counts as active, so the caller must
// look at the screen before typing. The focus can also move right after.
func (c *Computer) Refocus(ctx context.Context, window *Window) error {
	return c.withWindows(ctx, func(ctx context.Context, w *windows) error {
		if window == nil || window.from != w || window.of.gone {
			return ErrWindowGone
		}
		w.wl.send(window.of.id, 4, w.seat)
		err := w.until(ctx, func() bool { return window.of.active || window.of.gone })
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("computer: the desktop did not give the window the focus: %w", err)
		case err != nil:
			return err
		case window.of.gone:
			return ErrWindowGone
		}
		// Let the program take the focus up. Meanwhile the list is read, so
		// that a window that closed or lost the focus again is noticed.
		w.mu.Unlock()
		err = pause(ctx, 50*time.Millisecond)
		w.mu.Lock()
		if err == nil {
			err = w.sync(ctx)
		}
		// The screen may have locked meanwhile; then the focus means nothing.
		if err == nil {
			err = c.unlocked(ctx)
		}
		switch {
		case err != nil:
			return err
		case window.of.gone:
			return ErrWindowGone
		case !window.of.active:
			return errors.New("computer: the focus was taken from the window again")
		}
		return nil
	})
}
