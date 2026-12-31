package computer

import (
	"bytes"
	"context"
	"image/png"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// standIn is a compositor for one client. Like libwayland, it ends the
// connection when a request names an object that no longer exists. It has an
// 8x4 monitor whose top left quarter, as the person sees it, is red.
type standIn struct {
	managerOwnsFrames bool // Hyprland: destroying a capture manager destroys its frames
	upright           bool // Hyprland: a turned monitor is captured the way it is seen
	hyprland          bool // offers a global only Hyprland has
	older             bool // offers another of Hyprland's globals, not the lock one
	transform         int

	locked       bool // already locked when the client arrives
	lockAtKey    int  // lock when this many keys have gone down
	lockAtButton bool // lock when a button goes down
	silent       bool // never finish a capture
	secondOffer  bool // offer a huge buffer after the checked one

	mu                   sync.Mutex
	motion               []uint32 // x, y, width, height of the last pointer position
	moves, keys, buttons int      // pointer positions, key presses, button presses
	held                 int      // buttons still down
	split                bool     // a key went down without its release in the same read
	sock                 *net.UnixConn
	notification         uint32
	manager              uint32

	slowFirst, silentFirst bool // the first capture is late, or never comes
	captures               int

	windows   []bool // offers the window list; true marks the focused one
	stubborn  bool   // ignores a request to focus a window
	after     func() // happens shortly after a window was given the focus
	destroyed int    // window handles the client let go
	list      *net.UnixConn
}

func (s *standIn) then(after func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.after = after
}

// window tells the client about the window numbered i from 1.
func (s *standIn) window(i int, opcode uint16, values ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.list.Write(request(0xff000000+uint32(i), opcode, values...))
}

// announce lists window i as new, with a title and program name to be ignored.
func (s *standIn) announce(i int, focused bool) {
	s.mu.Lock()
	_, _ = s.list.Write(request(s.manager, 0, 0xff000000+uint32(i)))
	s.mu.Unlock()
	s.window(i, 0, "a secret title")
	s.window(i, 1, "a program")
	s.focus(i, focused)
}

func (s *standIn) focus(i int, focused bool) {
	if focused {
		s.window(i, 4, uint32(4), uint32(2)) // an array of one state: activated
	} else {
		s.window(i, 4, uint32(0))
	}
	s.window(i, 5)
}

// lock tells the client the screen is now locked, or is not.
func (s *standIn) lock(locked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	opcode := uint16(1)
	if locked {
		opcode = 0
	}
	_, _ = s.sock.Write(request(s.notification, opcode))
}

// released reports whether a key's release is among the requests waiting.
func released(in []byte, keyboard uint32, code uint32) bool {
	for {
		object, op, body, rest, ok, _ := message(in)
		if !ok {
			return false
		}
		a := &args{b: body}
		if a.u32(); object == keyboard && op == 1 && a.u32() == code && a.u32() == 0 {
			return true
		}
		in = rest
	}
}

func (s *standIn) serve(sock *net.UnixConn) {
	kind := map[uint32]string{1: "display"}
	globals := []string{"zxdg_output_manager_v1", "wl_shm", "zwlr_screencopy_manager_v1", "wl_seat",
		"zwlr_virtual_pointer_manager_v1", "zwp_virtual_keyboard_manager_v1", "wl_output"}
	if s.hyprland {
		globals = append(globals, "hyprland_lock_notifier_v1")
	}
	if s.older {
		globals = append(globals, "hyprland_global_shortcuts_manager_v1")
	}
	if s.windows != nil {
		globals = append(globals, "zwlr_foreign_toplevel_manager_v1")
	}
	send := func(object uint32, opcode uint16, values ...any) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, _ = sock.Write(request(object, opcode, values...))
	}
	gone := func(id uint32) { delete(kind, id); send(1, 1, id) }
	width, height := 8, 4 // as seen
	if s.transform&1 != 0 {
		width, height = 4, 8
	}
	rawWidth, rawHeight := 8, 4
	if s.upright {
		rawWidth, rawHeight = width, height
	}
	var frames []uint32
	var fds []int
	pools, buffers := map[uint32]int{}, map[uint32]int{}
	var in []byte
	buf, oob := make([]byte, 65536), make([]byte, 256)
	for {
		n, on, _, _, err := sock.ReadMsgUnix(buf, oob)
		if err != nil || n == 0 {
			return
		}
		if control, err := syscall.ParseSocketControlMessage(oob[:on]); err == nil {
			for _, m := range control {
				got, _ := syscall.ParseUnixRights(&m)
				fds = append(fds, got...)
			}
		}
		in = append(in, buf[:n]...)
		for {
			object, op, body, rest, ok, _ := message(in)
			if !ok {
				break
			}
			in = rest
			a := &args{b: body}
			switch k := kind[object]; {
			case k == "" && object < 0xff000000:
				send(1, 0, uint32(1), uint32(0), "invalid object")
				return
			case k == "display" && op == 0:
				callback := a.u32()
				send(callback, 0, uint32(0))
				send(1, 1, callback)
			case k == "display":
				registry := a.u32()
				kind[registry] = "registry"
				for i, g := range globals {
					version := uint32(1)
					switch g {
					case "wl_output":
						version = 4
					case "wl_seat":
						version = 5
					case "zwlr_screencopy_manager_v1", "zxdg_output_manager_v1":
						version = 3
					}
					send(registry, 0, uint32(i+1), g, version)
				}
			case k == "registry":
				a.u32()
				name := a.str()
				a.u32()
				id := a.u32()
				kind[id] = name
				if name == "wl_output" {
					send(id, 0, 0, 0, 0, 0, 0, "make", "model", s.transform)
					send(id, 4, "FAKE-1")
				}
				if name == "wl_seat" {
					send(id, 0, uint32(1))
				}
				if name == "zwlr_foreign_toplevel_manager_v1" {
					s.mu.Lock()
					s.list, s.manager = sock, id
					s.mu.Unlock()
					for i, focused := range s.windows {
						s.announce(i+1, focused)
					}
				}
			case k == "zxdg_output_manager_v1" && op == 1:
				id := a.u32()
				kind[id] = "xdg"
				send(id, 0, 0, 0)
				send(id, 1, width, height)
			case k == "zxdg_output_manager_v1":
				gone(object)
			case k == "zwlr_virtual_pointer_manager_v1":
				a.u32()
				kind[a.u32()] = "pointer"
			case k == "zwp_virtual_keyboard_manager_v1":
				a.u32()
				kind[a.u32()] = "keyboard"
			case k == "hyprland_lock_notifier_v1" && op == 1:
				id := a.u32()
				kind[id] = "notification"
				s.mu.Lock()
				s.notification, s.sock = id, sock
				s.mu.Unlock()
				if s.locked {
					send(id, 0)
				}
			case object > 0xff000000 && op == 4 && !s.stubborn:
				for i := range s.windows {
					s.focus(i+1, i+1 == int(object-0xff000000))
				}
				s.mu.Lock()
				after := s.after
				s.mu.Unlock()
				if after != nil {
					go func() {
						time.Sleep(10 * time.Millisecond)
						after()
					}()
				}
			case object > 0xff000000 && op == 7:
				s.mu.Lock()
				s.destroyed++
				s.mu.Unlock()
			case object > 0xff000000:
			case k == "pointer" && op == 1:
				a.u32()
				s.mu.Lock()
				s.motion = []uint32{a.u32(), a.u32(), a.u32(), a.u32()}
				s.moves++
				s.mu.Unlock()
			case k == "pointer" && op == 2:
				a.u32()
				a.u32()
				down := a.u32() == 1
				s.mu.Lock()
				if down {
					s.buttons, s.held = s.buttons+1, s.held+1
				} else {
					s.held--
				}
				s.mu.Unlock()
				if down && s.lockAtButton {
					s.lock(true)
				}
			case k == "keyboard" && op == 0: // the key map's file
				_ = syscall.Close(fds[0])
				fds = fds[1:]
			case k == "keyboard" && op == 1:
				a.u32()
				code := a.u32()
				if a.u32() != 1 {
					break
				}
				s.mu.Lock()
				s.keys++
				s.split = s.split || !released(in, object, code)
				lock := s.keys == s.lockAtKey
				s.mu.Unlock()
				if lock {
					s.lock(true)
				}
			case k == "zwlr_screencopy_manager_v1" && op == 0:
				id := a.u32()
				kind[id] = "frame"
				frames = append(frames, id)
				send(id, 0, uint32(0), rawWidth, rawHeight, rawWidth*4)
				send(id, 6)
			case k == "zwlr_screencopy_manager_v1" && op == 2:
				for _, id := range frames {
					if s.managerOwnsFrames && kind[id] == "frame" {
						gone(id)
					}
				}
				gone(object)
			case k == "wl_shm":
				id := a.u32()
				kind[id] = "pool"
				pools[id], fds = fds[0], fds[1:]
			case k == "pool" && op == 0:
				id := a.u32()
				kind[id] = "buffer"
				buffers[id], _ = syscall.Dup(pools[object])
			case k == "pool":
				_ = syscall.Close(pools[object])
				gone(object)
			case k == "buffer":
				_ = syscall.Close(buffers[object])
				gone(object)
			case k == "frame" && op == 0 && s.silent:
			case k == "frame" && op == 0:
				s.mu.Lock()
				s.captures++
				count := s.captures
				s.mu.Unlock()
				if count == 1 && s.silentFirst {
					break
				}
				if count == 1 && s.slowFirst {
					time.Sleep(slowCapture + 100*time.Millisecond)
				}
				pix := make([]byte, rawWidth*rawHeight*4)
				for v := range height {
					for u := range width {
						x, y := u, v
						if !s.upright {
							x, y = source(u, v, width, height, s.transform)
						}
						channel := 0 // blue
						if u < width/2 && v < height/2 {
							channel = 2 // red
						}
						pix[(y*rawWidth+x)*4+channel] = 255
						pix[(y*rawWidth+x)*4+1] = byte(count) // green counts pictures
					}
				}
				_, _ = syscall.Pwrite(buffers[a.u32()], pix, 0)
				if s.secondOffer {
					send(object, 0, uint32(0), 1<<20, 1<<20, 1<<22)
				}
				send(object, 1, uint32(0))
				send(object, 2, uint32(0), uint32(0), uint32(0))
			case k == "frame":
				gone(object)
			}
		}
	}
}

