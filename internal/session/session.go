// Package session is what a running turn looks like from outside the CLI:
// one stream of events (the answer's text as it is written, the tools the
// CLI calls, the files it changes, the usage it reports), whichever CLI is
// at work. The TUI, afk serve and anything else that watches a turn read
// this stream. How each CLI's output becomes events is in this package,
// one decoder per stream format a manifest can name.
package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Kind is what an event is about.
type Kind string

const (
	// Started: the CLI named its session. Session holds the id.
	Started Kind = "started"
	// Text: a piece of the answer. Text holds it, with the blank line
	// that separates it from the message before.
	Text Kind = "text"
	// Tool: a tool call started, finished or failed. Step holds it.
	Tool Kind = "tool"
	// File: the CLI changed a file. Step holds the path and what was
	// done to it.
	File Kind = "file"
	// Used: the CLI reported what the turn spent. Usage holds it.
	Used Kind = "usage"
	// Ctx: the CLI reported how full the session's context window is.
	// Context holds it.
	Ctx Kind = "context"
	// Compacted: the CLI compacted (summarised) the session's context
	// itself. Text holds what it said about it, when anything.
	Compacted Kind = "compacted"
	// Done: the turn finished.
	Done Kind = "done"
	// Failed: the CLI reported that the turn failed. Text holds what it
	// said.
	Failed Kind = "error"
)

// The states of a step.
const (
	StepStarted = "started"
	StepDone    = "done"
	StepFailed  = "failed"
)

// Event is one thing that happened in a turn.
type Event struct {
	Kind    Kind     `json:"kind"`
	Text    string   `json:"text,omitempty"`
	Session string   `json:"session,omitempty"`
	Step    *Step    `json:"step,omitempty"`
	Usage   *Usage   `json:"usage,omitempty"`
	Context *Context `json:"context,omitempty"`
}

// Step is a tool call or a file change.
type Step struct {
	// ID is the CLI's id for the call, so its end can be matched to its
	// start ("" when the CLI gives none).
	ID string `json:"id,omitempty"`
	// Name is the CLI's own name for the tool (Bash, Edit, shell).
	Name string `json:"name"`
	// Detail is what the call is about, on one line: the command, the
	// path, the query.
	Detail string `json:"detail,omitempty"`
	// Op is what was done to a file: edit, write, add or delete.
	Op     string `json:"op,omitempty"`
	Status string `json:"status"`
	// path is the changed file's path as the CLI gave it, for telling two
	// changes of one call apart: Detail is cut and cleaned for showing,
	// and two paths can read the same there.
	path string
	// Only foreground shell events with an intact, single-line command
	// can support a check. Never infer a command from a tool's label,
	// a truncated display string, or a model's reply.
	shell bool
	read  bool
}

// FileRead distinguishes native reads from similarly named MCP calls.
func (s Step) FileRead() bool { return s.read }

// Command returns a recognized command when its result can be attributed
// to the foreground process. The returned text is for local analysis only.
func (s Step) Command() string {
	if s.shell {
		return s.Detail
	}
	return ""
}

// Usage is the token count a CLI reported for a run: the CLI's own figure,
// never an estimate. What a CLI leaves out of its figure is left out here
// too (Claude Code's doesn't count what its subagents spent).
type Usage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
}

