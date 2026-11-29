package session

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// turn reads a fixture through a decoder and returns every event and the
// log of them. The fixtures are written from each CLI's documented format
// (testdata/README.md), not recorded.
func turn(t *testing.T, format, file string) ([]Event, *Log) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := NewDecoder(format)
	if !d.Knows() {
		t.Fatalf("no decoder for %s", format)
	}
	var evs []Event
	log := &Log{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		for _, ev := range d.Line(sc.Bytes()) {
			evs = append(evs, ev)
			log.Add(ev)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("%s was not read to its end: %v", file, err)
	}
	return evs, log
}

func lines(log *Log) []string {
	var out []string
	for _, s := range log.Steps {
		out = append(out, s.Line())
	}
	return out
}

func TestClaudeTurn(t *testing.T) {
	evs, log := turn(t, "claude-events", "claude-turn.jsonl")
	if log.Session != "3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44" {
		t.Errorf("session %q", log.Session)
	}
	// The pieces as they were written, once: the whole messages that
	// follow them are not the text a second time, a subagent's words are
	// not the turn's, and a second message starts after a blank line.
	if got, want := log.Text(), "I'll add the flag.\n\nAdded --since."; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	want := []string{
		"Read cmd/afk/report.go",
		"edit cmd/afk/report.go",
		"Task look around",
		"Bash go test ./cmd/afk/ -run Report (failed)",
	}
	if got := lines(log); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("steps\n got %q\nwant %q", got, want)
	}
	// The edit that went through is also reported as a file change, for a
	// watcher that only wants those.
	var files []string
	for _, ev := range evs {
		if ev.Kind == File {
			files = append(files, ev.Step.Op+" "+ev.Step.Detail)
		}
	}
	if len(files) != 1 || files[0] != "edit cmd/afk/report.go" {
		t.Errorf("file events %q", files)
	}
	if len(evs) < 2 {
		t.Fatalf("%d events: the turn has no end", len(evs))
	}
	last := evs[len(evs)-1]
	used := evs[len(evs)-2]
	if last.Kind != Done || used.Kind != Used || used.Usage == nil || used.Usage.Input != 4312 || used.Usage.Output != 90 {
		t.Errorf("end of the turn: %+v then %+v", used, last)
	}
}

// Without --include-partial-messages there are no pieces, so the whole
// messages are the text.
func TestClaudeTurnWithoutPartialMessages(t *testing.T) {
	d := NewDecoder("claude-events")
	log := &Log{}
	for _, l := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"First."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Second."}]}}`,
		`{"type":"result","is_error":true,"result":"overloaded"}`,
	} {
		for _, ev := range d.Line([]byte(l)) {
			log.Add(ev)
		}
	}
	if log.Text() != "First.\n\nSecond." || log.Failed != "overloaded" {
		t.Errorf("text %q failed %q", log.Text(), log.Failed)
	}
}

// A message's text can come as several blocks: on one line, or a line
// each under the message's id. A block is no paragraph. The next message
// is one, whether it names itself or not.
func TestClaudeTextBlocksOfOneMessageAreOneParagraph(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"blocks on one line": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"First "},{"type":"text","text":"second."}]}}`,
			`{"type":"assistant","message":{"id":"msg_2","content":[{"type":"text","text":"Third "},{"type":"text","text":"fourth."}]}}`,
		}, "First second.\n\nThird fourth."},
		"a line for each block": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"First "}]}}`,
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"second."}]}}`,
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}]}}`,
			`{"type":"assistant","message":{"id":"msg_2","content":[{"type":"text","text":"Third."}]}}`,
		}, "First second.\n\nThird."},
		"no ids": {[]string{
			`{"type":"assistant","message":{"content":[{"type":"text","text":"First "},{"type":"text","text":"second."}]}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"Third."}]}}`,
		}, "First second.\n\nThird."},
		"a message with no text between": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"First."}]}}`,
			`{"type":"assistant","message":{"id":"msg_2","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}]}}`,
			`{"type":"assistant","message":{"id":"msg_3","content":[{"type":"text","text":"Second."}]}}`,
		}, "First.\n\nSecond."},
		// What is written after a call is a paragraph of its own, in
		// the message the call is in too.
		"text, a call and text on one line": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"I will read it."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{}},{"type":"text","text":"Done."}]}}`,
		}, "I will read it.\n\nDone."},
		"text, a call and text, a line each": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"I will read it."}]}}`,
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{}}]}}`,
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1"}]}}`,
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"Done "},{"type":"text","text":"now."}]}}`,
		}, "I will read it.\n\nDone now."},
		"a call before any text": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{}},{"type":"text","text":"Done."}]}}`,
		}, "Done."},
		"an empty block first": {[]string{
			`{"type":"assistant","message":{"id":"msg_1","content":[{"type":"text","text":"First."}]}}`,
			`{"type":"assistant","message":{"id":"msg_2","content":[{"type":"text","text":""},{"type":"text","text":"Second "},{"type":"text","text":"half."}]}}`,
		}, "First.\n\nSecond half."},
	} {
		if _, log := feed("claude-events", tc.lines...); log.Text() != tc.want {
			t.Errorf("%s: %q, want %q", name, log.Text(), tc.want)
		}
	}
}

