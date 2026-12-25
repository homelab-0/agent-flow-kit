package browser

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const appPrefix = "afk-pilot-"

// window is the compositor's view of our window. It is found by its random
// app ID and never by title or by being active.
type window struct{ focused, visible bool }

// compositor keeps the new window from taking focus and reports its state.
// It has no way to send input. The rule names this one window's random app ID,
// lives in the running compositor only, and never touches settings on disk.
type compositor interface {
	quiet(ctx context.Context, app string) error
	restore(ctx context.Context, app string)
	find(ctx context.Context, app string) (window, bool, error)
}

// findCompositor accepts absolute socket paths only. A relative one would depend
// on the working directory, and a leading @ means an abstract socket.
func findCompositor() (compositor, error) {
	if s := os.Getenv("SWAYSOCK"); s != "" {
		if !filepath.IsAbs(s) {
			return nil, errors.New("SWAYSOCK is not an absolute path")
		}
		return sway(s), nil
	}
	dir, s := os.Getenv("XDG_RUNTIME_DIR"), os.Getenv("HYPRLAND_INSTANCE_SIGNATURE")
	if filepath.IsAbs(dir) && s != "" && s != "." && s != ".." && !strings.Contains(s, "/") {
		return hyprland(filepath.Join(dir, "hypr", s, ".socket.sock")), nil
	}
	return nil, errors.New("the Pilot browser needs Hyprland or Sway to open without taking focus")
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errors.New("could not reach the compositor")
	}
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	return c, nil
}

// errReply keeps a reply without usable window data from reading as "no such
// window", which a caller could take for a closed one.
var errReply = errors.New("unexpected compositor reply")

type sway string

func (s sway) ask(ctx context.Context, kind uint32, body string, out any) error {
	c, err := dial(ctx, string(s))
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })() // a cancelled request stops waiting
	head := binary.NativeEndian.AppendUint32([]byte("i3-ipc"), uint32(len(body)))
	if _, err := c.Write(append(binary.NativeEndian.AppendUint32(head, kind), body...)); err != nil {
		return err
	}
	reply := make([]byte, 14)
	if _, err := io.ReadFull(c, reply); err != nil {
		return err
	}
	size := binary.NativeEndian.Uint32(reply[6:])
	if string(reply[:6]) != "i3-ipc" || size > 16<<20 || binary.NativeEndian.Uint32(reply[10:]) != kind {
		return errReply
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(c, data); err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (s sway) quiet(ctx context.Context, app string) error {
	var out []struct{ Success bool }
	if err := s.ask(ctx, 0, `no_focus [app_id="^`+app+`$"]`, &out); err != nil {
		return err
	}
	if len(out) != 1 || !out[0].Success {
		return errors.New("sway refused the no-focus rule for the Pilot browser")
	}
	return nil
}

// Sway cannot remove a rule before its next reload. This one matches nothing
// once the window is gone.
func (sway) restore(context.Context, string) {}

type swayNode struct {
	App      string `json:"app_id"`
	Type     string
	Focused  *bool // nil if Sway doesn't report it
	Visible  *bool // the same, and normal for anything but a window
	Nodes    []swayNode
	Floating []swayNode `json:"floating_nodes"`
}

// Sway focuses the first container on an empty workspace even with
// no_focus. Only accept that case when no application had keyboard focus.
func (n swayNode) emptyFocus() bool {
	if n.Focused != nil && *n.Focused && n.Type == "workspace" && len(n.Nodes)+len(n.Floating) == 0 {
		return true
	}
	for _, child := range n.Nodes {
		if child.emptyFocus() {
			return true
		}
	}
	return false
}

// match refuses a window whose focus or visibility is unknown. Reading an
// unknown focus as "not focused" would hide that the window took it.
func (n swayNode) match(app string) (found []window, err error) {
	if n.App == app {
		if n.Focused == nil || n.Visible == nil {
			return nil, errors.New("sway did not report whether the Pilot browser window is focused and visible")
		}
		found = append(found, window{*n.Focused, *n.Visible})
	}
	for _, c := range append(n.Nodes, n.Floating...) {
		if c.Type == "" || c.Type == "root" {
			return nil, errReply
		}
		below, err := c.match(app)
		if err != nil {
			return nil, err
		}
		found = append(found, below...)
	}
	return found, nil
}

func (s sway) find(ctx context.Context, app string) (window, bool, error) {
	var root swayNode
	if err := s.ask(ctx, 4, "", &root); err != nil {
		return window{}, false, err
	}
	if root.Type != "root" || root.Nodes == nil {
		return window{}, false, errReply
	}
	found, err := root.match(app)
	if err != nil {
		return window{}, false, err
	}
	return only(found)
}

func only(found []window) (window, bool, error) {
	if len(found) > 1 {
		return window{}, false, ErrAmbiguous
	}
	if len(found) == 0 {
		return window{}, false, nil
	}
	return found[0], true, nil
}

type hyprland string

// errNoVisibility is not ErrHidden. Bringing the window into view can't help
// when the compositor leaves out whether it is.
var errNoVisibility = errors.New("this Hyprland doesn't report whether a window is visible, and Pilot needs that. Try another Hyprland version or Sway, or run afk pilot --text")

func (h hyprland) ask(ctx context.Context, request string) ([]byte, error) {
	c, err := dial(ctx, string(h))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })() // a cancelled request stops waiting
	if _, err := io.WriteString(c, request); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(c, 16<<20))
}

// quiet uses whichever config language this Hyprland runs. Each refuses the
// other's request. Chromium asks for activation when a field gets focus, which
// focus_on_activate would otherwise turn into a focus change.
func (h hyprland) quiet(ctx context.Context, app string) error {
	out, err := h.ask(ctx, `/eval hl.window_rule({ name = "`+app+`", match = { class = "^`+app+`$" }, no_initial_focus = true, focus_on_activate = false })`)
	if err != nil {
		return err
	}
	if string(bytes.TrimSpace(out)) == "ok" {
		return nil
	}
	for _, effect := range []string{"no_initial_focus on", "focus_on_activate off"} {
		if out, err = h.ask(ctx, "/keyword windowrule "+effect+", match:class ^"+app+"$"); err != nil {
			return err
		}
		if string(bytes.TrimSpace(out)) != "ok" {
			return errors.New("the compositor refused the no-focus rule for the Pilot browser")
		}
	}
	return nil
}

// restore turns the rule off. The older config language cannot do that before
// a reload, and there the rule simply matches nothing any more.
func (h hyprland) restore(ctx context.Context, app string) {
	_, _ = h.ask(ctx, `/eval hl.window_rule({ name = "`+app+`", enabled = false })`)
}

func (h hyprland) find(ctx context.Context, app string) (window, bool, error) {
	out, err := h.ask(ctx, "j/clients")
	if err != nil {
		return window{}, false, err
	}
	var clients []struct {
		Class           string
		Mapped, Visible *bool // nil if this Hyprland doesn't report it
		Hidden          bool
		FocusHistoryID  int
	}
	if err := json.Unmarshal(out, &clients); err != nil {
		return window{}, false, err
	}
	if clients == nil { // null, where no windows is an empty list
		return window{}, false, errReply
	}
	var found []window
	for _, c := range clients {
		if c.Class == app {
			if c.Mapped == nil || c.Visible == nil {
				return window{}, false, errNoVisibility
			}
			found = append(found, window{c.FocusHistoryID == 0, *c.Mapped && *c.Visible && !c.Hidden})
		}
	}
	return only(found)
}
