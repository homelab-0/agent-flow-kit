package desktop

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/godbus/dbus/v5"
)

const (
	portalName = "org.freedesktop.portal.Desktop"
	portalPath = "/org/freedesktop/portal/desktop"
	globalKeys = "org.freedesktop.portal.GlobalShortcuts."
	stopID     = "afk-pilot-stop"
)

var (
	errPortal = errors.New("global shortcuts unavailable. Use a Linux desktop with a running GlobalShortcuts portal")
	errDenied = errors.New("shortcut request declined or no shortcut assigned")
	errLost   = errors.New("shortcut session changed or disconnected. Stop was not verified")
)

// DeliverSignal runs on the connection reader. Preserve event order even
// when Response beats its method reply. Never block the reader or silently
// drop a stop event if this private queue overflows.
type stopSignals struct {
	queue  chan *dbus.Signal
	cancel context.CancelFunc
}

func (s stopSignals) DeliverSignal(_, _ string, sig *dbus.Signal) {
	// The name may be released after a Response but before the method
	// returns. Revoke immediately on the reader, before any next request.
	if sig.Sender == "org.freedesktop.DBus" && sig.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(sig.Body) == 3 && sig.Body[0] == portalName {
		s.cancel()
		return
	}
	switch sig.Name {
	case "org.freedesktop.portal.Request.Response", "org.freedesktop.portal.Session.Closed", globalKeys + "ShortcutsChanged", globalKeys + "Activated":
	default:
		return
	}
	select {
	case s.queue <- sig:
	default:
		s.cancel()
	}
}

type stopSession struct {
	conn          *dbus.Conn
	owner, sender string
	path          dbus.ObjectPath
	events        <-chan *dbus.Signal
	early         int // Signals queued before the test prompt was ready.
}

func endStopSession(ctx context.Context, session dbus.BusObject) {
	// A no-reply send racing a closed transport can return a nil Done
	// channel. Do not wait on it. Connection teardown also ends the session.
	session.GoWithContext(ctx, "org.freedesktop.portal.Session.Close", dbus.FlagNoAutoStart|dbus.FlagNoReplyExpected, nil)
}

// TestStop runs a one-shot diagnostic with a fresh, inert task. The
// binding and result must never be reused to authorize a live task.
func TestStop(ctx context.Context, ready chan<- string) error {
	return new(Task).watchStop(ctx, ready)
}

// watchStop is independent of the planner, adapter and UI. Every exit
// revokes this task. Only a verified portal activation returns success.
func (t *Task) watchStop(parent context.Context, ready chan<- string) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	return t.watchShortcut(ctx, ready, nil)
}

// A live session must see a test press before opening the app. Keep the
// exact same portal binding armed until Stop, loss or session teardown.
func (t *Task) watchShortcut(parent context.Context, ready chan<- string, tested chan<- struct{}) error {
	return t.watchPrompted(parent, ready, nil, tested)
}

// watchPrompted also refuses a test press that the bus sent here before shown
// was closed. With a nil shown, any press after ready passes the test.
func (t *Task) watchPrompted(parent context.Context, ready chan<- string, shown <-chan struct{}, tested chan<- struct{}) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	signals := stopSignals{make(chan *dbus.Signal, 32), cancel}
	conn, err := connect(ctx, socket(os.Getenv("DBUS_SESSION_BUS_ADDRESS")), dbus.WithSignalHandler(signals))
	if err != nil {
		t.Stop()
		return errPortal
	}
	defer conn.Close()
	var closeSession dbus.BusObject
	defer func() {
		// Revoke locally before attempting any portal cleanup. Closing
		// the connection also ends outstanding requests on cancellation.
		t.Stop()
		if closeSession != nil && ctx.Err() == nil {
			endStopSession(ctx, closeSession)
		}
	}()
	ctx = conn.Context()
	if conn.AddMatchSignalContext(ctx, dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, portalName)) != nil {
		return errPortal
	}
	owner, ok := read[string](ctx, conn.BusObject(), "org.freedesktop.DBus.GetNameOwner", portalName)
	if !ok || !strings.HasPrefix(owner, ":") {
		return errPortal
	}
	s := stopSession{conn: conn, owner: owner, events: signals.queue,
		sender: strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")}
	token := "afk_" + rand.Text()
	s.path = dbus.ObjectPath(portalPath + "/session/" + s.sender + "/" + token)
	for _, match := range []struct {
		iface, member string
		path          dbus.ObjectPath
	}{
		{"org.freedesktop.portal.Session", "Closed", s.path},
		{"org.freedesktop.portal.GlobalShortcuts", "ShortcutsChanged", portalPath},
		{"org.freedesktop.portal.GlobalShortcuts", "Activated", portalPath},
	} {
		if conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(owner), dbus.WithMatchObjectPath(match.path),
			dbus.WithMatchInterface(match.iface), dbus.WithMatchMember(match.member)) != nil {
			return errPortal
		}
	}
	res, err := s.request(ctx, "CreateSession", map[string]dbus.Variant{"session_handle_token": dbus.MakeVariant(token)})
	if err != nil {
		return err
	}
	if res["session_handle"].Value() != string(s.path) {
		return errLost
	}
	closeSession = conn.Object(owner, s.path)
	type binding struct {
		ID      string
		Options map[string]dbus.Variant
	}
	keys := []binding{{stopID, map[string]dbus.Variant{
		"description": dbus.MakeVariant("Stop AFK Pilot"),
	}}}
	res, err = s.request(ctx, "BindShortcuts", map[string]dbus.Variant{}, s.path, keys, "")
	if err != nil {
		return err
	}
	trigger, ok := stopBinding(res["shortcuts"])
	if !ok {
		return errDenied
	}
	select {
	case ready <- trigger:
	default:
		return errLost
	}
	if shown != nil {
		select {
		case <-shown:
		case <-ctx.Done():
			return errLost
		}
		// The bus sends to a connection in order, and the reader queues each
		// signal before it hands over a later reply. So this reply follows
		// every press sent here before the prompt was shown. A press that
		// lands before the reply is ambiguous and is refused as well.
		now, ok := read[string](ctx, conn.BusObject(), "org.freedesktop.DBus.GetNameOwner", portalName)
		if !ok || now != owner {
			return errLost
		}
		s.early = len(signals.queue)
	}
	_, err = s.wait(ctx, "")
	if err == nil && tested != nil {
		close(tested)
		s.early = 0
		_, err = s.wait(ctx, "")
	}
	return err
}