func TestCodexTurn(t *testing.T) {
	evs, log := turn(t, "codex-items", "codex-turn.jsonl")
	if log.Session != "0199a213-81c0-7800-8aa1-bbab2a035a53" {
		t.Errorf("session %q", log.Session)
	}
	if got, want := log.Text(), "I'll add the flag.\n\nAdded --since."; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	want := []string{
		"shell bash -lc 'rg -n since cmd/afk' (failed)",
		"edit cmd/afk/report.go",
		"add cmd/afk/report_test.go",
		"docs.search",
		"web search go flag duration",
	}
	if got := lines(log); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("steps\n got %q\nwant %q", got, want)
	}
	if len(evs) < 2 {
		t.Fatalf("%d events: the turn has no end", len(evs))
	}
	last, used := evs[len(evs)-1], evs[len(evs)-2]
	if last.Kind != Done || used.Kind != Used || used.Usage == nil || used.Usage.Input != 24763 || used.Usage.Output != 122 {
		t.Errorf("end of the turn: %+v then %+v", used, last)
	}
}

func TestCodexFailures(t *testing.T) {
	for line, want := range map[string]string{
		`{"type":"turn.failed","error":{"message":"usage limit reached"}}`: "usage limit reached",
		`{"type":"error","message":"stream disconnected"}`:                 "stream disconnected",
	} {
		evs := NewDecoder("codex-items").Line([]byte(line))
		if len(evs) != 1 || evs[0].Kind != Failed || evs[0].Text != want {
			t.Errorf("%s: %+v", line, evs)
		}
	}
}

// A session id goes back to the CLI as an argument, so one that could be
// read as an option or a path is never reported.
func TestOnlyASafeSessionIDIsReported(t *testing.T) {
	for _, id := range []string{"--dangerously-skip-permissions", "../../etc/passwd", "a b", "abc", "", strings.Repeat("a", 200), "id;rm -rf", "$(id)"} {
		if ValidID(id) {
			t.Errorf("%q passed", id)
		}
		line := `{"type":"thread.started","thread_id":` + quote(id) + `}`
		if evs := NewDecoder("codex-items").Line([]byte(line)); len(evs) != 0 {
			t.Errorf("codex reported %q: %+v", id, evs)
		}
		line = `{"type":"system","subtype":"init","session_id":` + quote(id) + `}`
		if evs := NewDecoder("claude-events").Line([]byte(line)); len(evs) != 0 {
			t.Errorf("claude reported %q: %+v", id, evs)
		}
		l := &Log{}
		l.Add(Event{Kind: Started, Session: id})
		if l.Session != "" {
			t.Errorf("the log kept %q", id)
		}
	}
	for _, id := range []string{"3f6c1a52-9d0e-4b7a-8c11-5e2f7a9b0c44", "ses_01HZX", "thread:42.a"} {
		if !ValidID(id) {
			t.Errorf("%q refused", id)
		}
	}
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

// What a CLI calls a tool, and what the tool was asked, come from the
// model: they are kept to one line and a fixed length, without control
// characters.
func TestStepDetailIsOneSafeLine(t *testing.T) {
	cmd := "echo hi\n\x1b[2Jrm -rf /\r\x07" + strings.Repeat("x", 500)
	b := `{"type":"item.started","item":{"id":"i1","type":"command_execution","command":` + jsonString(cmd) + `}}`
	evs := NewDecoder("codex-items").Line([]byte(b))
	if len(evs) != 1 {
		t.Fatalf("%+v", evs)
	}
	d := evs[0].Step.Detail
	if strings.ContainsAny(d, "\n\r\x1b\x07") || len(d) > detailMax+len("…") || !strings.HasPrefix(d, "echo hi [2Jrm -rf /") {
		t.Errorf("detail %q", d)
	}
}

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteString(string("0123456789abcdef"[r>>4]))
			b.WriteString(string("0123456789abcdef"[r&15]))
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func TestLogKeepsOneLineAStep(t *testing.T) {
	l := &Log{}
	l.Add(Event{Kind: Tool, Step: &Step{ID: "a", Name: "Bash", Detail: "make", Status: StepStarted}})
	if got := lines(l); len(got) != 1 || got[0] != "Bash make …" {
		t.Fatalf("%q", got)
	}
	// Its end replaces its start, and keeps the detail when the end has none.
	l.Add(Event{Kind: Tool, Step: &Step{ID: "a", Name: "Bash", Status: StepDone}})
	if got := lines(l); len(got) != 1 || got[0] != "Bash make" {
		t.Fatalf("%q", got)
	}
	// Steps without an id are each their own line.
	l.Add(Event{Kind: Tool, Step: &Step{Name: "web search", Detail: "x", Status: StepDone}})
	l.Add(Event{Kind: Tool, Step: &Step{Name: "web search", Detail: "x", Status: StepDone}})
	if len(l.Steps) != 3 {
		t.Fatalf("%q", lines(l))
	}
	// A turn with more steps than the log keeps counts the rest.
	for i := 0; i < maxLogSteps+10; i++ {
		l.Add(Event{Kind: Tool, Step: &Step{Name: "t", Status: StepDone}})
	}
	if len(l.Steps) != maxLogSteps || l.More != 13 {
		t.Errorf("%d steps kept, %d more", len(l.Steps), l.More)
	}
	l.Reset()
	if len(l.Steps) != 0 || l.Text() != "" || l.More != 0 {
		t.Errorf("after reset: %+v", l)
	}
}

func TestAnUnknownFormatReportsNothing(t *testing.T) {
	d := NewDecoder("")
	if d.Knows() || len(d.Line([]byte(`{"type":"result","result":"x"}`))) != 0 || d.Usage() != nil {
		t.Error("a decoder with no format reported something")
	}
	// Lines that are not the format's JSON are skipped, never fatal.
	for _, f := range []string{"claude-events", "codex-items"} {
		for _, l := range []string{"", "not json", `[1,2]`, `{"type":7}`, `{"type":"assistant","message":{"content":"text"}}`} {
			if evs := NewDecoder(f).Line([]byte(l)); len(evs) != 0 {
				t.Errorf("%s %q: %+v", f, l, evs)
			}
		}
	}
}
