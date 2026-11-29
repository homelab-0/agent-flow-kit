package core

import (
	"github.com/homelab-0/agent-flow-kit/internal/config"
	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/hooks"
)

// HookRunner is what runs config.toml's hooks (package hooks). Tests set
// it on the Core; nil builds one from the settings.
type HookRunner interface{ Fire(hooks.Event) }

// hooksFor is the runner for these settings: nil when there are no hooks.
func (c *Core) hooksFor(s Settings) HookRunner {
	if c.Hooks != nil {
		return c.Hooks
	}
	if len(s.Hooks) == 0 {
		return nil
	}
	return &hooks.Runner{Hooks: s.Hooks, StateDir: config.PathsFor(c.Home, c.getenv).State, Env: c.environ()}
}

// Fire runs the hooks for an event, with config.toml's hooks as they are
// now. The event's folder is AFK's own when it names none. A config that
// doesn't load runs no hooks: AFK says what is wrong with it elsewhere.
func (c *Core) Fire(e hooks.Event) {
	s, err := c.LoadSettings(c.cwd())
	if err != nil {
		return
	}
	c.fire(s, e)
}

// FireWith runs the hooks for an event with these settings, already
// loaded.
func (c *Core) FireWith(s Settings, e hooks.Event) { c.fire(s, e) }

func (c *Core) fire(s Settings, e hooks.Event) {
	r := c.hooksFor(s)
	if r == nil {
		return
	}
	if e.Dir == "" {
		e.Dir = c.cwd()
	}
	if e.At == "" {
		e.At = c.now().UTC().Format("2006-01-02T15:04:05Z")
	}
	r.Fire(e)
}

// RouteEvent is an event about a route: its CLI, model, pool and task.
func RouteEvent(name string, r engine.Route) hooks.Event {
	return hooks.Event{Event: name, CLI: r.Harness, Model: r.Model, Pool: r.EntitlementPool, Task: r.TaskClass}
}
