package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type fakeTree struct {
	nodes             map[object]node
	kids              map[object][]object
	parents           map[object]object
	expanded, queried []object
	onInterfaces      func()
	onChildren        func(object)
}

func (f *fakeTree) pid(context.Context, object) uint32        { return 4294967294 }
func (f *fakeTree) parent(_ context.Context, o object) object { return f.parents[o] }
func (f *fakeTree) describe(_ context.Context, o object) (node, bool) {
	n, ok := f.nodes[o]
	return n, ok
}
func (f *fakeTree) children(_ context.Context, o object) ([]object, bool) {
	f.expanded = append(f.expanded, o)
	if f.onChildren != nil {
		f.onChildren(o)
	}
	return f.kids[o], true
}
func (f *fakeTree) interfaces(_ context.Context, o object) ([]string, bool) {
	f.queried = append(f.queried, o)
	if f.onInterfaces != nil {
		f.onInterfaces()
	}
	if o.path == "/unsupported" {
		return nil, true
	}
	return []string{"org.a11y.atspi.Action", "org.a11y.atspi.EditableText"}, true
}

const usable = showing | visible | sensitive | enabled

func (f *fakeTree) add(p object, name string, role uint32, state uint64) object {
	o := object{":1.2", "/" + name}
	f.nodes[o] = node{role, state}
	f.parents[o] = p
	f.kids[p] = append(f.kids[p], o)
	return o
}

func picker(t *testing.T) (*fakeTree, Window, object) {
	t.Helper()
	f := &fakeTree{nodes: map[object]node{}, parents: map[object]object{}, kids: map[object][]object{}}
	app := f.add(registry, root[1:], 75, usable)
	win := f.add(app, "win", frame, usable)
	other := f.add(app, "other", frame, usable|active)
	f.add(app, "hidden", frame, usable|iconified)
	f.add(app, "stale", frame, usable|stale)
	f.kids[app] = append(f.kids[app], object{":1.7", "/foreign"})
	list, err := listWindows(t.Context(), f, "bus")
	if err != nil || !list.Partial || len(list.Windows) != 2 || list.Windows[0].window != win || !list.Windows[1].Active || !slices.Equal(f.expanded, []object{registry, app}) {
		t.Fatalf("unexpected list %+v, expanded %v, err %v", list, f.expanded, err)
	}
	return f, list.Windows[0], other
}

func TestInspectOneWindow(t *testing.T) {
	f, w, other := picker(t)
	// Same process, two frames, order changed after selection.
	slices.Reverse(f.kids[w.app])
	f.add(other, "decoy", button, usable)
	box := f.add(w.window, "box", panel, usable)
	field := f.add(box, "field", text, usable|editable)
	push := f.add(box, "button", button, usable)
	boxCheck := f.add(box, "check", check, usable)
	f.add(box, "disabled", button, usable&^sensitive)
	uncertain := f.add(box, "uncertain", button, usable&^enabled)
	f.add(box, "hidden", entry, usable&^showing)
	f.add(box, "readonly", entry, usable|editable|readOnly)
	f.add(box, "unsupported", button, usable)
	for _, role := range []uint32{40, 60, 95, 78, frame, 999} {
		blocked := f.add(box, "private"+strconv.Itoa(int(role)), role, usable|editable)
		f.add(blocked, "nested", button, usable)
	}
	got, err := w.scan(t.Context(), f, "bus")
	if err != nil || got != (Controls{Enabled: Counts{Fields: 1, Buttons: 1, Toggles: 1}, Unconfirmed: Counts{Buttons: 1}}) {
		t.Fatal(got, err)
	}
	for _, o := range f.expanded {
		if o != registry && o != w.app && o != w.window && o != box {
			t.Fatal("expanded private branch", o)
		}
	}
	for _, o := range f.queried {
		if o != field && o != push && o != boxCheck && o != uncertain && o.path != "/unsupported" && o.path != "/readonly" {
			t.Fatal("queried private control", o)
		}
	}
}

func TestInspectRejectsMovingPanel(t *testing.T) {
	f, w, other := picker(t)
	box := f.add(w.window, "box", panel, usable)
	f.onChildren = func(o object) {
		if o == box {
			f.parents[box] = other
			f.add(box, "foreign", button, usable)
		}
	}
	if got, err := w.scan(t.Context(), f, "bus"); err == nil || got != (Controls{}) || len(f.queried) != 0 {
		t.Fatal(got, err, f.queried)
	}
}

