package computer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// monitor is one output. x, y, w and h are in the compositor's layout.
type monitor struct {
	box
	id, global, xdg uint32
	name, maker     string
	transform       int
	pixels          [2]int // before it is turned, zero if the desktop didn't say
}

// A capture slower than this may have waited for the person.
const slowCapture = time.Second

// Computer is one Wayland desktop. Its methods may be called from any
// goroutine; they run one at a time and leave nothing held when they return.
type Computer struct {
	lock     chan struct{}
	mu       sync.Mutex // guards cancel and released
	cancel   context.CancelFunc
	released int

	pointer       uint32
	start         time.Time
	seen          monitor  // the monitor as the last picture showed it
	width, height int      // that picture's size
	buttons       []uint32 // held down now

	seat, keyboard, typer uint32
	seatKeyboard          bool
	theirs                []byte // the key map last seen in use, to put back
	mapped                bool   // our key map is in place of theirs

	detectsLock, locked bool
	lateLook            bool     // the last capture was given up on
	windows             *windows // followed from the first call of Focused on

	wl       *conn
	want     string // monitor name, or empty for the only one
	registry uint32
	globals  map[string][2]uint32 // interface to name and version
	monitors []*monitor
	shm      uint32
}

// Open connects to the desktop. monitorName may be empty if there is one monitor.
func Open(ctx context.Context, monitorName string) (*Computer, error) {
	wl, err := dial()
	if err != nil {
		return nil, err
	}
	c := &Computer{lock: make(chan struct{}, 1), wl: wl, want: monitorName, globals: map[string][2]uint32{}, start: time.Now()}
	if err := c.setup(ctx); err != nil {
		wl.close()
		return nil, err
	}
	return c, nil
}

// Monitors lists the monitors from left to right. It takes no picture, and adds no mouse or
// keyboard.
func Monitors(ctx context.Context) (all []Monitor, err error) {
	wl, err := dial()
	if err != nil {
		return nil, err
	}
	defer wl.close()
	c := &Computer{wl: wl, globals: map[string][2]uint32{}}
	if err := c.meet(ctx); err != nil {
		return nil, err
	}
	if err := c.refresh(ctx); err != nil {
		return nil, err
	}
	for _, m := range c.monitors {
		w, h := m.pixels[0], m.pixels[1]
		if w == 0 {
			w, h = m.w, m.h
		} else if m.transform&1 != 0 {
			w, h = h, w
		}
		all = append(all, Monitor{m.name, m.maker, m.x, w, h})
	}
	slices.SortStableFunc(all, func(a, b Monitor) int { return a.Left - b.Left })
	return all, nil
}

// meet hears what the desktop offers, and refuses one without what AFK needs.
func (c *Computer) meet(ctx context.Context) error {
	wl := c.wl
	c.registry = wl.id(func(opcode uint16, a *args) {
		name := a.u32()
		if opcode == 1 {
			c.monitors = slices.DeleteFunc(c.monitors, func(m *monitor) bool { return m.global == name })
			return
		}
		kind, version := a.str(), a.u32()
		if kind == "wl_output" {
			c.addMonitor(name, version)
		} else {
			c.globals[kind] = [2]uint32{name, version}
		}
	})
	wl.send(1, 1, c.registry)
	if err := wl.sync(ctx); err != nil {
		return err
	}
	needed := []string{"zxdg_output_manager_v1", "wl_shm", "zwlr_screencopy_manager_v1", "wl_seat", "zwlr_virtual_pointer_manager_v1", "zwp_virtual_keyboard_manager_v1"}
	var missing []string
	for _, kind := range needed {
		if _, ok := c.globals[kind]; !ok {
			missing = append(missing, kind)
		}
	}
	if missing != nil {
		return fmt.Errorf("computer: this desktop does not offer %s", strings.Join(missing, ", "))
	}
	return nil
}

func (c *Computer) setup(ctx context.Context) error {
	wl := c.wl
	if err := c.meet(ctx); err != nil {
		return err
	}
	c.shm = c.bind("wl_shm", 1, nil)
	c.seat = c.bind("wl_seat", 5, func(opcode uint16, a *args) {
		if opcode == 0 {
			c.seatKeyboard = a.u32()&2 != 0
		}
	})
	// Ask before the next wait, so a screen that is already locked is heard of.
	c.watchLock()
	if err := c.refresh(ctx); err != nil {
		return err
	}
	if _, err := c.choose(); err != nil { // better now than after the yes
		return err
	}
	// Learn the key map in use before adding a keyboard of our own.
	if err := c.learnKeymap(ctx); err != nil {
		return err
	}
	pointers := c.bind("zwlr_virtual_pointer_manager_v1", 1, nil)
	c.pointer = wl.id(nil)
	wl.send(pointers, 0, c.seat, c.pointer)
	typers := c.bind("zwp_virtual_keyboard_manager_v1", 1, nil)
	c.typer = wl.id(nil)
	wl.send(typers, 0, c.seat, c.typer)
	if err := wl.sync(ctx); err != nil {
		return err
	}
	// Programs need a moment to take up a newly added mouse and keyboard.
	return pause(ctx, 200*time.Millisecond)
}

