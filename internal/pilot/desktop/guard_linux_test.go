package desktop

import (
	"context"
	"errors"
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
				if err := <-done; err == nil {
					t.Fatal("unexpected grant")
				}
				return
			}
			select {
			case <-ready:
			case <-parent.Done():
				t.Fatal("missing test prompt")
			}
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
