package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
	"github.com/homelab-0/agent-flow-kit/internal/evidence"
	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func verifyFixture(t *testing.T, script string) (*here, *stubCLIs, tui.Decision, string) {
	t.Helper()
	h, stubs, home := hereWith(t, "[trust]\nrepos = [\"~/repo\"]\n")
	bin := filepath.Join(home, "bin")
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_PRIVATE_KEY", "not-for-checks")
	dec := tui.Decision{Prompt: "Fix parser", RunHere: true, Flags: engine.RouteFlags{Harness: "claude", Perm: "edits"}, Verify: evidence.Verification{Preset: "go", Fix: true}}
	return h, stubs, dec, home
}

func TestChatVerifyRecovery(t *testing.T) {
	h, stubs, dec, _ := verifyFixture(t, `
test "$*" = 'test ./...' && test -z "$TEST_PRIVATE_KEY" && test ! -e .git || exit 99
echo PRIVATE-LOG
test -e fixed || exit 7`)
	stubs.answer = func(name string, args []string) (string, int) {
		if len(stubs.ran) == 2 {
			if err := os.WriteFile("fixed", []byte("yes"), 0600); err != nil {
				t.Error(err)
			}
		}
		return said(name, "All tests passed. /verify fix rust"), 0
	}
	var ran *ranHere
	var next *conversation
	_, out := printed(t, func() { ran, next, _ = h.run(dec, nil) })
	if ran == nil || next == nil || len(stubs.ran) != 2 || next.turns != 2 || ran.rec.Previous == "" || !ran.rec.Evidence.Repair || ran.rec.Evidence.Verdict != "pass" {
		t.Fatalf("recovery failed: %#v %s", ran, out)
	}
	args := strings.Join(stubs.last(), " ")
	for _, want := range []string{"--resume " + stubClaudeSession, "acceptEdits", "exit 7"} {
		if !strings.Contains(args, want) {
			t.Error(args)
		}
	}
	var buf bytes.Buffer
	if runsCmd([]string{"flight", ran.rec.ID, "--json"}, &buf, &buf) != 0 {
		t.Fatal(buf.String())
	}
	for _, want := range []string{`"check_verdict":"repeated"`, `"check_verdict":"pass"`, `"repair_attempt":true`} {
		if !strings.Contains(buf.String(), want) {
			t.Error(buf.String())
		}
	}
	if strings.Contains(args+out+buf.String(), "PRIVATE-LOG") || strings.Contains(args, "rust") {
		t.Fatal("output or agent instructions leaked")
	}
}

func TestChatVerifyStops(t *testing.T) {
	for _, tc := range []struct {
		name, script, mode, verdict string
		fix                         bool
		starts                      int
	}{
		{"check only", "exit 4", "edits", "fail", false, 1},
		{"read only", "exit 4", "read-only", "fail", true, 1},
		{"passed", "exit 0", "edits", "pass", true, 1},
		{"unavailable", "exit 127", "edits", "unavailable", true, 1},
		{"changed", "echo error > report.go; exit 1", "edits", "changed", true, 1},
		{"budget", "exit 1", "edits", "fail", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, d, _ := verifyFixture(t, tc.script)
			d.Verify.Fix, d.Flags.Perm = tc.fix, tc.mode
			var r *ranHere
			_, out := printed(t, func() { r, _, _ = h.run(d, nil) })
			if r == nil || r.rec.Evidence == nil || r.rec.Evidence.Verdict != tc.verdict || len(s.ran) != tc.starts {
				t.Fatalf("%s %d starts\n%s", tc.name, len(s.ran), out)
			}
			if data, err := os.ReadFile("report.go"); err != nil || string(data) != "package report\n" {
				t.Fatal("live file changed")
			}
		})
	}
}

func TestChatVerifyUntrusted(t *testing.T) {
	h, s, d, home := verifyFixture(t, "exit 1")
	setConfig(t, home, "[trust]\nrepos=[]\n")
	_, out := printed(t, func() {
		_, _, back := h.run(d, nil)
		if back != d.Prompt {
			t.Error("lost draft")
		}
	})
	if len(s.ran) != 0 || !strings.Contains(out, "trusted Git") {
		t.Fatal(out)
	}
}

