package harness

import (
	"context"
	"encoding/json"
	"strings"
)

// Cursor Agent (checked against 2026.12.02).
//
// `cursor-agent about --format json` carries the plan as
// subscriptionTier (null when signed out). Cursor Agent has no command
// that prints plan usage. Only that one field is decoded; the account's
// email in the same document is never kept.
type cursorReporter struct{}

func init() { registerReporter("cursor", cursorReporter{}) }

func (cursorReporter) Report(ctx context.Context, _ Env, bin string) Account {
	rep := Account{UsageNote: "Cursor Agent shows no plan usage outside Cursor"}
	if out, ok := run(ctx, bin, "about", "--format", "json"); ok {
		rep.Plan = ParseCursorPlan(out)
	}
	a, _ := Lookup("cursor")
	rep.Models, rep.ModelsKnown = listModels(ctx, bin, a.Manifest.ModelList)
	return rep
}

// ParseCursorPlan reads subscriptionTier from `cursor-agent about
// --format json`.
func ParseCursorPlan(out []byte) string {
	var d struct {
		Tier *string `json:"subscriptionTier"`
	}
	if json.Unmarshal(out, &d) != nil || d.Tier == nil {
		return ""
	}
	if t := strings.TrimSpace(*d.Tier); len(t) <= 60 {
		return t
	}
	return ""
}
