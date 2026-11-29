package core

import (
	"context"
	"errors"
	"runtime"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// A background run keeps off the plans with no room, goes only where it
// is told for a reset, and a pin on a plan it is kept off is refused.
func TestPoolLimitsKeepARouteToSomePlans(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stubs")
	}
	c, ran, _ := printCore(t, func([]string) ([]byte, []byte, int) {
		return []byte(`{"type":"result","is_error":false,"result":"done"}`), nil, 0
	})
	ctx := context.Background()
	r, pool, err := c.PickRoute(ctx, engine.RouteFlags{}, "fix the failing test")
	if err != nil || pool == "" || r.Harness == "" {
		t.Fatalf("free: %+v %q %v", r, pool, err)
	}
	first := pool
	r, pool, err = c.PickRoute(ctx, engine.RouteFlags{Pools: &engine.PoolLimits{Avoid: []string{first}}}, "fix the failing test")
	if err != nil || pool == first || pool == "" {
		t.Errorf("avoiding %s: %+v %q %v", first, r, pool, err)
	}
	second := pool
	if _, pool, err = c.PickRoute(ctx, engine.RouteFlags{Pools: &engine.PoolLimits{Only: []string{second}}}, "fix the failing test"); err != nil || pool != second {
		t.Errorf("only %s: %q %v", second, pool, err)
	}
	// Kept off both, and only on one of them: nothing is left.
	var none *NoRouteError
	if _, _, err = c.PickRoute(ctx, engine.RouteFlags{Pools: &engine.PoolLimits{Avoid: []string{first, second}, Only: []string{first, second}}}, "fix the failing test"); !errors.As(err, &none) {
		t.Errorf("nothing left: %v", err)
	}
	// A pin on a plan the run is kept off.
	pin := engine.RouteFlags{Harness: "grok", Model: "grok-4", Pools: &engine.PoolLimits{Avoid: []string{"xai-grok"}}}
	if _, err := c.Print(ctx, PrintRequest{Prompt: "hi", Flags: pin}, nil); !errors.As(err, &none) {
		t.Errorf("pinned: %v", err)
	}
	pin.Pools = &engine.PoolLimits{Only: []string{"anthropic-max"}}
	if _, err := c.Print(ctx, PrintRequest{Prompt: "hi", Flags: pin}, nil); !errors.As(err, &none) {
		t.Errorf("pinned, only another: %v", err)
	}
	if len(*ran) != 0 {
		t.Errorf("ran %v", *ran)
	}
	// The same pin with nothing held back runs.
	pin.Pools = &engine.PoolLimits{}
	if res, err := c.Print(ctx, PrintRequest{Prompt: "hi", Flags: pin}, nil); err != nil || !res.OK {
		t.Errorf("pinned, free: %+v %v", res, err)
	}
}
