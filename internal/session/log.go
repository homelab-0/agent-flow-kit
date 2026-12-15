package session

import "strings"

// Log is what a turn has done so far, kept from its events: the answer's
// text, the steps in the order they started, and the CLI's session id.
// A watcher feeds it every event and reads it whenever it draws.
type Log struct {
	// Session is the id the CLI named, "" when it named none.
	Session string
	// Done means the CLI's structured stream reported turn completion.
	// A plain answer or process exit does not establish this.
	Done bool
	// Steps are the tool calls and file changes, each with its latest
	// status. A tool call that writes a file is one step, with Op set.
	// A long turn keeps its first logHead steps and its latest ones.
	Steps []Step
	// More counts the steps left out of Steps: the ones between its first
	// logHead and the rest.
	More int
	// Failed is what the CLI said when it reported the turn failed, and
	// Errored is whether it reported that at all: some failures come with
	// no words.
	Failed  string
	Errored bool
	// Context is how full the window was at the CLI's last report (nil
	// when it reported nothing), and Compactions how many times the CLI
	// said it compacted the session during the turn.
	Context     *Context
	Compactions int
	text        strings.Builder
	// keys are the steps' keys, one for each of Steps. at is where a step
	// that has an id is: its number among all the turn's steps, counted
	// from 0, whether it is still kept or not.
	keys []string
	at   map[string]int
	// gone is the key of the call left out of Steps that ended last: the
	// file change it reports next is part of it.
	gone string
}

// A log keeps at most maxLogSteps steps: the first logHead of the turn,
// which a transcript lists, and the latest, which a watcher shows. The
// ones between are counted.
const (
	maxLogSteps = 500
	logHead     = 100
)

// place is where the step numbered n is in Steps, and false when it was
// left out.
func (l *Log) place(n int) (int, bool) {
	if n < logHead {
		return n, true
	}
	return n - l.More, n-l.More >= logHead
}

// Add takes one event.
func (l *Log) Add(ev Event) {
	switch ev.Kind {
	case Done:
		l.Done = true
	case Started:
		if ValidID(ev.Session) {
			l.Session = ev.Session
		}
	case Text:
		l.text.WriteString(ev.Text)
	case Failed:
		l.Failed, l.Errored = ev.Text, true
	case Ctx:
		if ev.Context != nil {
			c := *ev.Context
			l.Context = &c
		}
	case Compacted:
		l.Compactions++
		l.Context = nil
	case Tool, File:
		if ev.Step == nil {
			return
		}
		s := *ev.Step
		key := "t\x00" + s.ID
		if ev.Kind == File {
			// The call that made the change is already listed as it.
			if n, ok := l.at[key]; ok && s.ID != "" {
				if i, kept := l.place(n); !kept || l.Steps[i].Op != "" {
					return
				}
			}
			if s.ID != "" && key == l.gone {
				return
			}
			path := s.path
			if path == "" {
				path = s.Detail
			}
			key = "f\x00" + s.ID + "\x00" + path
		}
		if n, ok := l.at[key]; ok && s.ID != "" {
			// The end of a call that is already listed, or was: one left
			// out has been counted.
			i, kept := l.place(n)
			if !kept {
				if s.Status != StepStarted {
					delete(l.at, key)
					l.gone = key
				}
				return
			}
			if s.Detail == "" {
				s.Detail = l.Steps[i].Detail
			}
			l.Steps[i] = s
			return
		}
		if len(l.Steps) >= maxLogSteps {
			// Room for the newest: the oldest after the first logHead
			// goes. A call still running keeps its place in at, so its
			// end is not taken for another step.
			old, k := l.Steps[logHead], l.keys[logHead]
			if old.ID == "" || old.Status != StepStarted || strings.HasPrefix(k, "f\x00") {
				delete(l.at, k)
			}
			l.Steps = append(l.Steps[:logHead], l.Steps[logHead+1:]...)
			l.keys = append(l.keys[:logHead], l.keys[logHead+1:]...)
			l.More++
		}
		if l.at == nil {
			l.at = map[string]int{}
		}
		if s.ID != "" {
			l.at[key] = len(l.Steps) + l.More
		}
		l.Steps = append(l.Steps, s)
		l.keys = append(l.keys, key)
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
