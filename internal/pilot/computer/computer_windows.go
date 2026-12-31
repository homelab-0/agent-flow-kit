package computer

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	advapi32 = windows.NewLazySystemDLL("advapi32.dll")
	wtsapi32 = windows.NewLazySystemDLL("wtsapi32.dll")
)

var errOld = errors.New("computer: this needs Windows 10 version 1703 or newer")

type monitor struct {
	box  // on the whole desktop, on which the main one is at 0,0
	name string
}

// Computer is the desktop of the person who runs AFK. Its methods may be called
// from any goroutine; they run one at a time and leave nothing held when they
// return.
type Computer struct {
	lock     chan struct{}
	mu       sync.Mutex // guards cancel and released
	cancel   context.CancelFunc
	released int

	want          string  // monitor name, or empty for the only one
	seen          monitor // the monitor as the last picture showed it
	width, height int     // that picture's size
	held          []input // what lets go of the keys and buttons that are down now
	named         *Window // the only one that gets keys, nil if Focused was never called
	level         uint32  // how much Windows lets this program do
	closed        bool
}

// Open gets ready to use the desktop. monitorName may be empty if there is one monitor.
func Open(ctx context.Context, monitorName string) (*Computer, error) {
	undo, err := realPixels()
	if err != nil {
		return nil, err
	}
	undo()
	level, err := integrity(windows.GetCurrentProcessId())
	if err != nil {
		return nil, fmt.Errorf("computer: Windows does not say which rights AFK has: %w", err)
	}
	return &Computer{lock: make(chan struct{}, 1), want: strings.TrimPrefix(monitorName, `\\.\`), level: level}, ctx.Err()
}

// realPixels keeps the caller on a thread for which Windows counts in real pixels on
// every monitor, whatever their scales, until undo.
func realPixels() (undo func(), err error) {
	dpi := user32.NewProc("SetThreadDpiAwarenessContext")
	if dpi.Find() != nil { // Call would panic
		return nil, errOld
	}
	runtime.LockOSThread()
	before, _, _ := dpi.Call(^uintptr(3)) // -4 is per monitor, version 2
	if before == 0 {
		runtime.UnlockOSThread()
		return nil, errOld
	}
	return func() { dpi.Call(before); runtime.UnlockOSThread() }, nil
}

type step = func(context.Context) error

// act takes steps in real pixels. The first one that fails is the last.
func (c *Computer) act(ctx context.Context, steps ...step) error {
	return c.do(ctx, func(ctx context.Context) error {
		if c.closed {
			return errors.New("computer: closed")
		}
		undo, err := realPixels()
		if err != nil {
			return err
		}
		defer undo()
		// letGo is for what a locked screen kept down.
		return each(ctx, slices.Concat([]step{unlocked, func(context.Context) error { return c.letGo() }}, steps)...)
	})
}

func each(ctx context.Context, steps ...step) error {
	for _, s := range steps {
		if err := s(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// DetectsLock reports that a locked screen is always noticed, and so is the
// desktop on which Windows asks for a password or an administrator's rights.
func (c *Computer) DetectsLock() bool { return true }

// unlocked refuses when it isn't this desktop that the person has in front of them.
func unlocked(ctx context.Context) error {
	const getsInput, thisSession, extended = 6, 0xFFFFFFFF, 25 // UOI_IO, WTS_CURRENT_SESSION, WTSSessionInfoEx
	var input, size uint32
	var info *[5]uint32 // the beginning of WTSINFOEXW: level, nothing, session, state, flags
	desktop, _, _ := user32.NewProc("GetThreadDesktop").Call(uintptr(windows.GetCurrentThreadId()))
	ok, _, err := user32.NewProc("GetUserObjectInformationW").Call(desktop, getsInput, uintptr(unsafe.Pointer(&input)), 4, uintptr(unsafe.Pointer(&size)))
	if ok != 0 && input == 0 {
		return ErrAway
	} else if ok != 0 {
		ok, _, err = wtsapi32.NewProc("WTSQuerySessionInformationW").Call(0, thisSession, extended, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&size)))
	}
	if ok == 0 || info == nil {
		return fmt.Errorf("computer: Windows does not say whether the screen is locked: %w", err)
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(info)))
	if info[0] != 1 || info[4] != 1 {
		return ErrAway // or not known
	}
	return ctx.Err()
}

// monitors lists what the desktop is shown on.
func monitors() (all []monitor) {
	for i := uintptr(0); ; i++ {
		const attached, mirroring, current = 1, 8, 0xFFFFFFFF
		d, mode := displayDevice{size: 840}, displayMode{size: 220}
		if ok, _, _ := user32.NewProc("EnumDisplayDevicesW").Call(0, i, uintptr(unsafe.Pointer(&d)), 0); ok == 0 {
			return all
		}
		ok, _, _ := user32.NewProc("EnumDisplaySettingsExW").Call(uintptr(unsafe.Pointer(&d.name)), current, uintptr(unsafe.Pointer(&mode)), 0)
		if ok != 0 && d.state&(attached|mirroring) == attached {
			b := box{int(mode.x), int(mode.y), int(mode.width), int(mode.height)}
			all = append(all, monitor{b, strings.TrimPrefix(windows.UTF16ToString(d.name[:]), `\\.\`)})
		}
	}
}

// Monitors is not needed yet, as afk pilot drive is only for Linux.
func Monitors(context.Context) ([]Monitor, error) {
	return nil, errors.New("computer: AFK can't list the monitors of Windows yet")
}

// choose finds the monitor to use. It also returns where all of them lie.
func (c *Computer) choose() (monitor, []box, error) {
	var names []string
	var boxes []box
	all := monitors()
	for _, m := range all {
		names, boxes = append(names, m.name), append(boxes, m.box)
	}
	i, err := pick(names, c.want)
	if err != nil {
		return monitor{}, nil, err
	}
	return all[i], boxes, nil
}

// Look takes a picture of the monitor, only in memory. Windows leaves out the
// mouse pointer, and shows a window that forbids pictures as black.
func (c *Computer) Look(ctx context.Context) (frame Frame, err error) {
	var m monitor
	var s shot
	err = c.act(ctx, func(context.Context) error {
		if m, _, err = c.choose(); err == nil {
			s, err = capture(m.box)
		}
		return err
	}, unlocked, func(context.Context) error {
		f, err := picture(s, 0)
		if err == nil {
			frame, c.seen, c.width, c.height = f, m, f.Width, f.Height
		}
		return err
	})
	return frame, err
}

func capture(b box) (shot, error) {
	s := shot{format: 1, width: b.w, height: b.h, stride: b.w * 4}
	if err := s.check(); err != nil {
		return s, err
	}
	s.pix = make([]byte, s.stride*s.height)
	const copyWithLayered = 0x00CC0020 | 0x40000000 // SRCCOPY, CAPTUREBLT
	w, h := uintptr(b.w), uintptr(b.h)
	screen, _, _ := user32.NewProc("GetDC").Call(0) // if this or the next fails, so does the copying
	defer user32.NewProc("ReleaseDC").Call(0, screen)
	memory, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(screen)
	defer gdi32.NewProc("DeleteDC").Call(memory)
	bitmap, _, _ := gdi32.NewProc("CreateCompatibleBitmap").Call(screen, w, h)
	defer gdi32.NewProc("DeleteObject").Call(bitmap)
	before, _, _ := gdi32.NewProc("SelectObject").Call(memory, bitmap)
	ok, _, err := gdi32.NewProc("BitBlt").Call(memory, 0, 0, w, h, screen, uintptr(b.x), uintptr(b.y), copyWithLayered)
	gdi32.NewProc("SelectObject").Call(memory, before) // GetDIBits wants it so
	if ok != 0 && before != 0 {
		info := [10]uint32{40, uint32(b.w), uint32(-b.h), 1 | 32<<16} // BITMAPINFOHEADER: 32 bits a pixel, top row first
		ok, _, err = gdi32.NewProc("GetDIBits").Call(memory, bitmap, 0, h, uintptr(unsafe.Pointer(&s.pix[0])), uintptr(unsafe.Pointer(&info)), 0)
	}
	if before == 0 || ok != h {
		return s, fmt.Errorf("computer: Windows gave no picture of the screen: %w", err)
	}
	return s, nil
}

// letGo must be called with the lock held. What Windows doesn't take, as while
// the screen is locked, is kept for the next time.
func (c *Computer) letGo() error { return c.send(c.held...) }

// Close is Release, after which every call fails.
func (c *Computer) Close() error {
	err := c.Release()
	c.lock <- struct{}{}
	defer func() { <-c.lock }()
	c.closed = true
	return err
}
