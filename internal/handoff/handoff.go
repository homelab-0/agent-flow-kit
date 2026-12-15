// Package handoff writes the note a conversation carries to another CLI
// when it moves (/switch). The note is built only from what passed
// through AFK: the prompts, the answers it showed, and the files changed
// since the conversation began, with their diff. No model writes it, so
// it can be made when the plan the conversation was on is already out.
package handoff

import (
	"errors"
	"fmt"
	"github.com/homelab-0/agent-flow-kit/internal/statedir"
	"os"
	"path/filepath"
	"strings"

	"github.com/homelab-0/agent-flow-kit/internal/gitstat"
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
	Goal  string // initial request, preserved across automatic rollovers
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
	// Earlier is the handoff note the conversation itself began with, as
	// it was sent, when an earlier /switch started it.
	Earlier string
}

// Limits on what goes in a note. A CLI is sent its prompt as one
// command-line argument, and Linux allows one of at most 128 KiB, so the
// whole note is kept under MaxNote, with room left for the task.
const (
	MaxNote      = 96 << 10
	MaxDiff      = 48 << 10
	maxAnswer    = 6 << 10
	maxPrompt    = 4 << 10
	maxSummary   = 8 << 10
	maxEarlier   = 32 << 10
	maxFiles     = 300
	maxFileBytes = 16 << 10
	// MaxSend is the most a note and its task may be when sent, after any edit
	// of yours: under Linux's 128 KiB for one argument.
	MaxSend = 120 << 10
)

// leftOut stands in for an answer or prompt left out to fit.
const leftOut = "(left out to keep the note short enough to send; AFK's run records have the run)"

// Text reserves space for the goal and newest exchange. Bound the work
// even for thousands of short turns. Drop older answers, older prompts,
// then diff lines before truncating the current exchange.
func (n Note) Text() string {
	return n.bounded(MaxNote)
}

// EndpointText carries recent exchanges without making another model
// request or copying a repository diff to a local engine or gateway.
// Limit bytes, not estimated tokens. Engines can have very small windows.
func (n Note) EndpointText() string {
	n.Diff, n.Summary = "", ""
	n.Earlier = clip(n.Earlier, 4<<10)
	return n.bounded(20 << 10)
}

func (n Note) bounded(limit int) string {
	skipped := max(0, len(n.Turns)-64)
	n.Turns = append([]Turn(nil), n.Turns[skipped:]...)
	t := n.text(skipped)
	for i := 0; len(t) > limit && i < len(n.Turns)-1; i++ {
		if len(n.Turns[i].Answer) > len(leftOut) {
			n.Turns[i].Answer = leftOut
			t = n.text(skipped)
		}
	}
	for len(t) > limit && len(n.Turns) > 1 {
		skipped++
		n.Turns = n.Turns[1:]
		t = n.text(skipped)
	}
	if over := len(t) - limit; over > 0 && n.Diff != "" {
		n.Diff, n.DiffCut = cutLine(n.Diff, len(n.Diff)-over-64), true
		t = n.text(skipped)
	}
	return cutLine(t, limit)
}

func (n Note) text(skipped int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Handoff from %s\n\n", n.From)
	fmt.Fprintf(&b, "You are taking over a conversation that began with %s. AFK wrote this note from the conversation's prompts, the answers shown, and the changes made in this folder. Read it, then carry on with the task at the end.\n\n", n.From)
	if n.Dir != "" {
		fmt.Fprintf(&b, "Folder: %s\n\n", n.Dir)
	}
	if s := strings.TrimSpace(n.Summary); s != "" {
		fmt.Fprintf(&b, "## Summary from %s\n\n%s\n\n", firstWord(n.From), clip(s, maxSummary))
	}
	if goal := strings.TrimSpace(n.Goal); goal != "" {
		fmt.Fprintf(&b, "## Original request (later instructions take precedence)\n\n%s\n\n", clip(goal, maxPrompt))
	}
	b.WriteString("## Conversation so far\n\n")
	if len(n.Turns) == 0 {
		b.WriteString("(no turn was answered)\n\n")
	}
	if skipped > 0 {
		fmt.Fprintf(&b, "Turns 1 to %d %s\n\n", skipped, leftOut)
	}
	for i, t := range n.Turns {
		fmt.Fprintf(&b, "### Turn %d\n\n**Prompt:**\n\n%s\n\n**Answer:**\n\n%s\n\n", skipped+i+1, clip(t.Prompt, maxPrompt), clip(t.Answer, maxAnswer))
	}
	if e := strings.TrimSpace(n.Earlier); e != "" {
		b.WriteString("## The handoff this conversation began with\n\n")
		b.WriteString("This note predates the turns above.\n\n")
		b.WriteString(fenced("markdown", clip(e, maxEarlier)))
	}
	b.WriteString("## Files changed since the conversation began\n\n")
	switch {
	case !n.FilesKnown:
		b.WriteString("Not known: this folder is not a git repository, or git couldn't say.\n\n")
	case len(n.Files) == 0:
		b.WriteString("None.\n\n")
	default:
		listed := 0
		for i, f := range n.Files {
			if i == maxFiles || listed+len(f)+3 > maxFileBytes {
				fmt.Fprintf(&b, "- and %d more (git status lists them)\n", len(n.Files)-i)
				break
			}
			listed += len(f) + 3
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if d := strings.TrimRight(n.Diff, "\n"); d != "" {
		b.WriteString("## Diff\n\n")
		if n.DiffCut {
			b.WriteString("(cut short; run git diff for the rest)\n\n")
		}
		b.WriteString(fenced("diff", d))
	}
	return b.String()
}

// fenced is text in a code fence longer than any run of backticks in it.
func fenced(lang, text string) string {
	width, run := 3, 0
	for _, r := range text {
		if r == '`' {
			run++
			width = max(width, run+1)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", width)
	return fence + lang + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n\n"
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

// clip cuts s at max bytes, on a line when one ends in its second half,
// and says so.
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return cutLine(s, max) + "\n\n(cut short)"
}

// cutLine is s cut to at most max bytes: at the end of a line in its
// second half when there is one, and never inside a UTF-8 character.
func cutLine(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	if i := strings.LastIndexByte(cut, '\n'); i > max/2 {
		return cut[:i]
	}
	return gitstat.TrimPartialRune(cut)
}

// Dir is where notes are kept: afk/state/handoff under the config folder
// (XDG_CONFIG_HOME, else ~/.config), beside the run records.
func Dir(home string, getenv func(string) string) string {
	return filepath.Join(statedir.Dir(home, getenv), "handoff")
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
