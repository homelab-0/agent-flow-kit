package computer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// send gives Windows events that go in together, with nothing of the person's
// between them. It can take only the first few, and then says so.
func (c *Computer) send(events ...input) error {
	if len(events) == 0 {
		return nil
	}
	n, _, err := user32.NewProc("SendInput").Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
	c.held = holding(c.held, events[:min(int(n), len(events))])
	if int(n) < len(events) {
		return fmt.Errorf("computer: Windows took only %d of %d events of the mouse or keyboard: %w", n, len(events), err)
	}
	return nil
}

func (c *Computer) sending(wait time.Duration, events ...input) step {
	return func(ctx context.Context) error {
		if err := c.send(events...); err != nil {
			return err
		}
		return pause(ctx, wait) // for programs to react
	}
}

// free waits a second for the person to hold nothing that would turn a click or a
// character into something else. Their keyboard and mouse are the same as AFK's.
func free(ctx context.Context) error {
	const mouse, win = "a mouse button", "the Windows key"
	keys := map[uintptr]string{1: mouse, 2: mouse, 4: mouse, 5: mouse, 6: mouse, vkShift: "Shift", vkCtrl: "Ctrl", vkAlt: "Alt", 0x5B: win, 0x5C: win}
	for tries := 0; ; tries++ {
		held := ""
		for vk, name := range keys {
			if state, _, _ := user32.NewProc("GetAsyncKeyState").Call(vk); state&0x8000 != 0 {
				held = name
			}
		}
		if held == "" {
			return ctx.Err()
		} else if tries == 50 {
			return fmt.Errorf("computer: nothing more was sent, because the person holds %s down", held)
		} else if err := pause(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
}

var errRights = errors.New("computer: the program there runs as administrator or as somebody else, and Windows keeps AFK's mouse and keys from it, so it did not get them")

// reach refuses a window that Windows would keep the input from without a word.
func (c *Computer) reach(window windows.HWND) error {
	var pid uint32
	if window == 0 {
		return nil
	} else if _, err := windows.GetWindowThreadProcessId(window, &pid); err != nil {
		return fmt.Errorf("computer: the window there has just closed: %w", err)
	}
	level, err := integrity(pid)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) || level > c.level {
		return errRights
	}
	return err
}

// integrity is how much Windows lets a program do. Input goes only to programs
// with the same or less.
func integrity(pid uint32) (uint32, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	var size uint32
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return 0, err
	}
	defer token.Close()
	_ = windows.GetTokenInformation(token, windows.TokenIntegrityLevel, nil, 0, &size) // says the size
	// Windows writes a pointer into the buffer, which must not move then. Call
	// puts it on the heap; windows.GetTokenInformation would leave it on the stack.
	buffer := make([]uint64, size/8+1)
	if ok, _, err := advapi32.NewProc("GetTokenInformation").Call(uintptr(token), windows.TokenIntegrityLevel, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)*8), uintptr(unsafe.Pointer(&size))); ok == 0 {
		return 0, err
	}
	sid := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buffer[0])).Label.Sid
	return sid.SubAuthority(uint32(sid.SubAuthorityCount()) - 1), nil
}

// at gives pixel x,y of the last picture on the whole desktop to what a step does there.
func (c *Computer) at(x, y int, do func(ctx context.Context, px, py int32, there input) error) step {
	return func(ctx context.Context) error {
		if err := inside(x, y, c.width, c.height); err != nil {
			return err
		}
		m, all, err := c.choose()
		if err != nil {
			return err
		} else if m != c.seen {
			return errMonitor
		}
		left, top := m.x, m.y
		for _, o := range all {
			left, top = min(left, o.x), min(top, o.y)
		}
		px, py, w, h := place(m.box, all, x, y, c.width, c.height) // thousandths from left, top
		dx, dy := int(px/1000), int(py/1000)
		return do(ctx, int32(left+dx), int32(top+dy), mouseInput(spot(dx, int(w/1000)), spot(dy, int(h/1000)), 0, mouseMove))
	}
}

// glide moves the mouse, with whatever is held.
func (c *Computer) glide(x, y int) step {
	return c.at(x, y, func(ctx context.Context, _, _ int32, there input) error {
		return each(ctx, unlocked, c.sending(10*time.Millisecond, there))
	})
}

// arrived waits until the mouse is there, give or take a pixel for rounding.
func (c *Computer) arrived(x, y int) step {
	return c.at(x, y, func(ctx context.Context, px, py int32, _ input) error {
		for range 30 {
			var now [2]int32
			ok, _, _ := user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&now)))
			if ok != 0 && max(now[0]-px, px-now[0], now[1]-py, py-now[1]) <= 1 {
				return nil
			} else if err := pause(ctx, 10*time.Millisecond); err != nil {
				return err
			}
		}
		return errors.New("computer: the mouse is not where AFK moved it; the person may be moving it, or a program keeps it elsewhere")
	})
}

// wheelSetting says which window the wheel turns, see wheelReaches. A Windows that
// doesn't know the setting turns the one with the focus, which is 0.
func wheelSetting() (setting uint32) {
	user32.NewProc("SystemParametersInfoW").Call(0x201C, 0, uintptr(unsafe.Pointer(&setting)), 0) // SPI_GETMOUSEWHEELROUTING
	return setting
}

