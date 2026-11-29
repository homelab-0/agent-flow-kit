package session

import "strings"

// Log is what a turn has done so far, kept from its events: the answer's
// text, the steps in the order they started, and the CLI's session id.
// A watcher feeds it every event and reads it whenever it draws.
type Log struct {
	// Session is the id the CLI named, "" when it named none.
	Session string
	// Steps are the tool calls and file changes, each with its latest
	// status. A tool call that writes a file is one step, with Op set.
	Steps []Step
	// More counts the steps past the most a log keeps.
	More int
	// Failed is what the CLI said when it reported the turn failed.
	Failed string
	text   strings.Builder
	at     map[string]int
}

// maxLogSteps is the most steps a log keeps; a turn with more keeps the
// first of them and counts the rest.
const maxLogSteps = 500

// Add takes one event.
func (l *Log) Add(ev Event) {
	switch ev.Kind {
	case Started:
		if ValidID(ev.Session) {
			l.Session = ev.Session
		}
	case Text:
		l.text.WriteString(ev.Text)
	case Failed:
		l.Failed = ev.Text
	case Tool, File:
		if ev.Step == nil {
			return
		}
		s := *ev.Step
		key := "t\x00" + s.ID
		if ev.Kind == File {
			// The call that made the change is already listed as it.
			if i, ok := l.at[key]; ok && s.ID != "" && l.Steps[i].Op != "" {
				return
			}
			key = "f\x00" + s.ID + "\x00" + s.Detail
		}
		if i, ok := l.at[key]; ok && s.ID != "" {
			// The end of a call that is already listed.
			if s.Detail == "" {
				s.Detail = l.Steps[i].Detail
			}
			l.Steps[i] = s
			return
		}
		if len(l.Steps) >= maxLogSteps {
			l.More++
			return
		}
		if l.at == nil {
			l.at = map[string]int{}
		}
		if s.ID != "" {
			l.at[key] = len(l.Steps)
		}
		l.Steps = append(l.Steps, s)
	}
}

// Text is the answer as far as it has been written.
func (l *Log) Text() string { return l.text.String() }

// Reset empties the log: another attempt is starting.
func (l *Log) Reset() { *l = Log{} }

// Line is a step in a few words: "edit cmd/afk/report.go", "shell go test
// ./...". A step still running ends in "…", a failed one says so.
func (s Step) Line() string {
	what := s.Name
	if s.Op != "" {
		what = s.Op
	}
	if s.Detail != "" {
		what += " " + s.Detail
	}
	switch s.Status {
	case StepStarted:
		what += " …"
	case StepFailed:
		what += " (failed)"
	}
	return what
}