func TestInspectRejectsMovingAncestor(t *testing.T) {
	f, w, other := picker(t)
	outer := f.add(w.window, "outer", panel, usable)
	inner := f.add(outer, "inner", panel, usable)
	push := f.add(inner, "foreign", button, usable&^showing)
	f.onChildren = func(o object) {
		if o == inner {
			f.parents[outer] = other
			f.nodes[push] = node{button, usable}
		}
	}
	// Checking only at the end would miss this round trip.
	f.onInterfaces = func() {
		f.parents[outer] = w.window
		f.nodes[push] = node{button, usable &^ showing}
	}
	if got, err := w.scan(t.Context(), f, "bus"); err == nil || got != (Controls{}) || len(f.queried) != 0 {
		t.Fatal(got, err, f.queried)
	}
}

func TestInspectRejectsChangedTargetsAndMalformedTrees(t *testing.T) {
	for _, tc := range []string{"bus", "pid", "gone", "reparent", "cycle", "foreign", "duplicate", "too deep", "too wide", "after read", "removed leaf", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			f, w, other := picker(t)
			id := "bus"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := f.add(w.window, "first", button, usable)
			switch tc {
			case "bus":
				id = "replacement"
			case "pid":
				w.PID++
			case "gone":
				f.kids[w.app] = []object{other}
			case "reparent":
				f.parents[c] = other
			case "cycle":
				f.kids[w.window] = append(f.kids[w.window], w.window)
			case "foreign":
				f.kids[w.window] = append(f.kids[w.window], object{":1.7", "/field"})
			case "duplicate":
				f.kids[w.window] = append(f.kids[w.window], c)
			case "too deep":
				o := w.window
				for i := range maxDepth {
					o = f.add(o, strconv.Itoa(i), panel, usable)
				}
			case "too wide":
				for i := range maxNodes {
					f.add(w.window, strconv.Itoa(i), button, usable)
				}
			case "after read":
				f.onInterfaces = func() { delete(f.nodes, w.window) }
			case "removed leaf":
				f.onInterfaces = func() { delete(f.parents, c) }
			case "cancel":
				f.onInterfaces = cancel
			}
			if got, err := w.scan(ctx, f, id); err == nil || got != (Controls{}) {
				t.Fatal("exposed partial result", got, err)
			}
		})
	}
}

func TestLocalBusOnly(t *testing.T) {
	for address, want := range map[string]string{
		"unix:path=/tmp/test%20socket,guid=abc": "/tmp/test socket",
		"unix:abstract=/tmp/bus":                "@/tmp/bus", "unix:path=/tmp/%00": "",
		"unix:path=relative": "", "tcp:host=example.org": "", "autolaunch:": "",
		"unix:path=/tmp/test;tcp:host=example.org": "", "unix:path=unix:abstract=/bad": "",
	} {
		if got := socket(address); got != want {
			t.Errorf("%s produced %q", address, got)
		}
	}
	for _, bad := range []any{nil, []any{"org.example.App", dbus.ObjectPath("/app")}, []any{":1.2", "/bad"}, []any{":1.2", dbus.ObjectPath("/org/a11y/atspi/null")}} {
		if _, valid := ref(bad); valid {
			t.Fatal("accepted invalid reference", bad)
		}
	}
	t.Setenv("AT_SPI_BUS_ADDRESS", "autolaunch:")
	if _, err := Discover(t.Context()); err != errOffline {
		t.Fatal(err)
	}
}

func TestHungBusHandshake(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("AT_SPI_BUS_ADDRESS", "unix:path="+path)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Discover(ctx); err != errOffline {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("ignored handshake deadline")
	}
}

func TestBusReplyValidation(t *testing.T) {
	for _, sig := range []string{"a(so)", "a(ii)"} {
		msg := &dbus.Message{Type: dbus.TypeMethodReply, Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldSignature: dbus.MakeVariant(dbus.ParseSignatureMust(sig)),
		}, Body: []any{[][]any{}}}
		checkArraySignature(msg)
		if (len(msg.Body) == 1) != (sig == "a(so)") {
			t.Fatal(sig)
		}
	}
	// A connection can end anywhere, including the header padding where
	// godbus v5.2.2 panicked on EOF in the background reader.
	reply := dbus.Message{Type: dbus.TypeMethodReply, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldReplySerial: dbus.MakeVariant(uint32(1)),
		dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf("ok")),
	}, Body: []any{"ok"}}
	var wire bytes.Buffer
	if err := reply.EncodeTo(&wire, binary.LittleEndian); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= wire.Len(); i++ {
		_, err := dbus.DecodeMessage(bytes.NewReader(wire.Bytes()[:i]))
		if (err == nil) != (i == wire.Len()) {
			t.Fatalf("prefix %d of %d, err %v", i, wire.Len(), err)
		}
	}
}