func (c *Computer) watchLock() {
	if _, offered := c.globals["hyprland_lock_notifier_v1"]; !offered {
		return
	}
	notifier := c.bind("hyprland_lock_notifier_v1", 1, nil)
	notification := c.wl.id(func(opcode uint16, _ *args) { c.locked = opcode == 0 })
	c.wl.send(notifier, 1, notification)
	c.detectsLock = true
}

// DetectsLock reports whether this desktop says when its screen is locked. If
// it does not, a locked screen goes unnoticed and the caller should say so.
//
// Even when true it does not cover everything. The desktop says so only once
// every monitor has drawn the lock screen, or after some seconds, though the
// lock screen may take the keyboard sooner. A lock program that dies before
// drawing leaves the screen locked without a word, and one that does not use
// the session lock protocol is not heard of at all.
func (c *Computer) DetectsLock() bool { return c.detectsLock }

// unlocked hears the latest from the compositor and refuses a locked screen.
func (c *Computer) unlocked(ctx context.Context) error {
	if err := c.wl.sync(ctx); err != nil {
		return err
	}
	if c.locked {
		return ErrLocked
	}
	return ctx.Err()
}

// bind takes a new object number and announces it at once, because the
// compositor requires new numbers to arrive in the order they are taken.
func (c *Computer) bind(kind string, version uint32, h handler) uint32 {
	id := c.wl.id(h)
	g := c.globals[kind]
	c.wl.send(c.registry, 0, g[0], kind, min(version, g[1]), id)
	return id
}

func (c *Computer) addMonitor(global, version uint32) {
	m := &monitor{global: global}
	m.id = c.wl.id(func(opcode uint16, a *args) {
		switch opcode {
		case 0: // geometry ends in make, model, transform
			for range 5 {
				a.u32()
			}
			made, model := a.str(), a.str()
			if m.maker = strings.TrimSpace(made + " " + model); made == model || strings.Contains(m.maker, "Unknown") {
				m.maker = ""
			}
			m.transform = a.i32()
		case 1: // a mode it has, and with this flag the one in use
			if a.u32()&1 != 0 {
				m.pixels = [2]int{a.i32(), a.i32()}
			}
		case 4:
			m.name = a.str()
		}
	})
	c.wl.send(c.registry, 0, global, "wl_output", min(version, 4), m.id)
	c.monitors = append(c.monitors, m)
}

// refresh brings the monitor list and their places in the layout up to date.
func (c *Computer) refresh(ctx context.Context) error {
	// First hear of added and removed monitors, then ask about the new ones.
	if err := c.wl.sync(ctx); err != nil {
		return err
	}
	manager := uint32(0)
	for _, m := range c.monitors {
		if m.xdg != 0 {
			continue
		}
		if manager == 0 {
			manager = c.bind("zxdg_output_manager_v1", 3, nil)
		}
		m.xdg = c.wl.id(func(opcode uint16, a *args) {
			switch opcode {
			case 0:
				m.x, m.y = a.i32(), a.i32()
			case 1:
				m.w, m.h = a.i32(), a.i32()
			case 3:
				m.name = a.str()
			}
		})
		c.wl.send(manager, 1, m.xdg, m.id)
	}
	if manager != 0 {
		c.wl.send(manager, 0)
	}
	return c.wl.sync(ctx)
}

func (c *Computer) choose() (*monitor, error) {
	names := make([]string, len(c.monitors))
	for i, m := range c.monitors {
		names[i] = m.name
	}
	i, err := pick(names, c.want)
	if err != nil {
		return nil, err
	}
	return c.monitors[i], nil
}

