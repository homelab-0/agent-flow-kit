package handoff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoteText(t *testing.T) {
	n := Note{From: "claude / opus", To: "codex", Turns: []Turn{{Prompt: "add a flag", Answer: "done\n```go\nx\n```"}},
		Files: []string{"a.go"}, FilesKnown: true, Diff: "+x ``` y\n", DiffCut: true, Summary: "the goal"}
	s := n.Text()
	for _, want := range []string{"# Handoff from claude / opus", "## Summary from claude", "the goal", "### Turn 1", "add a flag", "- a.go", "(cut short; run git diff for the rest)", "````diff\n+x ``` y\n````"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
	if s := (Note{From: "grok"}).Text(); !strings.Contains(s, "Not known") || !strings.Contains(s, "(no turn was answered)") {
		t.Errorf("empty:\n%s", s)
	}
	long := strings.Repeat("line\n", 3000)
	if s := (Note{Turns: []Turn{{Prompt: "p", Answer: long}}}).Text(); len(s) > maxAnswer+2000 || !strings.Contains(s, "(cut short)") {
		t.Errorf("long answer not cut: %d", len(s))
	}
	if p := Prompt("note\n\n", "go on"); p != "note\n\n## The task now\n\ngo on" {
		t.Errorf("%q", p)
	}
}

func TestWriteAndRead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "handoff")
	path, err := Write(dir, "n1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Read(path); err != nil || got != "hello" {
		t.Errorf("%q %v", got, err)
	}
	if _, err := Write(dir, "../x", "y"); err == nil {
		t.Error("an id with a slash was written")
	}
	_ = os.WriteFile(path, []byte(" \n"), 0o600)
	if _, err := Read(path); err == nil {
		t.Error("an empty note was read")
	}
	if d := Dir("/h", func(string) string { return "" }); d != "/h/.config/afk/state/handoff" {
		t.Error(d)
	}
}
