package browser

import (
	"bufio"
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Site is a search page as Chromium reports it over the pipe: one document, one
// field and one mouse button. It is exported for tests that put the real
// session in front of the real browser code.
type Site struct {
	pipe pipes

	mu       sync.Mutex
	before   func(command string)
	after    func(Record)          // for the current command only
	spy      func(sent)            // sees each command whole, ahead of before
	override func(name string) any // takes a command away from the page unless it returns nil
	loader   string
	token    string
	address  string
	script   string // the address that page.js gives, if it is not the same one
	focused  bool
	value    string
	guard    string // the kind of target that is armed
	hit      bool
	down     bool
	loads    int
	leaving  int               // the ID of a Page.navigate without an answer
	waiting  map[string]string // paused requests
	record   Record
	moved    bool   // clicks land beside the target
	release  string // "refused" or "silent": what happens to a release on the target
	detour   string // where every request for a document goes instead
	results  []Result
	leads    string     // where the armed result goes
	cursor   [2]float64 // where the drawn cursor is
	top      float64    // how far the page is scrolled, up to 1000
}

// Record is everything that reached the page.
type Record struct {
	Commands        []string
	Presses, Clicks int
	Away            int      // releases off the target
	Down            bool     // the button is pressed now
	Typed           []string // each text insertion
	Submitted       []string // the query of each results page that was requested
	Opened          []string // each other page that was requested
}

// sent is a command as the site sees it.
type sent struct {
	ID        int
	Method    string
	SessionID string
	Params    map[string]any
}

// unanswered and rejected are answers of override: none at all, and a refusal.
type (
	unanswered struct{}
	rejected   struct{}
)

func value(v any) any { return map[string]any{"result": map[string]any{"value": v}} }

// NewSite calls before as each command arrives, ahead of the answer.
func NewSite(t *testing.T, before func(command string)) (*Browser, *Site) {
	t.Helper()
	s := &Site{pipe: openPipes(t), before: before, loader: "L", token: "T", address: "http://127.0.0.1:1/", waiting: map[string]string{},
		results: []Result{{"One", "http://127.0.0.1:1/one"}, {"Two", "http://127.0.0.1:1/two"}}}
	b := driver(t, s.pipe.r, s.pipe.w)
	_ = s.pipe.in.SetDeadline(time.Time{}) // a test can speak for longer
	_ = s.pipe.out.SetDeadline(time.Time{})
	go func() {
		in := bufio.NewReader(s.pipe.in)
		for {
			data, err := in.ReadBytes(0)
			if err != nil {
				return
			}
			var m sent
			_ = json.Unmarshal(data[:len(data)-1], &m)
			switch a := s.answer(m).(type) {
			case unanswered:
			case rejected:
				s.say(map[string]any{"id": m.ID, "error": map[string]any{"message": "private"}})
			default:
				s.say(map[string]any{"id": m.ID, "result": a})
			}
		}
	}()
	return b, s
}

func (s *Site) say(v any) {
	data, _ := json.Marshal(v)
	_, _ = s.pipe.out.Write(append(data, 0))
}

func (s *Site) Seen() Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.record
	r.Down = s.down
	r.Commands, r.Typed = slices.Clone(r.Commands), slices.Clone(r.Typed)
	r.Submitted, r.Opened = slices.Clone(r.Submitted), slices.Clone(r.Opened)
	return r
}

// After is for the before callback. It calls f once, when the command that is
// arriving has taken effect but has not been answered. Nothing that depends on
// the answer can have been sent yet, so the record ends with that command.
func (s *Site) After(f func(Record)) { s.change(func() { s.after = f }) }

func (s *Site) change(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// verb is the function of page.js, the kind of input or the method.
func verb(m sent) string {
	e, _ := m.Params["expression"].(string)
	if _, call, ok := strings.Cut(e, "return afk."); ok {
		name, _, _ := strings.Cut(call, "(")
		return name
	}
	if kind, ok := m.Params["type"].(string); ok {
		return kind
	}
	return m.Method
}

// arguments decodes what ask passes to a function of page.js.
func arguments(expression string, out ...any) {
	_, list, _ := strings.Cut(expression, "(...")
	_ = json.NewDecoder(strings.NewReader(list)).Decode(&out)
}

func (s *Site) answer(m sent) any {
	name := verb(m)
	if m.Method == "Runtime.evaluate" && name == m.Method {
		name = "script"
	}
	var spy func(sent)
	var override func(string) any
	s.change(func() { s.record.Commands = append(s.record.Commands, name); spy, override = s.spy, s.override })
	if spy != nil {
		spy(m)
	}
	if s.before != nil {
		s.before(name)
	}
	var reply any
	if override != nil {
		reply = override(name)
	}
	if reply == nil {
		reply = s.act(m, name)
	}
	var after func(Record)
	s.change(func() { after, s.after = s.after, nil })
	if after != nil {
		after(s.Seen())
	}
	return reply
}

func (s *Site) act(m sent, name string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch m.Method {
	case "Page.getFrameTree":
		return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "main", "loaderId": s.loader, "url": s.address}}}
	case "Page.createIsolatedWorld":
		return map[string]any{"executionContextId": 1}
	case "Page.navigate": // is answered once the document is there or refused
		s.leaving = m.ID
		s.request(m.Params["url"].(string))
		return unanswered{}
	case "Runtime.evaluate":
		return s.evaluate(name, m.Params["expression"].(string))
	case "Input.dispatchMouseEvent":
		return s.mouse(m, name)
	case "Input.insertText":
		s.value = m.Params["text"].(string)
		s.record.Typed = append(s.record.Typed, s.value)
	case "Input.dispatchKeyEvent":
		if name == "keyDown" && s.focused {
			s.request("http://127.0.0.1:1/search?q=" + url.QueryEscape(s.value))
		}
	case "Fetch.continueRequest":
		id := m.Params["requestId"].(string)
		s.loader, s.token, s.address = id, "", s.waiting[id]
		s.focused, s.value, s.guard, s.top = false, "", "", 0
		if u, _ := url.Parse(s.address); u.Path == "/search" {
			s.value = u.Query().Get("q")
			s.record.Submitted = append(s.record.Submitted, s.value)
		} else {
			s.record.Opened = append(s.record.Opened, s.address)
		}
		s.left("")
	case "Fetch.failRequest":
		s.left("net::ERR_ABORTED")
	}
	return map[string]any{}
}