func stopBinding(v dbus.Variant) (string, bool) {
	rows, ok := v.Value().([][]any)
	if !ok || v.Signature().String() != "a(sa{sv})" || len(rows) != 1 || len(rows[0]) != 2 || rows[0][0] != stopID {
		return "", false
	}
	opts, ok := rows[0][1].(map[string]dbus.Variant)
	if !ok {
		return "", false
	}
	trigger, _ := opts["trigger_description"].Value().(string)
	if len(trigger) > 80 || strings.IndexFunc(trigger, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		trigger = ""
	}
	return trigger, true
}

func (s stopSession) request(ctx context.Context, method string, options map[string]dbus.Variant, args ...any) (map[string]dbus.Variant, error) {
	token := "afk_" + rand.Text()
	path := dbus.ObjectPath(portalPath + "/request/" + s.sender + "/" + token)
	if ctx.Err() != nil || s.conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(s.owner), dbus.WithMatchObjectPath(path),
		dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")) != nil {
		return nil, errLost
	}
	options["handle_token"] = dbus.MakeVariant(token)
	obj := s.conn.Object(s.owner, portalPath)
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	call := obj.CallWithContext(callCtx, globalKeys+method, dbus.FlagNoAutoStart, append(args, options)...)
	if call.Err != nil || len(call.Body) != 1 || call.Body[0] != path {
		return nil, errPortal
	}
	return s.wait(ctx, path)
}

// A nonempty request waits for a response. The final wait accepts only
// the exact session and shortcut. An early press can never pass a test.
func (s stopSession) wait(ctx context.Context, request dbus.ObjectPath) (map[string]dbus.Variant, error) {
	for n := 0; ; n++ {
		var sig *dbus.Signal
		select {
		case <-ctx.Done():
			return nil, errLost
		case sig = <-s.events:
		}
		if ctx.Err() != nil || sig == nil {
			return nil, errLost
		}
		b := sig.Body
		if sig.Sender != s.owner {
			continue
		}
		switch sig.Name {
		case "org.freedesktop.portal.Session.Closed":
			if sig.Path == s.path {
				return nil, errLost
			}
		case "org.freedesktop.portal.Request.Response":
			if request == "" || sig.Path != request {
				continue
			}
			if len(b) != 2 || b[0] != uint32(0) {
				return nil, errDenied
			}
			res, ok := b[1].(map[string]dbus.Variant)
			if !ok {
				return nil, errLost
			}
			return res, nil
		case globalKeys + "ShortcutsChanged", globalKeys + "Activated":
			if sig.Path != portalPath || len(b) == 0 || b[0] != s.path {
				continue
			}
			if sig.Name == globalKeys+"ShortcutsChanged" {
				return nil, errLost
			}
			if len(b) != 4 || b[1] != stopID {
				continue
			}
			_, timestamp := b[2].(uint64)
			_, options := b[3].(map[string]dbus.Variant)
			if request != "" || !timestamp || !options {
				return nil, errLost
			}
			if n < s.early {
				return nil, errEarly
			}
			return nil, nil
		}
	}
}
