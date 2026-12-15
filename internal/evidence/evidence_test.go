package evidence

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func feed(t *Tracker, format string, lines ...string) {
	d := session.NewDecoder(format)
	for _, ln := range lines {
		for _, e := range d.Line([]byte(ln)) {
			t.Add(e)
		}
	}
}

func shell(command string, exit int) string {
	b, _ := json.Marshal(command)
	return fmt.Sprintf(`{"type":"item.completed","item":{"type":"command_execution","id":"c","command":%s,"exit_code":%d}}`, b, exit)
}

const change = `{"type":"item.completed","item":{"type":"file_change","changes":[{"kind":"update","path":"parser.go"}]}}`

func TestReadRequestAndWrongFile(t *testing.T) {
	const request = "Read internal/tui/actions.go. What is the shortcut?"
	const answer = "The shortcut is /lowcost."
	for _, tc := range []struct {
		command string
		exit    int
		missing bool
	}{
		{"cat internal/tui/actions.go", 0, false},
		{"/bin/zsh -lc 'cat /repo/internal/tui/actions.go'", 0, false},
		{"cat internal/tui/actions.go", 1, true},
		{"cat other/actions.go", 0, true},
		{"echo cat internal/tui/actions.go", 0, true},
		{"cat README.md", 0, true},
		{"echo ok", 0, true},
	} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "codex-items", shell(tc.command, tc.exit))
		r := tr.Finish(request, answer, true)
		if !r.RequestedRead || r.MissingRead != tc.missing {
			t.Errorf("%s %+v", tc.command, r)
		}
	}
	tr := Tracker{Dir: "/repo"}
	if r := tr.Finish(request, answer, true); !r.MissingRead || r.ReadClaim {
		t.Fatal(r)
	}
	if r := tr.Finish(request, "I couldn't access that file.", true); r.MissingRead {
		t.Fatal(r)
	}
}

