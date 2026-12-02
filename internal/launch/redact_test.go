package launch

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactor(t *testing.T) {
	r := RedactorFor([]string{"PATH=/usr/bin", "TOK=abc/def\"12345", "SHORT=abc", "KEY=sk-12345678", "OTHER=sk-12345678-other"},
		map[string]string{"TOK": "afk:x", "SHORT": "afk:y"}, map[string]string{"KEY": "GW"})
	in := `t=abc/def"12345 j="abc/def\"12345" k=sk-12345678 short=abc path=/usr/bin`
	want := `t=[afk: secret hidden] j="[afk: secret hidden]" k=[afk: secret hidden] short=abc path=/usr/bin`
	if got := r.String(in); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	var none *Redactor
	if none.String("x") != "x" || RedactorFor(nil, nil, nil) != nil {
		t.Error("a nil redactor changed something")
	}
}

// A key streamed a few characters a line never shows whole or in part.
func TestLineRedactor(t *testing.T) {
	const key = "sk-gw-0123456789abcdef"
	r := NewRedactor([]string{key})
	delta := func(i int, s string) []byte {
		return []byte(`{"type":"stream_event","event":{"type":"content_block_delta","index":` + string(rune('0'+i)) + `,"delta":{"type":"text_delta","text":"` + s + `"}},"session_id":"s"}`)
	}
	in := [][]byte{delta(0, "my key: sk-g"), delta(0, "w-0123"), delta(0, "456789abc"), delta(0, "def and é more text here"),
		[]byte(`{"type":"stream_event","event":{"type":"content_block_stop","index":0}}`),
		delta(1, "tail sk-gw-01"), []byte(`{"type":"result","result":"x"}`)}
	l := r.Lines()
	var text strings.Builder
	var all []string
	for _, b := range in {
		for _, o := range l.Line(b) {
			all = append(all, string(o))
			var m struct {
				Event struct {
					Delta struct{ Text string } `json:"delta"`
				} `json:"event"`
			}
			if err := json.Unmarshal(o, &m); err != nil {
				t.Fatalf("not JSON: %s", o)
			}
			text.WriteString(m.Event.Delta.Text)
		}
	}
	got := text.String()
	if got != "my key: [afk: secret hidden] and é more text heretail sk-gw-01" {
		t.Errorf("text %q", got)
	}
	_ = all
	// The whole output, and a cut-off end.
	out := r.Stream([]byte(string(delta(0, "a sk-gw-0")) + "\n" + string(delta(0, "123456789abcdef b")) + "\n"))
	if strings.Contains(string(out), "sk-gw-0") || !strings.HasSuffix(string(out), "\n") {
		t.Errorf("stream %s", out)
	}
	if got := string(r.Tail([]byte("env: KEY=sk-gw-0123"))); got != "env: KEY=[afk: secret hidden]" {
		t.Errorf("tail %q", got)
	}
}
