package harness

import (
	"context"
	"strings"
)

// Devin CLI (checked against 3000.16.11).
//
// `devin auth status` prints, as text, whether it is signed in and the
// account's tier and plan ("Tier: Devin Teams", "Plan: Teams"). It has no
// JSON output and no command that prints plan usage, so the plan name is
// all AFK reads. The user and team ids in the same output are never kept.
type devinReporter struct{}

func init() { registerReporter("devin", devinReporter{}) }

func (devinReporter) Report(ctx context.Context, _ Env, bin string) Account {
	rep := Account{UsageNote: "Devin CLI shows no plan usage outside its app"}
	if out, ok := run(ctx, bin, "auth", "status"); ok {
		rep.Plan = ParseDevinPlan(out)
	}
	a, _ := Lookup("devin")
	rep.Models, rep.ModelsKnown = listModels(ctx, bin, a.Manifest.ModelList)
	return rep
}

// ParseDevinPlan reads the plan from `devin auth status`: the "Plan:"
// field, else the "Tier:" one. "" when neither is there.
func ParseDevinPlan(out []byte) string {
	field := func(name string) string {
		for _, l := range strings.Split(string(out), "\n") {
			for _, part := range strings.Split(l, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(part), ":")
				if ok && strings.EqualFold(strings.TrimSpace(k), name) {
					if v = strings.TrimSpace(v); v != "" && len(v) <= 60 {
						return v
					}
				}
			}
		}
		return ""
	}
	if p := field("Plan"); p != "" {
		return p
	}
	return field("Tier")
}
