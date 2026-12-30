package computer

import (
	"context"
	"errors"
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
		_, _ = c.Read(make([]byte, 1))
	})
	open("invalid object", func(c net.Conn) {
		_, _ = c.Write(request(1, 0, uint32(1), uint32(0), "invalid object"))
		_, _ = c.Read(make([]byte, 1))
	})
	open("malformed", func(c net.Conn) {
		_, _ = c.Write(make([]byte, 8))
		_, _ = c.Read(make([]byte, 1))
	})
	open("lost the compositor", func(net.Conn) {})

	compositor(t, func(c net.Conn) { _, _ = c.Read(make([]byte, 1)) })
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
		{both, "", nil, "there are 2: DP-1, HDMI-A-1"},
		{both, "DP-9", nil, `no monitor named "DP-9"`},
		{nil, "", nil, "there are 0"},
	} {
		got, err := (&Computer{monitors: c.monitors, want: c.want}).choose()
		if got != c.chosen || (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q among %d: %v, %v", c.want, len(c.monitors), got, err)
		}
	}
}
