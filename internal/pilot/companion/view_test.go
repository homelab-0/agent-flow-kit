package companion

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanView(t *testing.T) {
	v := View{State: "Root", Microphone: "a\nb\x00", Transcript: "x\u202ey\r\n\tz\x1b[0m\xff", Detail: strings.Repeat("é", maxText+1),
		Approval: "to\u200b evil\u00a0\ufe0f\ny", Level: math.NaN(), Active: true}.clean()
	if v.State != "Unavailable" || v.Microphone != "a b" || v.Transcript != "xy\n z[0m" || v.Level != 0 {
		t.Fatalf("%+v", v)
	}
	if n := len([]rune(v.Detail)); n != maxText+1 || !strings.HasSuffix(v.Detail, "é…") {
		t.Fatal(n)
	}
	if v.Approval != `to\u200b evil\u00a0\ufe0f`+"\ny" {
		t.Fatalf("%q", v.Approval)
	}
	for _, tc := range []struct {
		in   View
		want float64
	}{
		{View{Level: 7, Active: true}, 1}, {View{Level: .4, Active: true}, .4}, {View{Level: -1, Active: true}, 0},
		{View{Level: .4}, 0}, {View{Level: .4, Active: true, Muted: true}, 0}, {View{Level: math.Inf(1), Active: true}, 1},
	} {
		if got := tc.in.clean().Level; got != tc.want {
			t.Errorf("%+v: %v", tc.in, got)
		}
	}
}

func TestCleanState(t *testing.T) {
	for _, s := range []string{"Ready", "Starting", "Listening", "Hearing", "Thinking", "Speaking", "Working", "Interrupted", "Unavailable"} {
		if got := (View{State: s}).clean().State; got != s {
			t.Errorf("%s became %s", s, got)
		}
	}
	for in, want := range map[string]string{"": "Ready", "listening": "Unavailable", "Listening ": "Unavailable", "Allowed": "Unavailable"} {
		if got := (View{State: in}).clean().State; got != want {
			t.Errorf("%q became %s, want %s", in, got, want)
		}
	}
}

func TestCleanPlainText(t *testing.T) {
	const in = "<b>one</b>\r\n\r\ntwo\u2028three\a\n"
	const text, line = "<b>one</b>\n\ntwo three", "<b>one</b>  two three"
	v := View{Scope: in, Transcript: in, Detail: in, Microphone: in, Route: in}.clean()
	for name, got := range map[string]string{"scope": v.Scope, "transcript": v.Transcript, "detail": v.Detail} {
		if got != text {
			t.Errorf("%s: %q", name, got)
		}
	}
	if v.Microphone != line || v.Route != line {
		t.Errorf("microphone %q, route %q", v.Microphone, v.Route)
	}

	exact, over := strings.Repeat("é", maxLine), strings.Repeat("é", maxLine+1)
	if v := (View{Microphone: exact, Route: over}).clean(); v.Microphone != exact || v.Route != exact+"…" {
		t.Errorf("microphone %q, route %q", v.Microphone, v.Route)
	}
}

func TestApprovalShowsHiddenCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"rm a b\nrm c":    "rm a b\nrm c",
		"rm a\r\nrm b":    "rm a\nrm b",
		"rm a\rls":        `rm a\rls`,
		"rm\ta":           `rm\ta`,
		"rm \u202egpj.a":  `rm \u202egpj.a`,
		"rm a\u200db":     `rm a\u200db`,
		"rm a\u00adb":     `rm a\u00adb`,
		"rm a\u3164b":     `rm a\u3164b`,
		"rm a\u2800b":     `rm a\u2800b`,
		"rm a\U000e0041b": `rm a\U000e0041b`,
		"rm a\xffb":       `rm a\ufffdb`,
		"rm a\ufffdb":     `rm a\ufffdb`,
	} {
		if got := (View{Approval: in}).clean().Approval; got != want {
			t.Errorf("%q shown as %q, want %q", in, got, want)
		}
	}
}

func TestApprovalLength(t *testing.T) {
	pad := func(n int) string { return strings.Repeat("é", n) }
	for _, tc := range []struct {
		name, in string
		fits     bool
	}{
		{"empty", "", true},
		{"at the limit", pad(maxAsk), true},
		{"over the limit", pad(maxAsk + 1), false},
		{"hidden character at the limit", pad(maxAsk-6) + "\u200b", true},
		{"hidden character over the limit", pad(maxAsk-5) + "\u200b", false},
		{"long escape over the limit", pad(maxAsk-9) + "\U000e0041", false},
		{"invalid byte at the limit", pad(maxAsk-6) + "\xff", true},
		{"invalid byte over the limit", pad(maxAsk-5) + "\xff", false},
	} {
		if got := FitsApproval(tc.in); got != tc.fits {
			t.Errorf("%s: fits %v", tc.name, got)
		}
		// Text that fits is shown whole. Anything longer is visibly cut.
		shown := View{Approval: tc.in}.clean().Approval
		if tc.fits && shown != reveal(tc.in) {
			t.Errorf("%s: a fitting approval changed", tc.name)
		}
		if !tc.fits && (!strings.HasSuffix(shown, "…") || utf8.RuneCountInString(shown) != maxAsk+1) {
			t.Errorf("%s: cut to %d characters", tc.name, utf8.RuneCountInString(shown))
		}
	}
}

func TestViewJSON(t *testing.T) {
	got, err := json.Marshal(View{State: "Listening", Microphone: "Headset", Scope: "one\ntwo", Transcript: `say "hi"`,
		Detail: "d", Route: "local", ApprovalID: 4242, Approval: "a\u200bb", Level: math.Inf(1), Active: true, Working: true}.clean())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"state":"Listening","microphone":"Headset","scope":"one\ntwo","transcript":"say \"hi\"",` +
		`"detail":"d","route":"local","approval":"a\\u200bb","level":1,"active":true,"muted":false,"working":true}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
