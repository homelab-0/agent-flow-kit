//go:build linux || windows

package computer

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestReleaseStopsActions(t *testing.T) {
	c := &Computer{lock: make(chan struct{}, 1)}
	running, results := make(chan struct{}), make(chan error, 2)
	go func() {
		results <- c.do(context.Background(), func(ctx context.Context) error {
			close(running)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	<-running
	go func() {
		results <- c.do(context.Background(), func(context.Context) error { return errors.New("a waiting action ran") })
	}()
	time.Sleep(50 * time.Millisecond) // let it start waiting
	for range 2 {
		if err := c.Release(); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := <-results; !errors.Is(err, context.Canceled) && !errors.Is(err, errReleased) {
			t.Error(err)
		}
	}
	if err := c.do(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Error("after release:", err)
	}
}
