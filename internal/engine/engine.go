// Package engine holds the routing contract AFK's parts share: the route,
// the routing decision (explain), the launch plan and the pool usage, as
// JSON with a schema. Every payload carries a schema, and a version this
// package does not know is refused rather than guessed at.
package engine

import (
	"encoding/json"
	"fmt"
)

// Schemas this package reads and writes.
const (
	SchemaExplain    = "afk-route-explain/2"
	SchemaAdvice     = "afk-advice/1"
	SchemaLaunchPlan = "afk-launch-plan/1"
	SchemaPools      = "afk-router-pools/5"
)

// RouteFlags are the routing options the user gave.
type RouteFlags struct {
	Task, Prefer, Harness, Model, Effort, Repo string
	// Perm is the permission mode from --mode or --yolo ("" when not
	// given).
	Perm string
	// PermIsDefault says Perm is a command's own default (afk race and
	// afk bg run in edits unless told otherwise), not a mode the person
	// gave: the repository's permissions.default still makes it stricter,
	// as it does for any mode the person didn't choose.
	PermIsDefault bool
	// NoPlan keeps the route off every CLI's own sign-in: only a gateway,
	// a local engine or a free pool may answer. afk serve sets it while
	// serve.plan_runs is off.
	NoPlan bool
	// OwnSignIn keeps the route on a CLI's own sign-in: no gateway and
	// no local engine. afk race and /second set it, since each side is
	// a plan of its own; a CLI named with it takes its best plan route.
	OwnSignIn bool
	// NotYourPin says the harness and model were chosen by someone else
	// (a served call names them), so a CLI that bills an API key is not
	// started for them while route.allow_metered is off, pin or no pin.
	NotYourPin bool
	// Stay names the CLI a model pinned with no CLI goes to when that CLI
	// is one of those that serve it: the CLI of the conversation the
	// prompt is a follow-up in. A model it doesn't serve goes to the CLI
	// that does, as outside a conversation.
	Stay string
	// Avoid is a CLI the route never uses: afk mcp serve sets it to the
	// CLI that asked, so a task it hands on never comes back to it.
	Avoid string
	// Tools is the MCP config file that offers a caller's tools (afk
	// serve's tool calls): the route is one whose CLI can take them, and
	// the run has the CLI's own tools off.
	Tools string
	// Pictures says the task includes pictures: the route is one whose
	// CLI and model are both known to take them.
	Pictures bool
	// Pools, when set, keeps the route to some pools: a background run
	// keeps off the plans that have no room under limits.plan, and a run
	// queued for a reset goes only to a plan about to reset. (A pointer,
	// so the flags can still be compared.)
	Pools *PoolLimits
	// SubagentsOf, when set, keeps the route to the models that CLI's
	// sub-agents can be put on (afk advise), as its manifest's
	// [subagents] says.
	SubagentsOf string
}

// PoolLimits are the pools a route stays off (Avoid), and, when Only is
// set, the only ones it may draw on. A pinned route on another pool is
// refused.
type PoolLimits struct {
	Avoid, Only []string
}

// PlanError is a route AFK will not start, with its reason.
type PlanError struct{ Reason string }

func (e *PlanError) Error() string { return e.Reason }

// SchemaError is a payload whose schema this package does not know.
type SchemaError struct{ Want, Got string }

func (e *SchemaError) Error() string {
	if e.Got == "" {
		return fmt.Sprintf("the payload has no schema (expected %s)", e.Want)
	}
	return fmt.Sprintf("the payload is %s, expected %s", e.Got, e.Want)
}

func checkSchema(b []byte, want string) error {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	if head.Schema != want {
		return &SchemaError{Want: want, Got: head.Schema}
	}
	return nil
}
