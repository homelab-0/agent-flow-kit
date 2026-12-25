package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

func TestKeyGuard(t *testing.T) {
	testKeyGuard(t, func(ctx context.Context) error { return ctx.Err() })
}

func TestKeyGuardStoppedTaskReturnsNil(t *testing.T) {
	testKeyGuard(t, func(context.Context) error { return nil })
}

func testKeyGuard(t *testing.T, result func(context.Context) error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if PressStop() == nil {
		t.Fatal("no listener")
	}
	addr, _ := stopAddress()
	stale, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	ready, started := make(chan struct{}), make(chan struct{})
	parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- KeyGuard(parent, func(string) { close(ready) }, func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return result(ctx)
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	if err := KeyGuard(parent, func(string) { t.Fatal("replaced a live listener") }, nil); err == nil {
		t.Fatal("second listener")
	}
	select {
	case <-started:
		t.Fatal("ran before test")
	default:
	}
	if err := PressStop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-parent.Done():
		t.Fatal(parent.Err())
	}
	if err := PressStop(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if PressStop() == nil {
		t.Fatal("listener left behind")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := stopAddress(); err == nil {
		t.Fatal("shared runtime directory accepted")
	}
}
