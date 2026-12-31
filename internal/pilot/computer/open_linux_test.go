package computer

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// compositor listens like a desktop would and lets answer deal with one client.
func compositor(t *testing.T, answer func(net.Conn)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wayland-test")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	t.Setenv("WAYLAND_DISPLAY", path)
	go func() {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		defer client.Close()
		if _, err := client.Read(make([]byte, 4096)); err == nil {
			answer(client)
		}
	}()
}

func TestOpenFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	open := func(want string, answer func(net.Conn)) {
		t.Helper()
		compositor(t, answer)
		if _, err := Open(ctx, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	// The first callback is object 3, after the registry. Offering nothing
	// and then answering means every protocol is missing.
	open("does not offer zxdg_output_manager_v1", func(c net.Conn) {
		done := request(3, 0, uint32(0))
		for _, b := range done { // one byte at a time
			_, _ = c.Write([]byte{b})
		}
		_, _ = io.Copy(io.Discard, c)
	})
	open("invalid object", func(c net.Conn) {
		_, _ = c.Write(request(1, 0, uint32(1), uint32(0), "invalid object"))
		_, _ = io.Copy(io.Discard, c)
	})
	open("malformed", func(c net.Conn) {
		_, _ = c.Write(make([]byte, 8))
		_, _ = io.Copy(io.Discard, c)
	})
	open("lost the compositor", func(net.Conn) {})

	compositor(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := Open(short, ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("a silent compositor:", err)
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	if _, err := Open(ctx, ""); err == nil {
		t.Error("opened without a desktop")
	}
}

func TestChoose(t *testing.T) {
	left, right := &monitor{name: "DP-1"}, &monitor{name: "HDMI-A-1"}
	both := []*monitor{left, right}
	for _, c := range []struct {
		monitors []*monitor
		want     string
		chosen   *monitor
		says     string
	}{
		{[]*monitor{left}, "", left, ""},
		{both, "HDMI-A-1", right, ""},
		{both, "", nil, "there are 2 monitors now: DP-1, HDMI-A-1"},
		{both, "DP-9", nil, `monitor "DP-9" is not connected, only: DP-1, HDMI-A-1`},
		{nil, "", nil, "no monitor"},
	} {
		got, err := (&Computer{monitors: c.monitors, want: c.want}).choose()
		if got != c.chosen || (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q among %d: %v, %v", c.want, len(c.monitors), got, err)
		}
	}
}

// A session with the only monitor doesn't go on with one that takes its place, as when a laptop is closed.
func TestOnlyMonitorReplaced(t *testing.T) {
	s := &standIn{}
	ctx, c := openStandIn(t, s)
	all, err := Monitors(ctx)
	if _, looks := c.Look(ctx); err != nil || looks != nil || len(all) != 1 || all[0].Name == "" {
		t.Fatal(all, err, looks)
	}
	c.want, c.monitors[0].name = all[0].Name, "DP-9"
	_, looks := c.Look(ctx)
	clicks := c.Click(ctx, 1, 1, "left", 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if looks == nil || clicks == nil || s.captures != 1 || s.moves+s.buttons != 0 {
		t.Error(looks, clicks, s.captures, s.moves, s.buttons)
	}
}
