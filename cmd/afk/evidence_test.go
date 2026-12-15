package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/engine"
)

func TestEvidenceReceiptToFlight(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(name string, _ []string) (string, int) {
		return said(name, "I edited private.go. All tests passed. Secret text."), 0
	}
	ran, _, _, out := h.send(t, "Read secret.go and check parser.", engine.RouteFlags{Harness: "claude"}, nil)
	if ran == nil || ran.rec.Evidence == nil || ran.rec.Proof != nil || ran.rec.Outcome != nil {
		t.Fatal(out)
	}
	for _, want := range []string{"no matching read", "Git shows no file changes", "no completed test command", "/evidence"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if err := ran.rate("partly"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"flight", ran.rec.ID}, {"flight", ran.rec.ID, "--json"}} {
		var buf, errs bytes.Buffer
		if runsCmd(args, &buf, &errs) != 0 {
			t.Fatal(errs.String())
		}
		for _, secret := range []string{"secret.go", "private.go", "Secret text"} {
			if strings.Contains(buf.String(), secret) {
				t.Fatal(buf.String())
			}
		}
		if len(args) == 2 {
			if !strings.Contains(buf.String(), "no completed test command") {
				t.Fatal(buf.String())
			}
		} else {
			var f flightReport
			if json.Unmarshal(buf.Bytes(), &f) != nil || len(f.Steps) != 1 || f.Steps[0].Evidence == nil || *f.Steps[0].Evidence != *ran.rec.Evidence {
				t.Fatal(buf.String())
			}
		}
	}
	if len(stubs.ran) != 1 {
		t.Fatal("inspection launched an agent")
	}
}

func TestEvidenceResetsOnFailover(t *testing.T) {
	h, stubs, _ := hereWith(t, "")
	stubs.answer = func(name string, _ []string) (string, int) {
		if len(stubs.ran) > 1 {
			return said(name, "All tests passed."), 0
		}
		if name == "codex" {
			return `{"type":"item.completed","item":{"type":"command_execution","command":"go test ./...","exit_code":0}}
{"type":"turn.failed","error":{"message":"internal error"}}
`, 1
		}
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"b","input":{"command":"go test ./..."}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b","is_error":false}]}}
{"type":"result","is_error":true,"result":"internal error"}
`, 1
	}
	ran, _, _, out := h.send(t, "add a flag", engine.RouteFlags{}, nil)
	if ran == nil || len(stubs.ran) != 2 || ran.rec.Evidence == nil || ran.rec.Evidence.Checks != 0 || !strings.Contains(out, "no completed test command") {
		t.Fatal(out)
	}
}