// openStandIn connects a Computer to s.
func openStandIn(t *testing.T, s *standIn) (context.Context, *Computer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wayland")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Setenv("WAYLAND_DISPLAY", path)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	go func() {
		for {
			client, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go func() {
				s.serve(client)
				_ = client.Close()
			}()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	c, err := Open(ctx, "")
	if err != nil {
		t.Fatal("open:", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return ctx, c
}

// redTopLeft checks the picture's size and that only its top left is red.
func redTopLeft(t *testing.T, f Frame, width, height int) {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(f.PNG))
	if err != nil {
		t.Fatal(err)
	}
	red := func(x, y int) bool { r, _, _, _ := img.At(x, y).RGBA(); return r > 0 }
	if f.Width != width || f.Height != height || !red(0, 0) || red(width-1, 0) || red(0, height-1) {
		t.Errorf("picture %dx%d, red at top left %v, top right %v, bottom left %v; want %dx%d with red top left only",
			f.Width, f.Height, red(0, 0), red(f.Width-1, 0), red(0, f.Height-1), width, height)
	}
}

func TestHyprlandKeepsCaptureManager(t *testing.T) {
	ctx, c := openStandIn(t, &standIn{hyprland: true, managerOwnsFrames: true, upright: true})
	for range 3 { // object numbers are reused from the second picture on
		f, err := c.Look(ctx)
		if err != nil {
			t.Fatal(err)
		}
		redTopLeft(t, f, 8, 4)
	}
}

func TestTurnedMonitor(t *testing.T) {
	for name, s := range map[string]*standIn{
		"hyprland 90":  {hyprland: true, upright: true, transform: 1},
		"older 90":     {older: true, upright: true, transform: 1},
		"hyprland 180": {hyprland: true, upright: true, transform: 2},
		"wlroots 90":   {transform: 1},
		"wlroots 180":  {transform: 2},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, c := openStandIn(t, s)
			f, err := c.Look(ctx)
			if err != nil {
				t.Fatal(err)
			}
			width, height := 8, 4
			if s.transform&1 != 0 {
				width, height = 4, 8
			}
			redTopLeft(t, f, width, height)
			// A click on the red lands on that place of the monitor.
			if err := c.Click(ctx, 1, 1, "left", 1); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			want := []uint32{1500, 1500, uint32(width) * 1000, uint32(height) * 1000}
			if !slices.Equal(s.motion, want) {
				t.Errorf("pointer at %v, want %v", s.motion, want)
			}
		})
	}
}
