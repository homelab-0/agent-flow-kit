package computer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestWindowsDesk uses the desktop of the person who runs it, but only two windows
// of its own there. It runs only with AFK_WINDOWS_DESK=1, or =ask, which also asks
// the person to do a few things. The second window belongs to a second process, which
// the first starts with "window".
func TestWindowsDesk(t *testing.T) {
	mode := os.Getenv("AFK_WINDOWS_DESK")
	if mode == "" {
		t.Skip("set AFK_WINDOWS_DESK to 1 or ask")
	}
	runtime.LockOSThread() // this thread and the window's count in real pixels
	defer runtime.UnlockOSThread()
	user32.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
	if mode == "window" {
		fmt.Println(openWindow(0x288C14).main)
		_, _ = io.Copy(io.Discard, os.Stdin) // ends with the first process, however that ends
		return
	}
	limit := 45 * time.Second
	if mode == "ask" {
		limit = 8 * time.Minute
	}
	defer time.AfterFunc(limit+10*time.Second, func() { // ending takes the windows away
		fmt.Println("DOES NOT WORK: the test hung and was ended")
		os.Exit(1)
	}).Stop()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	d := &desk{t: t, ctx: ctx, ask: mode == "ask", a: openWindow(0x5A1EC8)}
	defer d.summary()
	defer user32.NewProc("PostMessageW").Call(d.a.main, 0x10, 0, 0) // WM_CLOSE
	closeB := d.second()
	defer closeB()
	all := monitors()
	if d.b == nil || len(all) == 0 {
		d.say("getting a second window and a monitor", errors.New("there is none"))
		return
	}
	for _, m := range all {
		d.look(m)
	}
	if err := d.use(all[0]); err != nil {
		d.say("looking again at the first monitor", err)
		return
	}
	defer d.c.Close()
	d.mouse(len(all))
	d.keyboard()
	d.focus(closeB)
	if d.ask {
		d.person()
	}
	_ = d.c.Close()
	d.say("refusing everything after the end", unless(d.c.Move(ctx, 1, 1) != nil, "it still moved the mouse"))
	d.say("leaving no key or button down", free(ctx))
}

// window is one coloured window with a text field and a button.
type window struct {
	main, edit, button uintptr
	mu                 sync.Mutex
	seen               []arrival
}

type arrival struct {
	kind uint32
	w, l uintptr
	ctrl bool
	caps bool // Caps Lock is on
	at   time.Time
}

func (w *window) take(kinds ...uint32) (found []arrival) {
	time.Sleep(100 * time.Millisecond) // for the last ones to come in
	w.mu.Lock()
	defer w.mu.Unlock()
	found, w.seen = w.seen, nil
	return slices.DeleteFunc(found, func(m arrival) bool { return !slices.Contains(kinds, m.kind) })
}

func (w *window) handle(number, kind, wp, lp uintptr) uintptr {
	switch kind {
	case 0x02: // WM_DESTROY
		user32.NewProc("PostQuitMessage").Call(0)
	case 0x2E0: // WM_DPICHANGED: keep the size
		return 0
	case 0x201: // the field loses the keyboard when the colour is clicked
		user32.NewProc("SetFocus").Call(number)
		fallthrough
	case 0x100, 0x111, 0x202, 0x203, 0x204, 0x207, 0x20A, 0x20E: // key, button, mouse buttons, wheels
		ctrl, _, _ := user32.NewProc("GetKeyState").Call(vkCtrl)
		caps, _, _ := user32.NewProc("GetKeyState").Call(0x14)
		w.mu.Lock()
		w.seen = append(w.seen, arrival{uint32(kind), wp, lp, ctrl&0x8000 != 0, caps&1 != 0, time.Now()})
		w.mu.Unlock()
	}
	answer, _, _ := user32.NewProc("DefWindowProcW").Call(number, kind, wp, lp)
	return answer
}

