package main

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// waysRig opens Pilot with stand-ins that only note what they were asked to do.
type waysRig struct {
	checked error // from check
	code    int   // from native and text
	stopped error // from stop

	calls     []string
	out, errs strings.Builder
}

func (r *waysRig) open(args ...string) int {
	note := func(what string) { r.calls = append(r.calls, what) }
	return pilotWays{
		check:  func() error { note("check"); return r.checked },
		native: func(_, _ io.Writer) int { note("native"); return r.code },
		stop:   func() error { note("stop"); return r.stopped },
		text:   func(link bool, _, _ io.Writer) int { note(fmt.Sprint("text ", link)); return r.code },
	}.open(args, &r.out, &r.errs)
}

func TestPilotCommandOpens(t *testing.T) {
	absent := pilotAbsent("Quickshell is not on PATH")
	refused := errors.New("Two desktops.")
	for name, test := range map[string]struct {
		args  []string
		rig   waysRig
		code  int
		calls string
		errs  string // exactly, unless it is the help
	}{
		"native":                {calls: "check, native"},
		"native that failed":    {rig: waysRig{code: 1}, code: 1, calls: "check, native"},
		"no desktop for it":     {rig: waysRig{checked: pilotAbsent("")}, calls: "check, text false"},
		"something is missing":  {rig: waysRig{checked: absent}, calls: "check, text false", errs: "afk pilot: Quickshell is not on PATH. Opening the text companion instead.\n"},
		"the text failed too":   {rig: waysRig{checked: absent, code: 1}, code: 1, calls: "check, text false", errs: "afk pilot: Quickshell is not on PATH. Opening the text companion instead.\n"},
		"refused":               {rig: waysRig{checked: refused}, code: 1, calls: "check", errs: "afk pilot: Two desktops. Or run afk pilot --text for the text companion.\n"},
		"missing and refused":   {rig: waysRig{checked: fmt.Errorf("%w Two desktops.", absent)}, code: 1, calls: "check", errs: "afk pilot: Quickshell is not on PATH Two desktops. Or run afk pilot --text for the text companion.\n"},
		"text":                  {args: []string{"--text"}, rig: waysRig{checked: refused}, calls: "text false"},
		"link":                  {args: []string{"--print"}, rig: waysRig{checked: refused}, calls: "text true"},
		"link that failed":      {args: []string{"--print"}, rig: waysRig{code: 1}, code: 1, calls: "text true"},
		"stop":                  {args: []string{"stop"}, rig: waysRig{checked: refused, code: 1}, calls: "stop"},
		"nothing to stop":       {args: []string{"stop"}, rig: waysRig{stopped: errors.New("no session")}, code: 1, calls: "stop", errs: "afk pilot stop: no session\n"},
		"stop and more":         {args: []string{"stop", "now"}, code: 2, errs: pilotHelp},
		"stop twice":            {args: []string{"stop", "stop"}, code: 2, errs: pilotHelp},
		"stop as one of two":    {args: []string{"--text", "stop"}, code: 2, errs: pilotHelp},
		"two modes":             {args: []string{"--text", "--print"}, code: 2, errs: pilotHelp},
		"text and more":         {args: []string{"--text", ""}, code: 2, errs: pilotHelp},
		"link and more":         {args: []string{"--print", "x"}, code: 2, errs: pilotHelp},
		"an empty word":         {args: []string{""}, code: 2, errs: pilotHelp},
		"several empty words":   {args: []string{"", ""}, code: 2, errs: pilotHelp},
		"unknown":               {args: []string{"--native"}, code: 2, errs: pilotHelp},
		"no remote chat offers": {args: []string{"--routes"}, code: 2, errs: pilotHelp},
	} {
		t.Run(name, func(t *testing.T) {
			r := test.rig
			if code := r.open(test.args...); code != test.code {
				t.Errorf("returned %d", code)
			}
			if calls := strings.Join(r.calls, ", "); calls != test.calls {
				t.Errorf("did %q", calls)
			}
			if r.errs.String() != test.errs {
				t.Errorf("said %q", r.errs.String())
			}
			// A line there would tell whoever started it that Pilot is open.
			if r.out.Len() != 0 {
				t.Errorf("said %q on stdout", r.out.String())
			}
		})
	}
}

func TestPilotCommandHelp(t *testing.T) {
	for _, line := range []string{"  afk pilot   ", "  afk pilot stop  ", "  afk pilot --text ", "  afk pilot --print "} {
		if strings.Count(pilotHelp, "\n"+line) != 1 {
			t.Errorf("%q is not in the help once", line)
		}
	}
	for line := range strings.Lines(pilotHelp) {
		if len([]rune(line)) > 90 {
			t.Errorf("too long: %q", line)
		}
	}
}

// The control panel asks whether to open Pilot in a browser, and says that it has no
// microphone. That must be what opens.
func TestPilotCommandFromControlPanel(t *testing.T) {
	if cmd := pilotWindow("/opt/afk"); cmd.Path != "/opt/afk" || !slices.Equal(cmd.Args[1:], []string{"pilot", "--text"}) {
		t.Fatalf("starts %q", cmd.Args)
	}
}

func TestPilotNativeLaunchElsewhere(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("this is about other systems")
	}
	var out, errs strings.Builder
	if err := checkNativePilot(); err != pilotAbsent("") {
		t.Errorf("checked %v", err)
	}
	if err := stopNativePilot(); err == nil || !strings.Contains(err.Error(), "require Linux") {
		t.Errorf("stopped with %v", err)
	}
	if openNativePilot(&out, &errs) != 1 || out.Len() != 0 || !strings.Contains(errs.String(), "require Linux") {
		t.Errorf("opened with %q and %q", out.String(), errs.String())
	}
}
