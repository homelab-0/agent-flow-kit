package hotkey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// held is a binding of the stand-in, as Hyprland lists it. The rest only its text or nobody shows.
type held struct {
	Mask      int    `json:"modmask"`
	Key       string `json:"key"`
	Code      int    `json:"keycode"`
	CatchAll  bool   `json:"catch_all"`
	Submap    string `json:"submap"`
	About     string `json:"description"`
	Does      string `json:"dispatcher"`
	Arg       string `json:"arg"`
	Universal string `json:"submap_universal"`

	flags, written string
	locked         bool
}

// hold makes a binding from what a request says.
func hold(mods, name, about, does, arg string) held {
	b := held{Key: name, About: about, Does: does, Arg: arg, written: strings.TrimPrefix(mods+" + "+name, " + ")}
	for bit, mod := range map[int]string{64: "SUPER", 4: "CTRL", 8: "ALT", 1: "SHIFT"} {
		if strings.Contains(mods, mod) {
			b.Mask |= bit
		}
	}
	if code, ok := strings.CutPrefix(name, "code:"); ok {
		b.Key = ""
		b.Code, _ = strconv.Atoi(code)
	}
	return b
}

// compositor answers as Hyprland's source does: 0.57.2 (lua), 0.55 and 0.56 (lua, old)
// or 0.54.3, which has only the older format.
type compositor struct {
	lua, old bool
	events   syscall.RawConn // who connects here is told of reloads

	mu       sync.Mutex
	binds    []held
	silent   bool
	dir      hyprland
	refuse   string // a request with this in it is refused
	watching []io.WriteCloser
	open     []io.WriteCloser // kept, so that a silent one isn't closed
}

func (c *compositor) answer(request string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Hyprland does all in one loop, so it knows who listens before it answers a later request.
	_ = c.events.Control(func(listener uintptr) {
		for {
			conn, _, err := syscall.Accept4(int(listener), syscall.SOCK_CLOEXEC)
			if err != nil { // nobody is waiting
				return
			}
			c.watching = append(c.watching, os.NewFile(uintptr(conn), "events"))
		}
	})
	if len(request)%1023 == 0 {
		panic("this freezes Hyprland up to 0.56")
	}
	if c.silent {
		return ""
	} else if c.refuse != "" && strings.Contains(request, c.refuse) {
		return "error: no\nway"
	}
	switch command, rest, _ := strings.Cut(request, " "); {
	case request == "j/status" && c.lua:
		return "{\n    \"configProvider\": \"lua\",\n    \"backend\": \"drm\"\n}\n"
	case request == "j/binds", request == "/binds":
		list, text := slices.Clone(c.binds), ""
		for i, b := range list {
			name := b.Key
			if c.old && b.Code != 0 { // 0.55 lists such a key only in the text
				name, b.Code, list[i].Code = b.written, 0, 0
			}
			if name == "" && c.lua {
				name = b.written
			}
			text += "bind"
			if c.lua && !c.old {
				text += "\n\tflags: " + b.flags
			}
			text += fmt.Sprintf("\n\tmodmask: %d\n\tsubmap: %s\n\tkey: %s\n\tkeycode: %d\n\tdescription: %s\n\n", b.Mask, b.Submap, name, b.Code, b.About)
		}
		if request == "/binds" {
			return text
		}
		out, _ := json.MarshalIndent(list, "", "    ")
		return string(out)
	case command == "/keyword" && !c.lua:
		word, value, _ := strings.Cut(rest, " ")
		// hyprlang: a comment, variables, an expression.
		value, _, _ = strings.Cut(value, "#")
		value = strings.NewReplacer("$mod", "SUPER", "{{", "<sum>").Replace(strings.TrimSpace(value))
		args := strings.SplitN(value+",,,", ",", 5)
		b := hold(args[0], args[1], args[2], args[3], strings.TrimSuffix(args[4], ",,,"))
		if word == "unbind" {
			c.binds = slices.DeleteFunc(c.binds, func(o held) bool { return o.Mask == b.Mask && o.Key == b.Key && o.Code == b.Code && !o.CatchAll })
		} else if !strings.HasPrefix(word, "bindpd") || strings.Trim(word[6:], "ul") != "" || b.Does != "exec" {
			return "bind: invalid flag"
		} else {
			b.locked = strings.HasSuffix(word, "l")
			c.binds = append(c.binds, b)
		}
		return "ok"
	case command == "/eval" && c.lua:
		// hl.unbind takes all that were written alike, whoever made them.
		alike := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }
		for _, m := range regexp.MustCompile(`hl\.unbind\("([^"]*)"\)`).FindAllStringSubmatch(rest, -1) {
			c.binds = slices.DeleteFunc(c.binds, func(b held) bool { return alike(b.written) == alike(m[1]) })
		}
		for _, m := range regexp.MustCompile(`hl\.bind\("([^"]*)", hl\.dsp\.exec_cmd\(\[==\[(.*?)\]==\]\), \{description = "(.*?)", dont_inhibit = true, submap_universal = true, locked = (true|false)\}\)`).FindAllStringSubmatch(rest, -1) {
			at := strings.LastIndex("+ "+m[1], "+ ")
			c.binds = append(c.binds, hold(m[1][:max(0, at-3)], m[1][at:], m[3], "function: 0x1", m[2]))
			c.binds[len(c.binds)-1].locked = m[4] == "true"
		}
		return "ok"
	}
	return "unknown request"
}