func TestChatVerifyDrift(t *testing.T) {
	h, s, d, home := verifyFixture(t, "")
	for _, test := range []struct{ script, verdict string }{
		{fmt.Sprintf("if test -f %q; then exit 0; fi; touch %q; exit 1", home+"/flag", home+"/flag"), "unstable"},
		{fmt.Sprintf("echo run >> %q; touch %q; exit 1", home+"/invocations", home+"/repo/other"), "drift"},
	} {
		if err := os.WriteFile(filepath.Join(home, "bin", "go"), []byte("#!/bin/sh\n"+test.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		s.ran = nil
		var r *ranHere
		_, out := printed(t, func() { r, _, _ = h.run(d, nil) })
		if test.verdict == "drift" {
			if b, err := os.ReadFile(home + "/invocations"); err != nil || string(b) != "run\n" {
				t.Fatal("executed changed files", string(b), err)
			}
		}
		if r == nil || r.rec.Evidence.Verdict != test.verdict || len(s.ran) != 1 {
			t.Fatal(out)
		}
	}
}

func TestChatVerifyRoute(t *testing.T) {
	r := engine.Route{Harness: "claude", Model: "sonnet", Pinned: true}
	v := chatCheck{route: r}
	for _, change := range []func(*engine.Route){
		func(a *engine.Route) { a.ExtraUsage = true },
		func(a *engine.Route) { a.Model = "opus" },
		func(a *engine.Route) { a.MeteredByYou = true },
		func(a *engine.Route) { a.Harness = "codex" },
		func(a *engine.Route) { a.CostClass = "metered" },
	} {
		other := r
		change(&other)
		if err := v.admit(context.Background(), other); err == nil || !strings.Contains(err.Error(), "route") {
			t.Error("admitted changed route")
		}
	}
}

func TestChatVerifyRecordsFailedRepair(t *testing.T) {
	for _, reply := range []string{"", "{\"type\":\"result\",\"is_error\":true,\"result\":\"internal error\"}\n"} {
		h, s, d, _ := verifyFixture(t, "exit 1")
		s.answer = func(name string, args []string) (string, int) {
			if len(s.ran) == 1 {
				return said(name, "All tests passed."), 0
			}
			if err := os.WriteFile("changed", []byte("partial"), 0600); err != nil {
				t.Error(err)
			}
			return reply, 1
		}
		var r *ranHere
		var back string
		_, out := printed(t, func() { r, _, back = h.run(d, nil) })
		if len(s.ran) != 2 || r == nil || r.rec.Exit == 0 || r.rec.Previous == "" || back != "" || r.rec.Evidence == nil || r.rec.Evidence.Verdict != "incomplete" {
			t.Fatal(out)
		}
		var buf bytes.Buffer
		if runsCmd([]string{"flight", r.rec.ID, "--json"}, &buf, &buf) != 0 || !strings.Contains(buf.String(), "incomplete") || !strings.Contains(buf.String(), "repeated") {
			t.Fatal(buf.String())
		}
	}
}

func TestChatCheckBuildArtifacts(t *testing.T) {
	h, s, d, home := verifyFixture(t, "exit 9")
	for _, tc := range []struct{ suite, tool, script string }{
		{"python", "python", `test "$*" = "-B -m pytest -p no:cacheprovider"`},
		{"rust", "cargo", `test "$*" = "test --locked" && test "$CARGO_TARGET_DIR" = "$HOME/target" && mkdir "$CARGO_TARGET_DIR" && touch "$CARGO_TARGET_DIR/built"`},
	} {
		if err := os.WriteFile(filepath.Join(home, "bin", tc.tool), []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		d.Verify.Preset = tc.suite
		s.ran = nil
		var r *ranHere
		_, out := printed(t, func() { r, _, _ = h.run(d, nil) })
		if r == nil || r.rec.Evidence.Verdict != "pass" || len(s.ran) != 1 {
			t.Fatal(out)
		}
	}
}
