package harness

import "context"

// GitHub Copilot CLI (checked against 1.0.119).
//
// Copilot shows the plan, its AI credits and its session and weekly
// limits only inside its own screen, with /usage. No command prints them
// without starting a session, so AFK reports none and says where to look.
type copilotReporter struct{}

func init() { registerReporter("copilot", copilotReporter{}) }

func (copilotReporter) Report(ctx context.Context, _ Env, bin string) Account {
	a, _ := Lookup("copilot")
	rep := Account{UsageNote: "Copilot shows plan usage only inside copilot, with /usage"}
	rep.Models, rep.ModelsKnown = listModels(ctx, bin, a.Manifest.ModelList)
	return rep
}
