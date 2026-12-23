package desktop

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	accessible  = "org.a11y.atspi.Accessible."
	getProperty = "org.freedesktop.DBus.Properties.Get"
	root        = "/org/a11y/atspi/accessible/root"
)

// Only use local sockets. Never invoke autolaunch, fall back to a network
// address, read cookies or activate a service to perform an inspection.
func socket(address string) string {
	if strings.Contains(address, ";") {
		return ""
	}
	key, _, _ := strings.Cut(address, ",")
	kind, encoded, _ := strings.Cut(key, "=")
	value, err := url.PathUnescape(encoded)
	if err != nil || strings.ContainsRune(value, 0) || value == "" {
		return ""
	}
	switch {
	case kind == "unix:path" && strings.HasPrefix(value, "/"):
		return value
	case kind == "unix:abstract":
		return "@" + value
	}
	return ""
}

func connect(ctx context.Context, path string, options ...dbus.ConnOption) (*dbus.Conn, error) {
	if path == "" {
		return nil, errOffline
	}
	raw, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errOffline
	}
	// Cover auth, Hello and blocking writes as well as method calls.
	if deadline, ok := ctx.Deadline(); ok {
		if raw.SetDeadline(deadline) != nil {
			raw.Close()
			return nil, errOffline
		}
	}
	c, err := dbus.NewConn(raw, append(options, dbus.WithContext(ctx), dbus.WithIncomingInterceptor(checkArraySignature))...)
	if err != nil {
		raw.Close()
		return nil, errOffline
	}
	if c.Auth([]dbus.Auth{dbus.AuthExternal(strconv.Itoa(os.Geteuid()))}) != nil || c.Hello() != nil {
		c.Close()
		return nil, errOffline
	}
	return c, nil
}

// Godbus represents every array of structs as [][]any. In particular,
// inspecting the elements of an empty array cannot validate its type.
// Our only such reply is GetChildren. Reject other shapes before godbus
// strips the signature from the method reply.
func checkArraySignature(msg *dbus.Message) {
	if msg.Type != dbus.TypeMethodReply || len(msg.Body) != 1 {
		return
	}
	if _, ok := msg.Body[0].([][]any); ok {
		sig, _ := msg.Headers[dbus.FieldSignature].Value().(dbus.Signature)
		if sig.String() != "a(so)" {
			msg.Body = nil
		}
	}
}

// Check the actual wire types instead of coercing app-provided data.
// Do not include native errors (which can contain private text) in output.
func read[T any](ctx context.Context, obj dbus.BusObject, method string, args ...any) (T, bool) {
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	call := obj.CallWithContext(ctx, method, dbus.FlagNoAutoStart, args...)
	if call.Err != nil || len(call.Body) != 1 || ctx.Err() != nil {
		var zero T
		return zero, false
	}
	v, ok := call.Body[0].(T)
	return v, ok
}

type bus struct {
	*dbus.Conn
	id string
}

func shortcutPortal(ctx context.Context) bool {
	session, err := connect(ctx, socket(os.Getenv("DBUS_SESSION_BUS_ADDRESS")))
	if err != nil {
		return false
	}
	defer session.Close()
	portal := session.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	version, ok := read[dbus.Variant](ctx, portal, getProperty, "org.freedesktop.portal.GlobalShortcuts", "version")
	n, _ := version.Value().(uint32)
	return ok && n > 0
}

// A resident launcher can start a new bus on GetAddress even with
// NoAutoStart. Only dial an existing socket, never contact the launcher.
func accessibilitySocket() string {
	if address := os.Getenv("AT_SPI_BUS_ADDRESS"); address != "" {
		return socket(address)
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, "at-spi", "bus")
}

func openBus(ctx context.Context) (bus, error) {
	conn, err := connect(ctx, accessibilitySocket())
	if err != nil {
		return bus{}, err
	}
	id, ok := read[string](ctx, conn.BusObject(), "org.freedesktop.DBus.GetId")
	if !ok || id == "" {
		conn.Close()
		return bus{}, errOffline
	}
	return bus{conn, id}, nil
}

func (b bus) pid(ctx context.Context, app object) uint32 {
	n, _ := read[uint32](ctx, b.BusObject(), "org.freedesktop.DBus.GetConnectionUnixProcessID", app.owner)
	return n
}

func (b bus) at(o object) dbus.BusObject {
	return b.Object(o.owner, dbus.ObjectPath(o.path))
}

func ref(raw any) (object, bool) {
	pair, ok := raw.([]any)
	if !ok || len(pair) != 2 {
		return object{}, false
	}
	name, _ := pair[0].(string)
	path, _ := pair[1].(dbus.ObjectPath)
	if !strings.HasPrefix(name, ":") || !path.IsValid() || path == "/org/a11y/atspi/null" {
		return object{}, false
	}
	return object{name, string(path)}, true
}

func (b bus) children(ctx context.Context, o object) ([]object, bool) {
	rows, ok := read[[][]any](ctx, b.at(o), accessible+"GetChildren")
	if !ok || len(rows) > maxNodes {
		return nil, false
	}
	var children []object
	seen := make(map[object]bool)
	for _, row := range rows {
		child, valid := ref(row)
		if !valid || seen[child] {
			return nil, false
		}
		seen[child] = true
		children = append(children, child)
	}
	return children, true
}

func (b bus) parent(ctx context.Context, o object) object {
	v, ok := read[dbus.Variant](ctx, b.at(o), getProperty, "org.a11y.atspi.Accessible", "Parent")
	if !ok {
		return object{}
	}
	p, _ := ref(v.Value())
	return p
}

func (b bus) describe(ctx context.Context, o object) (node, bool) {
	role, ok := read[uint32](ctx, b.at(o), accessible+"GetRole")
	if !ok {
		return node{}, false
	}
	words, ok := read[[]uint32](ctx, b.at(o), accessible+"GetState")
	if !ok || len(words) != 2 {
		return node{}, false
	}
	return node{role, uint64(words[0]) | uint64(words[1])<<32}, true
}

func (b bus) interfaces(ctx context.Context, o object) ([]string, bool) {
	return read[[]string](ctx, b.at(o), accessible+"GetInterfaces")
}