// idRE is what a session id may look like: it is passed to the CLI as an
// argument later, so nothing that could read as an option or a path.
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{3,127}$`)

// ValidID reports whether id can be handed back to a CLI.
func ValidID(id string) bool { return idRE.MatchString(id) }

// Decoder reads a CLI's output lines as they are printed.
type Decoder struct {
	format string
	// wrote is whether any text came out yet; gap is whether the next
	// text starts a new message and needs a blank line before it.
	wrote, gap bool
	// msg is the id of the whole message the last text came in ("" when
	// it had none).
	msg string
	// partial is whether the CLI sends the text piece by piece; the whole
	// messages it also prints are then not the text a second time.
	partial bool
	// pieces: only text sent piece by piece is the answer's text.
	pieces bool
	usage  *Usage
	// ctx is the context the CLI last reported, model the model of the
	// turn's own last message (whose window counts), and compactions how
	// often the CLI compacted the session during the turn.
	ctx         *Context
	model       string
	compactions int
	// open are the calls that started and haven't ended, by id.
	open map[string]Step
}

// NewDecoder reads the stream format a manifest names (stream.format). An
// unknown format, or none, gives a decoder that reports nothing.
func NewDecoder(format string) *Decoder {
	return &Decoder{format: format, open: map[string]Step{}}
}

// PiecesOnly makes the answer's text only what the CLI writes as it goes.
// A CLI that was asked for its text piece by piece (Claude Code) and
// prints a whole message with none before it is then not read as having
// written an answer: afk serve sends text on as it comes and can't take
// it back, so it sends only what was written as an answer.
func (d *Decoder) PiecesOnly() *Decoder {
	d.pieces = true
	return d
}

// Knows reports whether the decoder can read its format at all.
func (d *Decoder) Knows() bool { return d.format == "claude-events" || d.format == "codex-items" }

// Usage is what the CLI has reported so far, nil when nothing.
func (d *Decoder) Usage() *Usage { return d.usage }

// Context is how full the context window was at the CLI's last report,
// nil when it reported nothing.
func (d *Decoder) Context() *Context { return d.ctx }

// Compactions is how many times the CLI said it compacted the session.
func (d *Decoder) Compactions() int { return d.compactions }

// Line reads one output line and returns what it says happened.
func (d *Decoder) Line(b []byte) []Event {
	switch d.format {
	case "claude-events":
		return d.claude(b)
	case "codex-items":
		return d.codex(b)
	}
	return nil
}

func (d *Decoder) text(s string) []Event {
	if s == "" {
		return nil
	}
	if d.gap && d.wrote {
		s = "\n\n" + s
	}
	d.gap, d.wrote = false, true
	return []Event{{Kind: Text, Text: s}}
}

// read decodes a line into v. A field that arrives as another JSON type
// than v expects is left empty and the rest of the line is still read: a
// CLI that changes the shape of one field doesn't lose the line's text or
// usage with it.
func read(b []byte, v any) bool {
	err := json.Unmarshal(b, v)
	var te *json.UnmarshalTypeError
	return err == nil || errors.As(err, &te)
}

// set reports whether a JSON value is there and says something: not
// missing, null, false or an empty string.
func set(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "false", `""`:
		return false
	}
	return true
}

// Words are the messages in a JSON value a CLI reports errors in: a
// string, or a list of strings or of objects with a message.
func Words(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one = strings.TrimSpace(one); one != "" {
			return []string{one}
		}
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, it := range list {
		var s string
		var obj struct {
			Message string `json:"message"`
		}
		switch {
		case json.Unmarshal(it, &s) == nil:
		case json.Unmarshal(it, &obj) == nil:
			s = obj.Message
		}
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// claudeFileTools are Claude Code's tools that write a file, with what
// each does to it.
var claudeFileTools = map[string]string{"Edit": "edit", "MultiEdit": "edit", "NotebookEdit": "edit", "Write": "write"}

// claude reads Claude Code's stream-json. stream_event lines carry the
// text as it is written (with --include-partial-messages); assistant
// lines carry each finished message, and so its tool calls; user lines
// carry the tools' results; the result line ends the turn.
func (d *Decoder) claude(b []byte) []Event {
	var ev struct {
		Type    string  `json:"type"`
		Subtype string  `json:"subtype"`
		Session string  `json:"session_id"`
		Parent  *string `json:"parent_tool_use_id"`
		IsError bool    `json:"is_error"`
		Result  string  `json:"result"`
		// Errors is what an error result says in place of result.
		Errors json.RawMessage `json:"errors"`
		Event  struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			ID      string          `json:"id"`
			Model   string          `json:"model"`
			Content json.RawMessage `json:"content"`
			Usage   *struct {
				Input       int `json:"input_tokens"`
				CacheCreate int `json:"cache_creation_input_tokens"`
				CacheRead   int `json:"cache_read_input_tokens"`
				Output      int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"message"`
		// ModelUsage is the result's usage by model, with each model's
		// context window.
		ModelUsage map[string]struct {
			Window int `json:"contextWindow"`
		} `json:"modelUsage"`
		Compact *struct {
			Trigger string `json:"trigger"`
			Pre     int    `json:"pre_tokens"`
			Post    int    `json:"post_tokens"`
		} `json:"compact_metadata"`
		// Error is set on a message Claude Code wrote itself in place of
		// the model's: a limit, a sign-in or an API error.
		Error json.RawMessage `json:"error"`
		Usage *struct {
			Input       int `json:"input_tokens"`
			CacheCreate int `json:"cache_creation_input_tokens"`
			CacheRead   int `json:"cache_read_input_tokens"`
			Output      int `json:"output_tokens"`
		} `json:"usage"`
	}
	if !read(b, &ev) {
		return nil
	}
	// What a subagent writes and calls is not the turn's own.
	sub := ev.Parent != nil && *ev.Parent != ""
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" && ValidID(ev.Session) {
			return []Event{{Kind: Started, Session: ev.Session}}
		}
		if ev.Subtype == "compact_boundary" && !sub {
			d.compactions++
			d.ctx = nil // await usage after the boundary
			said := "compacted"
			if c := ev.Compact; c != nil && c.Pre > 0 && c.Post > 0 {
				said = fmt.Sprintf("compacted from %d to %d tokens", c.Pre, c.Post)
			}
			return []Event{{Kind: Compacted, Text: said}}
		}
	case "result":
		if u := ev.Usage; u != nil {
			d.usage = &Usage{Input: u.Input + u.CacheCreate + u.CacheRead, Output: u.Output}
		}
		var out []Event
		if d.usage != nil {
			u := *d.usage
			out = append(out, Event{Kind: Used, Usage: &u})
		}
		// The window is the one of the model that wrote the turn's own
		// messages; with one model in the turn, that one's.
		if d.ctx != nil && d.ctx.Window == 0 {
			w := 0
			if m, ok := ev.ModelUsage[d.model]; ok && d.model != "" {
				w = m.Window
			} else if len(ev.ModelUsage) == 1 {
				for _, m := range ev.ModelUsage {
					w = m.Window
				}
			}
			if w > 0 {
				c := *d.ctx
				c.Window = w
				d.ctx = &c
				out = append(out, Event{Kind: Ctx, Context: &c})
			}
		}
		if ev.IsError {
			said := ev.Result
			if strings.TrimSpace(said) == "" {
				said = strings.Join(Words(ev.Errors), "; ")
			}
			return append(out, Event{Kind: Failed, Text: said})
		}
		return append(out, Event{Kind: Done})
	case "stream_event":
		d.partial = true
		if sub {
			return nil
		}
		switch ev.Event.Type {
		case "message_start":
			d.gap = true
		case "content_block_delta":
			if ev.Event.Delta.Type == "text_delta" {
				return d.text(ev.Event.Delta.Text)
			}
		}
	case "assistant":
		if sub {
			return nil
		}
		var out []Event
		// What the window holds after this message: everything sent for
		// it, and what it wrote. A message Claude Code wrote itself has
		// no request behind it.
		if u := ev.Message.Usage; u != nil && ev.Message.Model != "<synthetic>" {
			if used := u.Input + u.CacheCreate + u.CacheRead + u.Output; used > 0 {
				d.model = ev.Message.Model
				c := Context{Used: used, Source: SourceClaudeStream}
				if same := d.ctx; same == nil || *same != c {
					d.ctx = &c
					cc := c
					out = append(out, Event{Kind: Ctx, Context: &cc})
				}
			}
		}
		var blocks []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			ID    string         `json:"id"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		}
		if json.Unmarshal(ev.Message.Content, &blocks) != nil {
			return out
		}
		// A message's text can come as several blocks, on one line or a
		// line each under the message's id. Only the next message starts
		// a paragraph: a block is no boundary.
		next := ev.Message.ID == "" || ev.Message.ID != d.msg
		for _, bl := range blocks {
			switch bl.Type {
			case "text":
				// A message Claude Code wrote itself (its limit or
				// sign-in notice) is not the answer: the result line
				// that follows reports the failure.
				if !d.partial && !d.pieces && !set(ev.Error) && ev.Message.Model != "<synthetic>" {
					if next {
						d.gap, next = true, false
					}
					d.msg = ev.Message.ID
					out = append(out, d.text(bl.Text)...)
				}
			case "tool_use":
				// What is written after a call is not the sentence
				// before it going on.
				d.gap = true
				if bl.Name == "" {
					continue
				}
				st := Step{ID: bl.ID, Name: oneLine(bl.Name), Detail: claudeDetail(bl.Input), Status: StepStarted}
				if file, ok := bl.Input["file_path"].(string); ok && bl.Name == "Read" && file == st.Detail && file != "" {
					st.read = true
				}
				if cmd, ok := bl.Input["command"].(string); ok && bl.Name == "Bash" && cmd == st.Detail {
					bg, has := bl.Input["run_in_background"]
					st.shell = !has || bg == false
				}
				if op, ok := claudeFileTools[bl.Name]; ok {
					st.Op = op
				}
				if st.ID != "" {
					d.open[st.ID] = st
				}
				out = append(out, Event{Kind: Tool, Step: &st})
			}
		}
		return out
	case "user":
		if sub {
			return nil
		}
		var blocks []struct {
			Type    string `json:"type"`
			ID      string `json:"tool_use_id"`
			IsError bool   `json:"is_error"`
		}
		// A user message's content can be plain text; that is no result.
		if json.Unmarshal(ev.Message.Content, &blocks) != nil {
			return nil
		}
		var out []Event
		for _, bl := range blocks {
			if bl.Type != "tool_result" {
				continue
			}
			st, ok := d.open[bl.ID]
			if !ok {
				continue
			}
			delete(d.open, bl.ID)
			st.Status = StepDone
			if bl.IsError {
				st.Status = StepFailed
			}
			end := st
			out = append(out, Event{Kind: Tool, Step: &end})
			// A file tool that went through changed the file.
			if st.Op != "" && st.Status == StepDone && st.Detail != "" {
				f := st
				out = append(out, Event{Kind: File, Step: &f})
			}
		}
		return out
	}
	return nil
}

// claudeDetail is what a Claude Code tool call is about: the first of its
// inputs that says so.
func claudeDetail(in map[string]any) string {
	for _, k := range []string{"command", "file_path", "notebook_path", "path", "pattern", "url", "query", "description"} {
		if s, ok := in[k].(string); ok && strings.TrimSpace(s) != "" {
			return oneLine(s)
		}
	}
	return ""
}

// codex reads codex exec --json: thread.started names the session, each
// item (a message, a command, a file change, a tool call) is one
// item.started and one item.completed line, and turn.completed carries the
// turn's usage.
func (d *Decoder) codex(b []byte) []Event {
	var ev struct {
		Type    string `json:"type"`
		Thread  string `json:"thread_id"`
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
		Item struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
			Status  string `json:"status"`
			Exit    *int   `json:"exit_code"`
			Server  string `json:"server"`
			Tool    string `json:"tool"`
			Query   string `json:"query"`
			Changes []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
		} `json:"item"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		} `json:"usage"`
	}
	if !read(b, &ev) {
		return nil
	}
	started := ev.Type == "item.started"
	switch ev.Type {
	case "thread.started":
		if ValidID(ev.Thread) {
			return []Event{{Kind: Started, Session: ev.Thread}}
		}
	case "turn.completed":
		if u := ev.Usage; u != nil {
			if d.usage == nil {
				d.usage = &Usage{}
			}
			d.usage.Input += u.Input
			d.usage.Output += u.Output
		}
		var out []Event
		if d.usage != nil {
			u := *d.usage
			out = append(out, Event{Kind: Used, Usage: &u})
		}
		return append(out, Event{Kind: Done})
	case "turn.failed":
		return []Event{{Kind: Failed, Text: ev.Error.Message}}
	case "error":
		return []Event{{Kind: Failed, Text: ev.Message}}
	case "item.started", "item.completed":
		it := ev.Item
		status := StepDone
		switch {
		case started:
			status = StepStarted
		case it.Status == "failed" || it.Status == "declined" || (it.Exit != nil && *it.Exit != 0):
			status = StepFailed
		}
		switch it.Type {
		case "agent_message":
			if started {
				return nil
			}
			d.gap = true
			return d.text(it.Text)
		case "command_execution":
			detail := oneLine(it.Command)
			known := started || it.Exit != nil || it.Status == "completed" || status == StepFailed
			return d.step(Step{ID: it.ID, Name: "shell", Detail: detail, Status: status, shell: known && it.Command == detail})
		case "mcp_tool_call":
			name := it.Tool
			if it.Server != "" {
				name = it.Server + "." + it.Tool
			}
			return d.step(Step{ID: it.ID, Name: oneLine(name), Status: status})
		case "web_search":
			return d.step(Step{ID: it.ID, Name: "web search", Detail: oneLine(it.Query), Status: status})
		case "file_change":
			// Codex reports a change once it is made (or refused).
			if started {
				return nil
			}
			var out []Event
			for _, c := range it.Changes {
				if c.Path == "" {
					continue
				}
				op := map[string]string{"add": "add", "delete": "delete", "update": "edit"}[c.Kind]
				if op == "" {
					op = "edit"
				}
				out = append(out, Event{Kind: File, Step: &Step{ID: it.ID, Name: "file_change", Detail: oneLine(c.Path), Op: op, Status: status, path: c.Path}})
			}
			return out
		}
	}
	return nil
}

// step reports a call's start or end. An end with no start seen (codex
// prints some items only once) is reported as it is.
func (d *Decoder) step(st Step) []Event {
	if st.Name == "" {
		return nil
	}
	if st.Status == StepStarted {
		if st.ID != "" {
			d.open[st.ID] = st
		}
	} else if st.ID != "" {
		if was, ok := d.open[st.ID]; ok && st.Detail == "" {
			st.Detail = was.Detail
			st.shell = st.shell && was.shell
		}
		delete(d.open, st.ID)
	}
	return []Event{{Kind: Tool, Step: &st}}
}

// detailMax is the longest detail kept, in bytes.
const detailMax = 200

// bidiControls are the characters that change the direction text is drawn
// in. In a command or a path they can make a line read as something it is
// not ("gnp.exe" drawn as "exe.png").
const bidiControls = "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069"

// oneLine is s on one line, without control characters or the characters
// that change the direction of text, cut to detailMax.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		case strings.ContainsRune(bidiControls, r):
			return -1
		}
		return r
	}, s)), " ")
	if len(s) <= detailMax {
		return s
	}
	n := detailMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