func TestClaudeToolResult(t *testing.T) {
	const start = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"x","name":"Read","input":{"file_path":"/repo/parser.go"}}]}}`
	const result = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","is_error":false}]}}`
	for _, end := range []string{result, "", strings.ReplaceAll(result, "false", "true")} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "claude-events", start, end)
		r := tr.Finish("", "I've inspected parser.go.", true)
		if !r.ReadClaim || r.MissingRead != (end != result) {
			t.Errorf("%s %+v", end, r)
		}
	}
	for _, background := range []bool{false, true} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "claude-events", fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"x","name":"Bash","input":{"command":"pytest","run_in_background":%t}}]}}`, background), result)
		if (tr.report.Checks > 0) == background {
			t.Fatal(tr)
		}
	}
}

func TestChecksInOrder(t *testing.T) {
	for _, tc := range []struct {
		events []string
		gap    string
	}{
		{nil, "no completed"},
		{[]string{shell("go test ./...", 1)}, "failed"},
		{[]string{shell("go test ./...", 1), shell("npm test", 0)}, "mixed"},
		{[]string{shell("go test ./...", 0), change}, "after the last"},
		{[]string{change, shell("go test ./...", 0)}, ""},
		{[]string{shell("pytest", 0), change, shell("/bin/bash -lc 'cargo test'", 0)}, ""},
	} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "codex-items", tc.events...)
		r := tr.Finish("", "I ran the suite and all tests passed.", true)
		gaps := r.Gaps(nil)
		if !r.PassClaim || (tc.gap == "") != (len(gaps) == 0) || !strings.Contains(strings.Join(gaps, " "), tc.gap) {
			t.Errorf("%+v %v", r, gaps)
		}
	}
}

func TestNoFalseTestEvidence(t *testing.T) {
	for _, cmd := range []string{"echo go test", "go test ./... || true", "pytest | head", "go test -list .", "cargo test --no-run", "pytest --collect-only", "npm test --if-present", "pytest\ntrue", "pytest " + strings.Repeat("a", 230) + " || true", "go test -c", "/bin/bash -lc 'pytest; echo ok'", "node --version"} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "codex-items", shell(cmd, 0))
		if tr.report.Checks != 0 {
			t.Error(cmd)
		}
	}
}

func TestClaimLanguage(t *testing.T) {
	tr := Tracker{Dir: "/repo"}
	for _, a := range []string{"I fixed it.", "I edited parser.go but didn’t test it.", "I updated parser.go.", "I've fixed the bug.", "Edited `parser.go`."} {
		r := tr.Finish("", a, true)
		if !r.EditClaim || !r.MissingEdit {
			t.Error(a)
		}
	}
	for _, a := range []string{"All 12 tests passed.", "Tests passed, but I didn’t edit anything.", "Tests are green.", "I ran go test ./... and all tests passed.", "Tests passed. I fixed parser.go.", "go test ./... passed."} {
		if !tr.Finish("", a, true).PassClaim {
			t.Error(a)
		}
	}
	for _, a := range []string{"Hi, how can I help?", "I will edit parser.go.", "I didn't read parser.go.", "I cannot say that tests passed.", "If all tests pass, merge.", "All tests should pass.", "Tests passed earlier.", "12 passed, 2 failed.", "```text\nTests passed.\n```", "> Tests passed.", "Tests passed?", "You said tests passed.", "Read parser.go to find out.", "Updated pricing is now available.", "I wrote a short poem."} {
		if r := tr.Finish("", a, true); len(r.Gaps(nil)) != 0 {
			t.Errorf("%q %+v", a, r)
		}
	}
}

func TestGitAndStepCoverage(t *testing.T) {
	tr := Tracker{Dir: "/repo"}
	feed(&tr, "codex-items", change)
	none, some := 0, 1
	r := tr.Finish("", "I edited parser.go.", true)
	if len(r.Gaps(&none)) == 0 || len(r.Gaps(&some)) != 0 || r.Edits != 1 {
		t.Fatal(r)
	}
	if !tr.Finish("", "I edited other.go.", true).MissingEdit {
		t.Fatal("unrelated edit")
	}
	if !strings.Contains((Report{}).Summary(nil), "unavailable") {
		t.Fatal("silent unknown")
	}
}

func TestOnlyIntactForegroundResultsCount(t *testing.T) {
	for _, cmd := range []string{"go test ./...", "go test ./...\nfalse", "go test ./... " + strings.Repeat("z", 205) + " && echo ok"} {
		tr := Tracker{Dir: "/repo"}
		b, _ := json.Marshal(cmd)
		feed(&tr, "codex-items", fmt.Sprintf(`{"type":"item.started","item":{"type":"command_execution","id":"x","command":%s}}`, b),
			`{"type":"item.completed","item":{"type":"command_execution","id":"x","exit_code":0}}`)
		if (tr.report.Checks == 1) != (cmd == "go test ./...") {
			t.Errorf("%s %+v", cmd, tr.report)
		}
	}
	tr := Tracker{Dir: "/repo"}
	feed(&tr, "codex-items",
		`{"type":"item.started","item":{"type":"command_execution","id":"x","command":"pytest"}}`,
		`{"type":"item.completed","item":{"type":"command_execution","id":"y","command":"pytest"}}`,
		`{"type":"item.completed","item":{"type":"mcp_tool_call","tool":"Read"}}`)
	if tr.report.Checks != 0 || tr.report.Reads != 0 {
		t.Fatal(tr.report)
	}
}

func TestReadOperandsAndRefusals(t *testing.T) {
	tr := Tracker{Dir: "/repo"}
	feed(&tr, "codex-items", shell("cat a.go b.go", 0), shell("cat --help parser.go", 0), shell("head --version parser.go", 0), shell("rg -n parser.go", 0))
	for _, name := range []string{"a.go", "b.go"} {
		if r := tr.Finish("Read "+name, "Found it.", true); r.MissingRead || r.Reads != 2 {
			t.Fatal(r)
		}
	}
	for _, answer := range []string{"I couldn't run tests.", "I couldn't open unrelated.go.", "The bug is an off-by-one error. I couldn't run tests."} {
		if r := tr.Finish("Read parser.go. Explain the bug and run tests.", answer, true); !r.MissingRead {
			t.Fatalf("%s %+v", answer, r)
		}
	}
	if r := tr.Finish("Read parser.go.", "I couldn't access that file.", true); r.MissingRead {
		t.Fatal(r)
	}
}
func TestEditClaimShowsStaleTestCommand(t *testing.T) {
	tr := Tracker{Dir: "/repo"}
	feed(&tr, "codex-items", shell("go test ./...", 0), change)
	r := tr.Finish("", "I've fixed the bug.", true)
	if !strings.Contains(r.Summary(nil), "after the last test command") || r.PassClaim {
		t.Fatal(r)
	}
	if r := tr.Finish("", "Here are some ideas.", true); len(r.Gaps(nil)) != 0 {
		t.Fatal(r)
	}
}

func TestPathsRelativeToLaunchDirectory(t *testing.T) {
	for _, file := range []string{"parser.go", "./parser.go", "/repo/parser.go", "vendor/parser.go", "/repo/vendor/parser.go", "/other/parser.go"} {
		tr := Tracker{Dir: "/repo"}
		feed(&tr, "codex-items", shell("cat "+file, 0), strings.Replace(change, "parser.go", file, 1))
		r := tr.Finish("Read parser.go", "I edited parser.go.", true)
		missing := strings.Contains(file, "vendor") || strings.Contains(file, "other")
		if r.MissingRead != missing || r.MissingEdit != missing {
			t.Errorf("%s: %+v", file, r)
		}
	}
}
func TestFailureAfterEditHasCurrentOrdering(t *testing.T) {
	var tr Tracker
	feed(&tr, "codex-items", shell("pytest", 0), change, shell("pytest", 1))
	r := tr.Finish("", "Tests passed.", true)
	if r.AfterCheck || !strings.Contains(r.Summary(nil), "mixed") {
		t.Fatal(r)
	}
}
