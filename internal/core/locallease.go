package core

import (
	"context"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/router"
)

// The main program sets these: what AFK does around a run on a local
// model lives with the engines (cmd/afk), not in the core.
var (
	// StoppedEngines are the local engines that don't run now but that
	// AFK starts for a route (router.ProbeEnv.Stopped). It is asked only
	// when local.start_on_route is on.
	StoppedEngines func(found []router.LocalEngine) []router.LocalEngine
	// GPUBusy reads what the GPUs are doing besides the local models
	// (router.ProbeEnv.GPUBusy). It is asked only when local.busy_gate
	// is on.
	GPUBusy func(ctx context.Context) *router.GPUBusy
	// CanWake says AFK put the vLLM server at u to sleep, and wakes it
	// for a run (router.ProbeEnv.CanWake).
	CanWake func(u string) bool
	// WakeNeed is the GPU memory such a server takes back on waking
	// (router.ProbeEnv.WakeNeed).
	WakeNeed func(u string) int64
	// LocalLease is called before a run on a local route: it starts the
	// route's server when AFK stopped it, and holds the model for the
	// run. release, called when the run ends, lets AFK unload the model
	// (or stop the server) once it has been idle for local.idle. An
	// error stops the run before it starts.
	LocalLease func(ctx context.Context, c *Core, r engine.Route, note func(string)) (release func(), err error)
)

// leaseLocal holds a local route's model for one run (a no-op for any
// other route, or with no LocalLease).
func (c *Core) leaseLocal(ctx context.Context, r engine.Route, note func(string)) (func(), error) {
	if !r.IsLocal() || LocalLease == nil {
		return func() {}, nil
	}
	if note == nil {
		note = func(string) {}
	}
	release, err := LocalLease(ctx, c, r, note)
	if release == nil {
		release = func() {}
	}
	return release, err
}

// LeaseLocal is leaseLocal for a run the main program starts itself (an
// interactive session).
func (c *Core) LeaseLocal(ctx context.Context, r engine.Route, note func(string)) (func(), error) {
	return c.leaseLocal(ctx, r, note)
}
