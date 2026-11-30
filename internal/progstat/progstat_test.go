package progstat

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func decodeMsg(t *testing.T, seq string) string {
	t.Helper()
	_, after, ok := strings.Cut(seq, ":msg=")
	if !ok {
		return ""
	}
	enc := strings.TrimSuffix(after, "\x1b\\")
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("msg is not base64: %v", err)
	}
	return string(b)
}

func TestSeq(t *testing.T) {
	got := Seq(Working, "claude / opus · high")
	if !strings.HasPrefix(got, "\x1b]7501;state=working:app=afk:msg=") || !strings.HasSuffix(got, "\x1b\\") {
		t.Fatalf("seq = %q", got)
	}
	if m := decodeMsg(t, got); m != "claude / opus · high" {
		t.Fatalf("msg = %q", m)
	}
	if got := Seq(Idle, ""); got != "\x1b]7501;state=idle:app=afk\x1b\\" {
		t.Fatalf("idle = %q", got)
	}
	if got := Seq(Clear, "ignored"); got != "\x1b]7501;state=clear:app=afk\x1b\\" {
		t.Fatalf("clear carries no message: %q", got)
	}
}

func TestSeqMessageIsOneCleanLine(t *testing.T) {
	m := decodeMsg(t, Seq(Error, "no answer:\n\ttried \x1b[31mclaude\x07  and\u0085 codex"))
	if m != "no answer: tried [31mclaude and codex" {
		t.Fatalf("msg = %q", m)
	}
	long := strings.Repeat("é", 300)
	m = decodeMsg(t, Seq(Working, long))
	if len(m) > maxMsg || !strings.HasSuffix(m, "…") || !strings.HasPrefix(m, "éé") {
		t.Fatalf("long msg = %d bytes %q", len(m), m)
	}
	for _, r := range m {
		if r == '�' {
			t.Fatal("cut in the middle of a character")
		}
	}
}

func TestEnabled(t *testing.T) {
	orca := func(k string) string {
		if k == "ORCA_PANE_KEY" {
			return "tab-1"
		}
		return ""
	}
	alias := func(k string) string {
		if k == "ORCA_AGENT_PANE" {
			return "tab-1"
		}
		return ""
	}
	none := func(string) string { return "" }
	cases := []struct {
		mode string
		env  func(string) string
		tty  bool
		want bool
	}{
		{"auto", orca, true, true},
		{"auto", alias, true, true},
		{"", orca, true, true},
		{"auto", none, true, false},
		{"on", none, true, true},
		{"off", orca, true, false},
		{"on", orca, false, false}, // never into a pipe
		{"auto", orca, false, false},
	}
	for _, c := range cases {
		if got := Enabled(c.mode, c.env, c.tty); got != c.want {
			t.Errorf("Enabled(%q, tty=%v) = %v, want %v", c.mode, c.tty, got, c.want)
		}
	}
}

func TestReporterSendsChangesOnly(t *testing.T) {
	var out bytes.Buffer
	r := New(true, &out)
	r.Report(Idle, "")
	r.Report(Idle, "")
	r.Report(Working, "routing")
	if s := r.Seq(Working, "routing"); s != "" {
		t.Fatalf("same state again = %q", s)
	}
	if got := strings.Count(out.String(), "\x1b]7501;"); got != 2 {
		t.Fatalf("%d reports, want 2: %q", got, out.String())
	}
	var off bytes.Buffer
	New(false, &off).Report(Working, "x")
	var nilR *Reporter
	nilR.Report(Working, "x")
	if off.Len() != 0 || nilR.Seq(Done, "") != "" {
		t.Fatal("an off or nil reporter sent something")
	}
}

func TestScrubPane(t *testing.T) {
	env := []string{
		"PATH=/bin",
		"ORCA_PANE_KEY=tab-1",
		"ORCA_AGENT_PANE=tab-1",
		"ORCA_AGENT_LAUNCH_TOKEN=t",
		"ORCA_AGENT_LAUNCH=t",
		"ORCA_AGENT_HOOK_PORT=4444",
		"ORCA_AGENT_HOOK_TOKEN=s",
		"ORCA_TERMINAL_ID=term-9",
		"HOME=/home/me",
	}
	got := ScrubPane(env)
	want := []string{"PATH=/bin", "ORCA_TERMINAL_ID=term-9", "HOME=/home/me"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ScrubPane = %q", got)
	}
	if env[1] != "ORCA_PANE_KEY=tab-1" {
		t.Fatal("ScrubPane changed its input")
	}
}

func TestSetOn(t *testing.T) {
	var out bytes.Buffer
	r := New(true, &out)
	r.Report(Done, "claude")
	r.SetOn(false)
	if got := out.String(); !strings.HasSuffix(got, Seq(Clear, "")) {
		t.Fatalf("switching off didn't clear: %q", got)
	}
	n := out.Len()
	r.Report(Working, "x")
	if out.Len() != n {
		t.Fatal("an off reporter sent a report")
	}
	r.SetOn(true)
	r.Report(Done, "claude")
	if !strings.HasSuffix(out.String(), Seq(Done, "claude")) {
		t.Fatalf("switched back on, the same state wasn't sent again: %q", out.String()[n:])
	}
	var quiet bytes.Buffer
	q := New(true, &quiet)
	q.SetOn(false) // nothing reported yet: nothing to clear
	var nilR *Reporter
	nilR.SetOn(true)
	if quiet.Len() != 0 {
		t.Fatalf("cleared with nothing reported: %q", quiet.String())
	}
}
