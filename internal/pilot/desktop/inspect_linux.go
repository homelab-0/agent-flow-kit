package desktop

import (
	"context"
	"errors"
	regexp "github.com/homelab-0/agent-flow-kit/internal/pilot/later"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// AT-SPI Role and StateType values from atspi-constants.h. Never use
// localized role names, Accessible.Name, Text, Value or the shared cache.
const (
	frame      = 23
	dialog     = 16
	window     = 69
	button     = 43
	entry      = 79
	text       = 61
	toggle     = 62
	check      = 7
	radio      = 44
	switchRole = 130
	filler     = 20
	panel      = 39
	rootPane   = 46
	scrollPane = 49
	splitPane  = 53
	toolBar    = 63
	viewport   = 68
	grouping   = 99

	active    = 1 << 1
	defunct   = 1 << 6
	editable  = 1 << 7
	enabled   = 1 << 8
	iconified = 1 << 15
	sensitive = 1 << 24
	showing   = 1 << 25
	stale     = 1 << 27
	visible   = 1 << 30
	readOnly  = 1 << 43

	maxNodes = 256
	maxDepth = 16
)

type object struct {
	owner, path string
}

var (
	errOffline = errors.New("no accessible desktop found. Run from a Linux desktop with a running AT-SPI bus")
	errChanged = errors.New("window changed or unavailable. Run afk pilot inspect again")
	errTree    = errors.New("could not verify this control tree. Try a smaller, stable window")
)

type windowRef struct {
	busID       string
	app, window object
	role        uint32
}

var registry = object{"org.a11y.atspi.Registry", root}

type node struct {
	role  uint32
	state uint64
}

func (n node) shown() bool {
	return n.state&(defunct|stale|iconified) == 0 && n.state&(visible|showing) == visible|showing
}

type reader interface {
	pid(context.Context, object) uint32
	children(context.Context, object) ([]object, bool)
	parent(context.Context, object) object
	describe(context.Context, object) (node, bool)
	interfaces(context.Context, object) ([]string, bool)
}

var safeName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,47}$")

func appName(pid uint32) string {
	path, err := os.Readlink("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/exe")
	if name := filepath.Base(path); err == nil && safeName.MatchString(name) {
		return name
	}
	return "application"
}

// Discover closes its connections before the picker opens.
func Discover(parent context.Context) (Inventory, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	b, err := openBus(ctx)
	if err != nil {
		return Inventory{}, err
	}
	defer b.Close()
	list, err := listWindows(ctx, b, b.id)
	if err == nil {
		probe, stop := context.WithTimeout(ctx, 400*time.Millisecond)
		defer stop()
		list.ShortcutPortal = shortcutPortal(probe)
	}
	return list, err
}

func listWindows(ctx context.Context, r reader, busID string) (Inventory, error) {
	var list Inventory
	apps, ok := r.children(ctx, registry)
	if !ok {
		return list, errOffline
	}
	budget := maxNodes
	for _, app := range apps {
		if ctx.Err() != nil {
			list.Partial = true
			break
		}
		if app.path != root {
			list.Partial = true
			continue
		}
		pid := r.pid(ctx, app)
		if pid == 0 {
			list.Partial = true
			continue
		}
		windows, ok := r.children(ctx, app)
		if !ok {
			list.Partial = true
			continue
		}
		for _, win := range windows {
			if budget == 0 || ctx.Err() != nil {
				list.Partial = true
				return list, nil
			}
			budget--
			if win.owner != app.owner || win == app {
				list.Partial = true
				continue
			}
			n, ok := r.describe(ctx, win)
			if !ok {
				list.Partial = true
				continue
			}
			if !n.shown() || (n.role != frame && n.role != dialog && n.role != window) {
				continue
			}
			if r.parent(ctx, win) != app {
				list.Partial = true
				continue
			}
			list.Windows = append(list.Windows, Window{
				App: appName(pid), PID: pid, Active: n.state&active != 0,
				windowRef: windowRef{busID: busID, app: app, window: win, role: n.role},
			})
		}
	}
	return list, nil
}