// left answers a Page.navigate.
func (s *Site) left(failure string) {
	if s.leaving != 0 {
		s.say(map[string]any{"id": s.leaving, "result": map[string]any{"frameId": "main", "errorText": failure}})
	}
	s.leaving = 0
}

func (s *Site) evaluate(name, expression string) any {
	if name == "script" { // page.js itself
		_, args, _ := strings.Cut(expression, pageScript+")(")
		_ = json.NewDecoder(strings.NewReader(args)).Decode(&s.token)
		return value(true)
	}
	if !strings.Contains(expression, "token !== "+strconv.Quote(s.token)+")") {
		return map[string]any{"result": map[string]any{}, "exceptionDetails": map[string]any{"exception": map[string]any{"type": "number", "value": 0}}}
	}
	switch name {
	case "state":
		gate := ""
		if strings.Contains(s.address, "/sorry/") {
			gate = "a check from the search site"
		}
		return value(map[string]any{"ready": "complete", "url": cmp.Or(s.script, s.address), "type": "text/html", "status": 200, "gate": gate})
	case "field":
		return value(map[string]any{"n": 1, "safe": true, "focused": s.focused, "value": s.value})
	case "clear":
		return value(s.focused)
	case "results":
		if !strings.Contains(s.address, "/search?") {
			return value([]any{})
		}
		return value(s.results)
	case "arm", "aim":
		var w want
		arguments(expression, &w)
		if w.Kind == "result" && (w.Index >= len(s.results) || s.results[w.Index] != Result{w.Title, w.URL}) {
			return value(map[string]any{"found": false})
		}
		if name == "arm" {
			s.guard, s.hit, s.leads = w.Kind, false, w.URL
		}
		return value(map[string]any{"found": true, "clear": true, "x": 10, "y": 20})
	case "article":
		return value("An article.")
	case "scroll":
		return value(map[string]any{"y": s.top, "max": 1000, "w": 800, "h": 600})
	case "cursor":
		arguments(expression, &s.cursor[0], &s.cursor[1])
	case "at":
		return value(map[string]any{"x": s.cursor[0], "y": s.cursor[1]})
	case "disarm":
		s.guard = ""
		return value(map[string]any{"hit": s.hit})
	}
	return value(nil)
}

func (s *Site) mouse(m sent, name string) any {
	on := m.Params["x"] == 10.0 && m.Params["y"] == 20.0
	switch {
	case name == "mouseWheel":
		s.top = min(max(s.top+m.Params["deltaY"].(float64), 0), 1000)
	case name == "mousePressed":
		s.record.Presses++
		s.down = true
		s.focused = s.focused || s.guard == "field"
	case name == "mouseReleased" && !on:
		s.record.Away++
		s.down = false
	case name == "mouseReleased" && s.release == "refused":
		return rejected{}
	case name == "mouseReleased" && s.release == "silent":
		return unanswered{}
	case name == "mouseReleased" && s.down:
		s.down = false
		if s.moved {
			break
		}
		s.hit = true
		s.record.Clicks++
		if s.guard == "result" {
			s.request(s.leads)
		}
	}
	return map[string]any{}
}

// request asks for a document. It loads only if the browser lets it through.
func (s *Site) request(to string) {
	to = cmp.Or(s.detour, to)
	s.loads++
	id := "N" + strconv.Itoa(s.loads)
	s.waiting[id] = to
	s.say(map[string]any{"method": "Fetch.requestPaused", "sessionId": "S", "params": map[string]any{
		"requestId": id, "networkId": id, "frameId": "main", "resourceType": "Document", "request": map[string]any{"url": to, "method": "GET"}}})
}
