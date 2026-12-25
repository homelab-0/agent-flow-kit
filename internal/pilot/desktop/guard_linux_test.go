package desktop

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestGuardUsesOneLiveBinding(t *testing.T) {
	for _, mode := range []string{"activate", "disconnect", "cancel", "deny"} {
		t.Run(mode, func(t *testing.T) {
			c, bound, _, _ := privatePortal(t, mode)
			parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, ready := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- Guard(parent, func(string) { close(ready) }, func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				})
			}()
			if mode == "deny" {
				if err := <-done; !errors.Is(err, errDenied) {
					t.Fatal("unexpected grant or error", err)
				}
				return
			}
			select {
			case <-ready:
			case <-parent.Done():
				t.Fatal("missing test prompt")
			}
			time.Sleep(promptGap)
			path := <-bound
			press := func() {
				if err := c.Emit(portalPath, globalKeys+"Activated", path, stopID, uint64(12), map[string]dbus.Variant{}); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-started:
				t.Fatal("ran before test press")
			default:
			}
			press()
			select {
			case <-started:
			case <-parent.Done():
				t.Fatal("did not run")
			}
			switch mode {
			case "activate":
				press()
			case "disconnect":
				c.Close()
			case "cancel":
				cancel()
			}
			select {
			case err := <-done:
				if mode == "disconnect" && !errors.Is(err, errLost) || mode != "disconnect" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("failed to revoke")
			}
		})
	}
}

// A press before the prompt returns is refused. Tests press after this gap.
const promptGap = 20 * time.Millisecond

type guardFunc func(context.Context, func(string), func(context.Context) error) error

// begin starts guard and returns once its prompt has.
func begin(t *testing.T, guard guardFunc, run func(context.Context) error) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- guard(ctx, func(string) { close(ready) }, run) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	time.Sleep(promptGap)
	return done
}

func running(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("did not run")
	}
}

func finish(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("session still running")
		return nil
	}
}

// activate returns once the bus has routed the signal to the guard.
func activate(t *testing.T, c *dbus.Conn, path dbus.ObjectPath, id string) {
	t.Helper()
	if err := c.Emit(portalPath, globalKeys+"Activated", path, id, uint64(12), map[string]dbus.Variant{}); err != nil {
		t.Error(err)
	}
	// The bus handles one sender's messages in order.
	if err := c.BusObject().Call("org.freedesktop.DBus.GetId", 0).Err; err != nil {
		t.Error(err)
	}
}

// eachGuard runs test with the portal and the private socket.
func eachGuard(t *testing.T, test func(t *testing.T, guard guardFunc, press func())) {
	t.Run("portal", func(t *testing.T) {
		c, bound, _, _ := privatePortal(t, "activate")
		var path dbus.ObjectPath
		test(t, Guard, func() {
			if path == "" {
				path = <-bound
			}
			activate(t, c, path, stopID)
		})
	})
	t.Run("key", func(t *testing.T) {
		privateRuntime(t)
		test(t, KeyGuard, func() {
			if err := PressStop(); err != nil {
				t.Error(err)
			}
		})
	})
}

