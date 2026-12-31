package computer

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// Window remembers one window so that it can be given the focus again. It says
// nothing about the window: titles and program names are never even read.
// Every call of Focused returns a new pointer, so compare what two point to,
// *a == *b, to learn whether they are the same window.
//
// Windows gives the number of a closed window out again, so the thread and the
// program it belongs to count as well, and when that program started.
type Window struct {
	number      windows.HWND
	thread, pid uint32
	started     windows.Filetime // zero if Windows doesn't say
}

// SameList reports whether both are windows. Windows' numbers hold for the whole
// session, so there is no list that could be read anew.
func (w Window) SameList(other Window) bool { return w.number != 0 && other.number != 0 }

func identify(number windows.HWND) (w Window, err error) {
	w.number = number
	if w.thread, err = windows.GetWindowThreadProcessId(number, &w.pid); err != nil || !windows.IsWindowVisible(number) {
		return Window{}, ErrWindowGone
	}
	if process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, w.pid); err == nil {
		defer windows.CloseHandle(process)
		var exit, kernel, user windows.Filetime
		_ = windows.GetProcessTimes(process, &w.started, &exit, &kernel, &user)
	}
	return w, nil
}

// foreground finds the window with the focus and waits a moment for there to be one.
func foreground(ctx context.Context) (windows.HWND, error) {
	for range 20 {
		if window := windows.GetForegroundWindow(); window != 0 {
			return window, ctx.Err()
		} else if err := pause(ctx, 10*time.Millisecond); err != nil {
			return 0, err
		}
	}
	return 0, errNoWindow
}

// inFront is the window with the focus, or the zero Window.
func inFront() Window {
	w, _ := identify(windows.GetForegroundWindow())
	return w
}

// Focused remembers the window that has the focus now. From then on Type and Press
// send keys only to that one, also after Refocus, until Focused names another.
func (c *Computer) Focused(ctx context.Context) (focused *Window, err error) {
	err = c.act(ctx, func(ctx context.Context) error {
		c.named = &Window{} // none, until it is known
		number, err := foreground(ctx)
		if err != nil {
			return err
		}
		w, err := identify(number)
		if err != nil {
			return errNoWindow // it closed just now
		}
		c.named, focused = &w, &w
		return nil
	})
	return focused, err
}

// Refocus gives a remembered window the focus and makes sure that it has it. One
// that is minimised comes back first. The focus can also move right after.
func (c *Computer) Refocus(ctx context.Context, window *Window) error {
	there := func(context.Context) error {
		if window == nil || window.number == 0 {
			return ErrWindowGone
		} else if now, err := identify(window.number); err != nil || now != *window {
			return ErrWindowGone
		}
		return nil
	}
	small := func() bool { is, _, _ := user32.NewProc("IsIconic").Call(uintptr(window.number)); return is != 0 }
	has := func() bool { return windows.GetForegroundWindow() == window.number && !small() }
	return c.act(ctx, there, func(ctx context.Context) error {
		if small() {
			user32.NewProc("ShowWindowAsync").Call(uintptr(window.number), 9) // SW_RESTORE
		}
		if !has() {
			// Windows lets the program that gave it the latest input choose the
			// window. This input is a mouse that neither moves nor clicks.
			if err := c.send(mouseInput(0, 0, 0, 0)); err != nil {
				return err
			}
			user32.NewProc("SetForegroundWindow").Call(uintptr(window.number)) // its answer is no proof, so look
		}
		for i := 0; !has(); i++ {
			if err := there(ctx); err != nil {
				return err
			} else if i == 100 {
				return errors.New("computer: Windows did not give the window the focus")
			} else if err := pause(ctx, 10*time.Millisecond); err != nil {
				return err
			}
		}
		// Let the program take the focus up, and see whether it kept it.
		return pause(ctx, 50*time.Millisecond)
	}, unlocked, there, func(context.Context) error {
		if !has() {
			return errors.New("computer: the focus was taken from the window again")
		}
		return nil
	})
}
