package evidence

import (
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/session"
)

func TestTaskArea(t *testing.T) {
	for prompt, want := range map[string]string{
		"fix the Go backend": "go", "go test ./...": "go", "Review src/Parser.GO:54": "go",
		"go ahead and ship it": "", "go to the homepage": "", "fix arbitrary code": "", "fix ../pkg/something.ts": "",
		"implement FastAPI handler": "python", "make cargo test pass": "rust", "style the React frontend": "frontend",
		"fix src/App.tsx.": "frontend", "check back-end": "backend", "deploy using Kubernetes": "infrastructure",
		"fix the PostgreSQL schema": "database", "update README.md": "docs", "change backend and frontend": "",
		"edit readme.md and code.py": "", "review src/foo.go and CSS": "", "fix main.go " + strings.Repeat("a", 1<<15): "",
	} {
		if got := TaskArea(prompt); got != want || got != "" && !ValidArea(got) {
			t.Errorf("%.45q: got %q want %q", prompt, got, want)
		}
	}
	if ValidArea("private/path.go") || ValidArea("go\n") || ValidArea("") {
		t.Fatal("untrusted label")
	}
}

func TestAreaObservedEdits(t *testing.T) {
	var tr Tracker
	edit := func(file string, ok bool) {
		s := &session.Step{Detail: file, Status: session.StepDone}
		if !ok {
			s.Status = session.StepFailed
		}
		tr.Add(session.Event{Kind: session.File, Step: s})
	}
	edit("secret.py", false)
	tr.Add(session.Event{Kind: session.Text, Text: "I changed the Python file"})
	edit("private/path.go", true)
	if tr.TaskArea("") != "go" || tr.TaskArea("fix the backend") != "backend" || tr.TaskArea("fix CSS") != "" {
		t.Fatal("incorrect attribution")
	}
	edit("page.tsx", true)
	if tr.TaskArea("fix main.go") != "" {
		t.Fatal("mixed edits")
	}
	tr = Tracker{}
	for range 257 {
		edit("file.rs", true)
	}
	if tr.TaskArea("fix rust") != "" {
		t.Fatal("truncated evidence")
	}
}

func TestAreaTruncatedFileDetails(t *testing.T) {
	const start = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"x","name":"Edit","input":{"file_path":"parser.go"}}]}}`
	const done = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"x","is_error":false}]}}`
	for _, format := range []string{"codex-items", "claude-events"} {
		for _, name := range []string{"helper.py", strings.Repeat("nested/", 30) + "helper.py"} {
			var tr Tracker
			if format == "codex-items" {
				feed(&tr, format, change, strings.Replace(change, "parser.go", name, 1))
			} else {
				feed(&tr, format, start, done, strings.Replace(start, "parser.go", name, 1), done)
			}
			if tr.report.Edits != 2 || tr.TaskArea("fix parser.go") != "" {
				t.Errorf("%s mixed edits: %v", format, tr.edits)
			}
		}
	}
}