func openWindow(colour uintptr) *window {
	w, ready := &window{}, make(chan bool)
	go func() {
		runtime.LockOSThread()
		user32.NewProc("SetThreadDpiAwarenessContext").Call(^uintptr(3))
		brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(colour)
		name := windows.StringToUTF16Ptr("AFK check")
		// WNDCLASSEXW: size and style (it hears of double clicks), what handles messages, colour, name.
		class := [10]uintptr{80 | 8<<32, windows.NewCallback(w.handle), 6: brush, 8: uintptr(unsafe.Pointer(name))}
		user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
		create := func(top uintptr, class, text *uint16, style, parent uintptr) uintptr {
			made, _, _ := user32.NewProc("CreateWindowExW").Call(top, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(text)), style, 0, 0, 100, 100, parent, 0, 0, 0)
			return made
		}
		const popup, child, visible, lines = 0x80000000, 0x40000000, 0x10000000, 0x1044
		w.main = create(8, name, name, popup|visible, 0) // on top of all others
		w.edit = create(0, windows.StringToUTF16Ptr("EDIT"), nil, child|visible|lines, w.main)
		w.button = create(0, windows.StringToUTF16Ptr("BUTTON"), windows.StringToUTF16Ptr("Test"), child|visible, w.main)
		close(ready)
		var m [6]uintptr // MSG
		for {
			if more, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(more) <= 0 {
				return
			}
			user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	<-ready
	return w
}

// second starts the process with window B. The function it returns ends that.
func (d *desk) second() func() {
	program, _ := os.Executable()
	second := exec.Command(program, "-test.run=^TestWindowsDesk$")
	second.Env = append(os.Environ(), "AFK_WINDOWS_DESK=window")
	in, _ := second.StdinPipe()
	out, _ := second.StdoutPipe()
	_ = second.Start() // if this fails, so does the reading
	w := &window{}
	if _, err := fmt.Fscanln(out, &w.main); err == nil && w.main != 0 {
		d.b = w
	}
	return sync.OnceFunc(func() { _ = in.Close(); _ = second.Wait() })
}

func unless(ok bool, format string, a ...any) error {
	if ok {
		return nil
	}
	return fmt.Errorf(format, a...)
}

// desk is the run of the checks on one monitor.
type desk struct {
	t             *testing.T
	ctx           context.Context
	ask           bool
	c             *Computer
	m             monitor
	f             Frame
	a, b          *window
	facts, failed []string
	checks        int
}

func (d *desk) say(what string, err error) {
	line := "works: " + what
	if err != nil {
		line = "DOES NOT WORK: " + what + ": " + err.Error()
		d.failed = append(d.failed, line)
		d.t.Fail()
	}
	d.checks++
	fmt.Println(line)
}

func (d *desk) summary() {
	v := windows.RtlGetVersion()
	keys, language := uintptr(windows.GetKeyboardLayout(0)), make([]uint16, 85)
	windows.NewLazySystemDLL("kernel32.dll").NewProc("LCIDToLocaleName").Call(keys&0xFFFF, uintptr(unsafe.Pointer(&language[0])), 85, 0)
	fmt.Printf("\n----- copy from here -----\nWindows %d.%d.%d, keyboard %s %08X, mouse buttons swapped: %v, wheel setting %d\n%s\n%d of %d checks work\n%s\n----- to here -----\n",
		v.MajorVersion, v.MinorVersion, v.BuildNumber, windows.UTF16ToString(language), uint32(keys), button("left")[0].data[3] == 8, wheelSetting(),
		strings.Join(d.facts, "\n"), d.checks-len(d.failed), d.checks, strings.Join(d.failed, "\n"))
}

// use puts the windows on a monitor, larger on one with more pixels, and looks.
func (d *desk) use(m monitor) (err error) {
	d.m = m
	for i, w := range []*window{d.a, d.b} {
		user32.NewProc("SetWindowPos").Call(w.main, ^uintptr(0), uintptr(m.x+d.px(40+470*i)), uintptr(m.y+d.px(40)), uintptr(d.px(460)), uintptr(d.px(330)), 0x10)
	}
	user32.NewProc("MoveWindow").Call(d.a.edit, uintptr(d.px(10)), uintptr(d.px(10)), uintptr(d.px(440)), uintptr(d.px(140)), 1)
	user32.NewProc("MoveWindow").Call(d.a.button, uintptr(d.px(10)), uintptr(d.px(170)), uintptr(d.px(120)), uintptr(d.px(40)), 1)
	time.Sleep(300 * time.Millisecond)
	if d.c, err = Open(d.ctx, m.name); err != nil {
		return err
	}
	d.f, err = d.c.Look(d.ctx)
	return err
}

func (d *desk) px(n int) int { return n * max(1400, d.m.w) / 1400 }

// at is where place x,y of window A or B is in the picture. B is 470 further right.
func (d *desk) at(x, y int) (int, int) {
	return d.px(40+x) * d.f.Width / d.m.w, d.px(40+y) * d.f.Height / d.m.h
}

const colourX, colourY, inB = 300, 250, 470

// mine makes sure that the mouse can only hit a window of the test at these places.
func (d *desk) mine(places ...[2]int) error {
	for _, p := range places {
		hit, _, _ := user32.NewProc("WindowFromPoint").Call(uintptr(uint32(d.m.x+d.px(40+p[0]))) | uintptr(uint32(d.m.y+d.px(40+p[1])))<<32)
		top, _, _ := user32.NewProc("GetAncestor").Call(hit, 2)
		if top != d.a.main && top != d.b.main {
			return errors.New("not tried, because another window lies over the test's own")
		}
	}
	return nil
}

func (d *desk) click(x, y int, button string, count int) error {
	if err := d.mine([2]int{x, y}); err != nil {
		return err
	}
	px, py := d.at(x, y)
	return d.c.Click(d.ctx, px, py, button, count)
}

func (d *desk) look(m monitor) {
	err := d.use(m)
	dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(d.a.main)
	d.facts = append(d.facts, fmt.Sprintf("%s: %dx%d at %d,%d, scale %d%%", m.name, m.w, m.h, m.x, m.y, dpi*100/96))
	if err == nil {
		err = d.colours()
	}
	d.say("seeing the test's windows at the right place on "+m.name, err)
	if err == nil {
		d.a.take()
		err = d.click(70, 190, "left", 1)
		_ = d.c.Close()
		if n := len(d.a.take(0x111)); err == nil && n != 1 {
			err = fmt.Errorf("the button was pressed %d times", n)
		}
		d.say("clicking a button on "+m.name, err)
	}
}

// colours looks for the edges of both windows in the picture.
func (d *desk) colours() error {
	img, err := png.Decode(bytes.NewReader(d.f.PNG))
	if err != nil {
		return err
	}
	red, green := [2]uint32{200, 20}, [2]uint32{30, 140}
	for _, p := range [][4]int{{4, 325, 0, 1}, {455, 325, 0, 1}, {455, 4, 0, 1}, {-6, 325, 0, 0}, {455, 336, 0, 0}, {inB + 4, 4, 1, 1}, {inB + 455, 325, 1, 1}, {inB + 466, 325, 1, 0}} {
		x, y := d.at(p[0], p[1]) // then the window, and whether its colour is there
		r, g, _, _ := img.At(x, y).RGBA()
		near := max(r>>8, red[p[2]])-min(r>>8, red[p[2]]) < 16 && max(g>>8, green[p[2]])-min(g>>8, green[p[2]]) < 16
		if near != (p[3] == 1) {
			return fmt.Errorf("at %d,%d of the picture is red %d and green %d", x, y, r>>8, g>>8)
		}
	}
	return nil
}

func (d *desk) mouse(monitors int) {
	if c, err := Open(d.ctx, ""); err == nil && monitors > 1 {
		_, err = c.Look(d.ctx)
		d.say("asking which monitor", unless(err != nil && strings.Contains(err.Error(), d.m.name), "got %v", err))
	}
	clicks := func(what, button string, count int, kinds ...uint32) {
		time.Sleep(600 * time.Millisecond) // or it would count with the click before
		d.a.take()
		err := d.click(colourX, colourY, button, count)
		if got := d.a.take(0x201, 0x203, 0x204, 0x207); err == nil && !slices.EqualFunc(got, kinds, func(m arrival, k uint32) bool { return m.kind == k }) {
			err = fmt.Errorf("%d other events arrived", len(got))
		}
		d.say(what, err)
	}
	clicks("double click", "left", 2, 0x201, 0x203)
	clicks("right click", "right", 1, 0x204)
	clicks("middle click", "middle", 1, 0x207)
	time.Sleep(600 * time.Millisecond)
	err := d.mine([2]int{180, 200}, [2]int{400, 300})
	x1, y1 := d.at(180, 200)
	x2, y2 := d.at(400, 300)
	if err == nil {
		err = d.c.Drag(d.ctx, x1, y1, x2, y2)
		near := func(m arrival, x, y int) bool {
			dx, dy := int(int16(m.l))-d.px(x), int(int16(m.l>>16))-d.px(y)
			return max(dx, -dx, dy, -dy) <= d.m.w/d.f.Width+2
		}
		if got := d.a.take(0x201, 0x202); len(got) == 2 && near(got[0], 180, 200) && near(got[1], 400, 300) {
			d.facts = append(d.facts, fmt.Sprintf("a drag held the button for %d ms", got[1].at.Sub(got[0].at).Milliseconds()))
		} else if err == nil {
			err = fmt.Errorf("it did not begin and end where it should, %d events", len(got))
		}
	}
	d.say("drag", err)
	if err == nil {
		done := make(chan error)
		go func() { done <- d.c.Drag(d.ctx, x1, y1, x2, y2) }()
		time.Sleep(120 * time.Millisecond)
		err = d.c.Release()
		d.say("stopping in the middle of a drag", errors.Join(err, unless(<-done != nil, "it went on"), free(d.ctx)))
	}
	d.a.take()
	if err = d.mine([2]int{colourX, colourY}); err == nil {
		x, y := d.at(colourX, colourY)
		err = d.c.Scroll(d.ctx, x, y, 2, 3)
	}
	turned := map[uint32]int{}
	for _, m := range d.a.take(0x20A, 0x20E) { // down counts as less than 0
		turned[m.kind] += int(int16(m.w >> 16))
	}
	d.say("scroll down and right", errors.Join(err, unless(turned[0x20A] == -360 && turned[0x20E] == 240, "it turned by %d and %d", turned[0x20A], turned[0x20E])))
}

// keys does something with the keyboard if window A has it, and compares the text after.
func (d *desk) keys(what, after string, do ...func() error) {
	var err error
	for _, step := range do {
		if err == nil && uintptr(windows.GetForegroundWindow()) != d.a.main {
			err = errors.New("stopped, because the test's window does not have the keyboard")
		}
		if err == nil {
			err = step()
		}
	}
	time.Sleep(200 * time.Millisecond)
	buffer := make([]uint16, 1000)
	user32.NewProc("SendMessageW").Call(d.a.edit, 0x0D, 1000, uintptr(unsafe.Pointer(&buffer[0])))
	if got := strings.ReplaceAll(windows.UTF16ToString(buffer), "\r\n", "\n"); err == nil && got != after {
		// Not what: the person may have typed it.
		err = fmt.Errorf("something else arrived, %d characters and not %d", utf8.RuneCountInString(got), utf8.RuneCountInString(after))
	}
	d.say(what, err)
	user32.NewProc("SendMessageW").Call(d.a.edit, 0x0C, 0, uintptr(unsafe.Pointer(new(uint16)))) // empties the field
}

func (d *desk) typed(s string) func() error   { return func() error { return d.c.Type(d.ctx, s) } }
func (d *desk) pressed(s string) func() error { return func() error { return d.c.Press(d.ctx, s) } }

func (d *desk) keyboard() {
	_ = d.click(100, 80, "left", 1) // in the field; if this fails, so does what follows
	d.keys("typing letters and signs", `Hello, World! 0123 @#{}[]\|~^`, d.typed(`Hello, World! 0123 @#{}[]\|~^`))
	d.keys("typing umlauts, an emoji and two lines", "\u00e4\u00f6\u00fc\u00df \u20ac \U0001F600\nsecond\tline", d.typed("\u00e4\u00f6\u00fc\u00df \u20ac \U0001F600\nsecond\tline"))
	d.keys("moving, marking and deleting with keys", "X\nde", d.typed("abc\ndef"), d.pressed("backspace"), d.pressed("ctrl+home"), d.pressed("shift+end"), d.pressed("delete"), d.pressed("shift+x"))
	_ = d.click(colourX, colourY, "left", 1)
	d.a.take()
	d.keys("pressing ctrl+l and ctrl+a", "", d.pressed("ctrl+l"), d.pressed("ctrl+a"), func() error {
		var got []uintptr
		for _, m := range d.a.take(0x100) {
			if m.ctrl && m.w != vkCtrl {
				got = append(got, m.w)
			}
		}
		return unless(slices.Equal(got, []uintptr{'L', 'A'}), "something else arrived, %d keys", len(got))
	})
}

func (d *desk) focus(closeB func()) {
	focused := func(x int, w *window) *Window {
		err := d.click(x, colourY, "left", 1)
		has, focusErr := d.c.Focused(d.ctx)
		if err = errors.Join(err, focusErr); err == nil && uintptr(has.number) != w.main {
			err = errors.New("it is not the one that was clicked")
		}
		d.say("knowing the window that was clicked", err)
		return has
	}
	a, b := focused(colourX, d.a), focused(inB+colourX, d.b)
	if a == nil || b == nil {
		return
	}
	d.say("telling windows apart", unless(*a != *b && a.SameList(*b), "two windows count as one"))
	err := d.c.Refocus(d.ctx, a)
	d.say("giving the focus back from another program's window", err)
	if err == nil { // the window named last is B
		err = d.c.Type(d.ctx, "x")
		d.say("keeping keys from a window that was not named", unless(errors.Is(err, errOther), "got %v", err))
		const back = "giving the focus back after the person clicked elsewhere"
		if d.ask && d.waited(back, "Click once with your own mouse into the green window.", 30*time.Second, func() bool {
			return uintptr(windows.GetForegroundWindow()) == d.b.main
		}) {
			d.say(back, errors.Join(free(d.ctx), d.c.Refocus(d.ctx, a))) // AFK sent nothing since that click
		}
	}
	user32.NewProc("ShowWindowAsync").Call(d.a.main, 6) // minimises it
	time.Sleep(500 * time.Millisecond)
	d.say("bringing back a minimised window", d.c.Refocus(d.ctx, a))
	closeB()
	err = d.c.Refocus(d.ctx, b)
	d.say("noticing that a window was closed", unless(errors.Is(err, ErrWindowGone), "got %v", err))
}

// waited asks the person to do something and waits until they have.
func (d *desk) waited(what, please string, wait time.Duration, done func() bool) bool {
	fmt.Printf("\nPLEASE: %s Or wait %.0f seconds to skip this.\n", please, wait.Seconds())
	for end := time.Now().Add(wait); time.Now().Before(end) && d.ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		if done() {
			return true
		}
	}
	line := "skipped, or it was not noticed: " + what
	d.facts = append(d.facts, line)
	fmt.Println(line)
	return false
}