// Inspect reopens the bus and checks the exact window before and after scanning.
func (w Window) Inspect(parent context.Context) (Controls, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	b, err := openBus(ctx)
	if err != nil {
		return Controls{}, err
	}
	defer b.Close()
	return w.scan(ctx, b, b.id)
}

func (w Window) matches(ctx context.Context, r reader) bool {
	apps, ok := r.children(ctx, registry)
	if !ok || !slices.Contains(apps, w.app) || r.pid(ctx, w.app) != w.PID {
		return false
	}
	wins, ok := r.children(ctx, w.app)
	if !ok || !slices.Contains(wins, w.window) || r.parent(ctx, w.window) != w.app {
		return false
	}
	n, ok := r.describe(ctx, w.window)
	return ok && n.role == w.role && n.shown()
}

func (w Window) scan(ctx context.Context, r reader, id string) (Controls, error) {
	if id == "" || w.busID != id || !w.matches(ctx, r) {
		return Controls{}, errChanged
	}
	var result Controls
	seen := map[object]bool{w.app: true, w.window: true}
	parents := map[object]object{w.window: w.app}
	// A nested panel can keep its immediate parent while an ancestor
	// moves between windows. Follow only our bounded, cycle-checked path.
	inScope := func(o object) bool {
		for o != w.app {
			want, ok := parents[o]
			if !ok || ctx.Err() != nil || r.parent(ctx, o) != want {
				return false
			}
			o = want
		}
		return true
	}
	var walk func(object, int) bool
	walk = func(parent object, depth int) bool {
		if depth > maxDepth || ctx.Err() != nil {
			return false
		}
		children, ok := r.children(ctx, parent)
		// A container can move to another window during GetChildren.
		if !ok || len(seen)+len(children) > maxNodes || !inScope(parent) {
			return false
		}
		for _, child := range children {
			if ctx.Err() != nil || len(seen) >= maxNodes || seen[child] || child.owner != w.app.owner {
				return false
			}
			seen[child] = true
			parents[child] = parent
			if !inScope(child) {
				return false
			}
			n, ok := r.describe(ctx, child)
			if !ok || !inScope(child) {
				return false
			}
			if !n.shown() {
				continue
			}
			switch n.role {
			case filler, panel, rootPane, scrollPane, splitPane, toolBar, viewport, grouping:
				if !walk(child, depth+1) {
					return false
				}
			case entry, text, button, toggle, check, radio, switchRole:
				if n.state&sensitive == 0 {
					continue
				}
				// Some GTK 4 controls expose SENSITIVE without ENABLED.
				// Count these separately from confirmed enabled controls.
				counts := &result.Enabled
				if n.state&enabled == 0 {
					counts = &result.Unconfirmed
				}
				ifaces, ok := r.interfaces(ctx, child)
				if !ok || !inScope(child) {
					return false
				}
				switch n.role {
				case entry, text:
					if n.state&(editable|readOnly) == editable && slices.Contains(ifaces, "org.a11y.atspi.EditableText") {
						counts.Fields++
					}
				default:
					if slices.Contains(ifaces, "org.a11y.atspi.Action") {
						if n.role == button {
							counts.Buttons++
						} else {
							counts.Toggles++
						}
					}
				}
			default:
				// Skip passwords, terminals, documents, embedded apps,
				// nested windows and any unknown branch.
				continue
			}
		}
		return true
	}
	if !walk(w.window, 1) {
		return Controls{}, errTree
	}
	for child, parent := range parents {
		if ctx.Err() != nil || r.parent(ctx, child) != parent {
			return Controls{}, errChanged
		}
	}
	if !w.matches(ctx, r) || ctx.Err() != nil {
		return Controls{}, errChanged
	}
	return result, nil
}