func (c *compositor) with(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

// reload loads the configuration again, with what the person has in it now.
func (c *compositor) reload(own ...held) {
	c.with(func() {
		c.binds = own
		for _, conn := range c.watching {
			_, _ = conn.Write([]byte("workspace>>2\nconfigreloaded>>\n"))
		}
	})
}

// list is what each binding runs. The person's are in capitals.
func (c *compositor) list() (all []string) {
	c.with(func() {
		for _, b := range c.binds {
			all = append(all, b.Arg)
		}
	})
	return all
}

func (c *compositor) wait(t *testing.T, want ...string) {
	t.Helper()
	for range 200 {
		if slices.Equal(c.list(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("the bindings run %q, want %q", c.list(), want)
}

// start lets the stand-in be the desktop that AFK finds.
func (c *compositor) start(t *testing.T) *compositor {
	run := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", run)
	t.Setenv("SWAYSOCK", "")
	t.Setenv("WAYLAND_DISPLAY", "wayland-7")
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "gone")
	c.instance(t, run, "abc_1_2", "wayland-7")
	program = func() (string, error) { return "/afk", nil }
	t.Cleanup(func() { program, stamina = installed, 10*time.Second })
	return c
}

func (c *compositor) instance(t *testing.T, run, name, display string) {
	dir := filepath.Join(run, "hypr", name)
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "hyprland.lock"), fmt.Appendf(nil, "%d\n%s\n", os.Getpid(), display), 0o600)
	c.dir = hyprland(dir)
	for _, socket := range []string{".socket2.sock", ".socket.sock"} {
		listener, err := net.Listen("unix", filepath.Join(dir, socket))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		if socket == ".socket2.sock" {
			c.events, _ = listener.(*net.UnixListener).SyscallConn()
			continue
		}
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go func() {
					in := make([]byte, 1<<16)
					n, _ := conn.Read(in)
					if answer := c.answer(string(in[:n])); answer != "" {
						_, _ = conn.Write([]byte(answer))
						_ = conn.Close()
					} else {
						c.with(func() { c.open = append(c.open, conn) })
					}
				}()
			}
		}()
	}
}

