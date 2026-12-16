package evidence

import "fmt"

// Verification is a single composer submission. Never treat task, repo,
// CLI output or a persisted value as a shell command.
type Verification struct {
	Preset string
	Fix    bool
}

func (v Verification) Command() string {
	switch v.Preset {
	case "go":
		return "go test ./..."
	case "python":
		return "python -B -m pytest -p no:cacheprovider"
	case "rust":
		return "cargo test --locked"
	case "npm":
		return "npm test"
	}
	return ""
}

// CheckSummary describes only the independent check. A passing sample
// cannot establish what the agent read, ran or changed.
func (r Report) CheckSummary() string {
	command := (Verification{Preset: r.Preset}).Command()
	if command == "" {
		return ""
	}
	prefix := "AFK checked · "
	if r.Repair {
		prefix = "After repair attempt · "
	}
	label := prefix + command + " · "
	switch r.Verdict {
	case "pass":
		return label + "passed"
	case "fail":
		return label + fmt.Sprintf("failed (exit %d)", r.Exit)
	case "repeated":
		return label + fmt.Sprintf("failed twice (exit %d)", r.Exit)
	case "unstable":
		return label + "inconsistent results"
	case "changed":
		return label + "check changed files, result unknown"
	case "drift":
		return label + "checkout changed, result unknown"
	case "cancelled":
		return label + "cancelled"
	case "timeout":
		return label + "timed out"
	case "incomplete":
		return label + "no completed answer, files unchecked"
	case "unavailable":
		return label + "could not run the check"
	}
	return label + "could not verify the Git snapshot"
}
