// Package progstat tells the terminal AFK runs in what AFK is doing, with
// the Program Status Protocol (OSC 7501): idle at the prompt, working on a
// task, done, or stopped on an error. A terminal that reads it, such as
// Orca, shows that state on AFK's tab the way it does for the agent CLIs
// that report it themselves (Claude Code, Codex, Grok, pi).
//
// It also keeps a terminal's pane identity away from the CLIs AFK runs
// headless, so a terminal that watches its agents through hooks doesn't
// take a CLI that AFK runs in the background for one it started in the
// tab.
package progstat

import (
	"encoding/base64"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

// State is one of the protocol's states. Clear drops AFK's report, so the
// terminal goes back to whatever it showed before, or to what a CLI
// handed the tab reports for itself.
type State string

const (
	Idle    State = "idle"
	Working State = "working"
	Done    State = "done"
	Blocked State = "blocked"
	Error   State = "error"
	Clear   State = "clear"
)

// App is the name AFK reports under.
const App = "afk"

// The protocol takes at most 2048 bytes of message once decoded; AFK
// sends a line, so it keeps far less.
const maxMsg = 200

// Modes of terminal.status.
const (
	ModeAuto = "auto"
	ModeOn   = "on"
	ModeOff  = "off"
)

// Seq is one report as the bytes to write to the terminal.
func Seq(state State, msg string) string {
	var b strings.Builder
	b.WriteString("\x1b]7501;state=")
	b.WriteString(string(state))
	b.WriteString(":app=")
	b.WriteString(App)
	if m := cleanMsg(msg); m != "" && state != Clear {
		b.WriteString(":msg=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(m)))
	}
	b.WriteString("\x1b\\")
	return b.String()
}

// cleanMsg is msg on one line, with no control characters, cut to maxMsg
// bytes on a character boundary.
func cleanMsg(msg string) string {
	msg = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < 0x20, r >= 0x7f && r <= 0x9f, r == utf8.RuneError:
			return -1
		}
		return r
	}, msg)
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) <= maxMsg {
		return msg
	}
	cut := maxMsg - len("…")
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

// InTerminalThatReads says whether getenv shows a terminal known to read
// these reports. Orca sets ORCA_PANE_KEY (or its alias) in every terminal
// it opens. Other terminals ignore an OSC they don't know, but AFK only
// sends to them when terminal.status is on.
func InTerminalThatReads(getenv func(string) string) bool {
	return getenv("ORCA_PANE_KEY") != "" || getenv("ORCA_AGENT_PANE") != ""
}

// Enabled says whether AFK reports, for terminal.status mode: on always,
// off never, auto (or anything else) in a terminal known to read them.
// Nothing is ever sent to output that isn't a terminal.
func Enabled(mode string, getenv func(string) string, tty bool) bool {
	if !tty {
		return false
	}
	switch mode {
	case ModeOn:
		return true
	case ModeOff:
		return false
	}
	return InTerminalThatReads(getenv)
}

// Reporter sends AFK's state to a terminal, each change once. A nil
// Reporter, or one that is off, sends nothing.
type Reporter struct {
	mu   sync.Mutex
	on   bool
	w    io.Writer
	last string
}

// New is a Reporter writing to w, sending only when on.
func New(on bool, w io.Writer) *Reporter { return &Reporter{on: on, w: w} }

// SetOn switches the Reporter on or off, for a setting changed while AFK
// runs. Switched off, it clears what it reported, so the terminal isn't
// left showing a state that will never change. Call it only while nothing
// else is drawing on the terminal.
func (r *Reporter) SetOn(on bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.on == on {
		return
	}
	if r.on && r.last != "" {
		_, _ = io.WriteString(r.w, Seq(Clear, ""))
	}
	r.on, r.last = on, ""
}

// On says whether the Reporter sends anything.
func (r *Reporter) On() bool { return r != nil && r.on }

// Seq is the report for state and msg as bytes for the caller to write,
// such as a Bubble Tea program that owns the screen; "" when it is off or
// the state hasn't changed. It counts as sent.
func (r *Reporter) Seq(state State, msg string) string {
	if !r.On() {
		return ""
	}
	s := Seq(state, msg)
	r.mu.Lock()
	defer r.mu.Unlock()
	if s == r.last {
		return ""
	}
	r.last = s
	return s
}

// Report writes the report for state and msg, if it is a change. Call it
// only while nothing else is drawing on the terminal.
func (r *Reporter) Report(state State, msg string) {
	if s := r.Seq(state, msg); s != "" {
		_, _ = io.WriteString(r.w, s)
	}
}

// paneVars are the variables a terminal that watches its agents through
// hooks uses to tell its tabs apart. Orca's hooks report only when one of
// them is set; ORCA_AGENT_HOOK_ variables are where they report to.
var paneVars = map[string]bool{
	"ORCA_PANE_KEY":           true,
	"ORCA_AGENT_PANE":         true,
	"ORCA_AGENT_LAUNCH_TOKEN": true,
	"ORCA_AGENT_LAUNCH":       true,
}

const hookPrefix = "ORCA_AGENT_HOOK_"

// ScrubPane is env without a terminal's pane identity, for a CLI AFK runs
// headless: its hooks then don't report into AFK's tab as if the tab were
// that CLI's. A CLI handed the tab (ctrl+o, /open) keeps it, since it then
// is the program in the tab. Other variables, such as what an agent needs
// to call the terminal's own command line, are kept.
func ScrubPane(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if paneVars[k] || strings.HasPrefix(k, hookPrefix) {
			continue
		}
		out = append(out, kv)
	}
	return out
}
