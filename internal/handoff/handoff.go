// Package handoff writes the note a conversation carries to another CLI
// when it moves (/switch). The note is built only from what passed
// through AFK: the prompts, the answers it showed, and the files changed
// since the conversation began, with their diff. No model writes it, so
// it can be made when the plan the conversation was on is already out.
package handoff

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Turn is one prompt of the conversation and the answer AFK showed.
type Turn struct {
	Prompt string `json:"prompt"`
	Answer string `json:"answer"`
}

// Note is what a handoff note is made from.
type Note struct {
	// From is the route the conversation was on, in a few words; To the
	// CLI it goes to.
	From, To string
	// Dir is the folder the conversation ran in.
	Dir   string
	Turns []Turn
	// Files are the files changed since the conversation began; FilesKnown
	// is false outside a repository or when git couldn't say.
	Files      []string
	FilesKnown bool
	// Diff is git's diff of those files against the commit the
	// conversation began on; DiffCut says it was cut short.
	Diff    string
	DiffCut bool
	// Summary is the outgoing CLI's own summary (/switch --summary).
	Summary string
}

// Limits on what goes in a note, so it fits in the next CLI's prompt.
const (
	MaxDiff   = 48 << 10
	maxAnswer = 6 << 10
	maxPrompt = 4 << 10
)

// Text is the note as the next CLI reads it.
func (n Note) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Handoff from %s\n\n", n.From)
	fmt.Fprintf(&b, "You are taking over a conversation that began with %s. AFK wrote this note from the conversation's prompts, the answers shown, and the changes made in this folder. Read it, then carry on with the task at the end.\n\n", n.From)
	if n.Dir != "" {
		fmt.Fprintf(&b, "Folder: %s\n\n", n.Dir)
	}
	if s := strings.TrimSpace(n.Summary); s != "" {
		fmt.Fprintf(&b, "## Summary from %s\n\n%s\n\n", firstWord(n.From), s)
	}
	b.WriteString("## Conversation so far\n\n")
	if len(n.Turns) == 0 {
		b.WriteString("(no turn was answered)\n\n")
	}
	for i, t := range n.Turns {
		fmt.Fprintf(&b, "### Turn %d\n\n**Prompt:**\n\n%s\n\n**Answer:**\n\n%s\n\n", i+1, clip(t.Prompt, maxPrompt), clip(t.Answer, maxAnswer))
	}
	b.WriteString("## Files changed since the conversation began\n\n")
	switch {
	case !n.FilesKnown:
		b.WriteString("Not known: this folder is not a git repository, or git couldn't say.\n\n")
	case len(n.Files) == 0:
		b.WriteString("None.\n\n")
	default:
		for _, f := range n.Files {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if d := strings.TrimRight(n.Diff, "\n"); d != "" {
		b.WriteString("## Diff\n\n")
		if n.DiffCut {
			b.WriteString("(cut short; run git diff for the rest)\n\n")
		}
		fence := "```"
		for strings.Contains(d, fence) {
			fence += "`"
		}
		fmt.Fprintf(&b, "%sdiff\n%s\n%s\n\n", fence, d, fence)
	}
	return b.String()
}

// Prompt is what the next CLI is sent: the note, then the task.
func Prompt(note, task string) string {
	return strings.TrimRight(note, "\n") + "\n\n## The task now\n\n" + task
}

func firstWord(s string) string {
	if i := strings.IndexAny(s, " ·/"); i > 0 {
		return s[:i]
	}
	return s
}

// clip cuts s at max bytes on a line, and says so.
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	if i := strings.LastIndexByte(cut, '\n'); i > max/2 {
		cut = cut[:i]
	}
	return cut + "\n\n(cut short)"
}

// Dir is where notes are kept: afk/state/handoff under the config folder
// (XDG_CONFIG_HOME, else ~/.config), beside the run records.
func Dir(home string, getenv func(string) string) string {
	base := ""
	if getenv != nil {
		base = getenv("XDG_CONFIG_HOME")
	}
	if base == "" {
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "afk", "state", "handoff")
}

// Write saves the note as <dir>/<id>.md, readable only by you (it holds
// your prompts and code), and returns its path.
func Write(dir, id, text string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return "", errors.New("handoff: bad note id")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".md")
	tmp, err := os.CreateTemp(dir, "."+id+"-*.md")
	if err != nil {
		return "", err
	}
	_, werr := tmp.WriteString(text)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return "", werr
	}
	return path, nil
}

// Read is the note at path as it is now, so an edit made after it was
// shown is what gets sent. An empty note is an error: there is nothing
// to hand over.
func Read(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(b)) == "" {
		return "", errors.New("the handoff note " + path + " is empty")
	}
	return string(b), nil
}
