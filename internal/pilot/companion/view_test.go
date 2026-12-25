package companion

import (
	"encoding/json"
	"math"
	"strconv"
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

	// Only an approval keeps its ends and spells out characters.
	const other = " \n a\\tb \u0645\u06cc\u200c\u062e \U0001f469\u200d\U0001f4bb \n "
	const kept = "a\\tb \u0645\u06cc\u200c\u062e \U0001f469\u200d\U0001f4bb"
	v = View{Scope: other, Transcript: other, Detail: other, Microphone: other, Route: other}.clean()
	for _, got := range []string{v.Scope, v.Transcript, v.Detail, v.Microphone, v.Route} {
		if got != kept {
			t.Errorf("%q, want %q", got, kept)
		}
	}

	exact, over := strings.Repeat("é", maxLine), strings.Repeat("é", maxLine+1)
	if v := (View{Microphone: exact, Route: over}).clean(); v.Microphone != exact || v.Route != exact+"…" {
		t.Errorf("microphone %q, route %q", v.Microphone, v.Route)
	}
}

func TestApprovalShowsHiddenCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"rm a b\nrm c":    "rm a b\nrm c",
		"rm a\r\nrm b":    `rm a\r` + "\nrm b",
		"rm a\rls":        `rm a\rls`,
		`rm a\ b`:         `rm a\\ b`,
		`say "hi" 'x'`:    `say "hi" 'x'`,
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

// TestFittingApprovalsAreExact recovers the original text from what is shown,
// so no two of these approvals can look the same.
func TestFittingApprovalsAreExact(t *testing.T) {
	quote := strings.NewReplacer(`"`, `\"`, "\n", `\n`)
	for _, in := range []string{
		"rm build\tmp", `rm build\tmp`, `rm build\\tmp`, "rm a\u200bb", `rm a\u200bb`, "a\U000e0041", `a\U000e0041`,
		"rm a\nrm b", "rm a\r\nrm b", "rm a\rrm b", `rm a\nrm b`, `rm a\r` + "\nrm b", "a\x00", `a\x00`, "a\ufffd", `a\ufffd`,
		"rm a", " rm a", "rm a ", "\nrm a", "rm a\n", "rm a\r\n", "rm a\t", `rm a\`, `rm a\ `, "rm a\u00a0",
		strings.Repeat(" ", 400) + `"open the second result"`, "x" + strings.Repeat("\n", maxAsk-1),
	} {
		if !FitsApproval(in) {
			t.Errorf("%.20q does not fit", in)
		}
		shown := View{Approval: in}.clean().Approval
		if got, err := strconv.Unquote(`"` + quote.Replace(shown) + `"`); err != nil || got != in {
			t.Errorf("%.20q shown as %.20q, which reads as %.20q (%v)", in, shown, got, err)
		}
	}
}

func TestUnusableApprovals(t *testing.T) {
	for in, want := range map[string]string{
		" ": "", "\n\n": "", " \n ": "", strings.Repeat("\n", maxAsk): "",
		"\t": `\t`, "\r\n": `\r` + "\n", "\u00a0": `\u00a0`, "\u2028": `\u2028`, " \u200b\u3164\u2800": ` \u200b\u3164\u2800`,
		"\xff": `\ufffd`, "rm a\xffb": `rm a\ufffdb`, "rm \xe2\x82": `rm \ufffd\ufffd`, "\xed\xa0\x80 rm": `\ufffd\ufffd\ufffd rm`,
	} {
		if FitsApproval(in) {
			t.Errorf("%.20q fits", in)
		}
		if got := (View{Approval: in}).clean().Approval; got != want {
			t.Errorf("%.20q shown as %.20q, want %q", in, got, want)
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
		{"replacement character at the limit", pad(maxAsk-6) + "\ufffd", true},
		{"replacement character over the limit", pad(maxAsk-5) + "\ufffd", false},
		{"invalid byte over the limit", pad(maxAsk-5) + "\xff", false},
		{"backslash at the limit", pad(maxAsk-2) + `\`, true},
		{"backslash over the limit", pad(maxAsk-1) + `\`, false},
		{"CRLF at the limit", pad(maxAsk-3) + "\r\n", true},
		{"CRLF over the limit", pad(maxAsk-2) + "\r\n", false},
		{"leading spaces at the limit", strings.Repeat(" ", maxAsk-1) + "x", true},
		{"leading spaces over the limit", strings.Repeat(" ", maxAsk) + "x", false},
		{"trailing spaces at the limit", "x" + strings.Repeat(" ", maxAsk-1), true},
		{"trailing spaces over the limit", "x" + strings.Repeat(" ", maxAsk), false},
		{"blank over the limit", strings.Repeat(" ", maxAsk+1), false},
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

// These have a graphic category in Unicode, but nothing to see of their own.
func TestApprovalShowsBlankCharacters(t *testing.T) {
	for _, r := range []rune{0x1d159, 0x13441, 0x13442, 0x16fe4, 0x2d7f, 0x1107f, 0x13440, 0xfffc} {
		code := strconv.QuoteRuneToASCII(r)
		code = code[1 : len(code)-1]
		if got := (View{Approval: "rm a" + string(r) + "b"}).clean().Approval; got != "rm a"+code+"b" {
			t.Errorf("%U shown as %q", r, got)
		}
		if !FitsApproval("rm a" + string(r) + "b") {
			t.Errorf("%U cannot be part of an approval", r)
		}
		if FitsApproval(string(r)) || FitsApproval(" "+string(r)+"\n") {
			t.Errorf("%U by itself fits", r)
		}
	}
	// Their visible neighbors stay as they are.
	const seen = "\U0001d158\U0001d15a\U0001342f\U00013443\u2422\u2d30\U00011066"
	if got := (View{Approval: seen}).clean().Approval; got != seen || !FitsApproval(seen) {
		t.Errorf("%q shown as %q", seen, got)
	}
	// Other text is not spelled out.
	if got := (View{Transcript: "a\U0001d159b"}).clean().Transcript; got != "a\U0001d159b" {
		t.Errorf("transcript %q", got)
	}
}

// Right-to-left text can be approved and is passed on as it is. The first two
// can look the same when laid out: only the panel can keep them apart.
func TestApprovalKeepsRightToLeftText(t *testing.T) {
	for _, in := range []string{"1 \u05d0", "\u05d0 1", "Send \u05dc\u05d0, \u05de\u05d7\u05e7 2?", "\u0633\u0644\u0627\u0645 \u0663"} {
		if got := (View{Approval: in}).clean().Approval; got != in || !FitsApproval(in) {
			t.Errorf("%+q shown as %+q", in, got)
		}
	}
}
