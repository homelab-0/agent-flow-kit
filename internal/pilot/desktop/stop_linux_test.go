package desktop

import (
	"bufio"
	"context"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type stopKey struct {
	ID      string
	Options map[string]dbus.Variant
}

func TestStopCleanupAfterSocketClose(t *testing.T) {
	client, peer := net.Pipe()
	defer peer.Close()
	conn, err := dbus.NewConn(client)
	if err != nil {
		t.Fatal(err)
	}
	session := conn.Object(":1.42", "/session")
	// The socket closes after the watcher's context check, before send.
	conn.Close()
	done := make(chan struct{})
	go func() { endStopSession(t.Context(), session); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup waited for a reply on a closed connection")
	}
}

// All connections go to this test's daemon. No user portal, real keyboard
// or desktop permission is involved. The fake replies before each method
// returns to exercise the subscription race.
func privatePortal(t *testing.T, mode string) (*dbus.Conn, <-chan dbus.ObjectPath, <-chan struct{}, <-chan error) {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	base := t.TempDir()
	address := "unix:path=" + filepath.Join(base, "bus")
	cmd := exec.CommandContext(ctx, "dbus-daemon", "--session", "--nofork", "--print-address=1", "--address="+address)
	cmd.Env = []string{"HOME=" + base, "XDG_RUNTIME_DIR=" + base}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	if !bufio.NewScanner(out).Scan() {
		t.Fatal("private D-Bus did not start")
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	c, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if result, err := c.RequestName(portalName, dbus.NameFlagDoNotQueue); err != nil || result != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(result, err)
	}
	bound := make(chan dbus.ObjectPath, 1)
	closed := make(chan struct{}, 1)
	released := make(chan error, 1)
	variant := dbus.MakeVariant
	tokenPath := func(sender dbus.Sender, kind string, token dbus.Variant) dbus.ObjectPath {
		name := strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_")
		return dbus.ObjectPath(portalPath + "/" + kind + "/" + name + "/" + token.Value().(string))
	}
	response := func(path dbus.ObjectPath, code uint32, result map[string]dbus.Variant) {
		if err := c.Emit(path, "org.freedesktop.portal.Request.Response", code, result); err != nil {
			t.Error(err)
		}
	}
	methods := map[string]any{
		"CreateSession": func(sender dbus.Sender, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			request := tokenPath(sender, "request", opts["handle_token"])
			session := tokenPath(sender, "session", opts["session_handle_token"])
			closeMethod := func() *dbus.Error { closed <- struct{}{}; return nil }
			if err := c.ExportMethodTable(map[string]any{"Close": closeMethod}, session, "org.freedesktop.portal.Session"); err != nil {
				t.Error(err)
			}
			if mode == "deny" {
				response(request, 1, nil)
				return request, nil
			}
			if mode == "wrong-session" {
				session += "_other"
			}
			response(request, 0, map[string]dbus.Variant{"session_handle": variant(string(session))})
			if mode == "lost-owner" {
				_, err := c.ReleaseName(portalName)
				released <- err
			}
			if mode == "noise" {
				for range 40 {
					if err := c.Emit(portalPath, "org.freedesktop.portal.Settings.SettingChanged", "example", "key", variant(true)); err != nil {
						t.Error(err)
					}
				}
			}
			if mode == "wrong-path" {
				request += "_other"
			}
			return request, nil
		},
		"BindShortcuts": func(sender dbus.Sender, session dbus.ObjectPath, keys []stopKey, parent string, opts map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
			request := tokenPath(sender, "request", opts["handle_token"])
			if parent != "" || len(keys) != 1 || keys[0].ID != stopID {
				t.Error("unexpected binding")
			}
			if mode == "empty" {
				keys = nil
			} else {
				keys[0].Options = map[string]dbus.Variant{"trigger_description": variant("Ctrl+F12")}
			}
			if mode == "early" {
				_ = c.Emit(portalPath, globalKeys+"Activated", session, stopID, uint64(2), map[string]dbus.Variant{})
			}
			response(request, 0, map[string]dbus.Variant{"shortcuts": variant(keys)})
			bound <- session
			return request, nil
		},
	}
	if err := c.ExportMethodTable(methods, portalPath, "org.freedesktop.portal.GlobalShortcuts"); err != nil {
		t.Fatal(err)
	}
	return c, bound, closed, released
}

func TestStopPortal(t *testing.T) {
	for _, mode := range []string{"activate", "close", "change", "disconnect", "cancel", "deny", "wrong-session", "wrong-path", "empty", "early", "lost-owner", "noise"} {
		t.Run(mode, func(t *testing.T) {
			c, bound, closed, released := privatePortal(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var task Task
			ready, done := make(chan string, 1), make(chan error, 1)
			go func() { done <- task.watchStop(ctx, ready) }()
			switch mode {
			case "deny", "wrong-session", "wrong-path", "empty", "early", "lost-owner":
				if err := <-done; err == nil || ctx.Err() != nil || len(ready) != 0 {
					t.Fatal("setup unexpectedly accepted or stalled", err)
				}
				if _, err := task.Run(t.Context(), target, draft, app(), next, allow); !errors.Is(err, context.Canceled) {
					t.Fatal("task not revoked", err)
				}
				if mode == "lost-owner" {
					// NameOwnerChanged can stop the watcher before the fake
					// service receives its own ReleaseName reply.
					select {
					case err := <-released:
						if err != nil || len(bound) != 0 {
							t.Fatal("unexpected owner release or stale binding", err)
						}
					case <-ctx.Done():
						t.Fatal("missing ReleaseName reply")
					}
				}
				return
			}
			select {
			case desc := <-ready:
				if desc != "Ctrl+F12" {
					t.Fatal(desc)
				}
			case err := <-done:
				t.Fatal("setup failed", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			path := <-bound
			f := app()
			started, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			result := make(chan error, 1)
			go func() {
				// Only the watcher is cancelled. The task needs an independent
				// parent to prove Stop actually revokes the running planner.
				_, err := task.Run(t.Context(), target, draft, f, func(ctx context.Context, v View) (Proposal, error) {
					close(started)
					<-release
					return next(ctx, v)
				}, allow)
				result <- err
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("planner never started")
			}
			var err error
			switch mode {
			case "activate", "noise":
				err = c.Emit(portalPath, globalKeys+"Activated", path, stopID, uint64(42), map[string]dbus.Variant{})
			case "close":
				err = c.Emit(path, "org.freedesktop.portal.Session.Closed", map[string]dbus.Variant{})
			case "change":
				err = c.Emit(portalPath, globalKeys+"ShortcutsChanged", path, []stopKey{})
			case "disconnect":
				err = c.Close()
			case "cancel":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if (err == nil) != (mode == "activate" || mode == "noise") {
					t.Fatal(mode, err)
				}
			case <-time.After(time.Second):
				t.Fatal("stop watcher blocked")
			}
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) || len(f.posts) != 0 {
					t.Fatal("late action", err, f.posts)
				}
			case <-time.After(time.Second):
				t.Fatal("task did not stop independently of the planner")
			}
			if mode == "activate" {
				select {
				case <-closed:
				case <-time.After(time.Second):
					t.Fatal("portal session not closed")
				}
			}
		})
	}
}

func TestStopSignalScope(t *testing.T) {
	const path dbus.ObjectPath = "/test"
	queue := make(chan *dbus.Signal, 5)
	s := stopSession{owner: ":1.4", path: path, events: queue}
	for _, sig := range []dbus.Signal{
		{Sender: ":1.5", Path: portalPath, Name: globalKeys + "Activated", Body: []any{path, stopID, uint64(1), map[string]dbus.Variant{}}},
		{Sender: s.owner, Path: portalPath, Name: globalKeys + "Activated", Body: []any{dbus.ObjectPath("/other"), stopID, uint64(1), map[string]dbus.Variant{}}},
		{Sender: s.owner, Path: portalPath, Name: globalKeys + "Activated", Body: []any{path, "unrelated", uint64(1), map[string]dbus.Variant{}}},
		{Sender: s.owner, Path: path, Name: "org.freedesktop.portal.Session.Closed"},
	} {
		queue <- &sig
	}
	close(queue)
	if _, err := s.wait(t.Context(), ""); err != errLost || len(queue) != 0 {
		t.Fatal("false stop", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	signals := stopSignals{make(chan *dbus.Signal, 1), cancel}
	signals.DeliverSignal("", "", &dbus.Signal{Name: globalKeys + "Activated"})
	signals.DeliverSignal("", "", &dbus.Signal{Name: globalKeys + "Activated"})
	if ctx.Err() == nil {
		t.Fatal("signal overflow did not revoke session")
	}
}

// Every signal is queued before the watcher reads any. Only its place before
// or after the prompt decides, not when the watcher gets to it.
func TestStopEarlyPress(t *testing.T) {
	const owner, path = ":1.4", dbus.ObjectPath("/test")
	press := &dbus.Signal{Sender: owner, Path: portalPath, Name: globalKeys + "Activated", Body: []any{path, stopID, uint64(1), map[string]dbus.Variant{}}}
	other := &dbus.Signal{Sender: owner, Path: portalPath, Name: globalKeys + "Activated", Body: []any{path, "unrelated", uint64(1), map[string]dbus.Variant{}}}
	closed := &dbus.Signal{Sender: owner, Path: path, Name: "org.freedesktop.portal.Session.Closed"}
	for _, tc := range []struct {
		name          string
		before, after []*dbus.Signal
		want          error
	}{
		{"before", []*dbus.Signal{press}, nil, errEarly},
		{"after", nil, []*dbus.Signal{press}, nil},
		{"both", []*dbus.Signal{press}, []*dbus.Signal{press}, errEarly},
		{"behind-other", []*dbus.Signal{other, press}, nil, errEarly},
		{"after-other", []*dbus.Signal{other}, []*dbus.Signal{press}, nil},
		{"lost", []*dbus.Signal{closed}, []*dbus.Signal{press}, errLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queue := make(chan *dbus.Signal, 2)
			for _, sig := range append(tc.before, tc.after...) {
				queue <- sig
			}
			s := stopSession{owner: owner, path: path, events: queue, early: len(tc.before)}
			if _, err := s.wait(t.Context(), ""); err != tc.want {
				t.Fatal(err)
			}
		})
	}
}

func TestStopLabel(t *testing.T) {
	for _, s := range []string{"\x1b[2J", "key\npress", "\u202eCtrl", strings.Repeat("a", 81)} {
		keys := [][]any{{stopID, map[string]dbus.Variant{"trigger_description": dbus.MakeVariant(s)}}}
		v := dbus.MakeVariantWithSignature(keys, dbus.ParseSignatureMust("a(sa{sv})"))
		if label, ok := stopBinding(v); !ok || label != "" {
			t.Fatal("unsafe label", label, ok)
		}
	}
}
