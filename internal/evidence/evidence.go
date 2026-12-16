// Package evidence compares a single answer with events from its own
// attempt. No commands are executed. Only the Report may be persisted.
package evidence

import (
	"path"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

// Report is an allowlist for run records and Flight Recorder. Preset and
// Verdict are fixed identifiers. Keep free text, paths, tool arguments
// and answer excerpts out of this structure.
type Report struct {
	Preset        string `json:"check_preset,omitempty"`
	Verdict       string `json:"check_verdict,omitempty"`
	Exit          int    `json:"check_exit,omitempty"`
	Repair        bool   `json:"repair_attempt,omitempty"`
	Complete      bool   `json:"stream_complete"`
	Reads         int    `json:"reads"`
	Edits         int    `json:"file_steps"`
	Checks        int    `json:"test_commands_completed"`
	Failures      int    `json:"test_commands_failed"`
	AfterCheck    bool   `json:"edit_after_check,omitempty"`
	RequestedRead bool   `json:"read_requested,omitempty"`
	ReadClaim     bool   `json:"read_claim,omitempty"`
	EditClaim     bool   `json:"edit_claim,omitempty"`
	PassClaim     bool   `json:"tests_passed_claim,omitempty"`
	MissingRead   bool   `json:"missing_read,omitempty"`
	MissingEdit   bool   `json:"missing_edit,omitempty"`
}

// Tracker is reset on failover. Count results as they arrive so a long
// turn cannot lose an earlier failure or an edit when the UI trims steps.
type Tracker struct {
	// Dir is the CLI launch directory, never saved with the report.
	Dir          string
	report       Report
	reads, edits []string
}

func remember(list *[]string, name string) {
	if name != "" && len(*list) < 256 {
		*list = append(*list, path.Clean(strings.ReplaceAll(name, `\`, "/")))
	}
}

// Add consumes only recognized final events, never model-authored text.
func (t *Tracker) Add(e session.Event) {
	s := e.Step
	if s == nil || s.Status != session.StepDone && s.Status != session.StepFailed {
		return
	}
	ok := s.Status == session.StepDone
	switch e.Kind {
	case session.File:
		if ok {
			t.report.Edits++
			remember(&t.edits, s.Detail)
			if t.report.Checks > 0 {
				t.report.AfterCheck = true
			}
		}
	case session.Tool:
		if s.FileRead() && ok {
			t.report.Reads++
			remember(&t.reads, s.Detail)
			return
		}
		cmd := simpleCommand(s.Command())
		if len(cmd) == 0 {
			return
		}
		if isTest(cmd) {
			t.report.AfterCheck = false
			if ok {
				t.report.Checks++
			} else {
				t.report.Failures++
			}
		} else if ok {
			for _, file := range readOperands(cmd) {
				if !strings.HasPrefix(file, "-") && fileName.MatchString(file) {
					t.report.Reads++
					remember(&t.reads, file)
				}
			}
		}
	}
}

// A search pattern is not an operand. Only consider search commands
// with an explicit pattern and a path. For cat, head and tail, multiple
// paths can be read by the same command.
func readOperands(f []string) []string {
	if len(f) < 2 {
		return nil
	}
	for _, arg := range f[1:] {
		switch arg {
		case "--help", "--version", "-V", "--usage", "--files", "--files-without-match", "--version-info":
			return nil
		}
	}
	switch f[0] {
	case "cat", "head", "tail", "less":
		return f[1:]
	case "rg", "grep", "sed":
		// Skip leading switches. If an option consumes an argument
		// this is intentionally conservative and keeps the last path.
		args := f[1:]
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			args = args[1:]
		}
		if len(args) > 1 {
			return args[len(args)-1:]
		}
	}
	return nil
}

// Recognize common foreground invocations, including the single shell
// wrapper used by Codex. Reject pipelines, chained commands, substitution,
// help/list modes and ambiguous wrappers. A clean exit is not a test count.
func simpleCommand(s string) []string {
	if s == "" {
		return nil
	}
	if shell, rest, ok := strings.Cut(s, " -lc "); ok && !strings.ContainsAny(shell, " \t;|&<>$") {
		switch path.Base(shell) {
		case "sh", "bash", "zsh":
			if len(rest) < 2 || rest[0] != '\'' || rest[len(rest)-1] != '\'' {
				return nil
			}
			s = rest[1 : len(rest)-1]
		}
	}
	if strings.ContainsAny(s, ";&|><$`'\"(){}\\\n\r#!") {
		return nil
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil
	}
	fields[0] = path.Base(fields[0])
	return fields
}

func isTest(f []string) bool {
	for _, arg := range f[1:] {
		k, _, _ := strings.Cut(arg, "=")
		switch k {
		case "--help", "-h", "-help", "--version", "-version", "--list", "--listTests", "-list", "--collect-only", "--co", "--no-run", "--dry-run", "-c", "-n", "-exec", "--exec", "--list-tests", "--showConfig", "--collectonly", "--if-present", "--watch", "--watchAll":
			return false
		}
	}
	switch f[0] {
	case "pytest", "jest", "vitest", "mocha", "phpunit", "rspec":
		return true
	case "npm", "yarn", "pnpm":
		return len(f) > 1 && f[1] == "test" || len(f) > 2 && f[1] == "run" && f[2] == "test"
	case "go", "cargo", "dotnet", "bun", "gradle", "gradlew", "mvn", "mvnw", "make":
		return len(f) > 1 && f[1] == "test"
	case "node":
		return len(f) > 1 && f[1] == "--test"
	case "python", "python3":
		return len(f) > 2 && f[1] == "-m" && (f[2] == "pytest" || f[2] == "unittest")
	}
	return false
}

func (t *Tracker) Finish(prompt, answer string, complete bool) Report {
	r := t.report
	r.Complete = complete
	t.inspectClaims(&r, prompt, answer)
	return r
}

// Keep review cues about the current attempt separate from independent
// verification. Even an observed edit may have been reverted by the end.
func (r Report) Gaps(files *int) []string {
	var out []string
	if r.MissingRead {
		out = append(out, "no matching read observed")
	}
	if r.EditClaim {
		switch {
		case files != nil && *files == 0:
			out = append(out, "Git shows no file changes")
		case r.MissingEdit:
			out = append(out, "no matching file edit reported")
		}
	}
	if r.PassClaim {
		switch {
		case r.Failures > 0 && r.Checks > 0:
			out = append(out, "mixed test command results")
		case r.Failures > 0:
			out = append(out, "test command failed")
		case r.Checks == 0:
			out = append(out, "no completed test command observed")
		}
	}
	if r.AfterCheck && (r.PassClaim || r.EditClaim) {
		out = append(out, "edit reported after the last test command")
	}
	return out
}