func TestGuardsKeepTaskErrors(t *testing.T) {
	failed := errors.New("task failed")
	for _, tc := range []struct {
		name string
		stop bool
		task error
	}{{"done", false, nil}, {"fail", false, failed}, {"stop", true, nil}, {"stop-fail", true, failed}} {
		t.Run(tc.name, func(t *testing.T) {
			eachGuard(t, func(t *testing.T, guard guardFunc, press func()) {
				started := make(chan struct{})
				done := begin(t, guard, func(ctx context.Context) error {
					close(started)
					if tc.stop {
						<-ctx.Done()
					}
					return tc.task
				})
				press()
				running(t, started)
				if tc.stop {
					press()
				}
				err := finish(t, done)
				if (err == nil) != (!tc.stop && tc.task == nil) || errors.Is(err, context.Canceled) != tc.stop || errors.Is(err, failed) != (tc.task != nil) {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestGuardsRefuseEarlyPress(t *testing.T) {
	// Without the wait, the prompt can return before the guard reads the press.
	for _, showing := range []time.Duration{0, 200 * time.Millisecond} {
		t.Run(showing.String(), func(t *testing.T) {
			eachGuard(t, func(t *testing.T, guard guardFunc, press func()) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				prompted := false
				err := guard(ctx, func(string) {
					prompted = true
					press()
					time.Sleep(showing)
				}, func(context.Context) error {
					t.Error("armed by a press before the prompt returned")
					return nil
				})
				if !prompted || !errors.Is(err, errEarly) {
					t.Fatal("early press not refused", prompted, err)
				}
			})
		})
	}
}

// A press can follow the prompt and still precede the bus reply that ends the
// early period. The relay holds the guard's query until the bus has sent a press.
func TestGuardRefusesPressBeforeBusReply(t *testing.T) {
	c, bound, _, _ := privatePortal(t, "activate")
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "relay"))
	if err != nil {
		t.Fatal(err)
	}
	server, err := net.Dial("unix", strings.TrimPrefix(os.Getenv("DBUS_SESSION_BUS_ADDRESS"), "unix:path="))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+l.Addr().String())
	prompted, relayed := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(relayed)
		defer server.Close()
		client, err := l.Accept()
		if err != nil {
			return
		}
		defer client.Close()
		go io.Copy(client, server)
		buf := make([]byte, 4096)
		for n, err := client.Read(buf); err == nil; n, err = client.Read(buf) {
			if len(bound) > 0 { // The first message after binding is the query.
				if len(prompted) == 0 {
					t.Error("queried the bus before the prompt returned")
				}
				activate(t, c, <-bound, stopID)
			}
			server.Write(buf[:n])
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := false
	// The gap only exposes a misplaced query. The relay orders the press.
	prompt := func(string) { time.Sleep(promptGap); prompted <- struct{}{} }
	err = Guard(ctx, prompt, func(context.Context) error { started = true; return nil })
	l.Close()
	<-relayed
	if started || !errors.Is(err, errEarly) {
		t.Fatal("press before the bus reply not refused", started, err)
	}
}

// Other shortcuts used during the prompt must not make later presses early.
func TestGuardIgnoresOtherShortcuts(t *testing.T) {
	c, bound, _, _ := privatePortal(t, "activate")
	var path dbus.ObjectPath
	guard := func(ctx context.Context, prompt func(string), run func(context.Context) error) error {
		return Guard(ctx, func(text string) {
			path = <-bound
			for range 3 {
				activate(t, c, path, "unrelated")
			}
			prompt(text)
		}, run)
	}
	started := make(chan struct{})
	done := begin(t, guard, func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return nil
	})
	activate(t, c, path, stopID)
	running(t, started)
	activate(t, c, path, stopID)
	if err := finish(t, done); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestGuardRefusesUnlabelledKey(t *testing.T) {
	c, _, _, _ := privatePortal(t, "activate")
	path := func(sender dbus.Sender, kind string, token dbus.Variant) string {
		return portalPath + "/" + kind + "/" + strings.ReplaceAll(string(sender)[1:], ".", "_") + "/" + token.Value().(string)
	}
	reply := func(sender dbus.Sender, opts map[string]dbus.Variant, key string, value any) (dbus.ObjectPath, *dbus.Error) {
		request := dbus.ObjectPath(path(sender, "request", opts["handle_token"]))
		if err := c.Emit(request, "org.freedesktop.portal.Request.Response", uint32(0), map[string]dbus.Variant{key: dbus.MakeVariant(value)}); err != nil {
			t.Error(err)
		}
		return request, nil
	}
	if err := c.ExportMethodTable(map[string]any{
		"CreateSession": func(sender dbus.Sender, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			return reply(sender, opts, "session_handle", path(sender, "session", opts["session_handle_token"]))
		},
		"BindShortcuts": func(sender dbus.Sender, _ dbus.ObjectPath, keys []stopKey, _ string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			return reply(sender, opts, "shortcuts", keys)
		},
	}, portalPath, "org.freedesktop.portal.GlobalShortcuts"); err != nil {
		t.Fatal(err)
	}
	err := Guard(t.Context(), func(string) { t.Error("prompted without a key") }, nil)
	if err == nil || !strings.Contains(err.Error(), "No Stop key assigned") {
		t.Fatal(err)
	}
}
