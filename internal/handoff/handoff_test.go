package handoff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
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
	if d := Dir("/h", func(string) string { return "" }); d != "/h/.local/state/afk/handoff" {
		t.Error(d)
	}
}

// A long conversation still makes a note that can be sent: the oldest
// answers are left out first.
func TestALongNoteIsKeptUnderTheLimit(t *testing.T) {
	var turns []Turn
	for i := 0; i < 14; i++ {
		turns = append(turns, Turn{Prompt: "and now the next step", Answer: strings.Repeat("answer line\n", 600)})
	}
	turns[13].Answer = "the last answer"
	n := Note{From: "claude", To: "codex", Turns: turns, FilesKnown: true, Files: []string{"a.go"},
		Diff: strings.Repeat("+x\n", MaxDiff/3), Summary: strings.Repeat("s", 20<<10)}
	s := n.Text()
	if len(s) > MaxNote || !strings.Contains(s, leftOut) || !strings.Contains(s, "the last answer") {
		t.Errorf("%d bytes, left out: %v", len(s), strings.Contains(s, leftOut))
	}
	if !strings.HasPrefix(turns[0].Answer, "answer line") {
		t.Error("the caller's turns were changed")
	}
}

func TestClipKeepsCharactersWhole(t *testing.T) {
	if got := clip(strings.Repeat("é", maxAnswer), maxAnswer+1); !utf8.ValidString(got) {
		t.Errorf("invalid UTF-8 at the end: % x", got[len(got)-20:])
	}
}

// Long paths don't take the file list past the note's limit.
func TestLongPathsStayUnderTheLimit(t *testing.T) {
	var files []string
	for i := 0; i < 300; i++ {
		files = append(files, strings.Repeat("d", 240)+"/"+strings.Repeat("e", 240)+"/f.go")
	}
	s := Note{From: "claude", Files: files, FilesKnown: true}.Text()
	if len(s) > MaxNote || !strings.Contains(s, "more (git status lists them)") {
		t.Errorf("%d bytes", len(s))
	}
}

func TestKeepGoalAndLastExchange(t *testing.T) {
	n := Note{Goal: "original", Earlier: strings.Repeat("earlier", 10000), Diff: strings.Repeat("+x\n", MaxDiff/3), Summary: strings.Repeat("s", maxSummary), Turns: make([]Turn, 3000)}
	for i := range n.Turns {
		n.Turns[i] = Turn{Prompt: strings.Repeat("x", maxPrompt), Answer: strings.Repeat("y", maxAnswer)}
	}
	n.Turns[2999] = Turn{Prompt: "newest prompt", Answer: "newest answer"}
	s := n.Text()
	if len(s) > MaxNote || !strings.Contains(s, "original") || !strings.Contains(s, "newest prompt") || !strings.Contains(s, "newest answer") || !strings.Contains(s, "Turn 3000") {
		t.Fatalf("lost continuity in %d bytes", len(s))
	}
}

func TestEndpointNoteBounds(t *testing.T) {
	n := Note{From: "ollama", Goal: "initial request", Earlier: strings.Repeat("猫", 50000), Diff: "private diff", Summary: "private summary"}
	for range 100 {
		n.Turns = append(n.Turns, Turn{Prompt: strings.Repeat("word ", 200), Answer: strings.Repeat("x", 2000)})
	}
	n.Turns = append(n.Turns, Turn{Prompt: "last question", Answer: "latest decision"})
	got := n.EndpointText()
	if len(got) > 20<<10 || !utf8.ValidString(got) || !strings.Contains(got, "initial request") || !strings.Contains(got, "latest decision") || strings.Contains(got, "private") {
		t.Fatal("endpoint note lost the goal or latest decision, leaked the diff/summary or exceeded its byte budget")
	}
}
