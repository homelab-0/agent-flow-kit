package launch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/homelab-0/agent-flow-kit/internal/session"
	"github.com/homelab-0/agent-flow-kit/internal/strictjson"
)

// LineRedactor hides secrets in a CLI's output line by line, including a
// secret a stream splits across many lines: Claude Code's partial
// messages (stream_event content_block_delta) send an answer a few
// characters at a time, so no one line holds a key the model wrote out.
// It holds back the end of each block's text, as long as the longest
// secret less one byte, until more text shows it isn't the start of one.
type LineRedactor struct {
	r    *Redactor
	max  int
	open map[string]*heldText
}

type heldText struct {
	line  map[string]any // the last delta line, to send the rest in
	field string         // text, or partial_json
	buf   string
}

// Lines is a LineRedactor for r; nil when r hides nothing.
func (r *Redactor) Lines() *LineRedactor {
	if r == nil {
		return nil
	}
	return &LineRedactor{r: r, max: len(r.olds[0]), open: map[string]*heldText{}}
}

var streamEvent = []byte(`"stream_event"`)

// Line is what to pass on for one line of output: none, it, or (when a
// block of streamed text ends) the text held back first.
func (l *LineRedactor) Line(b []byte) [][]byte {
	if l == nil {
		return [][]byte{b}
	}
	b = l.r.Bytes(b)
	if !bytes.Contains(b, streamEvent) {
		return append(l.Flush(), b)
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if !strictjson.Valid(b) || dec.Decode(&m) != nil || m["type"] != "stream_event" {
		return append(l.Flush(), b)
	}
	ev, _ := m["event"].(map[string]any)
	// A nested message can reuse a top-level block index. Never send
	// held text under a different parent when interleaved deltas arrive.
	parent, valid := session.ClaudeParent(m)
	if !valid {
		// Keep a malformed boundary visible to strict readers without
		// forwarding the ambiguous text to permissive readers.
		return append(l.Flush(), []byte("{}"))
	}
	key := fmt.Sprintf("%q/%v", parent, ev["index"])
	switch ev["type"] {
	case "content_block_delta":
		d, _ := ev["delta"].(map[string]any)
		field := ""
		switch d["type"] {
		case "text_delta":
			field = "text"
		case "input_json_delta":
			field = "partial_json"
		}
		text, ok := d[field].(string)
		if field == "" || !ok {
			return [][]byte{b}
		}
		var out [][]byte
		h := l.open[key]
		if h == nil || h.field != field {
			out = nonNil(l.flushKey(key))
			h = &heldText{field: field}
			l.open[key] = h
		}
		h.line, h.buf = m, h.buf+text
		if rel := l.take(h, false); rel != "" {
			out = append(out, h.send(rel))
		}
		return out
	case "content_block_stop":
		return append(nonNil(l.flushKey(key)), b)
	case "message_stop":
		return append(l.Flush(), b)
	}
	return [][]byte{b}
}

func nonNil(b []byte) [][]byte {
	if b == nil {
		return nil
	}
	return [][]byte{b}
}

// take hides what it can in h's text and returns what may be passed on;
// final passes on everything.
func (l *LineRedactor) take(h *heldText, final bool) string {
	s := l.r.String(h.buf)
	if final {
		h.buf = ""
		return s
	}
	cut := len(s) - (l.max - 1)
	if cut <= 0 {
		h.buf = s
		return ""
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	h.buf = s[cut:]
	return s[:cut]
}

// send is h's last delta line carrying text.
func (h *heldText) send(text string) []byte {
	ev := h.line["event"].(map[string]any)
	d := ev["delta"].(map[string]any)
	d[h.field] = text
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(h.line)
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func (l *LineRedactor) flushKey(key string) []byte {
	h := l.open[key]
	if h == nil {
		return nil
	}
	delete(l.open, key)
	if rel := l.take(h, true); rel != "" {
		return h.send(rel)
	}
	return nil
}

// Flush passes on all the text held back: at the end of the output, or
// when a line that isn't part of a stream comes.
func (l *LineRedactor) Flush() [][]byte {
	if l == nil || len(l.open) == 0 {
		return nil
	}
	keys := make([]string, 0, len(l.open))
	for k := range l.open {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out [][]byte
	for _, k := range keys {
		if b := l.flushKey(k); b != nil {
			out = append(out, b)
		}
	}
	return out
}

// Stream is a whole output with every secret hidden, split across lines
// or not, and its end checked for the start of one cut off by a cap.
func (r *Redactor) Stream(out []byte) []byte {
	if r == nil {
		return out
	}
	l := r.Lines()
	var buf bytes.Buffer
	buf.Grow(len(out))
	emit := func(lines [][]byte) {
		for _, b := range lines {
			buf.Write(b)
			buf.WriteByte('\n')
		}
	}
	lines := bytes.Split(out, []byte("\n"))
	last := len(lines) - 1
	for i, b := range lines {
		if i == last && len(b) == 0 {
			break
		}
		if len(b) == 0 {
			emit(l.Flush())
			buf.WriteByte('\n')
			continue
		}
		emit(l.Line(b))
	}
	emit(l.Flush())
	res := buf.Bytes()
	if len(out) == 0 || out[len(out)-1] != '\n' {
		res = bytes.TrimSuffix(res, []byte("\n"))
	}
	return r.Tail(res)
}