// under refuses to act on a window that Windows would keep these events from.
func (c *Computer) under(x, y int, events ...input) step {
	return c.at(x, y, func(_ context.Context, px, py int32, _ input) error {
		window, _, _ := user32.NewProc("WindowFromPoint").Call(uintptr(uint32(px)) | uintptr(uint32(py))<<32)
		if len(events) > 0 && events[0].data[3]&(mouseWheel|mouseWheelRight) != 0 {
			top, _, _ := user32.NewProc("GetAncestor").Call(window, 2) // GA_ROOT
			if err := wheelReaches(wheelSetting(), windows.HWND(top), windows.GetForegroundWindow()); err != nil {
				return err
			}
		}
		return c.reach(windows.HWND(window))
	})
}

// mouse sends events at x,y once all is well there.
func (c *Computer) mouse(x, y int, wait time.Duration, events ...input) step {
	return func(ctx context.Context) error {
		return each(ctx, free, c.arrived(x, y), unlocked, c.under(x, y, events...), c.sending(wait, events...))
	}
}

func button(name string) []input {
	swapped, _, _ := user32.NewProc("GetSystemMetrics").Call(23) // SM_SWAPBUTTON
	return buttonInput(name, swapped != 0)
}

func (c *Computer) Move(ctx context.Context, x, y int) error {
	return c.act(ctx, free, c.glide(x, y), c.arrived(x, y))
}

func (c *Computer) Click(ctx context.Context, x, y int, name string, count int) error {
	events := button(name) // in one call, so that not even a killed AFK leaves it down
	if len(events) != 2 || count < 1 || count > 5 {
		return fmt.Errorf("computer: cannot click %q %d times", name, count)
	}
	click := c.mouse(x, y, 40*time.Millisecond, events...)
	return c.act(ctx, append([]step{free, c.glide(x, y)}, slices.Repeat([]step{click}, count)...)...)
}

// Drag holds the left button for about a fifth of a second. Nothing else here
// holds anything between two calls of Windows.
func (c *Computer) Drag(ctx context.Context, x1, y1, x2, y2 int) error {
	left := button("left")
	steps := []step{c.under(x2, y2), free, c.glide(x1, y1), c.mouse(x1, y1, 10*time.Millisecond, left[0])}
	for i := range 16 {
		steps = append(steps, c.glide(x1+(x2-x1)*(i+1)/16, y1+(y2-y1)*(i+1)/16))
	}
	return c.act(ctx, append(steps, c.arrived(x2, y2), c.sending(40*time.Millisecond, left[1]))...)
}

// Scroll turns the wheel dx notches right and dy notches down at x,y.
func (c *Computer) Scroll(ctx context.Context, x, y, dx, dy int) error {
	if max(dx, -dx, dy, -dy) > 100 {
		return errors.New("computer: scroll at most 100 notches at a time")
	}
	steps := []step{free, c.glide(x, y), c.arrived(x, y)}
	for _, notch := range wheel(dx, dy) {
		steps = append(steps, c.mouse(x, y, 10*time.Millisecond, notch))
	}
	return c.act(ctx, steps...)
}

// part is something to type or press, and how long to wait after it.
type part struct {
	events func(layout) ([]input, error)
	wait   time.Duration
}

// keys sends parts, each for the keyboard layout of the window that Focused named
// last, or else of the one in front at the beginning. Should another one get the
// focus meanwhile, the rest is not sent. With turns it waits for that in the end.
func (c *Computer) keys(ctx context.Context, turns bool, parts ...part) error {
	var aim Window
	steps := []step{func(context.Context) (err error) { aim, err = target(c.named, inFront()); return err }}
	for _, p := range parts {
		steps = append(steps, free, unlocked, func(ctx context.Context) error {
			if err := c.reach(aim.number); err != nil {
				return err
			}
			on := uintptr(windows.GetKeyboardLayout(aim.thread))
			events, err := p.events(layout{func(half uint16) int {
				found, _, _ := user32.NewProc("VkKeyScanExW").Call(uintptr(half), on)
				return int(int16(found))
			}, func(vk uint16) uint16 {
				code, _, _ := user32.NewProc("MapVirtualKeyExW").Call(uintptr(vk), 0, on)
				return uint16(code)
			}})
			if err != nil {
				return err
			} else if _, err := target(&aim, inFront()); err != nil {
				return err
			}
			return c.sending(p.wait, events...)(ctx)
		})
	}
	if turns {
		steps = append(steps, func(ctx context.Context) error { return turned(ctx, aim.number, windows.GetForegroundWindow) })
	}
	return c.act(ctx, steps...)
}

// Type types text exactly, whatever the keyboard layout. A newline is the Enter key.
func (c *Computer) Type(ctx context.Context, text string) error {
	if _, err := spell(text); err != nil || text == "" {
		return err
	}
	var all []part
	for _, piece := range pieces(text) {
		all = append(all, part{func(on layout) ([]input, error) { return typing(piece, on), nil }, settles(piece)})
	}
	return c.keys(ctx, false, all...)
}

// Press taps a key with its modifiers, such as "ctrl+l", "enter" or "super",
// going by the keyboard layout of the window that gets it. After a chord with the
// Windows key or Alt it gives another window a moment to come up.
func (c *Computer) Press(ctx context.Context, s string) error {
	mods, _, err := chord(s)
	if err != nil {
		return err
	}
	return c.keys(ctx, switches(mods), part{func(on layout) ([]input, error) { return chording(s, on) }, pressWait})
}