func key(t *testing.T, s string) Key {
	t.Helper()
	k, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func actions(t *testing.T) []Action {
	return []Action{{Key: key(t, "super+shift+escape"), Args: []string{"pilot", "stop"}, Locked: true}, {Key: key(t, "super+f13"), Args: []string{"pilot", "mute"}}}
}

func claim(t *testing.T, actions ...Action) *Claimed {
	t.Helper()
	c, err := Claim(t.Context(), actions...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const stop, mute = "/afk pilot stop", "/afk pilot mute"

// each runs a test on the kinds of Hyprland that differ.
func each(t *testing.T, own []held, test func(t *testing.T, c *compositor)) {
	for name, c := range map[string]*compositor{"lua": {lua: true}, "lua 0.55": {lua: true, old: true}, "older": {}} {
		c.binds = slices.Clone(own)
		t.Run(name, func(t *testing.T) { test(t, c.start(t)) })
	}
}

func TestHyprlandClaims(t *testing.T) {
	theirs := []held{{Mask: 64, Key: "escape", Does: "exec", Arg: "MENU"}, {Mask: 64, Code: 20, written: "SUPER + code:20", Arg: "SMALLER"}}
	each(t, theirs, func(t *testing.T, c *compositor) {
		first := claim(t, actions(t)...)
		c.wait(t, "MENU", "SMALLER", stop, mute)
		c.with(func() {
			if !c.binds[2].locked || c.binds[3].locked {
				t.Error("not only Stop works on a locked screen")
			}
		})
		if by, err := Taken(t.Context(), key(t, "super+shift+escape")); by != "" || err != nil {
			t.Error("AFK's own key is taken by", by, err)
		}
		c.reload(append(theirs, held{Mask: 1, Key: "F9", Arg: "NEW"})...)
		c.wait(t, "MENU", "SMALLER", "NEW", stop, mute)
		// AFK dies here, and another one claims a single key.
		c.with(func() { c.open, c.watching = append(c.open, c.watching...), nil })
		second := claim(t, actions(t)[:1]...)
		if got := c.list(); len(got) != 4 || got[3] != stop {
			t.Errorf("after an AFK that died the bindings run %q", got)
		}
		if err := second.Close(); err != nil || second.Close() != nil {
			t.Error(err)
		}
		c.wait(t, "MENU", "SMALLER", "NEW")
		_ = first.Close()
		c.wait(t, "MENU", "SMALLER", "NEW")
	})
}

func TestHyprlandTaken(t *testing.T) {
	for what, c := range map[string]struct {
		key  string
		bind held
		by   string
	}{
		"other case":    {"super+shift+escape", held{Mask: 65, Key: "ESCAPE", About: "Lock\x1b[2J it"}, "Lock [2J it"},
		"by place":      {"super+shift+escape", held{Mask: 65, Code: 9, written: "SUPER + SHIFT + code:9", About: "Lock"}, "Lock"},
		"in a submap":   {"super+shift+escape", held{Mask: 65, Key: "Escape", Submap: "resize", About: "Leave"}, "Leave (in resize)"},
		"any modifier":  {"super+shift+escape", held{Key: "Escape", flags: "release, ignore_mods", About: "Any"}, "Any"},
		"another name":  {"super+pageup", held{Mask: 64, Key: "page_up", About: "Up"}, "Up"},
		"old name":      {"super+grave", held{Mask: 64, Key: "quoteleft", About: "Quote"}, "Quote"},
		"French 1":      {"super+1", held{Mask: 64, Key: "ampersand", About: "One"}, "One"},
		"chord":         {"super+shift+escape", held{Mask: 65, written: "SUPER + SHIFT + Escape + X", About: "Chord"}, "Chord"},
		"undescribed":   {"super+f13", held{Mask: 64, Key: "XF86Tools"}, "something without a description"},
		"command":       {"super+a", held{Mask: 64, Key: "A", Does: "exec", Arg: "foot -e top"}, "exec foot -e top"},
		"catch-all":     {"super+shift+escape", held{Mask: 65, CatchAll: true, Submap: "resize"}, ""},
		"mouse button":  {"super+a", held{Mask: 64, Key: "mouse:272", Does: "mouse"}, ""},
		"fewer mods":    {"super+shift+escape", held{Mask: 64, Key: "Escape"}, ""},
		"several parts": {"super+shift+escape", held{Mask: 65, Does: "exec"}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			each(t, []held{c.bind}, func(t *testing.T, h *compositor) {
				if c.bind.flags != "" && (!h.lua || h.old) || what == "chord" && !h.lua {
					t.Skip("this Hyprland doesn't tell")
				}
				if by, err := Taken(t.Context(), key(t, c.key)); by != c.by || err != nil {
					t.Fatalf("taken by %q, %v", by, err)
				}
				claimed, err := Claim(t.Context(), Action{Key: key(t, "super+z"), Args: []string{"x"}}, Action{Key: key(t, c.key), Args: []string{"x"}})
				if err == nil {
					_ = claimed.Close()
				}
				if got := h.list(); (err == nil) != (c.by == "") || len(got) != 1 {
					t.Errorf("claiming it: %v, bindings %q", err, got)
				}
			})
		})
	}
}

// A binding that comes to AFK's key while AFK has it stays, when AFK gives the key back or loses it.
func TestHyprlandShared(t *testing.T) {
	each(t, nil, func(t *testing.T, c *compositor) {
		claimed := claim(t, actions(t)[:1]...)
		their := held{Mask: 65, Key: "Escape", written: "super+SHIFT+escape", Arg: "THEIRS"}
		c.with(func() { c.binds = append(c.binds, their) })
		if err := claimed.Close(); err == nil || !strings.Contains(err.Error(), "left its own") || !slices.Equal(c.list(), []string{stop, "THEIRS"}) {
			t.Errorf("closing: %v, bindings %q", err, c.list())
		}
		// What was left is no hindrance on another key, and is replaced once its key is free.
		if err := claim(t, actions(t)[1:]...).Close(); err == nil {
			t.Error("not told that the binding is still there")
		}
		c.with(func() { c.binds = c.binds[:1] })
		claimed = claim(t, actions(t)[:1]...)
		c.reload(their)
		select {
		case err := <-claimed.Lost():
			if !strings.Contains(err.Error(), "already uses Super+Shift+Escape") {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("not told that the key is lost")
		}
		if err := claimed.Close(); err != nil {
			t.Error(err)
		}
		c.wait(t, "THEIRS")
	})
}

func TestHyprlandRefuses(t *testing.T) {
	each(t, nil, func(t *testing.T, c *compositor) {
		c.refuse = "pilot mute"
		if _, err := Claim(t.Context(), actions(t)...); err == nil || !strings.HasSuffix(err.Error(), "refused a key: error: no way") || len(c.list()) != 0 {
			t.Errorf("%v, bindings %q", err, c.list())
		}
		c.with(func() { c.silent = true })
		began := time.Now()
		_, err := Claim(t.Context(), actions(t)...)
		if took := time.Since(began); !errors.Is(err, os.ErrDeadlineExceeded) || took > 2*time.Second {
			t.Errorf("a silent desktop: %v after %v", err, took)
		}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(20*time.Millisecond, cancel)
		began = time.Now()
		if _, err := Taken(ctx, key(t, "f5")); err == nil || time.Since(began) > time.Second {
			t.Errorf("a cancelled look: %v after %v", err, time.Since(began))
		}
	})
}

// After a reload AFK tries for a while, which starts anew with another reload.
func TestHyprlandComesBack(t *testing.T) {
	each(t, nil, func(t *testing.T, c *compositor) {
		stamina = time.Second
		file := filepath.Join(t.TempDir(), "afk")
		_ = os.WriteFile(file, nil, 0o700)
		program = func() (string, error) { return present(file) }
		claimed := claim(t, actions(t)[:1]...)
		c.with(func() { c.refuse = "bind" })
		c.reload()
		time.Sleep(600 * time.Millisecond)
		c.reload()
		time.Sleep(600 * time.Millisecond)
		c.with(func() { c.refuse = "" })
		c.wait(t, file+" pilot stop")
		c.with(func() { // the desktop drops AFK, and a reload is missed
			c.binds = nil
			_ = c.watching[len(c.watching)-1].Close()
		})
		c.wait(t, file+" pilot stop")

		_ = os.Remove(file)
		c.reload()
		select {
		case err := <-claimed.Lost():
			if !strings.Contains(err.Error(), "AFK was updated") {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("not told that the program is gone")
		}
		_ = claimed.Close()

		c.with(func() { c.binds = []held{{Key: "x", About: "a\n\nbind b"}} })
		if _, err := Taken(t.Context(), key(t, "f5")); !errors.Is(err, ErrUnknown) {
			t.Error("two lists that differ:", err)
		}
	})
}

// A desktop that is slow to accept has a full queue, which the system refuses at once.
func TestDialWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "socket")
	queue, _ := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	defer syscall.Close(queue)
	if err := errors.Join(syscall.Bind(queue, &syscall.SockaddrUnix{Name: path}), syscall.Listen(queue, 0)); err != nil {
		t.Fatal(err)
	}
	first, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, _, err := dial(ctx, path); err == nil || time.Since(began) < 250*time.Millisecond {
		t.Errorf("gave up after %v: %v", time.Since(began), err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _, _, _ = syscall.Accept(queue) })
	conn, _, err := dial(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
}

func TestWhichHyprland(t *testing.T) {
	(&compositor{}).start(t)
	k, run := key(t, "f5"), os.Getenv("XDG_RUNTIME_DIR")
	(&compositor{binds: []held{{Key: "F5", About: "Other"}}}).instance(t, run, "other", "wayland-8")
	for display, want := range map[string]string{"wayland-7": "", "/x/wayland-8": "Other", "": "?", "wayland-9": "?"} {
		t.Setenv("WAYLAND_DISPLAY", display)
		if by, err := Taken(t.Context(), k); (by != want || err != nil) && (want != "?" || !errors.Is(err, ErrUnknown)) {
			t.Errorf("on %q: %q, %v", display, by, err)
		}
	}
}

// The configuration changes nothing in a path that would mean something to it. And up to
// 0.56 a request whose length is a multiple of 1023 stops the whole desktop: the stand-in
// ends the test at one, and paths with every length up to 1023 more give every remainder.
func TestHyprlandPaths(t *testing.T) {
	each(t, nil, func(t *testing.T, c *compositor) {
		for n := range 1023 {
			path := oddNames[n%len(oddNames)] + strings.Repeat("a", n)
			program = func() (string, error) { return path, nil }
			if err := c.dir.claim(t.Context(), actions(t)); err != nil {
				t.Fatal(n, err)
			}
			if want, _ := command(path, []string{"pilot", "stop"}); c.list()[0] != want {
				t.Fatalf("runs %q, want %q", c.list()[0], want)
			}
		}
		if err := c.dir.release(t.Context(), nil); err != nil || len(c.list()) != 0 {
			t.Error(err, c.list())
		}
		if err := c.dir.orders(t.Context(), []string{strings.Repeat("a", 32<<10)}, false); err == nil {
			t.Error("a request that doesn't go in at once was sent")
		}
	})
}
