package hotkey

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// mark is the description of AFK's bindings. AFK knows by it what an earlier AFK left.
const mark = "AFK Pilot until its session ends"

// running finds the desktop that AFK runs on, also when AFK was started over SSH.
func running() (desktop, error) {
	run := os.Getenv("XDG_RUNTIME_DIR")
	if run == "" {
		run = fmt.Sprint("/run/user/", os.Getuid())
	}
	display := os.Getenv("WAYLAND_DISPLAY")
	var found []desktop
	// A terminal that outlived a login has the name of a desktop that is gone. So then look at all.
	for _, names := range [][2]string{
		{os.Getenv("HYPRLAND_INSTANCE_SIGNATURE"), os.Getenv("SWAYSOCK")},
		{"*", filepath.Join(run, fmt.Sprintf("sway-ipc.%d.*.sock", os.Getuid()))},
	} {
		if len(found) > 0 {
			break
		}
		dirs, _ := filepath.Glob(filepath.Join(run, "hypr", names[0]))
		for _, dir := range dirs {
			// The file has the number of the process and the name of the display.
			lock, _ := os.ReadFile(filepath.Join(dir, "hyprland.lock"))
			lines := strings.Split(string(lock), "\n")
			if alive(lines[0]) && len(lines) > 1 && (display == "" || lines[1] == filepath.Base(display)) {
				found = append(found, hyprland(dir))
			}
		}
		sockets, _ := filepath.Glob(names[1])
		for _, socket := range sockets {
			// The name ends in the number of the process, unless the person chose another.
			parts := strings.Split(socket, ".")
			if _, err := strconv.Atoi(parts[max(0, len(parts)-2)]); err != nil || alive(parts[len(parts)-2]) {
				found = append(found, sway(socket))
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%w: it can ask only Hyprland and Sway, and found neither", ErrUnknown)
	case 1:
		return found[0], nil
	}
	return nil, fmt.Errorf("%w: several are running, and it doesn't know which one is yours", ErrUnknown)
}

func alive(process string) bool {
	number, _ := strconv.Atoi(process)
	return number > 0 && syscall.Kill(number, 0) == nil
}

// hyprland is the folder with its sockets.
type hyprland string

// ask must never let Hyprland wait. Up to 0.56 its whole desktop stands still from the
// connection to the end of the request. It takes 1023 bytes at a time and the end for one
// that is shorter, so a request may not have a length that this divides.
func (h hyprland) ask(ctx context.Context, request string) (string, error) {
	if len(request)%1023 == 0 {
		request += " "
	} else if len(request) > 32<<10 { // more doesn't go in at once
		return "", errors.New("AFK has too long a path for a key.")
	}
	conn, stop, err := dial(ctx, filepath.Join(string(h), ".socket.sock"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	defer stop()
	var reply []byte
	if _, err = io.WriteString(conn, request); err == nil {
		reply, err = io.ReadAll(io.LimitReader(conn, 8<<20))
	}
	if err != nil || len(reply) == 0 {
		return "", late(err)
	}
	return string(reply), nil
}

// bind is a binding as Hyprland lists it.
type bind struct {
	Modmask, Keycode                          int
	Key, Submap, Description, Dispatcher, Arg string
	CatchAll                                  bool    `json:"catch_all"`
	Universal                                 *string `json:"submap_universal"` // missing before 0.53

	name    string // the key or keys as they were written, where Key is empty
	anyMods bool
}

// look lists all bindings and says whether the configuration is in Lua.
func (h hyprland) look(ctx context.Context) (binds []bind, lua bool, err error) {
	reply, err := h.ask(ctx, "j/status")
	if err != nil {
		return nil, false, err
	}
	var status struct{ ConfigProvider string }
	if err := json.Unmarshal([]byte(reply), &status); reply != "unknown request" && (err != nil || (status.ConfigProvider != "lua" && status.ConfigProvider != "hyprlang")) {
		return nil, false, fmt.Errorf("%w: Hyprland has a configuration of a new kind", ErrUnknown)
	}
	// One request for both would keep Hyprland waiting longer. If they differ, a reload may have come between.
	for range 2 {
		binds = nil
		if reply, err = h.ask(ctx, "j/binds"); err != nil {
			return nil, false, err
		} else if err := json.Unmarshal([]byte(reply), &binds); err != nil {
			break
		} else if len(binds) > 0 { // otherwise the other answer is empty
			reply, err = h.ask(ctx, "/binds")
		}
		if err != nil || len(binds) == 0 || complete(binds, reply) {
			return binds, status.ConfigProvider == "lua", err
		}
	}
	return nil, false, fmt.Errorf("%w: Hyprland's list of them can't be read", ErrUnknown)
}

// complete adds what only Hyprland's list for people shows: some keys as they were
// written, and bindings for any modifier. Both lists have the same order.
func complete(binds []bind, text string) bool {
	more := strings.Split(text, "\n\nbind")
	if len(more) != len(binds) {
		return false
	}
	for i := range binds {
		if !strings.Contains(more[i], fmt.Sprintf("\tmodmask: %d\n", binds[i].Modmask)) {
			return false
		}
		_, flags, _ := strings.Cut(more[i], "\tflags: ")
		_, name, _ := strings.Cut(more[i], "\tkey: ")
		flags, _, _ = strings.Cut(flags, "\n")
		name, _, _ = strings.Cut(name, "\n")
		binds[i].name, binds[i].anyMods = strings.ReplaceAll(name, " ", ""), strings.Contains(flags, "ignore_mods")
	}
	return true
}

// uses reports whether b is for the key k, in whatever submap, on press or release, by
// name or by place, alone or in a chord of several keys. Of such a chord 0.57 shows only
// the last key. A mouse button never is, and catch-all takes only what nothing else does.
func (b bind) uses(k Key) bool {
	about, _ := find(k.Name)
	if b.CatchAll || (b.Modmask != k.modmask() && !b.anyMods) {
		return false
	}
	names := strings.Fields(strings.ToLower(about.syms + " code:" + strconv.Itoa(about.code)))
	return b.Keycode == about.code || slices.ContainsFunc(strings.Split(strings.ToLower(b.name+"+"+b.Key), "+"), func(part string) bool { return slices.Contains(names, part) })
}

// written is the key of a binding as claim wrote it.
func (b bind) written() (held Key, name string) {
	name = cmp.Or(b.Key, b.name[strings.LastIndex(b.name, "+")+1:])
	if b.Keycode != 0 {
		name = "code:" + strconv.Itoa(b.Keycode)
	}
	return Key{Super: b.Modmask&64 != 0, Ctrl: b.Modmask&4 != 0, Alt: b.Modmask&8 != 0, Shift: b.Modmask&1 != 0}, name
}

// shared reports whether removing b could remove a binding of somebody else as well.
// Hyprland removes all with the same modifiers and key.
func (b bind) shared(all []bind) bool {
	_, name := b.written()
	return slices.ContainsFunc(all, func(o bind) bool {
		_, other := o.written()
		return o.Description != mark && o.Modmask == b.Modmask && strings.EqualFold(name, other)
	})
}

func user(binds []bind, k Key) string {
	for _, b := range binds {
		if b.Description == mark || !b.uses(k) {
			continue
		}
		by := shown(b.Description)
		if by == "" && b.Dispatcher != "" && b.Dispatcher != "__lua" && !strings.HasPrefix(b.Dispatcher, "function") {
			by = shown(b.Dispatcher + " " + b.Arg)
		}
		by = cmp.Or(by, "something without a description")
		if b.Submap != "" {
			by += " (in " + shown(b.Submap) + ")"
		}
		return by
	}
	return ""
}

func (h hyprland) taken(ctx context.Context, k Key) (string, error) {
	binds, _, err := h.look(ctx)
	return user(binds, k), err
}

func (h hyprland) claim(ctx context.Context, actions []Action) error {
	binds, lua, err := h.look(ctx)
	if err != nil {
		return err
	}
	orders, _ := removals(binds, lua) // what stays is on a key that isn't claimed now
	flags := "bindpd"                 // also when a program asks for the keyboard, with a description
	if len(binds) > 0 && binds[0].Universal != nil {
		flags += "u" // in every submap
	}
	for _, a := range actions {
		if by := user(binds, a.Key); by != "" {
			return taken(a.Key, by)
		}
		run, err := a.command()
		if err != nil {
			return err
		}
		if lua {
			orders = append(orders, fmt.Sprintf(`hl.bind(%q, hl.dsp.exec_cmd([==[%s]==]), {description = %q, dont_inhibit = true, submap_universal = true, locked = %t})`,
				a.Key.lua(a.Key.xkb()), run, mark, a.Locked))
		} else {
			orders = append(orders, "keyword "+flags+map[bool]string{true: "l"}[a.Locked]+" "+a.Key.older(a.Key.xkb())+","+mark+",exec,"+run)
		}
	}
	if err = h.orders(ctx, orders, lua); err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), regret)
		defer cancel()
		_ = h.release(ctx, nil)
	}
	return err
}

// orders sends Lua as one request, so that there is no moment without the keys.
func (h hyprland) orders(ctx context.Context, all []string, lua bool) error {
	if lua && len(all) > 0 {
		all = []string{"eval do " + strings.Join(all, " ") + " end"}
	}
	for _, o := range all {
		// The / ends the flags. Without it Hyprland reads the r of keyword as one, which loads its screens and keyboards anew.
		if reply, err := h.ask(ctx, "/"+o); err != nil {
			return err
		} else if strings.TrimSpace(reply) != "ok" {
			return fmt.Errorf("Hyprland refused a key: %s", shown(reply))
		}
	}
	return nil
}

// removals is how AFK's bindings are removed, by the name of their key. They stay where
// somebody else has the key too. Never by the object that hl.bind returns: in 0.55 and 0.56
// it takes all others of the key along, and crashes Hyprland when the binding is gone.
func removals(binds []bind, lua bool) (orders, left []string) {
	for _, b := range binds {
		if b.Description != mark {
			continue
		}
		held, name := b.written()
		switch {
		case b.shared(binds):
			left = append(left, held.join("Super", "Ctrl", "Alt", "Shift", "+", name))
		case lua:
			orders = append(orders, fmt.Sprintf("hl.unbind(%q)", held.lua(name)))
		default:
			orders = append(orders, "keyword unbind "+held.older(name))
		}
	}
	return orders, left
}

func (h hyprland) release(ctx context.Context, _ []Action) error {
	binds, lua, err := h.look(ctx)
	if err != nil {
		return err
	}
	orders, left := removals(binds, lua)
	err = h.orders(ctx, orders, lua)
	if len(left) > 0 {
		err = errors.Join(err, fmt.Errorf("Something else uses %s now too, so AFK left its own binding there. It goes when Hyprland loads its configuration again.", strings.Join(left, " and ")))
	}
	return err
}

func (h hyprland) listen(ctx context.Context) (net.Conn, func(*bufio.Reader) error, error) {
	conn, stop, err := dial(ctx, filepath.Join(string(h), ".socket2.sock"))
	if err != nil {
		return nil, nil, err
	}
	stop()
	return conn, func(in *bufio.Reader) error {
		for {
			if line, err := in.ReadString('\n'); err != nil || strings.HasPrefix(line, "configreloaded>>") {
				return err
			}
		}
	}, nil
}
