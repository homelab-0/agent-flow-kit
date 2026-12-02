package launch

import "testing"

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