// Look takes a picture of the monitor.
func (c *Computer) Look(ctx context.Context) (frame Frame, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err = c.do(ctx, func(ctx context.Context) error {
		if err := c.refresh(ctx); err != nil {
			return err
		}
		if err := c.unlocked(ctx); err != nil {
			return err
		}
		m, err := c.choose()
		if err != nil {
			return err
		}
		began := time.Now()
		s, err := c.capture(ctx, m)
		// A desktop that first asks the person whether the screen may be seen
		// can hand over the picture from before the answer. Take another.
		if err == nil && (c.lateLook || time.Since(began) > slowCapture) {
			s, err = c.capture(ctx, m)
		}
		// Giving up on a capture leaves the same doubt as running out of time.
		c.lateLook = errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
		if err != nil {
			return err
		}
		if err := c.unlocked(ctx); err != nil {
			return err
		}
		turn := m.transform
		// Hyprland hands over the picture already upright, though it still
		// reports the turn. Only Hyprland offers globals named after itself.
		for kind := range c.globals {
			if strings.HasPrefix(kind, "hyprland_") {
				turn = 0
			}
		}
		frame, err = picture(s, turn)
		if err == nil {
			c.seen, c.width, c.height = *m, frame.Width, frame.Height
		}
		return err
	})
	if err != nil {
		return Frame{}, err
	}
	return frame, nil
}

func (c *Computer) capture(ctx context.Context, m *monitor) (s shot, err error) {
	wl := c.wl
	var offered, listed, ready, failed bool
	version := min(c.globals["zwlr_screencopy_manager_v1"][1], 3)
	manager := c.bind("zwlr_screencopy_manager_v1", version, nil)
	frame := wl.id(func(opcode uint16, a *args) {
		switch opcode {
		case 0:
			if offered {
				return // a second offer must not change what was checked
			}
			s.format, s.width, s.height, s.stride = a.u32(), a.i32(), a.i32(), a.i32()
			offered, listed = true, version < 3
		case 1:
			s.flipped = a.u32()&1 != 0
		case 2:
			ready = true
		case 3:
			failed = true
		case 6:
			listed = true
		}
	})
	wl.send(manager, 0, frame, 0, m.id)
	// Hyprland drops a manager's frames with it, so it outlives this capture.
	defer wl.send(manager, 2)
	defer wl.send(frame, 1)
	refused := errors.New("computer: the compositor refused to capture the screen")
	late := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("computer: no picture in time; the desktop may be waiting for permission to capture, or the monitor may be off: %w", err)
		}
		return err
	}
	if err := wl.wait(ctx, func() bool { return listed || failed }); err != nil {
		return s, late(err)
	}
	if failed || !offered {
		return s, refused
	}
	if err := s.check(); err != nil {
		return s, err
	}
	file, err := memory(int64(s.stride * s.height))
	if err != nil {
		return s, err
	}
	defer file.Close()
	pool := wl.id(nil)
	wl.sendFile(file, c.shm, 0, pool, s.stride*s.height)
	buffer := wl.id(nil)
	wl.send(pool, 0, buffer, 0, s.width, s.height, s.stride, s.format)
	wl.send(pool, 1)
	wl.send(frame, 0, buffer)
	defer wl.send(buffer, 0)
	if err := wl.wait(ctx, func() bool { return ready || failed }); err != nil {
		return s, late(err)
	}
	if failed {
		return s, refused
	}
	s.pix = make([]byte, s.stride*s.height)
	_, err = file.ReadAt(s.pix, 0)
	return s, err
}

// letGo must be called with the lock held. It ignores the action's context.
func (c *Computer) letGo() error {
	if len(c.buttons) == 0 && !c.mapped {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, button := range c.buttons {
		c.wl.send(c.pointer, 2, c.now(), button, uint32(0))
		c.wl.send(c.pointer, 4)
	}
	var err error
	if c.mapped {
		err = c.restoreKeymap(ctx)
	}
	if err = errors.Join(err, c.wl.sync(ctx)); err != nil {
		if c.wl.dead != nil {
			c.wl.close() // closing the connection takes the virtual devices away
		}
		return err
	}
	c.buttons, c.mapped = nil, false
	return nil
}

func (c *Computer) now() uint32 { return uint32(time.Since(c.start).Milliseconds()) }

// settle waits for the compositor, then gives programs time to react.
func (c *Computer) settle(ctx context.Context, d time.Duration) error {
	if err := c.wl.sync(ctx); err != nil {
		return err
	}
	return pause(ctx, d)
}

// Close releases and disconnects, which removes the virtual devices.
func (c *Computer) Close() error {
	err := c.Release()
	c.lock <- struct{}{}
	defer func() { <-c.lock }()
	if c.windows != nil {
		c.windows.close()
		c.windows = nil
	}
	c.wl.close()
	c.wl.dead = errors.New("computer: closed")
	return err
}