// person has the checks that need one.
func (d *desk) person() {
	// ready brings window A to the front, ready for keys: in its field, or outside of it.
	ready := func(x, y int) error {
		err := d.click(x, y, "left", 1)
		has, focusErr := d.c.Focused(d.ctx)
		if err = errors.Join(err, focusErr); err == nil && uintptr(has.number) != d.a.main {
			err = errors.New("the test's window did not get the keyboard")
		}
		d.a.take()
		return err
	}
	down := func(vk uintptr) bool {
		state, _, _ := user32.NewProc("GetAsyncKeyState").Call(vk)
		return state&0x8000 != 0
	}
	const shift, caps = "typing nothing while the person holds Shift", "typing right with Caps Lock on"
	if err := ready(100, 80); err != nil {
		d.say(shift, err)
	} else if d.waited(shift, "Hold the Shift key down until the next line comes.", 30*time.Second, func() bool { return down(vkShift) }) {
		d.keys(shift, "", func() error {
			err := d.c.Type(d.ctx, "x")
			return unless(err != nil && strings.Contains(err.Error(), "Shift"), "Shift was let go too early, or it was not noticed: %v", err)
		})
		fmt.Println("You can let go of Shift.")
		_ = free(d.ctx)
	}
	if err := ready(colourX, colourY); err != nil {
		d.say(caps, err)
	} else if d.waited(caps, "Press Caps Lock, so that its light is on.", 30*time.Second, func() bool {
		return slices.ContainsFunc(d.a.take(0x100), func(m arrival) bool { return m.caps })
	}) {
		err := ready(100, 80)
		d.keys(caps, "aBc", func() error { return err }, d.pressed("a"), d.pressed("shift+b"), d.typed("c"))
		fmt.Println("Press Caps Lock again to turn it off.")
	}
	away := func(what, please string, wait time.Duration) {
		var err error
		if !d.waited(what, please, wait, func() bool { err = unlocked(d.ctx); return errors.Is(err, ErrLocked) }) {
			return
		}
		_, looked := d.c.Look(d.ctx)
		moved := d.c.Move(d.ctx, 1, 1)
		for err != nil && d.ctx.Err() == nil { // until they are back
			time.Sleep(200 * time.Millisecond)
			err = unlocked(d.ctx)
		}
		if err == nil {
			time.Sleep(time.Second) // for the desktop to come back
			_, err = d.c.Look(d.ctx)
		}
		d.say(what, errors.Join(err, unless(errors.Is(looked, ErrLocked) && errors.Is(moved, ErrLocked), "looking gave %v and moving the mouse %v", looked, moved)))
	}
	away("nothing while the screen is locked, and going on after", "Press the Windows key and L, and then sign in again.", 30*time.Second)
	away("nothing while Windows asks for an administrator, and going on after", "Right-click the Start button, choose the entry with (Admin) or (Administrator), wait two seconds, and answer No.", time.Minute)
}
