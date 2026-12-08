package harness

import "context"

// GitHub Copilot CLI (checked against 1.0.119).
//
// Copilot shows the plan, its AI credits and its session and weekly
// limits only inside its own screen, with /usage. No command prints them
// without starting a session, so from the CLI alone AFK reports none and
// says where to look. The opt-in vendor lookup (vendor_copilot.go) asks
// GitHub for the plan and its monthly allowance, as Copilot itself does.
type copilotReporter struct{}

func init() { registerReporter("copilot", copilotReporter{}) }

func (copilotReporter) Report(ctx context.Context, _ Env, bin string) Account {
	a, _ := Lookup("copilot")
	rep := Account{UsageNote: "Copilot shows plan usage only inside copilot, with /usage; turn on the GitHub usage lookup in Config to see the monthly allowance here"}
	rep.Models, rep.ModelsKnown = listModels(ctx, bin, a.Manifest.ModelList)
	return rep
}
