package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

// TurnChoice describes the actual answer. A new preview could choose
// differently, and a held conversation may carry scores from an older turn.
type TurnChoice struct {
	Route                                  engine.Route
	Fallback, Continued, Rerouted, Handoff bool
	HarnessSet, ModelSet                   bool
}

func turnCost(r engine.Route) string {
	switch {
	case r.MeteredByYou || r.CostClass == "api-metered" || r.PoolQuotaSource == "api_key":
		return "pay-per-token"
	case r.ExtraUsage:
		return "extra usage"
	case r.IsLocal():
		return "local"
	case r.CostClass == "" || r.CostClass == "unknown":
		return "cost unknown"
	}
	return costText(r.CostClass)
}

func (c TurnChoice) CostAlert() string {
	switch turnCost(c.Route) {
	case "pay-per-token":
		return "This route uses pay-per-token billing."
	case "extra usage":
		return "This route uses extra usage beyond the plan."
	}
	return ""
}

func (c TurnChoice) Explanation() string {
	r := c.Route
	parts := []string{"Last answer from " + RouteLabel(r), turnCost(r)}
	switch {
	case c.Fallback:
		parts = append(parts, "An earlier attempt failed. AFK tried another route.")
	case c.Handoff:
		parts = append(parts, "AFK carried the task into a fresh session using a handoff note.")
	case c.Continued && !c.Rerouted:
		parts = append(parts, "AFK stayed with the conversation to keep its context.")
	case c.ModelSet || r.Pinned:
		parts = append(parts, "The model was pinned.")
	default:
		if c.HarnessSet {
			parts = append(parts, "The agent was pinned.")
		}
		if c.Rerouted && c.Continued {
			parts = append(parts, "AFK routed again and kept the conversation.")
		}
		if r.TaskClass != "" {
			parts = append(parts, "Matched to "+strings.ReplaceAll(r.TaskClass, "_", " "))
		}
		if r.BenchmarkBasis == engine.BasisUnrated {
			parts = append(parts, "No benchmark for this task")
		} else if r.BenchmarkScore != nil && r.BenchmarkBasis != "" {
			parts = append(parts, "Benchmark "+scoreText(r.BenchmarkScore)+" ("+r.BenchmarkBasis+")")
		}
		var biggest engine.ScorePart
		for _, p := range r.ScoreParts {
			if math.Abs(p.Points) > math.Abs(biggest.Points) {
				biggest = p
			}
		}
		if biggest.Points != 0 {
			parts = append(parts, fmt.Sprintf("Largest adjustment %+.2f for %s", biggest.Points, biggest.Label))
		}
		if s := projectText(r); s != "" {
			parts = append(parts, s)
		}
	}
	return safeLine(strings.Join(parts, " · "))
}
